package mcptest_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opwerm/mcp/mcptest"
)

type in struct {
	Name string `json:"name,omitempty"`
}

type out struct {
	Hello string `json:"hello"`
}

func TestClientInMemory(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "s", Version: "0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "hello", Description: "d"},
		func(_ context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, out, error) {
			if a.Name == "no" {
				return nil, out{}, errors.New("refused")
			}
			return nil, out{"hi " + a.Name}, nil
		})
	c := mcptest.ConnectServer(t, s)
	if c.Tools()["hello"] == nil {
		t.Fatal("no tool")
	}
	var o out
	if raw := c.Call("hello", in{"a"}, &o); o.Hello != "hi a" || !strings.Contains(raw, `"hi a"`) {
		t.Fatalf("%+v %s", o, raw)
	}
	c.Call("hello", nil, nil)
	if got := c.CallError("hello", in{"no"}); got != "refused" {
		t.Fatalf("error text %q", got)
	}
}
