// Robot Head relay.
//
// Sits between the robot's PC and the paid services so that no API key ever
// lives on that PC. It is a locked-down pass-through to the Claude Messages
// API plus a speech-to-text endpoint, with a daily cap.
//
//   GET  /v1/ping      health and remaining allowance
//   POST /v1/messages  -> Claude Messages API (model and size are fixed here)
//   POST /v1/hear      WAV audio in the body -> { text }
//
// Secrets: DEVICE_TOKEN (what the robot's PC presents), ANTHROPIC_API_KEY.
// Bindings: KV (daily counter), AI (Workers AI, for Whisper).

const MODEL = "claude-haiku-5-5";
const MAX_TOKENS = 2048;
const DAILY_CHATS = 400;          // Claude requests per day
const HEAR_PER_MINUTE = 30;       // speech clips per minute
const MAX_AUDIO_BYTES = 1_500_000; // ~45 s of 16 kHz mono WAV
const MAX_BODY_BYTES = 4_000_000;
const WHISPER = "@cf/openai/whisper-large-v3-turbo";

const json = (obj, status = 200) =>
  new Response(JSON.stringify(obj), { status, headers: { "content-type": "application/json" } });

// Same shape as a Claude API error so the client library reports it properly.
const apiError = (status, type, message) => json({ type: "error", error: { type, message } }, status);

function sameString(a, b) {
  const enc = new TextEncoder();
  const x = enc.encode(a), y = enc.encode(b);
  let diff = x.length ^ y.length;
  for (let i = 0; i < x.length; i++) diff |= x[i] ^ (y[i % (y.length || 1)] || 0);
  return diff === 0;
}

function authorised(req, env) {
  if (!env.DEVICE_TOKEN) return false;
  const bearer = (req.headers.get("authorization") || "").replace(/^Bearer\s+/i, "");
  const given = req.headers.get("x-api-key") || bearer;
  return !!given && sameString(given, env.DEVICE_TOKEN);
}

const today = () => new Date().toISOString().slice(0, 10);

async function chatsUsed(env) {
  return parseInt((await env.KV.get("chats:" + today())) || "0", 10);
}

let hearWindow = 0, hearCount = 0; // per-isolate, good enough to stop a runaway loop

function toBase64(bytes) {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

export default {
  async fetch(req, env, ctx) {
    const url = new URL(req.url);
    if (!authorised(req, env)) return apiError(401, "authentication_error", "Unknown device.");

    if (req.method === "GET" && url.pathname === "/v1/ping") {
      const used = await chatsUsed(env);
      return json({ ok: true, brain: !!env.ANTHROPIC_API_KEY, chatsLeft: Math.max(0, DAILY_CHATS - used), model: MODEL });
    }

    if (req.method === "POST" && url.pathname === "/v1/messages") {
      if (!env.ANTHROPIC_API_KEY) return apiError(503, "api_error", "The relay has no Claude key yet.");
      const raw = await req.arrayBuffer();
      if (raw.byteLength > MAX_BODY_BYTES) return apiError(413, "request_too_large", "Request too large.");
      let body;
      try { body = JSON.parse(new TextDecoder().decode(raw)); } catch { return apiError(400, "invalid_request_error", "Bad JSON."); }

      const used = await chatsUsed(env);
      if (used >= DAILY_CHATS) return apiError(429, "rate_limit_error", "daily_cap");
      ctx.waitUntil(env.KV.put("chats:" + today(), String(used + 1), { expirationTtl: 3 * 86400 }));

      body.model = MODEL; // the PC does not get to choose
      body.max_tokens = Math.min(body.max_tokens || MAX_TOKENS, MAX_TOKENS);

      const upstream = await fetch("https://api.anthropic.com/v1/messages", {
        method: "POST",
        headers: {
          "content-type": "application/json",
          "x-api-key": env.ANTHROPIC_API_KEY,
          "anthropic-version": req.headers.get("anthropic-version") || "2023-06-01",
        },
        body: JSON.stringify(body),
      });
      const headers = new Headers();
      for (const h of ["content-type", "request-id", "retry-after"]) {
        const v = upstream.headers.get(h);
        if (v) headers.set(h, v);
      }
      headers.set("cache-control", "no-store");
      return new Response(upstream.body, { status: upstream.status, headers });
    }

    if (req.method === "POST" && url.pathname === "/v1/hear") {
      const minute = Math.floor(Date.now() / 60000);
      if (minute !== hearWindow) { hearWindow = minute; hearCount = 0; }
      if (++hearCount > HEAR_PER_MINUTE) return apiError(429, "rate_limit_error", "Too many clips.");
      const audio = new Uint8Array(await req.arrayBuffer());
      if (audio.length < 1000) return json({ text: "" });
      if (audio.length > MAX_AUDIO_BYTES) return apiError(413, "request_too_large", "Clip too long.");
      try {
        const out = await env.AI.run(WHISPER, { audio: toBase64(audio), language: "en", vad_filter: true });
        return json({ text: (out.text || "").trim() });
      } catch (e) {
        return apiError(502, "api_error", "Could not transcribe: " + (e && e.message ? e.message : "error"));
      }
    }

    return apiError(404, "not_found_error", "No such route.");
  },
};
