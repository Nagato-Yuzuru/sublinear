// Command sublinear is a Linear MCP proxy.
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "sublinear: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	root := &cobra.Command{
		Use:     "sublinear",
		Short:   "Linear MCP proxy that lets a coding agent act as a Linear app, not as you",
		Version: buildVersion(),
		// Errors are printed once, by main; usage is not repeated on every failure.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("{{.Version}}\n")
	//nolint:contextcheck // cobra hands each command its context through cmd.Context(), set by ExecuteContext below
	root.AddCommand(serveCommand(), tokenCommand(), configCommand(), toolsCommand())
	return root.ExecuteContext(ctx) //nolint:wrapcheck // the command's error is already the message to show
}

// settings are the flags shared by commands that load the configuration.
type settings struct {
	app        string
	configFile string
	overrides  config.Overrides
}

// register adds the shared flags to cmd.
func (s *settings) register(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&s.app, "app", "", "name of the Linear app to act as; selects its token file")
	flags.StringVar(&s.configFile, "config", "", "config file (default $XDG_CONFIG_HOME/sublinear/config.toml)")
	flags.StringVar(&s.overrides.TokenFile, "token-file", "", "access token file (default $XDG_STATE_HOME/sublinear/<app>.token)")
	flags.StringVar(&s.overrides.Upstream, "upstream", "", "upstream MCP endpoint (default "+config.DefaultUpstream+")")
	// Every command acts for one app; completion of its name is a convenience.
	_ = cmd.MarkFlagRequired("app")                        //nolint:errcheck // fails only for an unknown flag name
	_ = cmd.RegisterFlagCompletionFunc("app", completeApp) //nolint:errcheck // fails only for an unknown flag name
}

// source parses the flags into the description of where configuration comes from.
func (s *settings) source() (config.Source, error) {
	app, err := config.ParseAppName(s.app)
	if err != nil {
		return config.Source{}, err //nolint:wrapcheck // config names the flag's value and the rule
	}
	dirs, err := config.ResolveDirs(os.Getenv, os.UserHomeDir)
	if err != nil {
		return config.Source{}, err //nolint:wrapcheck // config says which directory is unknown
	}
	return config.Source{
		File:      cmp.Or(s.configFile, dirs.ConfigFile()),
		App:       app,
		Environ:   os.Environ(),
		Overrides: s.overrides,
		Dirs:      dirs,
	}, nil
}

// completeApp offers the apps that already have a token file.
func completeApp(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	dirs, err := config.ResolveDirs(os.Getenv, os.UserHomeDir)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	files, err := filepath.Glob(filepath.Join(dirs.TokenDir(), "*.token"))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := make([]string, len(files))
	for i, file := range files {
		names[i] = strings.TrimSuffix(filepath.Base(file), ".token")
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	return cmp.Or(info.Main.Version, "dev")
}
