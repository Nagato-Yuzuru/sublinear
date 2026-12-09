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
		wantErr    error // nil means success; errAny means any failure
		wantStdout string
	}{
		{name: "version", args: []string{"--version"}, wantStdout: "(devel)\n"},
		{name: "unknown flag", args: []string{"--unknown"}, wantErr: errAny},
		{name: "unknown command", args: []string{"nope"}, wantErr: errAny},
		{name: "serve requires an app", args: []string{"serve"}, wantErr: errAny},
		{name: "refresh requires an app", args: []string{"token", "refresh"}, wantErr: errAny},
		{
			name:    "refresh requires credentials in the environment",
			args:    []string{"token", "refresh", "--app", "agy"},
			wantErr: errNoCredentials,
		},
		{
			name: "config check reports the effective configuration",
			args: []string{"config", "check", "--app", "agy", "--upstream", "https://example.test/mcp"},
			wantStdout: "config:     " + filepath.Join(dir, "config", "sublinear", "config.toml") + " (absent; defaults apply)\n" +
				"upstream:   https://example.test/mcp\n" +
				"token file: " + filepath.Join(dir, "state", "sublinear", "agy.token") + "\n" +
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
			err := run(t.Context(), tc.args, &stdout, &stderr)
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
