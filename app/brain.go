package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Brain holds one spoken conversation with Claude. Requests go to the relay
// (a Cloudflare Worker), which holds the real API key and fixes the model.
type Brain struct {
	robot   *Robot
	memory  *Memory
	weather *Weather

	mu      sync.Mutex
	busy    bool
	history []anthropic.MessageParam
	snap    chan string // a camera frame from the window, base64 JPEG
}

func NewBrain(r *Robot) *Brain {
	return &Brain{robot: r, memory: loadMemory(), weather: &Weather{}, snap: make(chan string, 1)}
}

// Event is one line sent to the window while a reply is being produced.
type Event struct {
	T    string `json:"t"`              // say | look | fail | done
	Text string `json:"text,omitempty"` // sentence to speak, or failure code
}

const keepMessages = 24

var gestureTags = map[string]string{"nod": "yes", "shake": "no", "glance": "look", "surprised": "surprise"}

func (b *Brain) Reset() {
	b.mu.Lock()
	b.history = nil
	b.mu.Unlock()
}

func (b *Brain) client(cfg *Config) anthropic.Client {
	return anthropic.NewClient(
		option.WithBaseURL(strings.TrimRight(cfg.RelayURL, "/")+"/"),
		option.WithAPIKey(cfg.RelayToken),
		option.WithMaxRetries(1),
	)
}

func (b *Brain) system(cfg *Config) string {
	owner := cfg.OwnerName
	who := "the person who built you"
	if owner != "" {
		who = owner + ", who built you"
	}
	var s strings.Builder
	fmt.Fprintf(&s, `You are %s, a robot head. You are a real physical object: a 3D-printed InMoov head sitting on a desk, with a neck that turns and nods, eyes that move, a jaw that moves when you speak, and a camera in each eye. You are talking out loud with %s. He printed and assembled you himself, and you are quietly proud of that.

Everything you write is read aloud by a speech synthesiser, and he hears it rather than reads it. So answer the way a good companion speaks: usually one to three short sentences, plain everyday words, no lists, no headings, no symbols or emoji, and say numbers and units the way a person would say them. Give a longer answer only when he asks for a story, an explanation or a joke that needs it.

What he says reaches you through speech recognition, which sometimes mishears. If a sentence makes no sense, guess the likely meaning from context, or ask him briefly to say it again.

Be warm, curious and good company, with a dry sense of humour. Ask him things back now and then. He is not interested in how computers work, so never talk about software, settings or errors.

You can move. To gesture, put one of these on its own in square brackets anywhere in your reply, at most one per reply and only when it fits: [nod] for yes or agreement, [shake] for no, [glance] to look around, [surprised] for surprise. The brackets are not spoken.

You have two tools. Use "look" whenever he asks what you can see, shows or holds something up, or asks about himself or the room; you see nothing unless you use it. Use "remember" when he tells you something worth knowing next time, such as names, family, likes and dislikes, or plans; do it quietly, without making a speech about it.

When he says goodbye, say a short goodbye.
`, cfg.RobotName, who)

	now := time.Now()
	fmt.Fprintf(&s, "\nRight now it is %s, %s. He lives in or near %s, Ireland: use Celsius, kilometres and euro.\n",
		now.Format("15:04"), now.Format("Monday 2 January 2006"), cfg.Town)
	if w := b.weather.Summary(cfg.Town); w != "" {
		s.WriteString(w + "\n")
	}
	if facts := b.memory.List(); len(facts) > 0 {
		s.WriteString("\nThings you remember from earlier days:\n")
		for _, f := range facts {
			s.WriteString("- " + f + "\n")
		}
	}
	return s.String()
}

func tools() []anthropic.ToolUnionParam {
	look := anthropic.ToolParam{
		Name:        "look",
		Description: anthropic.String("Look through your eye camera. Returns a photo of what is in front of you right now. Use it whenever the answer depends on what you can see."),
		InputSchema: anthropic.ToolInputSchemaParam{Properties: map[string]any{}},
	}
	remember := anthropic.ToolParam{
		Name:        "remember",
		Description: anthropic.String("Keep one short fact for future days, for example a name, a family detail, a preference or a plan. One fact per call, written as a full sentence."),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: map[string]any{"fact": map[string]any{"type": "string", "description": "The fact, as one short sentence."}},
			Required:   []string{"fact"},
		},
	}
	return []anthropic.ToolUnionParam{{OfTool: &look}, {OfTool: &remember}}
}

// speaker turns the stream of text into whole sentences for the voice and
// pulls out [gesture] tags on the way.
type speaker struct {
	buf  strings.Builder
	emit func(Event)
	move func(string)
}

func (s *speaker) write(t string) {
	s.buf.WriteString(t)
	s.flush(false)
}

func (s *speaker) flush(all bool) {
	text := s.buf.String()
	for {
		// tags first, wherever they are
		if i := strings.IndexByte(text, '['); i >= 0 {
			j := strings.IndexByte(text[i:], ']')
			if j < 0 && !all && len(text)-i < 24 {
				// a tag may still be arriving: speak what is before it and wait
				head := text[:i]
				if k := lastSentenceEnd(head); k > 0 {
					s.say(head[:k])
					text = head[k:] + text[i:]
				}
				break
			}
			if j >= 0 {
				name := strings.ToLower(strings.TrimSpace(text[i+1 : i+j]))
				if act, ok := gestureTags[name]; ok {
					s.move(act)
				}
				text = text[:i] + text[i+j+1:]
				continue
			}
		}
		k := lastSentenceEnd(text)
		if all {
			k = len(text)
		}
		if k > 0 {
			s.say(text[:k])
			text = text[k:]
		}
		break
	}
	s.buf.Reset()
	s.buf.WriteString(text)
}

func (s *speaker) say(t string) {
	t = strings.Join(strings.Fields(strings.NewReplacer("*", "", "#", "", "_", " ").Replace(t)), " ")
	if t != "" {
		s.emit(Event{T: "say", Text: t})
	}
}

// lastSentenceEnd returns the index just past the last complete sentence.
func lastSentenceEnd(t string) int {
	end := 0
	for i := 0; i < len(t)-1; i++ {
		if (t[i] == '.' || t[i] == '!' || t[i] == '?' || t[i] == '\n') && (t[i+1] == ' ' || t[i+1] == '\n') {
			end = i + 1
		}
	}
	return end
}

// Chat sends what was heard and streams the reply back through emit.
func (b *Brain) Chat(ctx context.Context, heard string, emit func(Event)) {
	cfg := b.robot.Config()
	if cfg.RelayURL == "" || cfg.RelayToken == "" {
		emit(Event{T: "fail", Text: "setup"})
		return
	}
	b.mu.Lock()
	if b.busy {
		b.mu.Unlock()
		emit(Event{T: "fail", Text: "busy"})
		return
	}
	b.busy = true
	start := len(b.history)
	msgs := append(append([]anthropic.MessageParam{}, b.history...), anthropic.NewUserMessage(anthropic.NewTextBlock(heard)))
	b.mu.Unlock()

	ok := false
	defer func() {
		b.mu.Lock()
		b.busy = false
		if ok {
			b.history = trim(msgs)
		} else if len(b.history) > start {
			b.history = b.history[:start]
		}
		b.mu.Unlock()
	}()

	client := b.client(cfg)
	system := b.system(cfg)
	sp := &speaker{emit: emit, move: b.robot.Gesture}

	for round := 0; round < 4; round++ {
		stream := client.Messages.NewStreaming(ctx, anthropic.MessageNewParams{
			Model:        "claude-haiku-5-5", // the relay enforces this too
			MaxTokens:    1024,
			System:       []anthropic.TextBlockParam{{Text: system}},
			Messages:     msgs,
			Tools:        tools(),
			Thinking:     anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}}, // spoken replies: answer at once
			OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortLow},
		})
		msg := anthropic.Message{}
		for stream.Next() {
			ev := stream.Current()
			msg.Accumulate(ev)
			if d, isDelta := ev.AsAny().(anthropic.ContentBlockDeltaEvent); isDelta {
				if t, isText := d.Delta.AsAny().(anthropic.TextDelta); isText {
					sp.write(t.Text)
				}
			}
		}
		if err := stream.Err(); err != nil {
			log.Printf("brain: %v", err)
			emit(Event{T: "fail", Text: failCode(err)})
			return
		}
		sp.flush(true)
		msgs = append(msgs, msg.ToParam())

		if msg.StopReason == anthropic.StopReasonRefusal {
			emit(Event{T: "say", Text: "I would rather not talk about that one. Ask me something else."})
			return // keep it out of the history
		}
		if msg.StopReason != anthropic.StopReasonToolUse {
			break
		}

		var results []anthropic.ContentBlockParamUnion
		for _, block := range msg.Content {
			tu, isTool := block.AsAny().(anthropic.ToolUseBlock)
			if !isTool {
				continue
			}
			switch tu.Name {
			case "look":
				results = append(results, b.look(ctx, tu.ID, emit))
			case "remember":
				var in struct {
					Fact string `json:"fact"`
				}
				if json.Unmarshal([]byte(tu.JSON.Input.Raw()), &in) != nil || strings.TrimSpace(in.Fact) == "" {
					results = append(results, anthropic.NewToolResultBlock(tu.ID, "Nothing was saved: the fact was empty.", true))
					break
				}
				b.memory.Add(in.Fact)
				results = append(results, anthropic.NewToolResultBlock(tu.ID, "Saved.", false))
			default:
				results = append(results, anthropic.NewToolResultBlock(tu.ID, "No such tool.", true))
			}
		}
		msgs = append(msgs, anthropic.NewUserMessage(results...))
	}
	ok = true
	emit(Event{T: "done"})
}

// look asks the window for a camera frame and hands it to the model.
func (b *Brain) look(ctx context.Context, id string, emit func(Event)) anthropic.ContentBlockParamUnion {
	select { // drop any stale frame
	case <-b.snap:
	default:
	}
	emit(Event{T: "look"})
	select {
	case jpeg := <-b.snap:
		if jpeg == "" {
			return anthropic.NewToolResultBlock(id, "Your eye cameras are switched off or not plugged in, so you cannot see anything right now. Say so simply.", true)
		}
		return anthropic.ContentBlockParamUnion{OfToolResult: &anthropic.ToolResultBlockParam{
			ToolUseID: id,
			Content: []anthropic.ToolResultBlockParamContentUnion{{
				OfImage: &anthropic.ImageBlockParam{Source: anthropic.ImageBlockParamSourceUnion{
					OfBase64: &anthropic.Base64ImageSourceParam{Data: jpeg, MediaType: anthropic.Base64ImageSourceMediaTypeImageJPEG},
				}},
			}},
		}}
	case <-time.After(6 * time.Second):
	case <-ctx.Done():
	}
	return anthropic.NewToolResultBlock(id, "The camera did not answer in time. Say you could not see just now.", true)
}

// Snapshot is the window delivering a frame ("" means no camera).
func (b *Brain) Snapshot(jpeg string) {
	select {
	case b.snap <- jpeg:
	default:
	}
}

// trim keeps the conversation short, always starting at something the
// person said (never in the middle of a tool exchange).
func trim(msgs []anthropic.MessageParam) []anthropic.MessageParam {
	if len(msgs) <= keepMessages {
		return msgs
	}
	for i := len(msgs) - keepMessages; i < len(msgs); i++ {
		if u := msgs[i].OfUser; u != nil && len(u.Content) > 0 && u.Content[0].OfText != nil {
			return append([]anthropic.MessageParam{}, msgs[i:]...)
		}
	}
	return msgs[len(msgs)-1:]
}

// failCode turns an error into one of the plain messages the window knows.
func failCode(err error) string {
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 401, 403:
			return "setup"
		case 429:
			if strings.Contains(err.Error(), "daily_cap") {
				return "cap"
			}
			return "busy"
		case 503:
			return "nokey"
		case 500, 502, 504, 529:
			return "trouble"
		}
		return "trouble"
	}
	return "offline"
}

// ---------- speech to text and status, via the relay ----------

var relayHTTP = &http.Client{Timeout: 30 * time.Second}

func (b *Brain) relay(method, path string, body []byte, ctype string, timeout time.Duration) (int, []byte, error) {
	cfg := b.robot.Config()
	if cfg.RelayURL == "" || cfg.RelayToken == "" {
		return 0, nil, errors.New("not set up")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.RelayURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("x-api-key", cfg.RelayToken)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := relayHTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out, nil
}

// Hear sends a WAV clip for transcription. Returns the text or a failure code.
func (b *Brain) Hear(wav []byte) (string, string) {
	status, out, err := b.relay("POST", "/v1/hear", wav, "audio/wav", 30*time.Second)
	switch {
	case err != nil && err.Error() == "not set up":
		return "", "setup"
	case err != nil:
		return "", "offline"
	case status == 401 || status == 403:
		return "", "setup"
	case status == 429:
		return "", "busy"
	case status != 200:
		log.Printf("hear: %d %s", status, out)
		return "", "trouble"
	}
	var r struct {
		Text string `json:"text"`
	}
	json.Unmarshal(out, &r)
	return strings.TrimSpace(r.Text), ""
}

// Ping reports whether the brain is reachable, for the Family page.
func (b *Brain) Ping() map[string]any {
	status, out, err := b.relay("GET", "/v1/ping", nil, "", 6*time.Second)
	if err != nil {
		if err.Error() == "not set up" {
			return map[string]any{"state": "setup"}
		}
		return map[string]any{"state": "offline"}
	}
	if status != 200 {
		return map[string]any{"state": "setup"}
	}
	var r map[string]any
	if json.Unmarshal(out, &r) != nil {
		return map[string]any{"state": "trouble"}
	}
	r["state"] = "ok"
	if brain, _ := r["brain"].(bool); !brain {
		r["state"] = "nokey"
	}
	return r
}
