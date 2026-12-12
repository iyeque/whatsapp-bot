# Hybrid architecture: Cloudflare (orchestration/DO) + Enzonic (system/host) + Workers AI (inference) + Vercel (executor)

Reviewed against how Traider/cloudflare is actually built (2026-12-11).

## How Traider/cloudflare actually works (verified)
- src/index.ts: routes /agents/trading-account/:name via `routeAgentRequest` /
  `getAgentByName`; serves /api/accounts, /api/overview, /api/control (pause/
  resume), /api/executor/intent, /api/testnet/*; else static dashboard ASSETS.
- src/account.ts: `export class TradingAccount extends Agent<Env, AccountState>`
  (Cloudflare **Agents SDK**, backed by Durable Objects).
  - `onStart()` creates a DO SQLite table `trades` via `this.sql`.
  - Persists AccountState (balance, equity, openPositions, recentTrades,
    sentiment, fearGreed, regime, lastSignal, lastTick, ticks, paused, halted,
    haltReason, lastError) in the DO/Agent state + SQLite.
  - Runs the safety gate (`isMarketSafe`) on each tick; `halted`/`haltReason`
    reflect gate outcomes.
- Execution plane is SEPARATE: a Vercel executor (`VERCEL_EXECUTOR_URL`,
  `EXECUTOR_TOKEN`) receives intents (/api/executor/intent) and places orders.
- Binance testnet WS (src/wsTestnet.ts) is short-lived per request/response,
  NOT a persistent socket.
So: Cloudflare = orchestration + per-account state/gate (DO/SQLite) + dashboard;
Vercel = order execution; external data (Binance klines/price, sentiment APIs).

## Your proposed shape, assessed
"Persistent ping on Cloudflare for the WebSocket; Enzonic servers for the system;
Cloudflare for inference; gate persistence maintained by DO credits."

What maps cleanly:
- Cloudflare DO/Agent: keep the TradingAccount-style Agent for the GATE + tick
  state + per-account halt/pause. This is exactly what the DO/SQLite is good at:
  strongly-consistent, low-latency, persisted per-account state, alarms/hibernation.
  A persistent WebSocket to the bot/executor can hang off the Agent if you need
  push; otherwise the Agent is the coordinator and Enzonic is the worker.
- Workers AI: inference layer called by the Cloudflare worker or Enzonic over
  HTTPS — unchanged, still the model/FLUX/STT/TTS provider. Good.
- Enzonic: run the HEAVY/always-on system processes that need a real host:
  the Go/whatsmeow bot, the executors/loops, any long-running job, the dashboard
  if it wants a real server. Enzonic panel/Deploy Pro is always-on when paid.

The key correction / nuance re "gate persistence maintained by DO credits":
- The GATE and its state are persisted by the DO's storage (SQLite / Agent
  state), NOT by "credits." Credits/billing = what you pay for the DO being
  allocated/running (DO storage + duration/SQLite are metered). Persistence and
  billing are separate: the DO persists data; you pay for the resources.
- A DO is not inherently "always-on 24/7 for free": billed for SQLite/storage/
  duration; it hibernates when idle (Alarms to wake), and an idle DO may not run
  a loop unless woken. So if you need a TICK LOOP every 60s 24/7, use an Alarm
  (or a WebSocket connection) to drive it — an idle DO won't spin on its own.

Design implications for the hybrid:
1. Where does the 60s tick run? Options:
   a) Cloudflare DO with an Alarm every 60s -> fetch sentiment/klines -> run gate
      -> POST intent to Vercel executor (or Enzonic). Keeps state + gate co-located
      with orchestration; DO hibernates between ticks (cheap), Alarm wakes it.
      This matches Traider's model and is the cleanest for the GATE.
   b) Enzonic always-on loop does the ticking and calls Cloudflare for gate/inference.
      Better if the tick needs a long-lived process/WS or heavy local state.
2. The "persistent ping on Cloudflare for the WebSocket": if the bot/executor holds
   a WebSocket to Cloudflare, that connection keeps the DO/Durable Object awake
   (WebSockets on DOs keep the instance alive; heartbeats). That's a legitimate
   way to avoid hibernation if you need a live connection — but it consumes
   duration billing. If you don't need push, prefer Alarms (cheaper, hibernating).
3. Enzonic's role: always-on host for anything that must be a real process
   (whatsmeow bot, executors, dashboard-as-server). It should NOT also host the
   gate state if the DO already owns it — avoid split-brain; pick ONE source of
   truth per datum (gate/state in DO; trading logs/executions in the executor +
   a durable store; bot memory in its own DB).
4. Inference: Workers AI from wherever the tick/bot runs. Fine. Watch the 10k
   neurons/day; small/big routing; fallback Groq/OpenRouter.
5. Avoid double-persistence conflicts: gate/account state = DO (single source);
   bot conversation/memory = its own DB (Enzonic/Neon/local); trade ledger =
   executor + DO SQLite (must reconcile — currently DO trades table vs executor).

Risks / open questions:
- Split-brain: if both Enzonic loop and DO tick, you get double gating/orders.
  Decide the tick owner (recommend DO+Alarm for the gate; Enzonic for the bot).
- DO billing for 24/7 ticks: 60s Alarms are metered; check cost vs Enzonic.
  An idle-per-tick DO (hibernating) is usually cheaper than a always-on loop.
- WebSocket-to-DO: confirm the exact Agents/DO WS usage and hibernation semantics
  in current docs before relying on it to "stay on."
- Credentials from clean device; don't run whatsmeow on Workers.

## Recommendation
- Keep the GATE + per-account state in the Cloudflare DO/Agent with Alarms
  (Traider pattern) — that's its strength (consistency, SQLite, alarms).
- Run the always-on PROCESSES (whatsmeow bot, executor loops, dashboard server)
  on Enzonic paid (panel/Deploy Pro).
- Inference on Workers AI (from either side).
- One source of truth per datum; reconcile DO ledger vs executor ledger.
- Use a DO WebSocket only if you truly need push/live connection; otherwise
  Alarms (cheaper, hibernating). "Credits" bill the resources; they don't store
  the gate — the DO storage does.