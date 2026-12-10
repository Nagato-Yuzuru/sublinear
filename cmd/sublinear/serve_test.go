package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
	"github.com/Nagato-Yuzuru/sublinear/internal/proxy"
	"github.com/Nagato-Yuzuru/sublinear/internal/token"
)

// fakeLinear is an in-memory MCP server standing in for Linear's. Its tools
// return canned text; save_comment echoes its arguments.
func fakeLinear(whoami string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "linear", Version: "0"}, nil)
	schema := json.RawMessage(`{"type":"object"}`)
	add := func(name string, reply func(*mcp.CallToolRequest) string) {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: schema},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: reply(req)}}}, nil
			})
	}
	add("whoami", func(*mcp.CallToolRequest) string { return whoami })
	add("delete_comment", func(*mcp.CallToolRequest) string { return "{}" })
	add("save_comment", func(req *mcp.CallToolRequest) string { return string(req.Params.Arguments) })
	return srv
}

// session connects a client to srv in memory.
func session(ctx context.Context, t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, serverSide, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() }) //nolint:errcheck // teardown; the session is discarded
	return cs
}

const (
	appIdentity    = `{"user":{"name":"Claude Agent","email":"6d37@oauthapp.linear.app"}}`
	personIdentity = `{"user":{"name":"Yuzuru","email":"person@example.com"}}`
)

func app(t *testing.T) config.AppName {
	t.Helper()
	name, err := config.ParseAppName("claude-code")
	if err != nil {
		t.Fatalf("ParseAppName: %v", err)
	}
	return name
}

// sourceIn returns a configuration source rooted in a new directory, with
// the token and config files written when their content is not empty.
func sourceIn(t *testing.T, token, configContent string) config.Source {
	t.Helper()
	dir := t.TempDir()
	src := config.Source{
		App:       app(t),
		File:      filepath.Join(dir, "config.toml"),
		Overrides: config.Overrides{TokenFile: filepath.Join(dir, "token"), Upstream: "https://linear.test/mcp"},
	}
	for file, content := range map[string]string{src.File: configContent, src.Overrides.TokenFile: token} {
		if content == "" {
			continue
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", file, err)
		}
	}
	return src
}

func TestConnector(t *testing.T) {
	t.Parallel()

	src := sourceIn(t, "tok", "")
	var dialed, sent string
	dial := func(ctx context.Context, endpoint string, token func() (string, error)) (*mcp.ClientSession, error) {
		dialed = endpoint
		sent, _ = token() //nolint:errcheck // an unreadable token shows up as the wrong value below
		return session(ctx, t, fakeLinear(appIdentity)), nil
	}

	up, err := connector(src, dial)(t.Context())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if dialed != "https://linear.test/mcp" || sent != "tok" {
		t.Errorf("dialed %q with token %q, want the configured upstream and the stored token", dialed, sent)
	}
	if up.Expose("delete_comment") || !up.Expose("save_comment") {
		t.Error("Expose does not apply the configured tool rules")
	}
	if !up.Reviewed("delete_comment") || up.Reviewed("brand_new") {
		t.Error("Reviewed does not apply the catalog")
	}
	if up.Endpoint != "https://linear.test/mcp" || up.Identity != "Claude Agent" {
		t.Errorf("connection described as %q acting as %q, want the upstream and the app's name", up.Endpoint, up.Identity)
	}
}

func TestConnectorRefuses(t *testing.T) {
	t.Parallel()

	errRefused := errors.New("connection refused")
	tests := []struct {
		name     string
		token    string // token file content; empty means no file
		config   string // config file content; empty means no file
		whoami   string
		dialErr  error
		wantErr  error
		wantHint bool // the error names the renew command
	}{
		{name: "a person's identity", token: "tok", whoami: personIdentity, wantErr: errNotApp},
		{name: "a missing token, naming the fix", whoami: appIdentity, wantErr: token.ErrAbsent, wantHint: true},
		{name: "an invalid config", token: "tok", config: "[tools]\ndenny = []\n", whoami: appIdentity, wantErr: config.ErrInvalid},
		{name: "a failed dial", token: "tok", whoami: appIdentity, dialErr: errRefused, wantErr: proxy.ErrUpstream},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dial := func(ctx context.Context, _ string, _ func() (string, error)) (*mcp.ClientSession, error) {
				if tc.dialErr != nil {
					return nil, tc.dialErr
				}
				return session(ctx, t, fakeLinear(tc.whoami)), nil
			}
			_, err := connector(sourceIn(t, tc.token, tc.config), dial)(t.Context())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("connect = %v, want %v", err, tc.wantErr)
			}
			if hinted := strings.Contains(err.Error(), "sublinear token refresh --app claude-code"); hinted != tc.wantHint {
				t.Errorf("error %q: names the renew command = %v, want %v", err, hinted, tc.wantHint)
			}
		})
	}
}

// TestProxyEndToEnd wires the real connector, proxy, and guard around a fake
// Linear and drives them as a harness would.
func TestProxyEndToEnd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("tok"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	src := config.Source{App: app(t), File: filepath.Join(dir, "absent.toml"), Overrides: config.Overrides{TokenFile: tokenFile}}
	dial := func(ctx context.Context, _ string, _ func() (string, error)) (*mcp.ClientSession, error) {
		return session(ctx, t, fakeLinear(appIdentity)), nil
	}
	origin := func(context.Context) guard.Origin { return guard.Origin{Host: "mac", Repo: "oxc", Branch: "main"} }

	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	p := proxy.New(local, connector(src, dial), proxy.Options{Intercept: intercept(origin)})
	t.Cleanup(p.Close)
	if err := p.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	harness := session(t.Context(), t, local)

	listed, err := harness.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"save_comment", "whoami"}) {
		t.Errorf("tools = %v, want the upstream's without delete_comment", names)
	}

	res, err := harness.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "save_comment", Arguments: map[string]any{"issueId": "YUZ-1", "body": "done"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	var sent struct {
		Body string `json:"body"`
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", res.Content[0])
	}
	if err := json.Unmarshal([]byte(text.Text), &sent); err != nil {
		t.Fatalf("decode %q: %v", text.Text, err)
	}
	if want := "done\n\n---\n*mac · oxc@main*"; sent.Body != want {
		t.Errorf("Linear received body %q, want %q", sent.Body, want)
	}
}
