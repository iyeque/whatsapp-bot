package mcpclient

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// newTestServer builds an in-process MCP server exposing "greet" and "add".
func newTestServer() *server.MCPServer {
	s := server.NewMCPServer("test", "1.0.0")
	s.AddTool(mcp.NewTool("greet",
		mcp.WithDescription("Greet a name"),
		mcp.WithString("name", mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, _ := req.Params.Arguments.(map[string]any)["name"].(string)
		return mcp.NewToolResultText("hello "+name), nil
	})
	s.AddTool(mcp.NewTool("add",
		mcp.WithDescription("Add two integers"),
		mcp.WithNumber("a", mcp.Required()),
		mcp.WithNumber("b", mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, _ := req.Params.Arguments.(map[string]any)
		_ = args
		return mcp.NewToolResultText("sum"), nil
	})
	return s
}

// newTestClient wires an in-process client to the test server and initializes it.
func newTestClient(t *testing.T) *Client {
	t.Helper()
	c, err := client.NewInProcessClient(newTestServer())
	if err != nil {
		t.Fatalf("in-process client: %v", err)
	}
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = "2024-11-05"
	init.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "1.0.0"}
	if _, err := c.Initialize(context.Background(), init); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return &Client{name: "test", mcp: c}
}

func TestToolsAndCall(t *testing.T) {
	c := newTestClient(t)
	defer c.Close()

	specs, err := c.Tools(context.Background())
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	names := map[string]bool{}
	for _, s := range specs {
		names[s.Name] = true
	}
	if !names["test__greet"] {
		t.Errorf("expected test__greet in %v", names)
	}
	if !names["test__add"] {
		t.Errorf("expected test__add in %v", names)
	}
	// greet spec should require "name"
	for _, s := range specs {
		if s.Name == "test__greet" {
			req, ok := s.Parameters["required"].([]interface{})
			if !ok || len(req) == 0 {
				t.Errorf("greet should require name, got params=%v", s.Parameters)
			}
		}
	}

	out, err := c.Call(context.Background(), "test__greet", map[string]any{"name": "Wilma"})
	if err != nil {
		t.Fatalf("call greet: %v", err)
	}
	if out != "hello Wilma" {
		t.Errorf("greet = %q, want %q", out, "hello Wilma")
	}
	// wrong server should error
	if _, err := c.Call(context.Background(), "other__greet", map[string]any{"name": "x"}); err == nil {
		t.Error("calling another server's tool should error")
	}
}

func TestSplitNamespaced(t *testing.T) {
	if s, tool, ok := splitNamespaced("srv__tool"); !ok || s != "srv" || tool != "tool" {
		t.Errorf("split(srv__tool) = %q,%q,%v want srv,tool,true", s, tool, ok)
	}
	if s, tool, ok := splitNamespaced("a__b__c"); !ok || s != "a" || tool != "b__c" {
		t.Errorf("split(a__b__c) = %q,%q,%v want a,b__c,true", s, tool, ok)
	}
	for _, bad := range []string{"nohyphen", "__lead", "trail__", ""} {
		if _, _, ok := splitNamespaced(bad); ok {
			t.Errorf("split(%q) should fail", bad)
		}
	}
}

func TestLoadServersMissingFile(t *testing.T) {
	if _, err := LoadServers(filepath.Join(t.TempDir(), "nope.json")); !os.IsNotExist(err) {
		t.Errorf("expected not-exist, got %v", err)
	}
}

func TestLoadServersParse(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(p, []byte(`[{"name":"gmail","command":"npx","args":["-y","x"]},{"name":"cal","url":"https://e/mcp"}]`), 0644); err != nil {
		t.Fatal(err)
	}
	ss, err := LoadServers(p)
	if err != nil || len(ss) != 2 {
		t.Fatalf("load: %v %v", len(ss), err)
	}
	if ss[0].Name != "gmail" || ss[1].URL != "https://e/mcp" {
		t.Errorf("unexpected servers: %+v", ss)
	}
}
