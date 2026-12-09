package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
	"github.com/Nagato-Yuzuru/sublinear/internal/token"
)

func TestRun(t *testing.T) {
	// Not parallel: the commands read the process environment.
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv(envClientID, "")
	t.Setenv(envClientSecret, "")

	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("[tools]\ndenny = []\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	tests := []struct {
		name       string
		args       []string
		stdin      string
		wantErr    error // nil means success; errAny means any failure
		wantStdout string
	}{
		{name: "version", args: []string{"--version"}, wantStdout: "(devel)\n"},
		{name: "unknown flag", args: []string{"--unknown"}, wantErr: errAny},
		{name: "unknown command", args: []string{"nope"}, wantErr: errAny},
		{name: "serve requires an app", args: []string{"serve"}, wantErr: errAny},
		{name: "refresh requires an app", args: []string{"token", "refresh"}, wantErr: errAny},
		{
			name:    "refresh requires credentials when non-interactive",
			args:    []string{"token", "refresh", "--app", "agy"},
			wantErr: errNoCredentials,
		},
		{
			name:    "refresh rejects empty stdin secret",
			args:    []string{"token", "refresh", "--app", "agy", "--client-id", "id", "--client-secret-file", "-"},
			stdin:   "   \n",
			wantErr: errSecretEmpty,
		},
		{
			name: "config check reports the effective configuration",
			args: []string{"config", "check", "--app", "agy", "--upstream", "https://example.test/mcp"},
			wantStdout: "config:     " + filepath.Join(dir, "config", "sublinear", "config.toml") + " (absent; defaults apply)\n" +
				"upstream:   https://example.test/mcp\n" +
				"token file: " + filepath.Join(dir, "state", "sublinear", "agy.token") + "\n" +
				"client id:  (none)\n" +
				"deny:       delete_*\n" +
				"allow:      (none)\n",
		},
		{
			name:    "config check rejects an invalid file",
			args:    []string{"config", "check", "--app", "agy", "--config", bad},
			wantErr: config.ErrInvalid,
		},
		{name: "an app name cannot leave the token directory", args: []string{"config", "check", "--app", "../agy"}, wantErr: config.ErrInvalid},
		{name: "completion script is generated", args: []string{"completion", "zsh"}, wantStdout: "#compdef sublinear"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := run(t.Context(), tc.args, strings.NewReader(tc.stdin), &stdout, &stderr)
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("run(%v) = %v, want success", tc.args, err)
			case errors.Is(tc.wantErr, errAny) && err == nil:
				t.Fatalf("run(%v) succeeded, want an error", tc.args)
			case tc.wantErr != nil && !errors.Is(tc.wantErr, errAny) && !errors.Is(err, tc.wantErr):
				t.Fatalf("run(%v) = %v, want %v", tc.args, err, tc.wantErr)
			}
			if !strings.HasPrefix(stdout.String(), tc.wantStdout) {
				t.Errorf("stdout = %q, want prefix %q", stdout.String(), tc.wantStdout)
			}
		})
	}
}

var errAny = errors.New("any error")

// fakeOAuth issues the token "new" and revokes only "old". Each revocation
// request's Authorization header is sent on the returned channel.
func fakeOAuth(t *testing.T) (token.Client, <-chan string) {
	t.Helper()
	revoked := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"new","expires_in":3600}`)) //nolint:errcheck // test server
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		revoked <- r.Header.Get("Authorization")
		if r.Header.Get("Authorization") != "Bearer old" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return token.NewClient(srv.Client(), srv.URL, time.Now), revoked
}

func TestRefreshToken(t *testing.T) {
	t.Parallel()
	client, revoked := fakeOAuth(t)

	tests := []struct {
		name        string
		existing    string // previous token file content; empty means none yet
		wantRevoked string
		wantOutput  string
	}{
		{name: "first token", wantOutput: "token stored in"},
		{name: "live token is replaced and revoked", existing: "old", wantRevoked: "Bearer old", wantOutput: "previous token revoked"},
		{name: "dead token is replaced", existing: "expired", wantRevoked: "Bearer expired", wantOutput: "previous token was already invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "agy.token")
			if err := os.WriteFile(file, []byte(tc.existing), 0o600); err != nil {
				t.Fatalf("seed token: %v", err)
			}
			var out bytes.Buffer
			app, err := token.ParseCredentials("id", "secret")
			if err != nil {
				t.Fatalf("ParseCredentials: %v", err)
			}
			if err := refreshToken(t.Context(), client, app, file, &out); err != nil {
				t.Fatalf("refreshToken: %v", err)
			}
			checkRefreshed(t, file, out.String(), tc.wantOutput)
			if tc.wantRevoked != "" {
				if got := <-revoked; got != tc.wantRevoked {
					t.Errorf("revoked %q, want %q", got, tc.wantRevoked)
				}
			}
		})
	}
}

func checkRefreshed(t *testing.T, file, output, wantOutput string) {
	t.Helper()
	if got, err := token.Read(file); err != nil || got.Reveal() != "new" {
		t.Errorf("stored token = %q, %v; want new", got.Reveal(), err)
	}
	if !strings.Contains(output, wantOutput) {
		t.Errorf("output = %q, want it to contain %q", output, wantOutput)
	}
}

func TestResolveCredentials(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretPath, []byte("from-file\n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	emptyPath := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptyPath, []byte(" \n "), 0o600); err != nil {
		t.Fatalf("write empty secret file: %v", err)
	}
	bigPath := filepath.Join(dir, "big")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("a"), maxSecretBytes+1), 0o600); err != nil {
		t.Fatalf("write big secret file: %v", err)
	}

	nonTTY := func() bool { return false }
	tty := func() bool { return true }
	noPass := func() (string, error) { return "", errors.New("unexpected password prompt") }

	tests := []struct {
		name       string
		in         secretInput
		wantErr    error
		wantPrompt string
	}{
		{
			name: "env secret",
			in: secretInput{
				clientID:     "id",
				envSecret:    "from-env",
				stdin:        strings.NewReader(""),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
		},
		{
			name: "secret file overrides env",
			in: secretInput{
				clientID:     "id",
				secretFile:   secretPath,
				envSecret:    "from-env",
				stdin:        strings.NewReader(""),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
		},
		{
			name: "stdin secret via dash",
			in: secretInput{
				clientID:     "id",
				secretFile:   "-",
				stdin:        strings.NewReader("from-stdin\n"),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
		},
		{
			name: "empty secret file does not fall back to env",
			in: secretInput{
				clientID:     "id",
				secretFile:   emptyPath,
				envSecret:    "from-env",
				stdin:        strings.NewReader(""),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
			wantErr: errSecretEmpty,
		},
		{
			name: "oversized secret file is rejected",
			in: secretInput{
				clientID:     "id",
				secretFile:   bigPath,
				stdin:        strings.NewReader(""),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
			wantErr: errSecretTooLarge,
		},
		{
			name: "missing secret file fails",
			in: secretInput{
				clientID:     "id",
				secretFile:   filepath.Join(dir, "missing"),
				stdin:        strings.NewReader(""),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
			wantErr: os.ErrNotExist,
		},
		{
			name: "non-tty without secret fails fast",
			in: secretInput{
				clientID:     "id",
				stdin:        strings.NewReader("ignored\n"),
				isTerminal:   nonTTY,
				readPassword: noPass,
			},
			wantErr: errNoCredentials,
		},
		{
			name: "dash secret file never prompts for missing client_id",
			in: secretInput{
				secretFile:   "-",
				stdin:        strings.NewReader("secret\n"),
				isTerminal:   tty,
				readPassword: noPass,
			},
			wantErr: errNoCredentials,
		},
		{
			name: "tty prompts for missing client_id and secret",
			in: secretInput{
				stdin:        strings.NewReader("prompted-id\n"),
				isTerminal:   tty,
				readPassword: func() (string, error) { return "prompted-secret", nil },
			},
			wantPrompt: "Client ID: Client secret: \n",
		},
		{
			name: "tty prompts only for secret when client_id is set",
			in: secretInput{
				clientID:     "id",
				stdin:        strings.NewReader(""),
				isTerminal:   tty,
				readPassword: func() (string, error) { return "prompted-secret", nil },
			},
			wantPrompt: "Client secret: \n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			in := tc.in
			in.stderr = &stderr
			_, err := resolveCredentials(in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("resolveCredentials() error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveCredentials() = %v, want nil", err)
			}
			if stderr.String() != tc.wantPrompt {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wantPrompt)
			}
		})
	}
}
