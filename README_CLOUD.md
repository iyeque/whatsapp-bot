# Maximus (Cloud-Hosted Edition) — README

> This branch (`cloud-hosted`) documents the **cloud deployment** of the Maximus
> WhatsApp bot. The **local** version remains the default on the `wb1` branch and
> is fully functional today. This README covers the cloud architecture only.

The bot is a **Go + whatsmeow** client that holds a persistent WebSocket to
WhatsApp. That single constraint drives everything below: the WhatsApp socket must
be owned by a long-running process that can execute Go, so it **cannot** run on
Cloudflare Workers/Durable Objects (those run JavaScript/WASM only, no Go, no child
processes, and freeze between requests). The cloud design therefore **splits
responsibilities** instead of trying to run the whole bot on the edge.

---

## Architecture (cloud)

```
                 WhatsApp WebSocket (persistent)
                              |
              [ Go + whatsmeow bot process ]   <-- owns the socket; must stay up/reconnect
              (Enzonic always-on server, or small VPS)
                 |        ^         \
                 |        |          \
   (a) inbound   |        |           \ (b) inference
   messages -----+        |            +--> Cloudflare Workers AI (models: small/big/vision/FLUX/STT/TTS)
   / healthz              |                 (called over HTTPS by either side)
                          |
                 [ Cloudflare Durable Object / Agent ]  <-- gate + tick coordinator
                  - 60s self-rearming Alarm: fetch klines/sentiment,
                    run isMarketSafe gate, track lastTick/ticks/halted,
                    persist state in DO SQLite
                  - calls bot /healthz (PRIMARY keep-alive + "bot awake" signal)
                  - can emit intents to the executor (e.g. Vercel) if trading
                          |
                 [ Executor plane (e.g. Vercel) ]  <-- order execution (optional)
```

### Responsibilities (single source of truth per datum)
- **Go + whatsmeow bot (Enzonic always-on / VPS):** owns the WhatsApp WebSocket,
  receives/sends messages, runs the local agent/tool loop, and exposes a trivial
  `/healthz` (200 + uptime/version + last-received time). Must be reliably
  up/reconnectable — on a free tier it sleeps, so keep-alive + durable queue matter.
- **Cloudflare DO/Agent:** the **gate + tick coordinator**. A self-rearming alarm
  ticks (fetch market/sentiment → run the safety gate → persist state → optionally
  signal the bot/executor). It also **calls the bot `/healthz` as PRIMARY keep-alive**
  and records whether the bot is awake (feeds gate health). Durable state lives in
  DO SQLite. (This is the pattern Traider/cloudflare already uses: `Agent` +
  DO SQLite + outbound fetches.)
- **Cloudflare Workers AI:** inference. Called over HTTPS by the bot and/or the DO.
  Task-routed models (small default / big-on-escalation / vision / FLUX / STT-TTS),
  with Groq/OpenRouter fallback near the neuron cap (10k neurons/day free).
- **Executor plane (optional, e.g. Vercel):** where actual order execution happens
  if the bot is also a trader; the DO emits intents, the executor places them.

### Keep-alive / health (the part you asked about)
- **Primary:** the DO tick calls `GET /healthz` on the bot. From Enzonic's view
  this is inbound traffic, so it resets the idle timer (keeps the free server-mode
  from sleeping), and the successful response doubles as the tick's "bot awake /
  gateway live" signal. Record it as gate health (`lastError`, last-seen).
- **Backstop (recommended):** an external pinger (cron-job.org / UptimeRobot,
  ~5 min) → same `/healthz`. Cheap insurance against a single point of failure
  (DO alarm mis-armed/down/quota), since tying the bot's uptime solely to the DO
  couples them.
- **Note:** a WebSocket alone likely does NOT keep Enzonic server-mode awake
  (it appears inbound-idle based); an HTTP request is the reliable keep-alive.
- **Important:** keep-alive only reduces the sleep window — it does **not** make
  sleep lossless. You **still need a durable inbound queue + replay** in the Go
  bot (persist incoming messages; on wake/reconnect, replay in order, dedupe by
  message ID). This is the real reliability layer; keep-alive just shrinks the gap.
- Wake delay: on Enzonic free, wake is on the order of seconds (not truly
  instantaneous), so tolerate a short gap on the first message after idle.

### Local vs cloud
- **Local (`wb1` branch):** the bot runs on your machine/VPS with local models
  (LM Studio) or cloud providers; SQLite locally; the DO/cloud pieces are not used.
- **Cloud (`cloud-hosted` branch):** bot process on an always-on host (Enzonic
  paid / VPS), gate+tick on Cloudflare DO, inference on Workers AI. Same code;
  configuration and the coordinator process differ.

---

## Deployment (outline — details per service)

1. **Bot process (Enzonic always-on, or small VPS):**
   - Build the Go binary / Docker image; run under systemd or the host's supervisor
     with restart-on-crash and reconnect backoff.
   - Provide `/healthz`.
   - Configure env: model provider/keys, DB (its own store — Enzonic/Neon/local),
     and the DO/executor endpoint if it coordinates with Cloudflare.
   - **Free Enzonic:** server mode sleeps after ~15 idle min → use the DO tick
     (primary) + external pinger (backstop) to call `/healthz`, and run the
     durable queue + replay. For reliable 24/7 prefer a paid always-on plan
     (Enzonic Pro / panel server) or a ~$5 VPS.
2. **Cloudflare DO/Agent (gate + tick):**
   - Deploy the Worker/Agent (`wrangler deploy`); configure bindings/secrets
     (API tokens, sentinel keys). Alarm re-arm logic must re-schedule each tick.
   - It calls the bot `/healthz` (keep-alive + health), fetches market/sentiment,
     runs the gate, persists to DO SQLite.
3. **Workers AI:** bind/enable Workers AI; set the model routing env; API token
   from a clean device. Watch the 10k neurons/day free budget; Groq/OpenRouter
   fallback configured. (The bot runs on Enzonic/VPS, so it calls Workers AI over
   HTTPS with WORKERSAI_ACCOUNT_ID + WORKERSAI_API_TOKEN — no binding needed.)
4. **Secrets/credentials:** from a clean device (prior malware incident). Keep
   `mcp.json` gitignored (it may hold credentials).

---

## What is NOT on Cloudflare
- The **whatsmeow/Go bot and its WebSocket** — must be a long-running Go process
  (Enzonic always-on or VPS). Workers/DOs cannot run Go or hold this socket.
- Any local-only dependencies you choose to keep (local Whisper/TTS, local models)
  unless you replace them with Workers AI / cloud equivalents.

## Inference role by branch (wb1 local vs cloud-hosted)

The Workers AI code is shared on both branches; the **role** is set by `AI_PROVIDER`:

- **`cloud-hosted`** (Enzonic/cloud host): set `AI_PROVIDER=WORKERSAI` →
  **Cloudflare Workers AI is primary** for both LLM and image processing
  (vision model for image input; Flux for `generate_image`). Other providers
  remain as secondary fallbacks.
- **`wb1`** (local): set `AI_PROVIDER` to your **local** model (e.g. `LOCAL`/
  Cerebras/other) → **local inference is primary** for LLM and image, and
  Workers AI is used as an **automatic fallback** when the primary fails and
  `WORKERSAI_ACCOUNT_ID` + `WORKERSAI_API_TOKEN` are configured.

In both cases routing is per-task (vision model for images, big model on
escalation, small default) and the circuit breaker skips a failed provider.

---

## Status / next steps
- [x] Architecture decided (DO gate+tick primary health; Enzonic bot host;
      Workers AI inference; optional executor plane).
- [x] `/healthz` on the Go bot (dashboard.go; also referenced by runbook).
- [x] Durable inbound queue + replay/reconnect (persist-before-handle, `inbound_queue`).
- [x] Workers AI provider wired (LLM + vision routing; Flux image-gen via
      `generate_image`, which sends the image to the chat) — see Inference role
      by branch above. NOT yet proven live on the Enzonic host (needs the
      host + WORKERSAI creds there).
- [ ] Deploy the bot to Enzonic (paid always-on) with `.env` (AI_PROVIDER=
      WORKERSAI + WORKERSAI_ACCOUNT_ID/API_TOKEN, /data volume, :8080), scan
      the WhatsApp QR, and run e2e (message -> Workers AI -> reply; /healthz;
      DO tick keep-alive). This is the only remaining step; it needs the host.

---

## See also
- `HYBRID_ARCHITECTURE_NOTES.md` — verified against Traider's Cloudflare setup.
- `CLOUDFLARE_RESEARCH.md` — Workers AI free tier + routing scheme.
- `FREE_WS_PERSISTENCE.md` — free-tier websocket keep-alive comparison.
- `PARITY_ASSESSMENT.md` — Maximus vs 2026 standard.