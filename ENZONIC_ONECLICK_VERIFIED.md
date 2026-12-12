# Enzonic (all-in-one host) + Cloudflare Workers AI — verified policy fit (2026-12-11)

Requirement: keep the WhatsApp bot on ONE always-on platform (Enzonic), and take
the AI inference from Cloudflare Workers AI (outsourced models). Does Enzonic's
current docs/policy support a 24/7 whatsmeow Go bot, and is calling Workers AI
from it acceptable?

## Enzonic — what the docs actually say (source: enzonic.com/cloud/deploy,
## enzonic.com/pricing, enzonic.com/free, checked 2026-12-11)

Two distinct products; the always-on one matters:

1) Enzonic Deploy (git-push / apps):
   - Functions: start on request, stop when idle (serverless).
   - "Server mode": an app that must listen on a port (e.g. a WebSocket server)
     runs as a long-lived process, ONE instance per node.
     - Free: 1 server-mode instance, 512 MB, SLEEPS AFTER 15 IDLE MINUTES,
       wakes on next request.
     - Pro $10/mo: 3 always-on servers, 2 GB each, stay on; 2-node failover.
     - Business $29: 10 always-on, 4 GB.
   - Free plan: 200 projects, 150 GB bandwidth/mo, 2M invocations, 400 GB-h
     compute, no card. Paid from $10.
   - => A WhatsApp bot on a persistent socket: on Free it will SLEEP (idle
     between messages) => NOT 24/7. On Pro it stays on 24/7.

2) Enzonic game/panel servers (panel.enzonic.com create-server) — tiny-VPS-like:
   - Always-on 24/7 on PAID plans. Free plan: sleeps after 15 idle min, waitlist.
   - Dirt $0.69 (512 MB, always-on 24/7), Wood 4 GB $3.79 (promo $2.65),
     Stone 6 GB $5.49, up to XL. Includes 1 DB, SFTP, console, cron.
   - Free Discord/Node bot hosting: 512 MB, stays online if you check in weekly;
     "Always On" removes the check-in for ~$1 per 3 months.

=> CONCLUSION on "one platform": POSSIBLE but NOT on free tiers. A 24/7
   whatsmeow socket needs a paid always-on server:
   - Deploy Pro $10/mo (3 always-on 2GB servers) if deploying as an app/server
     mode, OR
   - a panel server (Dirt $0.69 minimum 512MB — likely too small for Go bot +
     websocket; Wood 4GB ~$3.79 or Stone 6GB $5.49 more realistic).
   Confirm actual RAM/CPU needs of the Go bot (whatsmeow is light; ~256-512MB
   typically, but Go binary + SQLite + buffers; 1GB is a safer floor).

## Cloudflare Workers AI — calling it from Enzonic
   Workers AI is callable from ANYWHERE via the REST API
   (POST /accounts/{account}/ai/run @cf/...) or as a binding from a Worker.
   From an Enzonic server it is just an HTTPS API call with an API token —
   no binding needed. Free plan: 10,000 neurons/day (reset 00:00 UTC); some
   frontier models require Workers Paid; 300 rpm free text gen. So policy-wise
   there is no restriction on a non-Cloudflare client calling it. Cost is the
   constraint (neurons, not tokens) — see CLOUDFLARE_RESEARCH.md for the
   small/big/vision/image tiers and the 10k/day reality for 24/7 chat.

## Net assessment
- Technically: yes, Enzonic can host the bot (always-on, paid) and it can call
  Cloudflare Workers AI over HTTPS. One platform for the process + DB (Enzonic
  has one-click Postgres), Cloudflare only for inference.
- Caveats:
  * Free tiers sleep/waitlist -> must pay for always-on (~$10 Deploy Pro or
    ~$3.79-5.49 panel server).
  * Enzonic region: US live at launch (EU/Asia coming). Latency to a UAE user
    and to WhatsApp endpoints: verify acceptable; Cloudflare is only DNS/TLS
    in front, compute is Enzonic's (US).
  * Workers AI 10k neurons/day is tight for always-on chat -> plan for paid
    Workers AI or a Groq/OpenRouter fallback once near the cap (already built
    into the ai/client fallback chain).
  * Neon not needed if Enzonic hosts the DB (one-click Postgres) — keeps it
    one platform. (Neon only if you want serverless/compat PG specifically.)
  * New credentials (Enzonic, Cloudflare token) from a clean device (prior
    malware incident).
- Verify before committing: current free-tier terms (waitlist status), the
  exact RAM needed by the Go bot, and Enzonic's current region/latency.