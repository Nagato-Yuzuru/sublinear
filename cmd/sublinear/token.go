package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
	"github.com/Nagato-Yuzuru/sublinear/internal/token"
)

const (
	envClientID     = "SUBLINEAR_CLIENT_ID"
	envClientSecret = "SUBLINEAR_CLIENT_SECRET" //nolint:gosec // the name of a variable, not a credential
	oauthTimeout    = 30 * time.Second
)

var (
	errNoCredentials = errors.New(envClientID + " and " + envClientSecret + " must be set to the Linear app's credentials")
	// errOutcome reports a rotation outcome this command does not know how to describe.
	errOutcome = errors.New("unhandled rotation outcome")
)

func tokenCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Manage a Linear app's access token",
	}
	cmd.AddCommand(tokenRefreshCommand())
	return cmd
}

func tokenRefreshCommand() *cobra.Command {
	var s settings
	cmd := &cobra.Command{
		Use:   "refresh --app NAME",
		Short: "Mint a new access token for a Linear app and store it",
		Long: "Mint a new 30-day access token for a Linear app, store it where serve reads it,\n" +
			"and revoke the token it replaces. Running sessions use the new token on their next call.\n\n" +
			"The app credentials are read from " + envClientID + " and " + envClientSecret + ".\n" +
			"They are never read from flags or the config file, and never stored.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := s.source()
			if err != nil {
				return err
			}
			cfg, err := config.Load(src)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			app, err := token.ParseCredentials(os.Getenv(envClientID), os.Getenv(envClientSecret))
			if err != nil {
				return errNoCredentials
			}
			client := token.NewClient(&http.Client{Timeout: oauthTimeout}, token.DefaultEndpoint, time.Now)
			return refreshToken(cmd.Context(), client, app, cfg.TokenFile, cmd.OutOrStdout())
		},
	}
	s.register(cmd)
	return cmd
}

// refreshToken rotates the token in file and reports the outcome on out,
// without ever printing a token.
func refreshToken(ctx context.Context, client token.Client, app token.Credentials, file string, out io.Writer) error {
	rotation, err := client.Rotate(ctx, app, file)
	if !rotation.Expires.IsZero() {
		_, _ = fmt.Fprintf(out, "token stored in %s, valid until %s\n", file, rotation.Expires.Format(time.DateOnly)) //nolint:errcheck // the token is already stored; a lost message changes nothing
	}
	if err != nil {
		return err //nolint:wrapcheck // token.Client names the operation and the file
	}
	switch rotation.Previous {
	case token.PreviousNone:
	case token.PreviousRevoked:
		_, _ = fmt.Fprintln(out, "previous token revoked") //nolint:errcheck // informational
	case token.PreviousInvalid:
		_, _ = fmt.Fprintln(out, "previous token was already invalid") //nolint:errcheck // informational
	default:
		return fmt.Errorf("%w: %v", errOutcome, rotation.Previous)
	}
	return nil
}
