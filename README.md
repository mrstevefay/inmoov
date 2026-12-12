# Robot Head

Simple control software for an InMoov robot head, built for a non-technical user.

One Windows program (`Robot Head.exe`), nothing to install:

- **Talk to it.** One big button starts a hands-free spoken conversation with Claude: it looks at you, listens, answers aloud with the jaw moving, nods and shakes its head, can look through its eye cameras when asked, and remembers facts between days.
- **Finds the robot by itself.** No COM port to pick. It scans USB serial devices, ignores Bluetooth and built-in ports, and recognises the head by its greeting.
- **Installs the Arduino firmware itself.** If a board is plugged in without the firmware, one button loads it (Uno, Nano incl. old bootloader, Mega 2560 are tried in turn; `avrdude` is built in).
- **Set-up page** teaches it each servo's safe end stops, rest position and pin.
- **Control page**: sliders, canned moves (yes, no, look around, come alive), and text-to-speech with the jaw moving in time.
- **Eye cameras**: live view from up to two USB cameras and a "Follow faces" mode (eyes steer to the face, head follows). Face detection runs offline in the window using pico.js (MIT, https://github.com/nenadmarkus/picojs).
- Reconnects by itself after an unplug. Closes when its window is closed.

## Layout

| Path | What |
|---|---|
| `app/` | The PC program (Go). Web UI in `app/web/index.html`, served on `127.0.0.1:8642` and opened in an Edge app window. |
| `app/fw/*.hex` | Prebuilt firmware embedded in the program. |
| `app/tools/` | `avrdude` 8.0 for Windows (GPL-2.0, https://github.com/avrdudes/avrdude), embedded for firmware loading. |
| `relay/` | Cloudflare Worker that holds the Claude API key and does speech-to-text. See below. |
| `firmware/RobotHead/` | Arduino sketch. Serial protocol is documented at the top of the file. |
| `docs/Instructions.pdf` | One-sheet guide that goes on the USB stick. |
| `build.sh` | Builds `dist/RobotHead-USB/` and a zip of it. |

## Defaults

Pins on a Mega follow the usual InMoov/MyRobotLab head wiring: head turn 13, neck 12, eye X 22, eye Y 24, jaw 26. On an Uno/Nano: 10, 9, 5, 6, 3. All changeable on the Set-up page.

Settings and a log live in `%AppData%\RobotHead\`.

## The brain (relay)

No API key is ever on the robot's PC. The PC talks to a Cloudflare Worker (`relay/`), which:

- forwards chat to the Claude Messages API with the model (`claude-haiku-5-5`) and reply size fixed, capped at 400 requests a day;
- turns microphone clips into text with Workers AI Whisper;
- only answers a PC that presents the device pass.

The PC learns the relay address and pass from `robot-link.txt` placed beside `Robot Head.exe` (line 1 address, line 2 pass), or from Help → "For the family helper". That file is not in this repo.

Worker secrets (Cloudflare dashboard → Workers → `robot-head-relay` → Settings → Variables and Secrets):

| Secret | What |
|---|---|
| `ANTHROPIC_API_KEY` | Claude API key. Set a monthly spend limit on it in the Claude Console. |
| `DEVICE_TOKEN` | The pass the robot's PC presents. Change it to lock the robot out; put the new value in `robot-link.txt`. |

To cut the robot off at once, delete `ANTHROPIC_API_KEY` or disable the Worker. To change the daily cap or model, edit the constants at the top of `relay/src/index.js` and `npx wrangler deploy` from `relay/`.

What leaves the PC: microphone clips (to Cloudflare, only while "Talk to me" is on), the conversation text, and a camera frame only when he asks the robot to look (to Anthropic). "Keep me company" and the Manual page send nothing.

## Testing without a robot

`ROBOTHEAD_PORT=<port>` forces a port, `ROBOTHEAD_NOBROWSER=1` stops the window opening. Compile the sketch with `-DSELFTEST` to run its built-in checks in `simavr`.
