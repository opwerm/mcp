// Package mcptest calls the tools of an MCP server from a test, the way a
// client does.
package mcptest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Client is a connected test client.
type Client struct {
	t       *testing.T
	session *mcp.ClientSession
}

// Connect opens a client on a streamable HTTP endpoint.
func Connect(t *testing.T, endpoint string) *Client {
	t.Helper()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &Client{t: t, session: s}
}

// ConnectServer opens a client on s, in memory.
func ConnectServer(t *testing.T, s *mcp.Server) *Client {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("connect server: %v", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &Client{t: t, session: cs}
}

// SurvivesRestart checks that a client which connected before a restart is
// still served after it: the server holds no session. newHandler is called
// once per "process", and path is the MCP endpoint on it.
func SurvivesRestart(t *testing.T, path string, newHandler func() http.Handler) {
	t.Helper()
	var current atomic.Value
	current.Store(newHandler())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current.Load().(http.Handler).ServeHTTP(w, r)
	}))
	// Registered before the client's cleanup, so it runs after it.
	t.Cleanup(srv.Close)
	c := Connect(t, srv.URL+path)
	c.Tools()
	current.Store(newHandler())
	c.Tools()
}

// Tools returns the tools by name.
func (c *Client) Tools() map[string]*mcp.Tool {
	c.t.Helper()
	out := map[string]*mcp.Tool{}
	for tl, err := range c.session.Tools(c.t.Context(), nil) {
		if err != nil {
			c.t.Fatalf("list tools: %v", err)
		}
		out[tl.Name] = tl
	}
	return out
}

// Raw calls a tool and returns the result as it came.
func (c *Client) Raw(name string, args any) *mcp.CallToolResult {
	c.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	r, err := c.session.CallTool(c.t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.t.Fatalf("call %s: %v", name, err)
	}
	return r
}

// Call calls a tool that must succeed, decodes its structured result into out
// (unless nil) and returns the whole result as JSON text.
func (c *Client) Call(name string, args, out any) string {
	c.t.Helper()
	r := c.Raw(name, args)
	if r.IsError {
		c.t.Fatalf("call %s: tool error: %s", name, Text(r))
	}
	b, err := json.Marshal(r.StructuredContent)
	if err != nil {
		c.t.Fatalf("call %s: %v", name, err)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("call %s: decode %s: %v", name, b, err)
		}
	}
	return string(b)
}

// CallError calls a tool that must fail and returns its message.
func (c *Client) CallError(name string, args any) string {
	c.t.Helper()
	r := c.Raw(name, args)
	if !r.IsError {
		c.t.Fatalf("call %s: succeeded, want a tool error: %s", name, Text(r))
	}
	return Text(r)
}

// Text joins the text parts of a result.
func Text(r *mcp.CallToolResult) string {
	var parts []string
	for _, p := range r.Content {
		if tc, ok := p.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}
