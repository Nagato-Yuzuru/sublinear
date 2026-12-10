package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
	"github.com/Nagato-Yuzuru/sublinear/internal/linear"
	"github.com/Nagato-Yuzuru/sublinear/internal/proxy"
	"github.com/Nagato-Yuzuru/sublinear/internal/token"
	"github.com/Nagato-Yuzuru/sublinear/internal/workspace"
)

func serveCommand() *cobra.Command {
	var s settings
	cmd := &cobra.Command{
		Use:   "serve --app NAME",
		Short: "Serve the Linear MCP proxy on stdin and stdout",
		Long: "Serve the Linear MCP proxy on stdin and stdout, acting as a Linear app.\n\n" +
			"A harness starts this command as an MCP server. Configuration is read once at start;\n" +
			"the token file is read on every request, so a renewed token needs no restart.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := s.source()
			if err != nil {
				return err
			}
			return serve(cmd.Context(), src, cmd.ErrOrStderr())
		},
	}
	s.register(cmd)
	return cmd
}

// serve speaks MCP over this process's stdin and stdout until the harness
// disconnects or ctx is cancelled. While Linear cannot be reached it still
// serves, offering one tool that explains why and retries when called.
//
// This is the composition root of the proxy: everything that touches the
// machine or the network is chosen here and handed down.
func serve(ctx context.Context, src config.Source, stderr io.Writer) error {
	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("working directory: %w", err)
	}
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("hostname: %w", err)
	}

	// Logs go to stderr so stdout remains dedicated to MCP stdio JSON-RPC frames.
	logger := slog.New(slog.NewTextHandler(stderr, nil)).With(slog.String("app", src.App.String()))
	logger.InfoContext(ctx, "serving", slog.String("version", buildVersion()), slog.String("config", src.File))
	self := &mcp.Implementation{Name: "sublinear", Version: buildVersion()}
	srv := mcp.NewServer(self, nil)

	origin := func(ctx context.Context) guard.Origin {
		info := workspace.Detect(ctx, dir) // per call: the branch changes during a session
		return guard.Origin{Host: host, Repo: info.Repo, Branch: info.Branch}
	}
	p := proxy.New(srv, connector(src, dialer(self)), proxy.Options{
		Intercept: intercept(origin),
		Renew:     renewCommand(src.App),
		Review:    reviewCommand(src.App),
		Logger:    logger,
	})
	defer p.Close()

	// A failed first connection is not fatal: the proxy has logged it and now
	// offers the tool that explains it to the agent.
	_ = p.Reload(ctx) //nolint:errcheck // see above

	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("serve stdio: %w", err)
	}
	return nil
}

// intercept adapts the guard to the proxy: each call is vetted by a guard
// that reads Linear through the connection the proxy currently holds.
//
// The guard and the proxy each define their own verdict so that neither
// package depends on the other; this is the one place the two meet.
func intercept(origin func(context.Context) guard.Origin) proxy.Intercept {
	return func(ctx context.Context, upstream proxy.Caller, tool string, args []byte) (proxy.Verdict, error) {
		verdict, err := guard.New(origin, linear.New(upstream)).Apply(ctx, tool, args)
		if err != nil {
			return nil, err //nolint:wrapcheck // the proxy shows the guard's error to the agent as is
		}
		switch v := verdict.(type) {
		case guard.Forward:
			return proxy.Forward{Args: v.Args, Note: v.Note}, nil
		case guard.Reject:
			return proxy.Reject{Reason: v.Reason}, nil
		default:
			return nil, fmt.Errorf("%w: %T", errVerdict, verdict)
		}
	}
}

// dialer returns the dialFunc that reaches Linear over the network as self.
func dialer(self *mcp.Implementation) dialFunc {
	return func(ctx context.Context, endpoint string, token func() (string, error)) (*mcp.ClientSession, error) {
		return mcp.NewClient(self, nil).Connect(ctx, proxy.UpstreamTransport(endpoint, token), nil) //nolint:wrapcheck // the connector wraps it with the endpoint
	}
}

// dialFunc opens an MCP session with endpoint, authenticating each request
// with the token the given function returns.
type dialFunc func(ctx context.Context, endpoint string, token func() (string, error)) (*mcp.ClientSession, error)

var (
	// errNotApp is returned when the token belongs to a person. The proxy
	// must never write as the person.
	errNotApp = errors.New("the token is a person's, not a Linear app's")
	// errVerdict reports a guard verdict this adapter does not know.
	errVerdict = errors.New("unhandled guard verdict")
)

// connector returns the function that connects to Linear as the app: it
// loads the configuration, dials, and refuses any identity that is not an
// app. The token file is read on every upstream request, so a renewed token
// takes effect on the next call.
func connector(src config.Source, dial dialFunc) proxy.Connect {
	return func(ctx context.Context) (proxy.Upstream, error) {
		cfg, err := config.Load(src)
		if err != nil {
			return proxy.Upstream{}, fmt.Errorf("load config: %w", err)
		}
		read := func() (string, error) {
			t, err := token.Read(cfg.TokenFile)
			return t.Reveal(), err //nolint:wrapcheck // token.Read names the file and the failure
		}
		if _, err := read(); err != nil { // fail here for a plain message, not inside the handshake
			return proxy.Upstream{}, fmt.Errorf("%w (run: %s)", err, renewCommand(src.App))
		}
		endpoint := cfg.Upstream.String()
		session, err := dial(ctx, endpoint, read)
		if err != nil {
			return proxy.Upstream{}, fmt.Errorf("%w: connect %s: %v", proxy.ErrUpstream, endpoint, err)
		}
		viewer, err := linear.New(session).Viewer(ctx)
		if err == nil && !viewer.IsApp() {
			err = fmt.Errorf("%w: %s", errNotApp, viewer.Name)
		}
		if err != nil {
			_ = session.Close() //nolint:errcheck // the identity error is the one worth reporting
			return proxy.Upstream{}, fmt.Errorf("identity check: %w", err)
		}
		return proxy.Upstream{
			Session:  session,
			Expose:   cfg.Tools.Exposes,
			Reviewed: cfg.Tools.Reviewed,
			Endpoint: endpoint,
			Identity: viewer.Name,
		}, nil
	}
}

// reviewCommand is what the person runs to see the tools awaiting review.
func reviewCommand(app config.AppName) string {
	return "sublinear tools --app " + app.String()
}

// renewCommand is what the person runs to renew app's token.
func renewCommand(app config.AppName) string {
	return "sublinear token refresh --app " + app.String()
}
