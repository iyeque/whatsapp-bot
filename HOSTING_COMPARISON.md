# Always-on host for the Maximus bot (whatsmeow Go) — Neon vs Enzonic (2026-12-11)

Important framing: neither Neon nor Enzonic is the same KIND of thing, and for a
whatsmeow bot the HOST (always-on process) and the DATABASE are separate needs.

- Neon = SERVERLESS POSTGRES. It is a DATABASE, not an app host. Compute sleeps
  after ~5 min idle and cold-starts (few hundred ms) on next query. Good for the
  bot's Postgres/state, NOT for running the bot. "Always-on" on Neon costs money
  (1 CU 24/7 on Launch ≈ $77/mo compute; Scale ~$162/mo) or you accept cold
  starts (fine for a DB, not for holding a WhatsApp socket).
  Free: 100 CU-hours/project/month + 1 GB, scales to zero after 5 min, fixed.
  So Neon = "managed Postgres that may nap", optional always-on at a price.

- Enzonic = ALWAYS-ON APP/SERVER HOST (and separate DB hosting). Runs persistent
  processes (Node/Python/Go/Bun/Java/Rust) with no cold starts, real filesystem,
  SFTP + web console, cron loops, WebSockets. This is the right SHAPE for the
  always-on whatsmeow bot process. (Its own "Web hosting" panel = tiny-VPS-like;
  its "Deploy" product is serverless git-push + scale-to-zero functions — the
  Deploy FUNCTIONS are NOT always-on; the panel servers are.)
  Free tier: 1 server, 24/7, 1 GB storage, no card (free plan was waitlist at
  last check). Paid: Wood 4GB ~$3.79/mo (was $2.65 on promo), up to XL 64.
  Regions: US live at launch; EU/Asia coming. Runs Enzonic's own hardware;
  Cloudflare only DNS/TLS/network in front (not compute).

What Maximus actually needs:
  1. An always-on process holding the WhatsApp WebSocket  -> Enzonic panel server
     (or any small VPS / Fly / Railway background worker). Neon cannot do this.
  2. A database for state/contacts/truth/logs -> Neon (serverless PG) is a
     good fit; note cold starts + connection pooling (use Neon's pooler). Or
     Enzonic's own one-click Postgres if you want one vendor.
  3. AI inference -> Cloudflare Workers AI (outsourced), as researched.

So a sensible split: Bot on Enzonic always-on (Go binary) + DB on Neon (or
Enzonic Postgres) + models on Cloudflare Workers AI + dashboard on a Worker
(or Enzonic Deploy if it's a persistent app, not functions).

Caveats / verify before committing:
- Prices/free-tier limits change; both pages updated ~Nov-Dec 2026. Confirm
  current free-tier terms and whether the free plan is still waitlist (Enzonic
  web-hosting said "Free plan, waitlist" at last check — sign up early).
- Enzonic region is US-only at launch (latency to a Dubai user / WhatsApp
  endpoints matters; WhatsApp is region-agnostic but your users are UAE).
- Neon cold starts + connection limits: use the pooled connection string; a
  long-lived bot holding DB connections should use the pooler and not pin.
- New credentials (Enzonic/Neon/Cloudflare tokens) from a clean device (prior
  malware incident).
- Do not run whatsmeow on Cloudflare Workers or on Neon compute — neither holds
  a persistent socket. Host = always-on process (Enzonic panel / VPS).