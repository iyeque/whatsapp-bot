// Package mcpclient connects to external MCP servers (stdio or streamable HTTP),
// lists their tools, and converts them into the bot's ai.ToolSpec so the normal
// tool loop can call them (namespaced as "<server>__<tool>").
package mcpclient

import (
	"context"
	"encoding/json"
	"os"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"whatsapp-gpt-bot/ai"
)

// Server configures one MCP backend: either a stdio command or an HTTP URL.
type Server struct {
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`  // stdio: executable
	Args    []string          `json:"args,omitempty"`     // stdio: args
	Env     map[string]string `json:"env,omitempty"`      // stdio: env
	URL     string            `json:"url,omitempty"`      // streamable HTTP: base url
	Headers map[string]string `json:"headers,omitempty"`  // HTTP: auth headers
}

// Client wraps a connected MCP server and exposes its tools as ai.ToolSpec plus a
// Call function that executes them by namespaced name.
type Client struct {
	name string
	mcp  *client.Client
}

// Connect connects to a configured server (stdio or HTTP) and initializes it.
func Connect(ctx context.Context, s Server) (*Client, error) {
	var c *client.Client
	var err error
	switch {
	case s.URL != "":
		c, err = client.NewStreamableHttpClient(s.URL)
	case s.Command != "":
		env := make([]string, 0, len(s.Env))
		for k, v := range s.Env {
			env = append(env, k+"="+v)
		}
		c, err = client.NewStdioMCPClient(s.Command, env, s.Args...)
	default:
		return nil, fmt.Errorf("mcp server %q: need command (stdio) or url (http)", s.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("mcp %q connect: %w", s.Name, err)
	}
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = "2024-11-05"
	initReq.Params.ClientInfo = mcp.Implementation{Name: "maximus", Version: "1.0.0"}
	if _, err := c.Initialize(ctx, initReq); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp %q initialize: %w", s.Name, err)
	}
	return &Client{name: s.Name, mcp: c}, nil
}

// Close closes the underlying MCP connection.
func (c *Client) Close() error { return c.mcp.Close() }

// Tools returns the server's tools as namespaced ai.ToolSpecs.
func (c *Client) Tools(ctx context.Context) ([]ai.ToolSpec, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := c.mcp.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, err
	}
	out := make([]ai.ToolSpec, 0, len(list.Tools))
	for _, t := range list.Tools {
		spec, err := toolSpec(c.name, t)
		if err != nil {
			continue // skip malformed tools rather than break the loop
		}
		out = append(out, spec)
	}
	return out, nil
}

// Call invokes a namespaced tool ("<server>__<tool>") with args and returns text.
func (c *Client) Call(ctx context.Context, namespaced string, args map[string]interface{}) (string, error) {
	server, tool, ok := splitNamespaced(namespaced)
	if !ok || server != c.name {
		return "", fmt.Errorf("mcp: tool %q not from server %q", namespaced, c.name)
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := c.mcp.CallTool(ctx, req)
	if err != nil {
		return "", err
	}
	if res.IsError {
		return "", fmt.Errorf("mcp %s:%s returned error: %s", c.name, tool, contentText(res.Content))
	}
	return contentText(res.Content), nil
}

func splitNamespaced(n string) (server, tool string, ok bool) {
	i := strings.Index(n, "__")
	if i <= 0 {
		return "", "", false
	}
	server, tool = n[:i], n[i+2:]
	if server == "" || tool == "" {
		return "", "", false
	}
	return server, tool, true
}

// toolSpec converts one mcp.Tool into a namespaced ai.ToolSpec.
func toolSpec(server string, t mcp.Tool) (ai.ToolSpec, error) {
	schema := t.InputSchema
	props := schema.Properties
	if props == nil {
		props = map[string]any{}
	}
	params := map[string]interface{}{"type": "object", "properties": props}
	if len(schema.Required) > 0 {
		req := make([]interface{}, 0, len(schema.Required))
		for _, r := range schema.Required {
			req = append(req, r)
		}
		params["required"] = req
	}
	return ai.ToolSpec{
		Name:        server + "__" + t.Name,
		Description: t.Description,
		Parameters:  params,
	}, nil
}

// contentText flattens MCP content into a single string (text parts joined).
func contentText(content []mcp.Content) string {
	parts := make([]string, 0, len(content))
	for _, c := range content {
		switch v := c.(type) {
		case mcp.TextContent:
			parts = append(parts, v.Text)
		case mcp.ImageContent:
			parts = append(parts, "[image data omitted]")
		case mcp.AudioContent:
			parts = append(parts, "[audio data omitted]")
		default:
			if b, err := json.Marshal(c); err == nil {
				parts = append(parts, string(b))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// LoadServers reads a JSON array of Server configs from a file path.
func LoadServers(path string) ([]Server, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var servers []Server
	if err := json.Unmarshal(b, &servers); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return servers, nil
}
