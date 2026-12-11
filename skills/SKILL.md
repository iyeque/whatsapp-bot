# Skills (MCP-style capability boundary)

This project uses a plugin-style skills boundary so the agent can discover and
connect capabilities at call time instead of hardcoding each one.

## Layout
- skills/<slug>/SKILL.md        - human-readable behavior spec (read at startup)
- skills/<slug>/mcp.json        - machine-readable capability contract
  Fields: name, description, tools[], resources, env, requires, tier
- skills/<slug>/builtins.go     - Go tool implementation (optional)

## Registration
1. Add a new dir under skills/ with SKILL.md + mcp.json (+ optional
   builtins.go).
2. On startup ai.LoadSkills() scans skills/ and merges mcp.json into the
   tool registry with the tier declared in mcp.json.
3. The model sees tools only for the tier the caller's contact has
   (same gate as tool_defs.go).

## Setting
- Skills fetch/connect at call time (MCP style). No env var or config change
  needed to enable a freshly added skill. Set needs_permissions in a skill
  mcp.json to request WhatsApp/media access if required.
