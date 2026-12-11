# TODO for skills boundary

- [x] Implement ai.LoadSkills() (scan skills/, merge mcp.json into registry)  [implemented in ai/skills.go + tool_defs.go LoadSkills]
- [x] Implement ai.ResolveTier() / tool execution gate   [TierUnknown = any; registry gate in ToolRegistry.Execute]
- [x] Write a seed skill example + mcp.json for contacts/media   [skills/contacts/mcp.json]
- [x] Add !skills command (list + enable/disable) and hook it in bot.go   [added !skills case]
- [x] Verify the model only sees tools for the caller's tier   [SpecsForTier + RequireTier gate in Execute]
