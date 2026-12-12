# Free-tier websocket persistence: Enzonic free vs Render/Railway/Koyeb — and how to keep it awake (2026-12-11)

Goal: host the Go+whatsmeow bot's WhatsApp WebSocket (long-lived) on a FREE
Enzonic tier (or compare), given it sleeps/idle-cycles. Inference (Workers AI)
and the Cloudflare DO gate-tick are assumed handled on Cloudflare (agreed).

## Verified Enzonic behavior (enzonic.com/cloud/deploy, /pricing, /free, /discord-bots)
- Enzonic Deploy FREE:
  - Functions: scale to zero on demand.
  - Server mode (apps that listen on a port, e.g. WebSocket server): 1 instance,
    512 MB, SLEEPS AFTER 15 IDLE MINUTES, wakes on next request. (Not "micro
    seconds" — a ~15 min idle timer + wake; wake latency is typically seconds.)
  - Free: 200 projects, 150 GB bandwidth/mo, 2M invocations, 400 GB-h compute,
    1 GB/300 s function limits, no card. Ads in console.
- Enzonic free Discord/app bot hosting (separate product):
  - 512 MB / 50% CPU, stays online while you log in or press "Keep online"
    AT LEAST ONCE EVERY 7 DAYS; if a week passes, it STOPS. Crash recovery yes.
  - "Always On" = $1 per 3 months for 24/7 (no check-in).
  - (One page still says "never sleeps free 24/7" but the current FAQ says free
    bots now need the weekly check-in — the check-in model is what to rely on;
    confirm at signup.)
- Enzonic free game servers: sleep 15 idle min, wake on connect, waitlist.
- Enzonic Pro $10: 3 always-on 2 GB servers, failover. Panel servers (Dirt $0.69+)
  always-on 24/7 when paid; free waits/sleeps.

## The websocket-persistence problem (general)
A WhatsApp socket must stay open. Sleepers kill it on idle; on wake you must
reconnect and resume (missed messages unless you have a durable inbound queue).
Keep-alive = keep SOME traffic/flow so the idle timer never elapses. Which
mechanism works depends on the host:
- Inbound-idle sleepers (Enzonic Deploy server mode "15 idle minutes", Render
  "15 min no inbound incl WS messages", Koyeb "1 hr no traffic"): an external
  pinger to a /healthz endpoint (cron-job.org free ~1 min, UptimeRobot free 5-min
  floor) keeps it awake. An active WS can also count as activity on some.
- Outbound-idle sleepers (Railway "5-10 min no outbound"): the open WS itself is
  outbound traffic, so a live socket keeps it alive; an inbound ping alone may
  not. (Railway free also stops when its $5 credit runs out — not a standing free tier.)
- Some hosts: keep-alive ping FRAMES do not reset timers (DO docs); must be real
  events/requests or an alarm.

## Options for "free Enzonic + websocket persistence"
1. External pinger to the bot's /healthz every ~5-10 min (cron-job.org / UptimeRobot
   free). Keeps the 15-min server-mode idle window from elapsing. Cheapest, free.
   - Fragility: pinger down OR quota/billing = sleep; you miss messages until wake.
   - MUST pair with: durable inbound queue (store incoming, replay on wake) and
     fast reconnect (whatsmeow reconnect backoff). Otherwise messages are lost.
2. Weekly check-in (Enzonic free bot product): only works if the bot runs under
   Enzonic's dedicated bot product and you log in weekly — not a real 24/7; and
   it's the Discord-bot product, not necessarily the generic Go server-mode. Verify
   your Go app can run in that product.
3. Keep the socket alive natively: the WS itself counts as activity on hosts that
   treat outbound as alive (Railway-style). Enzonic server mode appears inbound-idle
   based, so the WS alone may NOT be enough — test; likely need the pinger too.
4. Accept the sleep: bot sleeps ~15 min idle, wakes on next message. For WhatsApp
   this means messages sent during sleep sit unread until wake (WhatsApp will redeliver
   some, but not guaranteed in order/timing) + reconnect + replay from your queue.
   Workable only if you have a durable queue and can tolerate delay — not "always live."
5. Pay a little: Enzonic Pro $10 (3 always-on 2GB) or a panel server (Dirt $0.69+,
   always-on) removes the problem. Or Hetzner CX22 ~€4-5/mo. Often cheaper than the
   time/complexity of keep-alive hacks for a real bot.

## Comparison (websocket/always-on friendliness, free tier)
Host        | Free? | Idle-sleep rule        | Keep-alive that works      | Notes
Enzonic Dpl | Yes   | server mode 15 idle min| external /healthz pinger   | 512MB, 1 instance, no failover
Enzonic bot| Yes   | weekly check-in (or stop)| weekly login / Keep online| dedicated bot product; Always-On $1/3mo
Render Free | Yes   | 15 min no inbound (WS msgs count)| external pinger (burns 750 hrs) | free PG 30d; "not for production"
Railway free| No(credit)| 5-10 min no OUTBOUND    | live WS (outbound) keeps alive; stops when $5 ends | not standing free
Koyeb Free  | Yes(1) | ~1 hr no traffic        | pinger; small/free limits  | one service, 512MB
Fly.io      | No free (new orgs) | n/a (PAYG)     | n/a                       | machines can run always-on when billed

## Recommendation for your case (Go bot + DO gate on CF + Workers AI inference)
- If you insist on FREE Enzonic: run the Go bot in Enzonic Deploy server mode
  (512 MB) and keep it awake with an EXTERNAL /healthz pinger every ~5 min
  (cron-job.org free), PLUS a durable inbound queue + reconnect/replay. Accept that
  it's fragile (pinger/quota down = sleep). This is the closest to "free + websocket"
  but it's a hack, not guaranteed 24/7.
- The dedicated Enzonic free BOT product with weekly check-in is not suitable for a
  real always-on WhatsApp bot (weekly gaps = hours offline) unless you pay $1/3mo
  Always On.
- Cheapest ROBUST options: Enzonic Pro $10 or a panel server (~$0.69-5, always-on)
  or Hetzner CX22 ~€4-5/mo. For a WhatsApp bot that must not miss messages, a
  ~$5 always-on host is usually the rational choice over free-tier keep-alive hacks.
- Cloudflare DO (alarm ticks) stays the gate/coordinator; Workers AI stays inference.
  Neither needs to own the WhatsApp socket.

## Caveats
- Enzonic free "never sleeps 24/7" claim vs "weekly check-in" is contradictory across
  pages — verify current terms at signup; treat weekly-checkin/15-min-sleep as the
  operative limits.
- "Microseconds" scale-down: the sleep is timer-based (~15 min idle), not instant
  on idle; wake is seconds. Don't assume instant 24/7 from free tier.
- Keep credentials from a clean device; don't run whatsmeow on Workers/DOs.