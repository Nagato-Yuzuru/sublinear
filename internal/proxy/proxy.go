// Package proxy mirrors an upstream MCP server's tools onto a local server.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrUpstream marks a failure reported by, or while talking to, the upstream server.
var ErrUpstream = errors.New("upstream")

// upstreamTimeout bounds one HTTP exchange with the upstream, including a streamed tool result.
const upstreamTimeout = 2 * time.Minute

// ErrUnauthorized is returned when the upstream rejects the access token.
var ErrUnauthorized = errors.New("upstream rejected the access token")

// UpstreamTransport returns a Streamable HTTP transport that authenticates
// every request to endpoint with a bearer credential. token is asked for the
// credential on each request, so a renewed token is used without reconnecting.
func UpstreamTransport(endpoint string, token func() (string, error)) *mcp.StreamableClientTransport {
	return &mcp.StreamableClientTransport{
		Endpoint: endpoint,
		HTTPClient: &http.Client{
			Transport: bearer{token: token, base: http.DefaultTransport},
			Timeout:   upstreamTimeout,
		},
		// The proxy only issues requests; a standing stream would outlive the client timeout.
		DisableStandaloneSSE: true,
	}
}

type bearer struct {
	token func() (string, error)
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := b.token()
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	resp, err := b.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close() //nolint:errcheck // the response is discarded in favour of ErrUnauthorized
		return nil, ErrUnauthorized
	}
	return resp, nil
}

// ErrUnavailable is returned for calls made while there is no upstream connection.
var ErrUnavailable = errors.New("proxy unavailable")

// Verdict is an interceptor's decision about one call: [Forward] or [Reject].
//
//sumtype:decl
type Verdict interface{ isVerdict() }

// Forward lets the call through.
type Forward struct {
	// Args are the arguments to send upstream.
	Args []byte
	// Note, when set, is shown to the agent after the tool's result.
	Note string
}

// Reject stops the call. Reason is shown to the agent in place of a result.
type Reject struct {
	Reason string
}

func (Forward) isVerdict() {}
func (Reject) isVerdict()  {}

// Intercept vets one tool call before it is forwarded. It may read from the
// upstream through the given caller.
type Intercept func(ctx context.Context, upstream Caller, tool string, args []byte) (Verdict, error)

// Options adjusts a [Proxy]. The zero value forwards every call unchanged.
type Options struct {
	// Intercept, if set, vets each forwarded call.
	Intercept Intercept
	// Renew is the command that renews the access token. The agent is told
	// to pass it on to the person when the upstream rejects the token.
	Renew string
	// Review is the command that lists the upstream tools awaiting review.
	// The agent is told to pass it on to the person when there are any.
	Review string
	// Logger receives one event per connection attempt. Nil discards them.
	Logger *slog.Logger
}

// Upstream is a live upstream connection and the rule for what to offer from it.
type Upstream struct {
	Session *mcp.ClientSession
	// Endpoint and Identity describe the connection in the proxy's log: where
	// it leads and who it acts as.
	Endpoint string
	Identity string
	// Expose reports whether a tool is offered to the harness. Nil offers all.
	Expose func(tool string) bool
	// Reviewed reports whether someone has decided about a tool. The upstream
	// tools it does not know are reported in the log and to the agent. Nil
	// knows all.
	Reviewed func(tool string) bool
}

// Connect establishes the upstream connection from the current configuration
// and credentials.
type Connect func(ctx context.Context) (Upstream, error)

// Caller calls a tool. Both [mcp.ClientSession] and [Proxy] are Callers.
type Caller interface {
	CallTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

// UnavailableTool is the only tool the server offers while the proxy is
// unavailable.
const UnavailableTool = "sublinear_unavailable"

// Proxy keeps a local server's tools in step with an upstream connection that
// can be replaced while the server runs.
//
// It is always in one of three states — idle, connected, or unavailable —
// and the state alone decides which tools the server offers and where a call
// goes. [Proxy.Reload] and [Proxy.Close] are the only transitions.
type Proxy struct {
	srv     *mcp.Server
	connect Connect
	opts    Options

	reloading sync.Mutex // serialises transitions

	mu    sync.RWMutex // guards state
	state state
}

// state is what the proxy is currently doing for the harness.
type state interface {
	// offer registers the state's tools on the proxy's server.
	offer(p *Proxy)
	// names lists the tools the state registered.
	names() []string
	// call makes an upstream call on the state's connection.
	call(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error)
	// leave releases what the state holds.
	leave()
}

// idle is the state before the first Reload and after Close: nothing is
// offered and there is no connection.
type idle struct{}

func (idle) offer(*Proxy)    {}
func (idle) names() []string { return nil }
func (idle) leave()          {}
func (idle) call(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	return nil, ErrUnavailable
}

// connected offers the upstream's tools and forwards calls to it.
type connected struct {
	session *mcp.ClientSession
	tools   []*mcp.Tool
	// unreviewed names the upstream tools no one has decided about.
	unreviewed []string
	// told is set once the agent has been told about unreviewed.
	told *atomic.Bool
}

// notice returns, once per connection, what the agent is to tell the person
// about unreviewed tools. It is empty when there is nothing to tell.
func (c connected) notice(review string) string {
	if len(c.unreviewed) == 0 || !c.told.CompareAndSwap(false, true) {
		return ""
	}
	return fmt.Sprintf("sublinear: Linear offers tools that sublinear has not reviewed, so they are hidden: %s. "+
		"Tell the person; each needs a decision in sublinear's tool catalog (`%s` lists them).",
		strings.Join(c.unreviewed, ", "), review)
}

func (c connected) offer(p *Proxy) {
	for _, tool := range c.tools {
		p.srv.AddTool(tool, p.forward(tool.Name))
	}
}

func (c connected) names() []string {
	names := make([]string, len(c.tools))
	for i, tool := range c.tools {
		names[i] = tool.Name
	}
	return names
}

func (c connected) call(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	return c.session.CallTool(ctx, params)
}

func (c connected) leave() {
	_ = c.session.Close() //nolint:errcheck // the connection is being discarded
}

// unavailable offers one tool that explains why Linear cannot be reached and
// retries when called. A harness shows a server that fails as a bare
// connection error; a tool the agent can read tells it, and the person, what
// to fix.
type unavailable struct {
	reason string
}

func (u unavailable) offer(p *Proxy) {
	text := "The Linear proxy is not available in this session: " + u.reason +
		". Tell the person. Do not use another Linear connection in its place. " +
		"Call this tool again after the cause is fixed to reconnect."
	p.srv.AddTool(
		&mcp.Tool{Name: UnavailableTool, Description: text, InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if err := p.Reload(ctx); err != nil {
				return failure("Still unavailable: " + err.Error() + ". Tell the person."), nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.TextContent{Text: "Reconnected. The Linear tools are available again."},
			}}, nil
		},
	)
}

func (unavailable) names() []string { return []string{UnavailableTool} }
func (unavailable) leave()          {}
func (unavailable) call(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	return nil, ErrUnavailable
}

// New returns an idle proxy: it offers nothing until [Proxy.Reload] is called.
func New(srv *mcp.Server, connect Connect, opts Options) *Proxy {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	return &Proxy{srv: srv, connect: connect, opts: opts, state: idle{}}
}

// Reload connects to the upstream anew. On success the proxy becomes
// connected and offers the upstream's tools, under the same names and with
// the same schemas. On failure it becomes unavailable and the error is
// returned: a session that kept serving a stale connection would hide the
// failure. The error is the one [Connect] returned, or [ErrUpstream] when
// the upstream's tools cannot be listed.
//
// Reload owns the outcome of a connection attempt and logs it, once, however
// the attempt was triggered.
func (p *Proxy) Reload(ctx context.Context) error {
	p.reloading.Lock()
	defer p.reloading.Unlock()

	next, up, err := p.dial(ctx)
	if err != nil {
		p.enter(unavailable{reason: err.Error()})
		p.opts.Logger.ErrorContext(ctx, "upstream connection failed",
			slog.Any("error", err))
		return err
	}
	p.enter(next)
	p.opts.Logger.InfoContext(ctx, "upstream connected",
		slog.String("upstream", up.Endpoint), slog.String("identity", up.Identity), slog.Int("tools", len(next.tools)))
	if len(next.unreviewed) > 0 {
		p.opts.Logger.WarnContext(ctx, "upstream offers unreviewed tools; they are hidden",
			slog.Any("tools", next.unreviewed))
	}
	return nil
}

// Close makes the proxy idle, releasing the upstream connection.
func (p *Proxy) Close() {
	p.reloading.Lock()
	defer p.reloading.Unlock()
	p.enter(idle{})
}

func (p *Proxy) dial(ctx context.Context) (connected, Upstream, error) {
	up, err := p.connect(ctx)
	if err != nil {
		return connected{}, Upstream{}, err
	}
	next := connected{session: up.Session, told: new(atomic.Bool)}
	for tool, err := range up.Session.Tools(ctx, nil) {
		if err != nil {
			next.leave()
			return connected{}, Upstream{}, fmt.Errorf("%w: list tools: %v", ErrUpstream, err)
		}
		if up.Expose == nil || up.Expose(tool.Name) {
			next.tools = append(next.tools, tool)
		}
		if up.Reviewed != nil && !up.Reviewed(tool.Name) {
			next.unreviewed = append(next.unreviewed, tool.Name)
		}
	}
	return next, up, nil
}

// enter is the one place the state changes: the new state's tools are
// offered, the tools only the old state offered are withdrawn, and the old
// state releases what it held.
func (p *Proxy) enter(next state) {
	p.mu.Lock()
	old := p.state
	p.state = next
	p.mu.Unlock()

	next.offer(p)
	kept := next.names()
	p.srv.RemoveTools(slices.DeleteFunc(old.names(), func(name string) bool {
		return slices.Contains(kept, name)
	})...)
	old.leave()
}

func (p *Proxy) current() state {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}

// CallTool calls a tool on the current upstream connection, reconnecting
// once if the upstream has dropped the session. The error is
// [ErrUnavailable] when the proxy is not connected, [ErrUnauthorized] when
// the token is rejected, the error of [Proxy.Reload] when reconnecting
// fails, and [ErrUpstream] for any other failure of the call.
func (p *Proxy) CallTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	res, err := p.current().call(ctx, params)
	// A missing session means the request was not processed, so repeating it is safe.
	if errors.Is(err, mcp.ErrSessionMissing) {
		if err := p.Reload(ctx); err != nil {
			return nil, err
		}
		res, err = p.current().call(ctx, params)
	}
	switch {
	case err == nil:
		return res, nil
	case errors.Is(err, ErrUnavailable), errors.Is(err, ErrUnauthorized):
		return nil, err
	case strings.Contains(err.Error(), ErrUnauthorized.Error()):
		// The SDK flattens transport errors into text on some paths.
		return nil, fmt.Errorf("%w: call %s", ErrUnauthorized, params.Name)
	default:
		return nil, fmt.Errorf("%w: call %s: %v", ErrUpstream, params.Name, err)
	}
}

const unauthorizedText = "sublinear: Linear rejected the access token; it has expired or was revoked. " +
	"This call was not made. Tell the person to run `%s`; the next call picks up the new token."

func (p *Proxy) forward(name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var verdict Verdict = Forward{Args: req.Params.Arguments}
		if p.opts.Intercept != nil {
			var err error
			verdict, err = p.opts.Intercept(ctx, p, name, req.Params.Arguments)
			if err != nil {
				// The agent can act on this; a protocol error would hide it.
				return failure("sublinear: could not vet this call, so it was not made: " + err.Error()), nil
			}
		}
		switch v := verdict.(type) {
		case Reject:
			return failure(v.Reason), nil
		case Forward:
			return p.send(ctx, name, v)
		default:
			return failure(fmt.Sprintf("sublinear: could not vet this call, so it was not made: verdict %T", verdict)), nil
		}
	}
}

// send makes a vetted call and reports its outcome in terms the agent can act on.
func (p *Proxy) send(ctx context.Context, name string, v Forward) (*mcp.CallToolResult, error) {
	res, err := p.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(v.Args)})
	if errors.Is(err, ErrUnauthorized) {
		return failure(fmt.Sprintf(unauthorizedText, p.opts.Renew)), nil
	}
	if err != nil {
		return nil, err
	}
	if v.Note != "" {
		res.Content = append(res.Content, &mcp.TextContent{Text: v.Note})
	}
	if c, ok := p.current().(connected); ok {
		if notice := c.notice(p.opts.Review); notice != "" {
			res.Content = append(res.Content, &mcp.TextContent{Text: notice})
		}
	}
	return res, nil
}

func failure(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
