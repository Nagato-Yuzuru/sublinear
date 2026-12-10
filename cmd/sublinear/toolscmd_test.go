package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Nagato-Yuzuru/sublinear/internal/proxy"
)

func TestListTools(t *testing.T) {
	t.Parallel()

	srv := mcp.NewServer(&mcp.Implementation{Name: "linear", Version: "0"}, nil)
	for _, tool := range []*mcp.Tool{
		{Name: "get_issue", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		{Name: "delete_comment"},
		{Name: "brand_new", Description: "Does new things.\nAt length."},
	} {
		tool.InputSchema = json.RawMessage(`{"type":"object"}`)
		srv.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	}
	src := sourceIn(t, "tok", "")
	connect := func(ctx context.Context) (proxy.Upstream, error) {
		up, err := connector(src, func(ctx context.Context, _ string, _ func() (string, error)) (*mcp.ClientSession, error) {
			return session(ctx, t, fakeLinear(appIdentity)), nil
		})(ctx)
		if err != nil {
			return up, err
		}
		up.Session = session(ctx, t, srv) // list the tools above, with the configured rules
		return up, nil
	}

	var out bytes.Buffer
	if err := listTools(t.Context(), connect, &out); err != nil {
		t.Fatalf("listTools: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	want := [][]string{
		{"DECISION", "TOOL", "READ-ONLY", "DESCRIPTION"},
		{"unreviewed", "brand_new", "false", "Does", "new", "things."},
		{"exposed", "get_issue", "true"},
		{"hidden", "delete_comment", "false"},
	}
	if len(lines) != len(want) {
		t.Fatalf("listing = %q, want %d lines", out.String(), len(want))
	}
	for i, fields := range want {
		if got := strings.Fields(lines[i]); strings.Join(got, " ") != strings.Join(fields, " ") {
			t.Errorf("line %d = %q, want %q", i, got, fields)
		}
	}
}
