# Always-on hosting for the Maximus (whatsmeow Go) bot — providers compared + how to beat persistence limits (2026-12-11)

Constraint: the bot holds a PERSISTENT WhatsApp WebSocket and must stay connected
24/7. Most free PaaS tiers sleep. Two viable strategies:
  A) Find a host that is genuinely always-on (free or cheap) and run the bot there.
  B) Use a sleeping/free host but OVERCOME the sleep (keep-alive / external pinger /
     outbound traffic) — with caveats per platform.

## The core problem (from research)
- A service that only reacts to inbound HTTP sleeps; a bot holding a WebSocket is
  "idle" between messages on platforms that count INBOUND traffic.
- KEY nuance: Railway sleeps on OUTBOUND inactivity (not inbound) — a WebSocket
  connection and its heartbeats are outbound traffic, so a bot on Railway can stay
  awake on the free plan by virtue of its connection (but Railway free is credit-based
  and stops when the $5 runs out). Render counts BOTH inbound HTTP and WebSocket
  messages toward its 15-min idle timer, so an active WebSocket helps but a silent
  bot sleeps.
- Keep-alive works by having SOME traffic (inbound ping for inbound-based sleepers,
  or outbound heartbeats) reset the idle timer. It costs free-tier quota and is
  fragile (pinger down = sleep). For a WhatsApp bot, the WhatsApp WebSocket itself
  is a persistent outbound connection that many hosts treat as activity.

## Provider comparison (what's actually free/always-on, 2026)

1) Oracle Cloud Always Free (OCI) — BEST free always-on "real VM"
   - Ampere A1: 2 OCPU + 12 GB total (was 4/24; CUT in 2026), 1,500 OCPU-h + 9,000
     GB-h/month; splittable into up to 2 VMs. Plus 2 AMD micro VMs (1/8 OCPU, 1 GB
     each), 200 GB block storage, 10 TB egress, 2 Autonomous DBs (20 GB each).
   - ALWAYS ON (it's a real VM, not serverless). No sleep.
   - CATCHES: (a) "out of host capacity" — Ampere A1 often unavailable in your
     home region; signup approval + capacity lottery; can take days. (b) HOME
     REGION FIXED at signup; can't move. (c) IDLE RECLAMATION: Oracle may reclaim
     an Always Free instance if, over 7 days, 95th-pct CPU<20%, network<20%, and
     (A1) memory<20%. A bot that's mostly idle COULD be flagged idle — need to
     keep some CPU/network/memory active (the bot + periodic checks help, but
     don't rely on it). (d) free tier is subject to capacity; account abandonment
     (30 days idle) can suspend.
   - For a Go bot: 1 OCPU/1-2 GB A1 VM is plenty; run under systemd. This is the
     closest thing to "free always-on server" that survives 24/7.

2) Google Cloud e2-micro Always Free — small free VM
   - 1 e2-micro (2 shared vCPU ~0.25, 1 GB RAM, 30 GB disk) in us-west1/
     us-central1/us-east1 ONLY; 1 GB egress/mo (tight). Always on, no sleep.
   - CATCH: 1 GB is small (Docker builds OOM; need swap), US regions only,
     1 GB egress is very tight for a WhatsApp bot (media). Real but limited.

3) Hetzner CX22 / CPX02 — cheapest REAL always-on VPS (not free, but tiny)
   - CX22: 2 vCPU / 4 GB / 40 GB / 20 TB ~€3.79-4.55/mo (~$4-5). CPX021 1 vCPU/1 GB
     cheaper. Docker native, persistent disk, root, no sleep. Never sleeps.
   - The pragmatic "always-on for $5" option; far more reliable than free tiers.
   (Not free — but honest always-on.)

4) Fly.io — NO free tier for new orgs (since Oct 2024); trial then pay-as-you-go.
   Machines can run always-on; 256 MB ~$/mo. Metered, never sleeps, but not free.

5) Render Free — 750 instance-hours/workspace/month, 512 MB, spins down after
   15 min WITHOUT inbound traffic (counts WebSocket messages too), ~1 min wake.
   Free Postgres expires in 30 days. Not 24/7 for a quiet bot; keep-alive possible
   but burns hours. Paid from $7.

6) Koyeb Free — 1 web service 512 MB/0.1 vCPU, scales to zero after ~1 hr idle;
   new accounts needed Pro ($29) at one point; one per org. Not reliably 24/7.

7) Railway — trial credit then free ($1 usage/mo) sleeps after 5-10 min OUTBOUND
   inactivity; a WebSocket keeps outbound traffic alive so a bot can stay up, BUT
   free stops when credits run out; not a standing free always-on tier. Hobby $5/mo
   never sleeps.

8) Enzonic (earlier researched) — Deploy free server mode sleeps after 15 idle min;
   Pro $10 = 3 always-on 2 GB. Panel servers always-on only paid (Dirt $0.69+).

## Overcoming the persistence / sleep problem (strategy B)
If you use a sleeping free host, the playbook:
  1. Give the bot an HTTP health endpoint (/healthz) so it counts as a "web
     service" and can be pinged; the socket itself often provides outbound traffic.
  2. External pinger every N minutes (cron-job.org free ~1 min; UptimeRobot free
     5-min floor) hitting /healthz — resets INBOUND idle timers (Render, etc.).
     For OUTBOUND-based sleepers (Railway), the WebSocket/heartbeat already counts;
     a ping also adds inbound. 
  3. Keep the bot's own loop alive (it polls/heartbeats), and handle reconnects
     with backoff (whatsmeow does).
  4. Accept the fragility: pinger outage or quota exhaustion = sleep/cold start.
     For a WhatsApp bot, a sleep means missed messages until wake + reconnect.
     Mitigate with a durable queue (store outgoing/incoming, replay on wake) and
     a watchdog that restarts the process. But it's a hack, not production 24/7.
  5. Some hosts (Railway) sleep on OUTBOUND inactivity — an always-open WebSocket
     that sends heartbeats avoids that; a purely inbound-pinged bot on Railway
     may still sleep. Match keep-alive to the platform's mechanism (see table).
  6. GitHub Actions schedule is NOT a reliable keep-alive (rate limits, no
     guaranteed timing) — use a dedicated cron service (cron-job.org) instead.

  Honest verdict: keep-alive can keep a free PaaS awake, but it's fragile and
  burns quota; for a 24/7 personal bot it can work, for anything reliable use a
  real always-on VM (Oracle Always Free if you get capacity, or ~$5 Hetzner).

## Recommendation
- If "free + always-on" is the goal: try ORACLE Cloud Always Free Ampere A1
  (2 OCPU/12 GB) — run the Go bot under systemd; it's a real always-on VM. Main
  risks: capacity lottery (may be unavailable), home-region fixed, and the
  idle-reclamation rule (keep some activity). Keep a Hetzner $5 fallback.
- If you want guaranteed always-on with little fuss: Hetzner CX22 (~$4-5/mo) or
  the Enzonic paid panel/Deploy Pro — cheaper than the time spent fighting free tiers.
- Strategy B (keep-alive on a sleeping free host) is a fallback for low-traffic,
  and works best where the persistent WebSocket itself counts as activity
  (Railway outbound model). Not recommended as the primary for a WhatsApp bot.
- Cloudflare Workers AI stays the inference layer (from wherever the bot runs);
  Neon optional if you want serverless PG; Enzonic/other host runs the bot.

## Comparison quick table (always-on? free?)
Provider        | Always-on free?      | Always-on cost   | Sleep?        | Notes
Oracle AlwaysFree| Yes (real VM)       | $0 (2 OCPU/12GB) | no (idle-recv)| capacity lottery, home region, idle-reclaim
GCP e2-micro      | Yes (1 VM, US only)| $0 (1 GB, 1GB egr)| no          | 1GB small, egress tight
Hetzner CX22      | No (paid VPS)       | ~€4-5/mo         | no           | reliable, root, docker
Fly.io            | No free (new orgs)  | PAYG (~$/256MB)  | no (machines)| no free tier
Enzonic Pro       | Yes (paid)          | $10/mo (3x2GB)   | no (Pro)     | Deploy server mode
Enzonic panel     | Yes (paid)          | $0.69+ (Dirt)    | no (paid)    | tiny-VPS-like
Render Free       | No                  | $7/mo Starter    | 15 min idle  | 750 hrs, free PG 30d
Railway free      | No (credit-based)   | $5/mo Hobby      | 5-10 min out | WS may keep alive; stops when credits end
Koyeb Free        | No                  | $29 Pro          | ~1 hr idle   | 1 service, small
Workers AI        | n/a (inference)     | 10k neurons/day  | n/a         | not a host; call from bot

## Caveats
- Prices/free-tier terms change fast (pages checked Dec 2026); verify before signup.
- Oracle capacity/availability and idle-reclamation are the main risks for "free
  always-on"; Hetzner is the reliable cheap always-on fallback.
- Keep credentials from a clean device (prior malware incident).
- Do not run whatsmeow on Workers/PaaS functions; it needs a persistent process.