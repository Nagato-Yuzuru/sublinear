package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
	"github.com/Nagato-Yuzuru/sublinear/internal/token"
)

const (
	envClientID     = "SUBLINEAR_CLIENT_ID"
	envClientSecret = "SUBLINEAR_CLIENT_SECRET" //nolint:gosec // the name of a variable, not a credential
	oauthTimeout    = 30 * time.Second
	maxSecretBytes  = 64 << 10
)

var (
	errNoCredentials  = errors.New("client ID and secret are required (set " + envClientID + "/" + envClientSecret + ", use --client-id/--client-secret-file, or run interactively)")
	errSecretEmpty    = errors.New("client secret is empty")
	errSecretTooLarge = errors.New("client secret exceeds size limit")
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
	var (
		s          settings
		secretFile string
	)
	cmd := &cobra.Command{
		Use:   "refresh --app NAME",
		Short: "Mint a new access token for a Linear app and store it",
		Long: "Mint a new 30-day access token for a Linear app, store it where serve reads it,\n" +
			"and revoke the token it replaces. Running sessions use the new token on their next call.\n\n" +
			"The client ID is read from --client-id, " + envClientID + ", or [apps.<app>].client_id\n" +
			"in the config file. The client secret is read from --client-secret-file (path or '-'\n" +
			"for stdin) or " + envClientSecret + "; it is never accepted as a direct flag or stored.\n" +
			"When stdin is a terminal and a credential is missing, refresh prompts for it.",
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
			isTTY, readPass := stdinTerminal(cmd.InOrStdin())
			app, err := resolveCredentials(secretInput{
				clientID:     cfg.ClientID,
				secretFile:   secretFile,
				envSecret:    os.Getenv(envClientSecret),
				stdin:        cmd.InOrStdin(),
				stderr:       cmd.ErrOrStderr(),
				isTerminal:   isTTY,
				readPassword: readPass,
			})
			if err != nil {
				return err
			}
			client := token.NewClient(&http.Client{Timeout: oauthTimeout}, token.DefaultEndpoint, time.Now)
			return refreshToken(cmd.Context(), client, app, cfg.TokenFile, cmd.OutOrStdout())
		},
	}
	s.register(cmd)
	flags := cmd.Flags()
	flags.StringVar(&s.overrides.ClientID, "client-id", "", "Linear app client ID (overrides "+envClientID+" and config)")
	flags.StringVar(&secretFile, "client-secret-file", "", "read Linear app client secret from path, or '-' for stdin")
	return cmd
}

type secretInput struct {
	clientID     string
	secretFile   string
	envSecret    string
	stdin        io.Reader
	stderr       io.Writer
	isTerminal   func() bool
	readPassword func() (string, error)
}

func resolveCredentials(in secretInput) (token.Credentials, error) {
	canPrompt := in.secretFile != "-" && in.isTerminal()

	clientID := strings.TrimSpace(in.clientID)
	if clientID == "" && canPrompt {
		var err error
		if clientID, err = promptLine(in.stdin, in.stderr, "Client ID: "); err != nil {
			return token.Credentials{}, fmt.Errorf("read client ID: %w", err)
		}
	}
	if clientID == "" {
		return token.Credentials{}, errNoCredentials
	}

	secret, err := resolveSecret(in, canPrompt)
	if err != nil {
		return token.Credentials{}, err
	}

	app, err := token.ParseCredentials(clientID, secret)
	if err != nil {
		return token.Credentials{}, errNoCredentials
	}
	return app, nil
}

func resolveSecret(in secretInput, canPrompt bool) (string, error) {
	if in.secretFile != "" {
		return readSecretFile(in.secretFile, in.stdin)
	}
	if secret := strings.TrimSpace(in.envSecret); secret != "" {
		return secret, nil
	}
	if !canPrompt {
		return "", errNoCredentials
	}
	return promptSecret(in.stderr, in.readPassword)
}

func readSecretFile(path string, stdin io.Reader) (string, error) {
	if path == "-" {
		secret, err := readSecret(stdin)
		if err != nil {
			return "", fmt.Errorf("read client secret from stdin: %w", err)
		}
		return secret, nil
	}
	f, err := os.Open(path) //nolint:gosec // user-supplied credential file path is intentional
	if err != nil {
		return "", fmt.Errorf("open client secret file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // read-only file; read errors already reported
	secret, err := readSecret(f)
	if err != nil {
		return "", fmt.Errorf("read client secret from %s: %w", path, err)
	}
	return secret, nil
}

func readSecret(r io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxSecretBytes+1))
	if err != nil {
		return "", err //nolint:wrapcheck // caller adds the file/stdin context
	}
	if len(raw) > maxSecretBytes {
		return "", errSecretTooLarge
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", errSecretEmpty
	}
	return secret, nil
}

func promptLine(r io.Reader, w io.Writer, label string) (string, error) {
	if _, err := io.WriteString(w, label); err != nil {
		return "", err //nolint:wrapcheck // caller adds context
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err //nolint:wrapcheck // caller adds context
	}
	return strings.TrimSpace(line), nil
}

func promptSecret(w io.Writer, readPassword func() (string, error)) (string, error) {
	if _, err := io.WriteString(w, "Client secret: "); err != nil {
		return "", fmt.Errorf("prompt for client secret: %w", err)
	}
	secret, err := readPassword()
	_, _ = io.WriteString(w, "\n") //nolint:errcheck // best-effort newline after hidden terminal input
	if err != nil {
		return "", fmt.Errorf("read client secret: %w", err)
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", errSecretEmpty
	}
	return secret, nil
}

func stdinTerminal(r io.Reader) (func() bool, func() (string, error)) {
	f, ok := r.(*os.File)
	if !ok {
		return func() bool { return false }, func() (string, error) { return "", errNoCredentials }
	}
	fd := int(f.Fd()) //nolint:gosec // file descriptor fits in int on all supported platforms
	return func() bool { return term.IsTerminal(fd) }, func() (string, error) {
		b, err := term.ReadPassword(fd)
		return string(b), err
	}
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
