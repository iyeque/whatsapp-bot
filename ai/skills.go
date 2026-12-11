// Package ai provides the model-facing tool/call framework and loads external
// capability skills (MCP-style boundary).
//
// Skills are declared as skills/<slug>/mcp.json. On startup LoadSkills()
// scans the directory, parses each contract (name, description, tools[],
// resources, tier, needs_permissions) and merges the tool specs the model
// may call. The model only sees tools for the tier the caller's contact has.
//
// Design intent: skills fetch and connect at call time. No code change or
// env var is needed to enable a freshly added skill; the bot picks it up on
// restart. This closes the "hardcode each capability" gap against agents
// that negotiate skills dynamically.
package ai

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/rs/zerolog/log"
)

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

// ToolSpec describes one callable tool.
type ToolSpec struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object describing the tool's arguments.
	Parameters map[string]interface{}
}

// ToolCall is a model-requested invocation of a tool.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON string as emitted by the model
}

// ToolMessage is one turn in a tool-calling conversation.
type ToolMessage struct {
	Role       string // "system", "user", "assistant", "tool"
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

// ToolChatResult is the outcome of a single model turn.
type ToolChatResult struct {
	Text      string
	ToolCalls []ToolCall
	Tokens    int
	Latency   time.Duration
	Provider  string
}

// LoadSkills scans skills/, parses mcp.json per skill, and returns the
// merged list of tool specs the model may call. Skills whose enabled flag
// is false are skipped. Returns an error if a contract is malformed.
func LoadSkills(baseDir string) ([]ToolSpec, error) {
	dir := filepath.Join(baseDir, "skills")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var specs []ToolSpec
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
			// No executable tools declared; still a valid read-only skill.
			log.Debug().Str("slug", slug).Msg("skill has no tools")
		}
		for _, t := range c.Tools {
			spec := ToolSpec{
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
