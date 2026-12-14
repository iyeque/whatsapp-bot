# Cloud deployment + e2e runbook (Maximus bot + Traider worker)

Status: DESIGN/PLAN (no credentials or host access from here). This is the
concrete path to deploy and run the e2e test. You (or someone with the accounts)
must supply: Cloudflare login, the bot host (Enzonic/VPS), WhatsApp QR login,
and API keys.

Two independently deployed halves:
  A. Traider Cloudflare worker + Durable Object (gate/tick/dashboard).
  B. Go+whatsmeow bot process on an always-on host (Enzonic paid / VPS) that
     owns the WhatsApp WebSocket and exposes /healthz.

They talk over HTTPS: the DO ticks and calls the bot's /healthz (keep-alive +
liveness); the bot and DO can call Workers AI for inference; optionally the DO
emits intents to the Vercel executor for order execution.

---

## A. Deploy the Cloudflare worker (Traider)

Prereqs: Node + npm, `wrangler` (via npx or devDep), a Cloudflare account,
`wrangler login`.

1. Install deps (this environment could not: `npm install` timed out; run locally):
   `cd cloudflare && npm install`
2. Set secrets (never commit):
   `npx wrangler secret put BINANCE_TESTNET_API_KEY`
   `npx wrangler secret put BINANCE_TESTNET_SECRET`
   `npx wrangler secret put CRYPTOPANIC_API_KEY`
   `npx wrangler secret put NEWSAPI_KEY`
   `npx wrangler secret put VERCEL_EXECUTOR_URL`
   `npx wrangler secret put EXECUTOR_TOKEN`
   `npx wrangler secret put BOT_HEALTHZ_URL`   # e.g. https://bot.example.com:8080/healthz
   (DEMO_MODE=true is already a var in wrangler.jsonc; keep demo/testnet for the
   first e2e.)
3. Build assets: `npm run build` (produces dist/ for the ASSETS binding).
4. Deploy: `npx wrangler deploy` (or `npm run deploy`).
5. Verify: `python3 check_live_demo.py` (it now also reports Bot /healthz if
   BOT_HEALTHZ_URL is set in its env). Expect accounts listed, ticks advancing
   (lastTick/lastError), and bot health ok/degraded/unreachable.

Notes:
- DO is SQLite-backed (`new_sqlite_classes` migration) — state/gate persist.
- The DO alarm re-arms every 60s (self-repeating in code via scheduleEvery).
- If BOT_HEALTHZ_URL is unset, the DO just skips the probe (no keep-alive).

## B. Deploy the Go bot (always-on host)

Prereqs: a host (Enzonic paid panel/Deploy-Pro server-mode, or a small VPS like
Hetzner CX22). Free tiers sleep — see FREE_WS_PERSISTENCE.md; the DO tick is the
PRIMARY keep-alive, with an external pinger as backstop.

1. Build image: `docker build -t maximus-bot .` (Dockerfile included; Go 1.25,
   ffmpeg, non-root, /data volume for session+DB).
   Or build natively: `CGO_ENABLED=0 go build -o maximus-bot .`
2. Create `.env` (see below) and start with a volume for /data:
   `docker run --env-file .env -v /data:/data --restart unless-stopped maximus-bot`
   (or run under systemd/pm2 on a VPS; must stay running — it holds the socket.)
3. First run: scan the WhatsApp QR it prints with your phone (multi-device link).
   This cannot be automated here — needs your phone.
4. Confirm /healthz: `curl http://localhost:8080/healthz` -> {"status":"ok",...}
   (port 8080 = the dashboard server; if you expose it publicly for the DO probe,
   put it behind HTTPS/reverse proxy or use a dedicated port.)
5. Keep-alive: the Cloudflare DO tick calls BOT_HEALTHZ_URL every ~60s (primary).
   Optionally add an external pinger (cron-job.org ~5 min) as backstop.

`.env` keys (minimum): HUMAN_ASSISTANT_JID, DB_PATH, AI_PROVIDER + provider keys
or local endpoint, and any MCP_CONFIG if using external tools. See the main
README for the full list.

## C. e2e test (after both deployed)

1. Health: `curl $BOT_HEALTHZ_URL` -> ok; and DO tick records botLastStatus=ok.
2. Message path: send a WhatsApp text to the bot from your phone.
   - Expect: bot persists it to inbound_queue, processes, replies.
   - Check the queue row got processed=1 (DB or logs).
3. Restart/resilience: stop the bot host, send a message (or wait), restart it.
   - Expect: the unprocessed/queued message is replayed on startup (inbound_queue
     replayInbound) and the bot responds; no silent drop.
4. Gate/tick: `python3 check_live_demo.py` shows the account ticking and the bot
   health line ok; if the bot was down, the DO should show degraded/unreachable
   and (with keep-alive) bring it back on the next tick.
5. Inference path (if routing to Workers AI): confirm a reply used the cloud
   model; watch neurons/fallback in logs.

Pass criteria: message -> reply works; restart does not drop queued messages;
DO tick stays alive and reports bot health; no unhandled errors in logs.

## Honest blockers / cannot-do-from-here
- Cloudflare login + secrets + `npm install` (needs your account/network).
- Bot host + Docker registry or panel + `.env` + WhatsApp QR login (needs your
  phone/accounts). The QR/link is interactive.
- If `npm install` fails in your environment too, install Node deps locally before
  `wrangler deploy`.
- The WhatsApp session (noise/multi-device) must exist before a clean e2e; first
  link requires scanning a QR.

## Files
- Dockerfile (Go bot image) — wb1
- check_live_demo.py (Traider; now also reports bot /healthz) — Traider/cloudflare
- PARITY_ASSESSMENT.md / HYBRID_ARCHITECTURE_NOTES.md / CLOUDFLARE_RESEARCH.md
  / FREE_WS_PERSISTENCE.md — design rationale