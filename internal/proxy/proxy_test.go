package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Nagato-Yuzuru/sublinear/internal/proxy"
)

const echoSchema = `{"type":"object","properties":{"body":{"type":"string"}},"required":["body"]}`

// connect serves srv in memory and returns a client session attached to it.
func connect(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() }) //nolint:errcheck // teardown; the session is discarded
	return cs
}

// echoUpstream serves tools that return their arguments as text.
func echoUpstream(names ...string) *mcp.Server {
	upstream := mcp.NewServer(&mcp.Implementation{Name: "upstream", Version: "0"}, nil)
	for _, name := range names {
		upstream.AddTool(
			&mcp.Tool{Name: name, Description: "echoes its arguments", InputSchema: json.RawMessage(echoSchema)},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{
					Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}},
				}, nil
			},
		)
	}
	return upstream
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	listed, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, len(listed.Tools))
	for i, tool := range listed.Tools {
		names[i] = tool.Name
	}
	slices.Sort(names)
	return names
}

func TestReloadForwardsToolsAndCalls(t *testing.T) {
	t.Parallel()

	upstream := echoUpstream("echo")
	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	p := proxy.New(local, func(context.Context) (proxy.Upstream, error) {
		//nolint:contextcheck // the fake upstream lives for the test, not for one connect call
		return proxy.Upstream{Session: connect(t, upstream)}, nil
	}, proxy.Options{})
	if err := p.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	harness := connect(t, local)

	listed, err := harness.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(listed.Tools) != 1 || listed.Tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, want exactly echo", listed.Tools)
	}
	gotSchema, err := json.Marshal(listed.Tools[0].InputSchema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	if !jsonEqual(t, gotSchema, []byte(echoSchema)) {
		t.Errorf("schema = %s, want %s", gotSchema, echoSchema)
	}

	res, err := harness.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "echo", Arguments: map[string]any{"body": "hi"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := texts(t, res); len(got) != 1 || !jsonEqual(t, []byte(got[0]), []byte(`{"body":"hi"}`)) {
		t.Errorf("upstream received %q, want the arguments unchanged", got)
	}
}

func TestReloadLogsEachAttemptOnce(t *testing.T) {
	t.Parallel()

	errToken := errors.New("token expired")
	fail := true
	var log bytes.Buffer
	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	p := proxy.New(local, func(context.Context) (proxy.Upstream, error) {
		if fail {
			return proxy.Upstream{}, errToken
		}
		//nolint:contextcheck // the fake upstream lives for the test, not for one connect call
		return proxy.Upstream{Session: connect(t, echoUpstream("echo")), Endpoint: "https://linear.test/mcp", Identity: "Claude Agent"}, nil
	}, proxy.Options{Logger: slog.New(slog.NewTextHandler(&log, nil))})

	_ = p.Reload(t.Context()) //nolint:errcheck // the failure is what is being logged
	fail = false
	harness := connect(t, local)
	// A reconnection the agent triggers is logged like any other.
	if _, err := harness.CallTool(t.Context(), &mcp.CallToolParams{Name: proxy.UnavailableTool}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("log has %d events, want one per attempt:\n%s", len(lines), log.String())
	}
	if !strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], "token expired") {
		t.Errorf("failed attempt logged as %q", lines[0])
	}
	for _, want := range []string{"level=INFO", "upstream=https://linear.test/mcp", `identity="Claude Agent"`, "tools=1"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("successful attempt logged as %q, want it to contain %q", lines[1], want)
		}
	}
}

func TestUpstreamTransportAuthenticatesEachRequest(t *testing.T) {
	t.Parallel()

	got := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Authorization")
		if r.Header.Get("Authorization") == "Bearer expired" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	current := "first"
	client := proxy.UpstreamTransport(srv.URL, func() (string, error) { return current, nil }).HTTPClient
	do := func() error {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, http.NoBody)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}

	if err := do(); err != nil {
		t.Fatalf("do: %v", err)
	}
	if h := <-got; h != "Bearer first" {
		t.Errorf("Authorization = %q, want %q", h, "Bearer first")
	}

	// The token is asked for again on the next request, and a rejection is typed.
	current = "expired"
	if err := do(); !errors.Is(err, proxy.ErrUnauthorized) {
		t.Errorf("do with a rejected token = %v, want ErrUnauthorized", err)
	}
	if h := <-got; h != "Bearer expired" {
		t.Errorf("Authorization = %q, want %q", h, "Bearer expired")
	}
}

func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	ja, _ := json.Marshal(x) //nolint:errcheck // re-marshalling a value that just unmarshalled
	jb, _ := json.Marshal(y) //nolint:errcheck // re-marshalling a value that just unmarshalled
	return string(ja) == string(jb)
}

func TestReloadAppliesExposeAndIntercept(t *testing.T) {
	t.Parallel()

	upstream := echoUpstream("save_comment", "delete_comment")
	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	p := proxy.New(local, func(context.Context) (proxy.Upstream, error) {
		//nolint:contextcheck // the fake upstream lives for the test, not for one connect call
		session := connect(t, upstream)
		return proxy.Upstream{
			Session: session,
			Expose:  func(tool string) bool { return tool != "delete_comment" },
		}, nil
	}, proxy.Options{
		// The interceptor reads from the upstream it is handed, as a guard does.
		Intercept: func(ctx context.Context, up proxy.Caller, _ string, args []byte) (proxy.Verdict, error) {
			if string(args) == `{"body":"no"}` {
				return proxy.Reject{Reason: "not allowed"}, nil
			}
			looked, err := up.CallTool(ctx, &mcp.CallToolParams{Name: "save_comment", Arguments: map[string]any{"body": "lookup"}})
			if err != nil || len(looked.Content) != 1 {
				return nil, errors.New("lookup through the upstream failed")
			}
			return proxy.Forward{Args: []byte(`{"body":"rewritten"}`), Note: "a note"}, nil
		},
	})
	if err := p.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	harness := connect(t, local)

	if got := toolNames(t, harness); !slices.Equal(got, []string{"save_comment"}) {
		t.Fatalf("tools = %v, want only save_comment", got)
	}

	res, err := harness.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "save_comment", Arguments: map[string]any{"body": "hi"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := texts(t, res); len(got) != 2 || !jsonEqual(t, []byte(got[0]), []byte(`{"body":"rewritten"}`)) || got[1] != "a note" {
		t.Errorf("content = %q, want the rewritten arguments then the note", got)
	}

	res, err = harness.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "save_comment", Arguments: map[string]any{"body": "no"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := texts(t, res); !res.IsError || len(got) != 1 || got[0] != "not allowed" {
		t.Errorf("rejected call = %q (IsError %v), want the rejection as a tool error", got, res.IsError)
	}
}

func TestReloadReportsUnreviewedTools(t *testing.T) {
	t.Parallel()

	upstream := echoUpstream("save_comment", "brand_new")
	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	var log bytes.Buffer
	p := proxy.New(local, func(context.Context) (proxy.Upstream, error) {
		//nolint:contextcheck // the fake upstream lives for the test, not for one connect call
		return proxy.Upstream{
			Session:  connect(t, upstream),
			Expose:   func(tool string) bool { return tool == "save_comment" },
			Reviewed: func(tool string) bool { return tool == "save_comment" },
		}, nil
	}, proxy.Options{Review: "sublinear tools --app claude", Logger: slog.New(slog.NewTextHandler(&log, nil))})
	if err := p.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	harness := connect(t, local)

	if got := toolNames(t, harness); !slices.Equal(got, []string{"save_comment"}) {
		t.Fatalf("tools = %v, want the unreviewed tool hidden", got)
	}
	if !strings.Contains(log.String(), "unreviewed") || !strings.Contains(log.String(), "brand_new") {
		t.Errorf("log = %q, want a warning naming brand_new", log.String())
	}

	call := func() []string {
		res, err := harness.CallTool(t.Context(), &mcp.CallToolParams{Name: "save_comment", Arguments: map[string]any{"body": "hi"}})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		return texts(t, res)
	}
	if got := call(); len(got) != 2 || !strings.Contains(got[1], "brand_new") || !strings.Contains(got[1], "sublinear tools --app claude") {
		t.Errorf("first call = %q, want the result then a notice naming the tool and the review command", got)
	}
	if got := call(); len(got) != 1 {
		t.Errorf("second call = %q, want the notice only once per connection", got)
	}
}

func TestReloadFollowsTheUpstream(t *testing.T) {
	t.Parallel()

	errToken := errors.New("token expired")
	// Each Reload takes the next step: fail, connect, connect with fewer tools, fail, fail.
	steps := []func() (proxy.Upstream, error){
		func() (proxy.Upstream, error) { return proxy.Upstream{}, errToken },
		func() (proxy.Upstream, error) {
			return proxy.Upstream{Session: connect(t, echoUpstream("get_issue", "save_issue"))}, nil
		},
		func() (proxy.Upstream, error) {
			return proxy.Upstream{
				Session: connect(t, echoUpstream("get_issue", "save_issue")),
				Expose:  func(tool string) bool { return tool != "save_issue" },
			}, nil
		},
		func() (proxy.Upstream, error) { return proxy.Upstream{}, errToken },
		func() (proxy.Upstream, error) { return proxy.Upstream{}, errToken }, // the final retry
	}
	next := 0
	local := mcp.NewServer(&mcp.Implementation{Name: "sublinear", Version: "0"}, nil)
	p := proxy.New(local, func(context.Context) (proxy.Upstream, error) {
		step := steps[next]
		next++
		return step()
	}, proxy.Options{})

	if err := p.Reload(t.Context()); !errors.Is(err, errToken) {
		t.Fatalf("first Reload = %v, want the connect error", err)
	}
	harness := connect(t, local)
	if got := toolNames(t, harness); !slices.Equal(got, []string{proxy.UnavailableTool}) {
		t.Fatalf("tools while unavailable = %v", got)
	}

	// Calling the tool retries, and a successful retry restores the tools.
	res, err := harness.CallTool(t.Context(), &mcp.CallToolParams{Name: proxy.UnavailableTool})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("retry reported %q, want success", texts(t, res))
	}
	if got := toolNames(t, harness); !slices.Equal(got, []string{"get_issue", "save_issue"}) {
		t.Fatalf("tools after reconnect = %v", got)
	}

	if err := p.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := toolNames(t, harness); !slices.Equal(got, []string{"get_issue"}) {
		t.Fatalf("tools after a denial was added = %v", got)
	}

	if err := p.Reload(t.Context()); !errors.Is(err, errToken) {
		t.Fatalf("last Reload = %v, want the connect error", err)
	}
	if got := toolNames(t, harness); !slices.Equal(got, []string{proxy.UnavailableTool}) {
		t.Fatalf("tools after losing the upstream = %v", got)
	}
	res, err = harness.CallTool(t.Context(), &mcp.CallToolParams{Name: proxy.UnavailableTool})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := texts(t, res); !res.IsError || len(got) != 1 || !strings.Contains(got[0], "token expired") {
		t.Errorf("result = %q (IsError %v), want an error naming the reason", got, res.IsError)
	}
}

func texts(t *testing.T, res *mcp.CallToolResult) []string {
	t.Helper()
	out := make([]string, len(res.Content))
	for i, c := range res.Content {
		text, ok := c.(*mcp.TextContent)
		if !ok {
			t.Fatalf("content[%d] is %T, want text", i, c)
		}
		out[i] = text.Text
	}
	return out
}
