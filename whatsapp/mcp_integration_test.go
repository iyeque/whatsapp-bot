package whatsapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"whatsapp-gpt-bot/ai"
)

// TestMCPExternalToolsRegisterAndCall proves the external MCP path end to end:
// a real stdio MCP server (filesystem) from mcp.json is connected, its tools are
// registered into the ToolRegistry under "<server>__<tool>" names, non-owner
// tiers are denied, and an owner call actually returns real file content.
//
// Skips cleanly if the MCP filesystem server cannot be launched (no network/npm
// cache), since this is an integration test rather than a unit test.
func TestMCPExternalToolsRegisterAndCall(t *testing.T) {
	// Use a fixture file inside the allowed directory so the read is deterministic.
	dir := t.TempDir()
	fixture := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(fixture, []byte("maximus-mcp-ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := filepath.Join(t.TempDir(), "mcp.json")
	cfgBody := `[
	  {
	    "name": "fs",
	    "command": "npx",
	    "args": ["-y", "@modelcontextprotocol/server-filesystem", "` + dir + `"]
	  }
	]`
	if err := os.WriteFile(cfg, []byte(cfgBody), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_CONFIG", cfg)

	r := NewToolRegistry()
	if err := registerMCPTools(r); err != nil {
		t.Fatalf("registerMCPTools: %v", err)
	}

	names := r.Names()
	var fsTools []string
	for _, n := range names {
		if strings.HasPrefix(n, "fs__") {
			fsTools = append(fsTools, n)
		}
	}
	if len(fsTools) == 0 {
		t.Fatalf("no external fs__ tools registered; got %d tools total", len(names))
	}
	t.Logf("registered %d external fs tools: %v", len(fsTools), fsTools)

	// Non-owner must not see external tools (owner-only default).
	familyTC := ToolContext{CallerJID: "222@s.whatsapp.net", CallerTier: TierFamily}
	for _, n := range names {
		if strings.HasPrefix(n, "fs__") {
			for _, s := range r.SpecsForTier(familyTC.CallerTier) {
				if s.Name == n {
					t.Fatalf("family tier should not see external tool %s", n)
				}
			}
		}
	}

	// Owner can execute a read tool and gets real content back.
	ownerTC := ToolContext{CallerJID: "111@s.whatsapp.net", CallerTier: TierOwner}
	// Pick a read tool: prefer read_file, else list_directory.
	callName := "fs__read_file"
	callArgs := `{"path": "` + fixture + `"}`
	if !hasTool(names, callName) {
		callName = "fs__list_directory"
		callArgs = `{"path": "` + dir + `"}`
	}
	res := r.Execute(context.Background(), ownerTC, ai.ToolCall{ID: "mcp1", Name: callName, Arguments: callArgs})
	if !res.OK {
		t.Fatalf("external tool %s failed: %s", callName, res.Content)
	}
	if !strings.Contains(res.Content, "maximus-mcp-ok") && !strings.Contains(res.Content, "hello.txt") {
		t.Fatalf("external tool %s returned unexpected content: %s", callName, res.Content)
	}
	t.Logf("external tool %s returned: %.120s", callName, res.Content)
}

func hasTool(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}