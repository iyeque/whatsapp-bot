# Implementation sketches: browser computer + external MCP client (Maximus)

> STATUS UPDATE (2026-12-10): the BROWSER WORKER and the EXTERNAL MCP CLIENT
> are both IMPLEMENTED and tested (see browser/, mcpclient/, and the wiring in
> whatsapp/tool_defs.go `registerMCPTools`; configs in mcp.json.example).
> Deps: github.com/go-rod/rod, github.com/mark3labs/mcp-go. Browser tools are
> owner-only and lazy (BROWSER_ENABLE=1). MCP tools are namespaced
> "<server>__<tool>" and registered owner-only. Both committed.
>
> Reference patterns from verified code (wb1):
- Tool contract: whatsapp/tool_defs.go `Tool{Name, Description, Parameters,
  RequiredTier, Handler}`; registry `(*ToolRegistry).MustRegister/Register`.
- Tool spec (model-facing): ai/skills.go `ToolSpec{Name, Description,
  Parameters}`; model call `ai.MakeToolChat(msgs, specs, timeout)`.
- Execution: `b.tools.Execute(ctx, tc ToolContext, call ai.ToolCall) ToolResult`.
- Tiers: whatsapp/contacts.go `TierOwner/TierKnown/TierUnknown` (unknown fails closed).
- Local skills: ai/skills.go `LoadSkills(baseDir)` reads skills/<slug>/mcp.json.

NOT yet dependencies (add to go.mod): github.com/modelcontextprotocol/go-sdk
(or mcp-go), and a browser driver (github.com/go-rod/rod OR playwright-go).

--------------------------------------------------------------------------
1) BROWSER COMPUTER (sketch)
--------------------------------------------------------------------------
Goal: let Maximus act on the web (navigate/click/type/screenshot) with a
persistent Chromium profile + human takeover.

Design: a separate browser worker process (or in-process goroutines) exposes
tools; Maximus calls them via the normal tool loop. Keep it behind an interface
so the driver (rod/playwright) can be swapped.

a) New package browser/ (driver-agnostic):
   type Browser interface {
       Navigate(ctx, url string) (err error)
       Click(ctx, selector string) (err error)
       Type(ctx, selector, text string) (err error)
       Screenshot(ctx) (base64PNG string, err error)
       Close()
   }
   type RodBrowser struct { browser *rod.Browser; page *rod.Page } // impl
   // persistent profile: chrome user-data-dir via env BROWSER_PROFILE

b) Tools registered in registerTools() (whatsapp/tool_defs.go), e.g.:
   r.MustRegister(Tool{
     Name: "browser_navigate",
     Description: "Navigate the browser to a URL.",
     Parameters: schema with required "url",
     RequiredTier: TierOwner,          // irreversible-ish / account actions: owner-only
     Handler: func(ctx, tc, args) (interface{}, error) {
         url, _ := args["url"].(string)
         if err := browser.Navigate(ctx, url); err != nil { return nil, err }
         return map[string]interface{}{"ok": true, "url": url}, nil
     },
   })
   ... browser_click, browser_type, browser_screenshot similarly.

c) Wiring:
   - Start browser worker at boot (lazy: start on first browser_* use, or at
     boot if BROWSER_ENABLE=true) so it doesn't eat resources idle.
   - Expose page/selector helpers; guard with timeouts + max pages.
   - Human takeover: when a flow needs it, pause automation and surface the
     browser URL/state to Max (dashboard/chat) for manual input; resume after.

d) Safety: browser_* tools owner-only (TierOwner) by default; never auto-fill
   credentials; log every action; screenshot redaction for secrets.

e) Deps: go get github.com/go-rod/rod (or playwright-go). Run chromium with a
   persistent user-data-dir so cookies/sessions persist.

--------------------------------------------------------------------------
2) EXTERNAL MCP CLIENT (sketch)
--------------------------------------------------------------------------
Goal: let Maximus use any MCP server (Gmail/Calendar/Notion/GitHub) without
writing Go per integration, by registering remote tools into ToolRegistry.

Design: an MCP client that connects to a server (stdio or streamable HTTP),
lists tools, converts each to ai.ToolSpec/Tool, and registers into the existing
ToolRegistry so the normal tool loop can call them. Local skills layer stays
for in-repo skills; MCP client handles external servers.

a) Config (e.g. mcp.json or env), one entry per server:
   {
     "gmail": { "command": "npx", "args": ["@modelcontextprotocol/server-gmail"],
                "env": {"GMAIL_...": "..."} },
     "calendar": { "url": "https://.../mcp" }   // streamable HTTP variant
   }

b) New package mcpclient/:
   type Server struct { name string; cmd []string; env map[string]string; url string }
   func Connect(ctx, s Server) (Client, error)   // spawns stdio or dials http
   type Client interface {
       ListTools(ctx) ([]ToolDef, error)          // name, description, inputSchema
       Call(ctx, name string, args map[string]interface{}) (string, error)
   }
   Use github.com/modelcontextprotocol/go-sdk (client) for both transports.

c) Registration (whatsapp/tool_defs.go registerTools or a new mcpRegister()):
   for each server, for each tool def:
     spec := ai.ToolSpec{Name: srv+"__"+def.Name, Description: def.Description,
                         Parameters: def.InputSchema}
     // specs for the model:
     allSpecs = append(allSpecs, spec)
     // executable handler wrapping the MCP call:
     reg.MustRegister(Tool{
       Name: spec.Name, Description: spec.Description, Parameters: def.InputSchema,
       RequiredTier: TierKnown,   // or owner for write actions; decide per tool
       Handler: func(ctx, tc, args) (interface{}, error) {
           return client.Call(ctx, def.Name, args)
       },
     })
   - IMPORTANT: specs passed to ai.MakeToolChat must include MCP tool specs in
     addition to local skills (merge in the same place LoadSkills specs are built).
   - Namespacing ("srv__tool") avoids collisions.

d) Lifecycle:
   - Connect lazily/on boot; reconnect on failure; surface errors to the model
     (do not fabricate).
   - Redact secrets in logs; per-server allowlist of tools if needed.

e) Deps: go get github.com/modelcontextprotocol/go-sdk/sdk/... (client).

--------------------------------------------------------------------------
Integration notes (both)
- Add new specs to the same slice passed to ai.MakeToolChat (where LoadSkills
  specs are merged) so the model can see them; handlers go into ToolRegistry.
- Keep RequiredTier conservative (owner for irreversible / credential-touching).
- Add tests with fake tool handlers / fake MCP client (no live external calls).
- Respect the decision order: these are capability-boundary additions; do not
  reorder voice last etc.

Files likely touched:
  whatsapp/tool_defs.go   (register browser_* / mcp tools; merge specs)
  ai/skills.go / ai/tools.go (spec plumbing if needed)
  browser/ (new), mcpclient/ (new), go.mod
