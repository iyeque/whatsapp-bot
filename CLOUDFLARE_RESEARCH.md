# Maximus on Cloudflare — research + routing scheme (2026-12-11)

## The hard constraint first
Maximus is a whatsmeow (Go) bot: it holds a PERSISTENT WebSocket to WhatsApp and
must stay connected 24/7. Cloudflare Workers are request/response (no child
processes, no long-lived outbound socket you can hold). Therefore:

  - WhatsApp connection CANNOT run on Workers. (Confirmed: whatsmeow-node docs,
    Reddit r/Cloudflare baileys-in-DO experiment, and the
    mergd/whatsapp-mcp-cloudflare project which runs Baileys INSIDE a Durable
    Object and accepts the cost/duration billing that implies.)
  - Cloudflare is a good fit for the STATELESS parts: the AI inference calls,
    the dashboard/API, RAG retrieval, scheduled jobs (Cron Triggers), and image
    generation. Those become Workers AI bindings / REST calls.

So the realistic shape is HYBRID, not "move everything to Cloudflare":

  [WhatsApp] <-persistent ws-> [always-on host: current VPS/WSL or a container]
                                   |  (call out to Cloudflare for the heavy/staterless work)
                                   +-> Workers AI (llm + image + ASR/TTS) via binding
                                   +-> D1/KV/R2 (memory, logs, media) instead of local sqlite/files
                                   +-> Cron Triggers (schedules)
  [Dashboard/API] <-> Worker (stateless)  (replaces Nerve Center?)

Options for the WhatsApp leg:
  A. Keep the Go/whatsmeow bot on a small always-on VM (as now), and only send
     AI/vision/image calls to Workers AI. Lowest risk; Cloudflare = inference +
     storage + dashboard. (Recommended first step.)
  B. Move the WhatsApp leg into a Durable Object running Baileys (Node) — the
     mergd pattern. Works but: new runtime (JS not Go), DO duration billing for
     an always-on socket, and you'd rewrite the bot. High effort, later if ever.
  C. Hybrid: Go bot stays; expose its tools via an MCP/HTTP endpoint; Cloudflare
     Workers front the dashboard + call the bot endpoint. Clean separation.

## Workers AI free tier facts (Dec 2026)
- Free: 10,000 NEURONS/day, resets 00:00 UTC. Paid: $0.011/1k neurons above that.
  "Neurons" = GPU compute units, NOT tokens. Cost per model varies wildly.
- Text Generation: 300 rpm free (paid/frontier models lower or need paid).
- Image (FLUX.2): ~3,750 neurons for a 1024x1024 @25 steps image => ~2 full-res
  images/day free. FLUX.1-schnell is ~58 neurons @4 steps (very cheap, Apache-2.0).
- Some "frontier" models now require Workers PAID (Kimi K2.6/2.7, GLM-5.x,
  DeepSeek V4 flash/pro, inkling). Stay on free-allowed models for free tier.

## Free-allowed models relevant to Maximus (sizes / access)
Small/fast (cheap neurons, good for routing + tool-call/formatting):
  - @cf/meta/llama-3.2-1b-instruct   (~2.4k neurons/M in)  -> tiny, classification
  - @cf/meta/llama-3.2-3b-instruct   (~4.6k/M in)          -> small fast
  - @cf/meta/llama-3.1-8b-instruct-fp8-fast (~4.1k/M in)   -> small fast
  - @cf/meta/llama-3.2-11b-vision-instruct (vision)        -> image UNDERSTANDING
Medium/frontier (hard reasoning, persona, tool use):
  - @cf/google/gemma-4-26b-a4b-it    (256k ctx, vision)     <- current default!
  - @cf/meta/llama-3.3-70b-instruct-fp8-fast (70b, fast)
  - @cf/openai/gpt-oss-20b / 120b (reasoning, 128k ctx)
  - @cf/deepseek-ai/deepseek-r1-distill-qwen-32b (reasoning, heavier)
  - @cf/qwen/qwen2.5-72b-instruct, @cf/zai-org/glm-4.7-flash, etc.
Image generation (Workers AI):
  - @cf/black-forest-labs/flux-2-dev (high quality), flux-2-klein-4b/9b (fast/cheap),
    flux-1-schnell (cheapest). Also image UNDERSTANDING models (e.g. llama 3.2-11b
    vision, moondream) for "what's in this image".
Speech: Workers AI has ASR (Whisper) + TTS voices (e.g. @cf/deepgram/aura-2) —
could replace local Whisper/NeuTTS-Air in the cloud path.

## Neurons budget reality check for a chat bot
A typical reply: small in (~1-3k tokens) + out (~200-500 tokens).
  - 8B class: ~4k neurons/M-in => ~1-2k neurons for a small prompt; ~35k/M-out
    => ~10-18k neurons for a 300-500 token reply. THAT ALONE can blow 10k/day
    after a handful of messages. => Use the SMALL models for chat turns and the
    70b/26b only for escalated "hard" turns; cache; keep outputs short.
  - The 26b/70b are expensive per output; free tier is tight for 24/7 chat.
  => Practical free-tier stance: small model for most turns, big model for
     escalation, image gen on demand (few/day), and expect to need PAID or a
     fallback (Groq/OpenRouter) once you exceed 10k neurons/day.

## Routing scheme (fits existing ai/client.go provider abstraction)
Currently: one model per provider, env-driven (OPENROUTER_MODEL default
gemma-4-26b...), fallback chain local->groq->openrouter.
Add a ROUTER that picks a model by task, keeping the same provider/fallback:

  Tier assignment by request shape:
  - "tiny"  : intent/tool-call/formatting/classification, short replies
             -> llama-3.2-1b/3b or llama-3.1-8b-fast (cheap neurons)
  - "small" : normal conversation/persona replies (the common case)
             -> gemma-4-26b-a4b-it OR 8b-fast, depending on need for vision/long ctx
  - "hard"  : complex reasoning, long context, code, multi-step
             -> gpt-oss-120b / llama-3.3-70b / deepseek-r1-32b (escalate)
  - "vision": image in -> a vision model (llama-3.2-11b-vision or gemma-4-26b)
  - "image" : generation request -> FLUX (klein for volume, dev for quality)
  - "stt/tts": Workers AI Whisper / deepgram aura (cloud voice path)

Routing signals (cheap, no extra LLM call): task type from the tool loop /
message heuristics (has image? tool call needed? short vs long? keywords?),
plus a tiny classifier if needed. Keep the fallback chain (breaker) as the
resilience layer: if a tier model errors/neutrates, drop a tier.

Cost guard: per-day neuron budget + per-conversation token cap; when the free
budget is near, auto-downgrade to the cheapest model or fail over to Groq/
OpenRouter (already supported) rather than hard-fail.

Migration note: ai/client.go already has Provider + breaker + fallback. The
routing layer plugs in as "choose provider+model by tier" before the existing
fallback logic, so it doesn't disturb the current local-first behavior.

## Recommended sequence
1. Routing scheme (this doc) + implement "tier" selection on top of the existing
   provider/fallback (small default, big on escalation, vision for images).
2. Make AI calls go to Workers AI (binding or REST) when deployed to Cloudflare,
   with Groq/OpenRouter as fallback (keeps the current resilience story).
3. Swap local storage (sqlite/files/truth.md) for D1/KV/R2 in the cloud build,
   keeping a local mode for dev.
4. Dashboard/API on a Worker; keep the WhatsApp bot on its always-on host
   (option A) — do NOT try to run whatsmeow on Workers.
5. Only consider Durable Object + Baileys (option B) if you must have the whole
   thing in one Cloudflare account — budget for DO duration cost and a rewrite.

## Caveats
- Neurons/tokens and free-allowed models change; verify against the live pricing
  page before committing to a budget (page updated Dec 9, 2026).
- New external credentials (Workers AI API token, etc.) from a clean device
  (prior malware incident).
- Do not rewrite core (Go + whatsmeow + truth.md is correct) — route, don't fork.