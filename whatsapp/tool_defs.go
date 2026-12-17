package whatsapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"whatsapp-gpt-bot/ai"
	"whatsapp-gpt-bot/browser"
	"whatsapp-gpt-bot/mcpclient"

	"github.com/rs/zerolog/log"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	wtypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// browserInstance is the lazy, persistent browser used by browser_* tools.
var browserInstance browser.Browser

// SkillContract is the machine-readable mcp.json for a skill.
type SkillContract struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Tools       []SkillTool       `json:"tools"`
	Resources   []Resource        `json:"resources,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Requires    []string          `json:"requires,omitempty"`
	Tier        string            `json:"tier"`
	NeedsPerms  string            `json:"needs_permissions,omitempty"`
	Enabled     bool              `json:"enabled"`
	SourceDir   string            `json:"-"`
}

// SkillTool mirrors ToolSpec but keeps the mcp.json shape simple.
type SkillTool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  interface{} `json:"parameters"`
	Tier        string      `json:"tier,omitempty"`
}

// Resource is a skill-level resource (file path / URI).
type Resource struct {
	URI      string `json:"uri"`
	Name     string `json:"name"`
	MIMEType string `json:"mimeType,omitempty"`
}

// ToolContext carries everything a tool handler needs to act safely.
// It is deliberately explicit: a handler must never reach for ambient state,
// because that is how a permission check gets bypassed.
type ToolContext struct {
	CallerJID  string      // the WhatsApp address that triggered this turn
	CallerName string      // resolved display name
	CallerTier ContactTier // resolved permission tier
	ChatID     string      // the conversation this turn belongs to
	IsGroup    bool
	RawMessage string // the user's original text, for guardrails
	Bot        *Bot
}

// Tool is one capability the model may invoke.
type Tool struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object for the tool's arguments.
	Parameters map[string]interface{}
	// RequiredTier is the minimum permission tier allowed to invoke this tool.
	// An unknown contact is TierUnknown, so a tool with RequiredTier=TierOwner
	// is owner-only and a tool with TierUnknown is open to anyone.
	RequiredTier ContactTier
	// RequiresConfirmation, when true, means the tool must not execute directly:
	// Execute returns a pending action instead and the owner must approve it
	// (e.g. via !confirm <id>). Used for irreversible outward actions.
	RequiresConfirmation bool
	// Handler executes the tool. It returns a JSON-serialisable result on
	// success, or an error whose message is fed back to the model so it can
	// explain the failure rather than fabricate success.
	Handler func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error)
}

// pendingAction is a side-effecting tool call held for owner approval.
type pendingAction struct {
	tool    Tool
	args    map[string]interface{}
	tc      ToolContext
	created time.Time
}

// ToolRegistry holds the registered tools and enforces permissions.
type ToolRegistry struct {
	tools   map[string]Tool
	mu      sync.Mutex
	pending map[string]pendingAction // id -> awaiting approval
}

// NewToolRegistry creates an empty registry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]Tool), pending: make(map[string]pendingAction)}
}

// approve/ deny store pending actions. id -> action.

// RequestApproval stores a side-effecting tool call for owner approval and
// returns its id. The caller should NOT execute until Confirm/Deny is called.
func (r *ToolRegistry) RequestApproval(t Tool, args map[string]interface{}, tc ToolContext) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := fmt.Sprintf("pa-%d", time.Now().UnixNano())
	r.pending[id] = pendingAction{tool: t, args: args, tc: tc, created: time.Now()}
	return id, nil
}

// PendingCount returns the number of awaiting-approval actions (for status).
func (r *ToolRegistry) PendingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// LookupPending returns a pending action without consuming it.
func (r *ToolRegistry) LookupPending(id string) (pendingAction, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.pending[id]
	return a, ok
}

// ApprovePending removes and returns a pending action for execution.
func (r *ToolRegistry) ApprovePending(id string) (pendingAction, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.pending[id]
	if !ok {
		return pendingAction{}, false
	}
	delete(r.pending, id)
	return a, true
}

// Register adds a tool, rejecting duplicates and invalid definitions so a
// misconfiguration surfaces at startup rather than as a silent no-op.
func (r *ToolRegistry) Register(t Tool) error {
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("tool requires a name")
	}
	if t.Handler == nil {
		return fmt.Errorf("tool %q requires a handler", t.Name)
	}
	if _, exists := r.tools[t.Name]; exists {
		return fmt.Errorf("tool %q already registered", t.Name)
	}
	if t.RequiredTier == "" {
		t.RequiredTier = TierOwner // fail closed: unlabelled tools are owner-only
	}
	r.tools[t.Name] = t
	return nil
}

// MustRegister is Register for static setup, panicking on programmer error.
func (r *ToolRegistry) MustRegister(t Tool) {
	if err := r.Register(t); err != nil {
		panic(err)
	}
}

// Get returns a tool by name.
func (r *ToolRegistry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Names returns all registered tool names, sorted (for logging/tests).
func (r *ToolRegistry) Names() []string {
	out := make([]string, 0, len(r.tools))
	for n := range r.tools {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// SpecsForTier returns the tool specs visible to a given permission tier.
// This is the security boundary: a caller never sees a tool they may not use,
// so the model cannot request it and no denial path needs to exist.
func (r *ToolRegistry) SpecsForTier(tier ContactTier) []ai.ToolSpec {
	var specs []ai.ToolSpec
	for _, t := range r.tools {
		if !tier.AtLeast(t.RequiredTier) {
			continue
		}
		specs = append(specs, ai.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// Execute resolves one requested tool call, checks the caller tier, validates
// required arguments, and runs the handler. A tier breach returns a denial so
// the model cannot claim success.
func (r *ToolRegistry) Execute(ctx context.Context, tc ToolContext, call ai.ToolCall) ToolResult {
	t, ok := r.tools[call.Name]
	if !ok {
		return ToolResult{Name: call.Name, OK: false, Denied: true, Error: "unknown tool " + call.Name, Content: "unknown tool " + call.Name + ": do not claim success"}
	}
	if !tc.CallerTier.AtLeast(t.RequiredTier) {
		return ToolResult{
			Name:    call.Name,
			OK:      false,
			Denied:  true,
			Error:   "permission denied for " + call.Name,
			Content: "permission denied: you are not able to do that. Do not claim success.",
		}
	}
	// Validate required parameters against the JSON Schema.
	if err := validateParams(t.Parameters, call.Arguments); err != nil {
		return ToolResult{Name: call.Name, OK: false, Error: "invalid arguments: " + err.Error(), Content: "invalid arguments: " + err.Error()}
	}
	// Approval gate: side-effecting tools must not run until the owner approves.
	if t.RequiresConfirmation {
		id, err := r.RequestApproval(t, parseArgs(t.Parameters, call.Arguments), tc)
		if err != nil {
			return ToolResult{Name: call.Name, OK: false, Error: err.Error(), Content: err.Error()}
		}
		return ToolResult{
			Name:      call.Name,
			OK:        false,
			Pending:   true,
			PendingID: id,
			Content: fmt.Sprintf("confirmation required: %s needs your approval before it runs. Reply !confirm %s to approve or !deny %s to cancel.",
				call.Name, id, id),
		}
	}
	res, err := t.Handler(ctx, tc, parseArgs(t.Parameters, call.Arguments))
	if err != nil {
		return ToolResult{Name: call.Name, OK: false, Error: err.Error(), Content: err.Error()}
	}
	// Populate Content from Result so the model actually sees successful output
	// (the tool loop feeds Content back to the model, not Result).
	return ToolResult{Name: call.Name, OK: true, Result: res, Content: stringifyResult(res)}
}

// ExecuteApproved runs a previously-approved pending action (after ownership
// check by the caller). Returns the same ToolResult shape as Execute.
func (r *ToolRegistry) ExecuteApproved(a pendingAction) ToolResult {
	res, err := a.tool.Handler(context.Background(), a.tc, a.args)
	if err != nil {
		return ToolResult{Name: a.tool.Name, OK: false, Error: err.Error(), Content: err.Error()}
	}
	return ToolResult{Name: a.tool.Name, OK: true, Result: res, Content: stringifyResult(res)}
}

// stringifyResult renders a handler result as text for the model. Strings pass
// through; other values are JSON-marshaled; failures yield an explanatory string.
func stringifyResult(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(b)
	}
}

// objSchema builds a JSON Schema object with the given properties.
func objSchema(props map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"type": "object", "properties": props}
}

// objSchemaReq is objSchema with a top-level "required" array (JSON Schema correct).
func objSchemaReq(props map[string]interface{}, required ...string) map[string]interface{} {
	req := make([]interface{}, 0, len(required))
	for _, r := range required {
		req = append(req, r)
	}
	return map[string]interface{}{"type": "object", "properties": props, "required": req}
}
func strProp(desc string) map[string]interface{} {
	return map[string]interface{}{"type": "string", "description": desc}
}
func intProp(desc string) map[string]interface{} {
	return map[string]interface{}{"type": "integer", "description": desc}
}

// parseArgs turns a JSON args string into a typed map per the parameter schema.
func parseArgs(schema map[string]interface{}, raw string) map[string]interface{} {
	var m map[string]interface{}
	if raw == "" {
		return m
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

// validateParams checks that required parameters are present in the args.
func validateParams(schema map[string]interface{}, raw string) error {
	m := parseArgs(schema, raw)
	if m == nil {
		return fmt.Errorf("could not parse JSON arguments")
	}
	// JSON Schema: "required" is a TOP-LEVEL array of property names.
	if reqRaw, ok := schema["required"].([]interface{}); ok {
		for _, r := range reqRaw {
			name, ok := r.(string)
			if !ok {
				continue
			}
			if _, present := m[name]; !present {
				return fmt.Errorf("missing required parameter %q", name)
			}
		}
	}
	// Also honor a per-property "required" bool if present (convenience).
	props, _ := schema["properties"].(map[string]interface{})
	for name, p := range props {
		prop, ok := p.(map[string]interface{})
		if !ok {
			continue
		}
		if req, _ := prop["required"].(bool); req {
			if _, present := m[name]; !present {
				return fmt.Errorf("missing required parameter %q", name)
			}
		}
	}
	return nil
}

// parseWhenFlexible accepts RFC3339 / common shorthand and rejects past times.
func parseWhenFlexible(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	layouts := []string{
		time.RFC3339,                // 2026-10-08T14:00:00+04:00
		"2006-01-02T15:04:05Z07:00", // explicit offset
		"2006-01-02T15:04:05",       // no zone
		"2006-01-02 15:04:05",       // space separator
		"2006-01-02T15:04",          // no seconds
		"2006-01-02 15:04",          // space, no seconds
		"2006-01-02",                // date only
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognised datetime format %q", s)
}

// registerTools builds the tool registry for this bot. Tools are declared here
// with an explicit RequiredTier; the registry enforces the tier at execution
// time against the caller's resolved contact tier, so a model cannot escalate
// privileges by being persuasive.
func (b *Bot) registerTools() {
	r := NewToolRegistry()

	// ---- contact_lookup: any contact may resolve names to people ----
	r.MustRegister(Tool{
		Name:        "contact_lookup",
		Description: "Look up a person the assistant knows. Use this to resolve a name to a known contact before acting on their behalf, or to check someone's email.",
		Parameters: objSchema(map[string]interface{}{
			"name": strProp("The person's name, or part of it."),
		}),
		RequiredTier: TierUnknown, // read-only, no side effects
		Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			name, _ := args["name"].(string)
			c, ok := tc.Bot.lookupContactByName(name)
			if !ok {
				return map[string]interface{}{
					"found":   false,
					"message": fmt.Sprintf("No known contact matching %q.", name),
				}, nil
			}
			// Do not leak email addresses to non-owner callers.
			out := map[string]interface{}{
				"found": true,
				"name":  c.Name,
				"tier":  string(c.Tier),
			}
			if tc.CallerTier.AtLeast(TierOwner) {
				out["email"] = c.Email
				out["jid"] = c.JID
				out["aliases"] = c.Aliases
			}
			return out, nil
		},
	})

	// ---- save_note: remember a durable fact about the current person ----
	r.MustRegister(Tool{
		Name:        "save_note",
		Description: "Save a durable fact worth remembering about the person you are talking to. Use when they state a preference, a personal detail, or something that should persist.",
		Parameters: objSchema(map[string]interface{}{
			"note": strProp("The fact to remember, phrased concisely."),
		}),
		RequiredTier: TierUnknown, // about the caller themselves
		Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			note, _ := args["note"].(string)
			note = strings.TrimSpace(note)
			if note == "" {
				return nil, fmt.Errorf("note was empty")
			}
			name := tc.CallerName
			if name == "" {
				name = "Unknown"
			}
			_, err := tc.Bot.SqlDB.Exec(
				"INSERT INTO notes (created_at, contact_jid, contact_name, note, created_by_jid) VALUES (?,?,?,?,?)",
				time.Now(), tc.CallerJID, name, note, tc.ChatID,
			)
			if err != nil {
				return nil, fmt.Errorf("could not save note: %w", err)
			}
			return map[string]interface{}{"saved": true, "note": note}, nil
		},
	})

	// ---- schedule_meeting: placeholder until the calendar backend is wired ----
	// Declared now so the loop, permissions and validation are exercised
	// end-to-end. The handler deliberately reports "not configured" instead of
	// pretending, so the model cannot tell the user a meeting was booked.
	r.MustRegister(Tool{
		Name:        "schedule_meeting",
		Description: "Schedule a meeting with a known contact. Requires a person, a start time, and a duration.",
		Parameters: objSchemaReq(map[string]interface{}{
			"attendee":         strProp("Name of the known contact to meet."),
			"when":             strProp("Start time in RFC3339 / ISO-8601 format, e.g. 2026-10-08T14:00:00+04:00."),
			"duration_minutes": intProp("Length of the meeting in minutes."),
			"title":            strProp("Short title for the meeting."),
		}, "attendee", "when", "duration_minutes"),
		RequiredTier:         TierOwner, // creates outward-facing invitations
		RequiresConfirmation: true,      // outward calendar/email side effect
		Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			attendee, _ := args["attendee"].(string)
			whenRaw, _ := args["when"].(string)

			contact, ok := tc.Bot.lookupContactByName(attendee)
			if !ok {
				return nil, fmt.Errorf("no known contact named %q; ask the user to add them first", attendee)
			}

			// The model is known to emit plausible-but-wrong datetimes (including
			// past dates), so parse strictly and reject the past outright.
			when, err := parseWhenFlexible(whenRaw)
			if err != nil {
				return nil, fmt.Errorf("could not understand the start time %q: %v", whenRaw, err)
			}
			if when.Before(time.Now().Add(-time.Minute)) {
				return nil, fmt.Errorf("the start time %s is in the past; ask the user to confirm the date", when.Format(time.RFC3339))
			}

			return map[string]interface{}{
				"configured": false,
				"attendee":   contact.Name,
				"when":       when.Format(time.RFC3339),
				"message":    "Calendar integration is not configured yet, so no invitation was sent. Tell the user the meeting was NOT booked.",
			}, nil
		},
	})

	// ---- send_message (owner-only: outward side effect) ----
	r.MustRegister(Tool{
		Name:        "send_message",
		Description: "Send a text message to a WhatsApp contact/group JID. Owner-only (outward action).",
		Parameters: objSchema(map[string]interface{}{
			"jid":  strProp("Recipient JID, e.g. 973...@s.whatsapp.net or a group JID"),
			"text": strProp("Message text to send"),
		}),
		RequiredTier:         TierOwner,
		RequiresConfirmation: true, // outbound chat message
		Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			rawJID, _ := args["jid"].(string)
			text, _ := args["text"].(string)
			if strings.TrimSpace(rawJID) == "" || strings.TrimSpace(text) == "" {
				return nil, fmt.Errorf("jid and text are required")
			}
			chat, err := wtypes.ParseJID(rawJID)
			if err != nil {
				return nil, fmt.Errorf("invalid jid %q: %w", rawJID, err)
			}
			msg := &waProto.Message{Conversation: proto.String(text)}
			if _, err := b.client.SendMessage(ctx, chat, msg); err != nil {
				return nil, fmt.Errorf("send message: %w", err)
			}
			return map[string]interface{}{"ok": true, "to": rawJID}, nil
		},
	})

	// ---- browser computer (owner-only; persistent Chromium) ----
	// The browser is lazy-started on first use (BROWSER_ENABLE=true to pre-start).
	// Requires a Chromium binary (BROWSER_CHROME, or one on PATH).
	var browserOnce sync.Once
	var browserErr error
	getBrowser := func() (browser.Browser, error) {
		browserOnce.Do(func() {
			if os.Getenv("BROWSER_ENABLE") != "1" {
				browserErr = fmt.Errorf("browser computer is disabled (set BROWSER_ENABLE=1)")
				return
			}
			prof := os.Getenv("BROWSER_PROFILE")
			br, err := browser.NewRod(prof)
			if err != nil {
				browserErr = fmt.Errorf("browser unavailable: %v", err)
				return
			}
			browserInstance = br
		})
		if browserErr != nil {
			return nil, browserErr
		}
		return browserInstance, nil
	}

	regBrowser := func(name, desc string, props map[string]interface{}, required []string, confirm bool, handler func(context.Context, ToolContext, map[string]interface{}) (interface{}, error)) {
		r.MustRegister(Tool{
			Name:         name,
			Description:  desc,
			Parameters:   objSchema(props),
			RequiredTier: TierOwner, // acting on a real browser / accounts: owner-only
			// Mutating browser actions need owner approval; screenshots are read-only.
			RequiresConfirmation: confirm,
			Handler:              handler,
		})
		_ = required
	}

	regBrowser("browser_navigate",
		"Navigate the persistent browser to a URL and return the page title. Owner-only.",
		map[string]interface{}{"url": strProp("Full http(s) URL to open")},
		[]string{"url"}, true,
		func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			br, err := getBrowser()
			if err != nil {
				return nil, err
			}
			url, _ := args["url"].(string)
			if err := br.Navigate(ctx, url); err != nil {
				return nil, err
			}
			title, _ := br.Title(ctx)
			return map[string]interface{}{"ok": true, "url": url, "title": title}, nil
		})

	regBrowser("browser_click",
		"Click an element by CSS selector in the browser. Owner-only.",
		map[string]interface{}{"selector": strProp("CSS selector of the element to click")},
		[]string{"selector"}, true,
		func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			br, err := getBrowser()
			if err != nil {
				return nil, err
			}
			sel, _ := args["selector"].(string)
			if err := br.Click(ctx, sel); err != nil {
				return nil, fmt.Errorf("click %q: %v", sel, err)
			}
			return map[string]interface{}{"ok": true, "clicked": sel}, nil
		})

	regBrowser("browser_type",
		"Type text into an element by CSS selector. Owner-only. Do not type credentials unless the owner explicitly asks in this turn.",
		map[string]interface{}{
			"selector": strProp("CSS selector of the input"),
			"text":     strProp("Text to type"),
		},
		[]string{"selector", "text"}, true,
		func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			br, err := getBrowser()
			if err != nil {
				return nil, err
			}
			sel, _ := args["selector"].(string)
			text, _ := args["text"].(string)
			if err := br.Type(ctx, sel, text); err != nil {
				return nil, fmt.Errorf("type into %q: %v", sel, err)
			}
			return map[string]interface{}{"ok": true, "typed_into": sel}, nil
		})

	regBrowser("browser_screenshot",
		"Take a screenshot and return it as a data URL (base64 PNG). Owner-only. Use for human takeover / verification.",
		map[string]interface{}{},
		[]string{}, false,
		func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			br, err := getBrowser()
			if err != nil {
				return nil, err
			}
			b64, err := br.Screenshot(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]interface{}{"ok": true, "image": "data:image/png;base64," + b64}, nil
		})

	// Generate an image with Workers AI (Flux). Returns a data URL; the model is
	// expected to relay it back to the user. Owner-only (produces real media).
	r.MustRegister(Tool{
		Name:        "generate_image",
		Description: "Generate an image from a text description using Cloudflare Workers AI (Flux). Returns an image the assistant can send.",
		Parameters: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"prompt": map[string]interface{}{"type": "string", "description": "Description of the image to create"},
			},
			"required": []string{"prompt"},
		},
		RequiredTier: TierOwner,
		Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
			prompt, _ := args["prompt"].(string)
			if strings.TrimSpace(prompt) == "" {
				return nil, fmt.Errorf("prompt is required")
			}
			dataURL, latency, err := ai.GenerateImage(ctx, prompt, 60*time.Second)
			if err != nil {
				return nil, fmt.Errorf("image generation failed: %w", err)
			}
			log.Info().Dur("latency", latency).Msg("generated image via Workers AI")

			// Send the generated image directly to the caller's chat.
			if tc.Bot != nil && tc.CallerJID != "" {
				if chat, err := wtypes.ParseJID(tc.CallerJID); err == nil {
					if err := tc.Bot.sendImage(chat, dataURL, "Generated image: "+prompt); err != nil {
						log.Warn().Err(err).Msg("failed to send generated image")
						return map[string]interface{}{
							"ok":     false,
							"prompt": prompt,
							"note":   "Image was generated but sending it to WhatsApp failed: " + err.Error(),
						}, nil
					}
				} else {
					log.Warn().Str("caller_jid", tc.CallerJID).Msg("bad caller JID for image send")
				}
			}

			return map[string]interface{}{
				"ok":         true,
				"prompt":     prompt,
				"note":       "Generated and sent an image to the chat.",
				"latency_ms": latency.Milliseconds(),
			}, nil
		},
	})

	// Seed skill for the MCP-style boundary: auto-fetch skills via the model
	// at call time instead of hardcoding each capability.
	LoadSkills(".")

	// External MCP servers: connect configured servers and register their tools
	// (namespaced "<server>__<tool>") so the model can call them like builtins.
	if err := registerMCPTools(r); err != nil {
		log.Warn().Err(err).Msg("MCP registration failed; continuing without external tools")
	}

	// Keep the registry on the Bot so the tool loop can reach it (SpecsForTier /
	// Execute). Without this, b.tools stays nil and every tool call panics.
	b.tools = r
}

// mcpClients holds live MCP clients by server name so tool handlers can call them.
var mcpClients sync.Map

// mcpConfigPath returns the MCP servers config path (MCP_CONFIG env, default mcp.json).
func mcpConfigPath() string {
	if p := os.Getenv("MCP_CONFIG"); p != "" {
		return p
	}
	return "mcp.json"
}

// registerMCPTools connects configured MCP servers and registers their tools into r.
// A missing/unreadable config is not an error (no external tools configured).
func registerMCPTools(r *ToolRegistry) error {
	path := mcpConfigPath()
	servers, err := mcpclient.LoadServers(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // no MCP config: fine, builtins only
		}
		return err
	}
	for _, s := range servers {
		// Give stdio/npx servers a generous connect budget: a cold npx download or
		// first-run node boot can exceed a short timeout, which would wrongly skip
		// a healthy server.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		c, err := mcpclient.Connect(ctx, s)
		cancel()
		if err != nil {
			log.Warn().Err(err).Str("server", s.Name).Msg("mcp: connect failed; skipping server")
			continue
		}
		mcpClients.Store(s.Name, c)
		specs, err := c.Tools(context.Background())
		if err != nil {
			log.Warn().Err(err).Str("server", s.Name).Msg("mcp: list tools failed; skipping server")
			continue
		}
		for _, spec := range specs {
			spec := spec // capture
			r.MustRegister(Tool{
				Name:        spec.Name,
				Description: spec.Description,
				Parameters:  spec.Parameters,
				// Default to owner-only for external side-effecting tools; narrow per tool if needed.
				RequiredTier: TierOwner,
				Handler: func(ctx context.Context, tc ToolContext, args map[string]interface{}) (interface{}, error) {
					v, ok := mcpClients.Load(s.Name)
					if !ok {
						return nil, fmt.Errorf("mcp server %q not connected", s.Name)
					}
					c := v.(*mcpclient.Client)
					text, err := c.Call(ctx, spec.Name, args)
					if err != nil {
						return nil, err
					}
					return map[string]interface{}{"ok": true, "result": text}, nil
				},
			})
		}
		log.Info().Int("tools", len(specs)).Str("server", s.Name).Msg("mcp: registered tools")
	}
	return nil
}

// LoadSkills scans skills/, parses mcp.json per skill, and returns the merged
// list of tool specs the model may call. Skills whose enabled flag is false
// are skipped. Returns an error if a contract is malformed.
func LoadSkills(baseDir string) ([]ai.ToolSpec, error) {
	dir := filepath.Join(baseDir, "skills")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var specs []ai.ToolSpec
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		slug := e.Name()
		mcpPath := filepath.Join(dir, slug, "mcp.json")
		data, err := os.ReadFile(mcpPath)
		if err != nil {
			log.Debug().Err(err).Str("slug", slug).Msg("skip skill (no mcp.json)")
			continue
		}
		var c SkillContract
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, fmt.Errorf("skills/%s: invalid mcp.json: %w", slug, err)
		}
		if !c.Enabled {
			log.Debug().Str("slug", slug).Msg("skill disabled by enabled=false")
			continue
		}
		if c.Name == "" {
			return nil, fmt.Errorf("skills/%s: mcp.json missing \"name\"", slug)
		}
		if c.Tier == "" {
			c.Tier = "unknown"
		}
		if len(c.Tools) == 0 {
			log.Debug().Str("slug", slug).Msg("skill has no tools")
		}
		for _, t := range c.Tools {
			spec := ai.ToolSpec{
				Name:        t.Name,
				Description: c.Description + ". " + t.Description,
				Parameters:  t.Parameters.(map[string]interface{}),
			}
			specs = append(specs, spec)
		}
		if len(c.Resources) > 0 {
			for _, r := range c.Resources {
				log.Debug().Str("slug", slug).Str("uri", r.URI).Msg("skill resource")
			}
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, nil
}
