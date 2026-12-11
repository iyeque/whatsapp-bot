# Maximus vs 2026 industry standard (Grok Bot / Meta Muse) — verified state

Status: VERIFIED against repo code (wb1), 2026-12-10.
This CORRECTS the old audit in the conversation (that audit said "no native tool
calling", "no MCP", "scheduling in-memory"). Several of those are now OUTDATED:
the repo has a native tool loop, a local MCP-style skills layer, and DB-backed
scheduling. Verified below with file references.

## Already in place (verified, NOT gaps)
- Native tool-calling loop: whatsapp/tool_loop.go (maxToolRounds, tool results
  fed back, duplicate-call guard). NOT prompt tags. (old audit: wrong)
- Local MCP-style skills boundary: skills/<slug>/mcp.json + ai/skills.go
  LoadSkills() + whatsapp/tool_defs.go registry; per-contact tier gating.
  NOTE: this is a LOCAL skills layer, not yet a client for EXTERNAL MCP servers.
  (old audit: said "no MCP" — partially outdated; external MCP client still absent)
- Tier-based permissions: ToolRegistry enforces RequiredTier vs CallerTier
  (owner/known/unknown; unknown fails closed). (old audit: "no approvals" —
  tiers exist but no human-approval GATE; see gaps)
- DB-backed scheduling: whatsapp/bot.go loadScheduledTasks() rehydrates cron
  entries from `scheduled_tasks` table on startup. (old audit: said in-memory —
  outdated)
- Voice note loop (Whisper STT -> TTS), auto-pilot back-off, local-first +
  provider fallback, RAG/personality/truth, doc parsing, self-healing. (audit: correct)

## REAL gaps vs Grok/Muse parity (verified missing)
1. Browser computer — NO playwright/go-rod/chromedp (only a User-Agent in the
   search client). Can search; cannot act on web (login/fill/CAPTCHA/booking).
2. MCP CLIENT for external servers — NO mcp-go / stdio-http MCP client. The
   existing skills layer is local-only. Cannot plug in Gmail/Calendar/Notion/
   GitHub MCP servers yet.
3. Approvals / safety GATE — tiers gate WHO, but there is no human confirmation
   for irreversible actions (send/delete/buy). No approval queue.
4. Multi-agent / router / sub-agents — single agent; no specialist roster.
5. Model routing/tiering — no explicit small/fast/hard routing (free-tier
   speed/rate-limit concern).
6. Transport — still whatsmeow (unofficial, ban risk), not Cloud API.

## What parity needs (priority)
1. Browser computer (persistent Chromium + browser_* tools + human takeover).
2. External MCP client (mcp-go) -> register remote tools into ToolRegistry.

   STATUS 2026-12-11: PARTIALLY DONE. The mcpclient package (stdio + streamable
   HTTP) and ToolRegistry integration exist, and an end-to-end integration test
   (whatsapp/mcp_integration_test.go) proves a real stdio MCP server connects,
   registers its tools as <server>__<tool>, is owner-only, and returns real
   content when called. Remaining: ship a working mcp.json per environment
   (mcp.json is gitignored; mcp.json.example is the template), and add more
   servers (Gmail/Calendar/Notion/GitHub). The client is no longer the gap.
3. Approvals gate for sensitive actions (layer on top of tiers).
4. Multi-agent router (Maximus routes to specialists sharing memory).
5. Model routing/tiering.
6. (later) transport hardening.

## Non-goals / cautions
- Do NOT rewrite core (Go + whatsmeow + truth.md is correct).
- Keep the decision order: async foundation -> capability boundary -> voice last.
- New external credentials (Twilio etc.) from a clean device (prior malware).
