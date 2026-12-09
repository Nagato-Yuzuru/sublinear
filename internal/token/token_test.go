package token_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nagato-Yuzuru/sublinear/internal/token"
)

func TestWriteThenRead(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state", "sublinear", "agy.token")
	for _, want := range []string{"first", "second"} { // the second write replaces the first
		if err := token.Write(file, parse(t, want)); err != nil {
			t.Fatalf("Write: %v", err)
		}
		got, err := token.Read(file)
		if err != nil || got.Reveal() != want {
			t.Fatalf("Read = %q, %v; want %q", got.Reveal(), err, want)
		}
	}

	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("token file mode = %o, want 600", perm)
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only the token file", len(entries))
	}
}

func parse(t *testing.T, s string) token.Token {
	t.Helper()
	tok, err := token.Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return tok
}

func TestSecretsDoNotPrint(t *testing.T) {
	t.Parallel()

	tok := parse(t, " lin_oauth_secret\n")
	if tok.Reveal() != "lin_oauth_secret" {
		t.Errorf("Reveal = %q, want the token without surrounding space", tok.Reveal())
	}
	app, err := token.ParseCredentials("client-id", "client-secret")
	if err != nil {
		t.Fatalf("ParseCredentials: %v", err)
	}

	var log bytes.Buffer
	slog.New(slog.NewTextHandler(&log, nil)).Info("m", slog.Any("token", tok), slog.Any("app", app))
	printed := fmt.Sprintf("%v %+v %#v %s %v %+v %#v", tok, tok, tok, tok, app, app, app) + log.String()
	for _, secret := range []string{"lin_oauth_secret", "client-secret", "client-id"} {
		if strings.Contains(printed, secret) {
			t.Errorf("%q leaked into %q", secret, printed)
		}
	}

	for _, pair := range [][2]string{{"", "s"}, {"i", ""}} {
		if _, err := token.ParseCredentials(pair[0], pair[1]); !errors.Is(err, token.ErrEmpty) {
			t.Errorf("ParseCredentials(%q, %q) error = %v, want ErrEmpty", pair[0], pair[1], err)
		}
	}
}

func TestReadErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if _, err := token.Read(filepath.Join(dir, "absent")); !errors.Is(err, token.ErrAbsent) {
		t.Errorf("Read(absent) = %v, want ErrAbsent", err)
	}
	blank := filepath.Join(dir, "blank")
	if err := os.WriteFile(blank, []byte(" \n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := token.Read(blank); !errors.Is(err, token.ErrEmpty) {
		t.Errorf("Read(blank) = %v, want ErrEmpty", err)
	}
}

// clock is the fixed time the fake client mints tokens at.
var clock = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// fakeLinear issues "minted" to the right credentials and revokes only "live".
func fakeLinear(t *testing.T) token.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("grant_type") != "client_credentials" || r.FormValue("scope") != token.Scope ||
			r.FormValue("client_id") != "id" || r.FormValue("client_secret") != "secret" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"minted","token_type":"Bearer","expires_in":3600}`)) //nolint:errcheck // test server
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer live" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return token.NewClient(srv.Client(), srv.URL, func() time.Time { return clock })
}

func credentials(t *testing.T, id, secret string) token.Credentials {
	t.Helper()
	app, err := token.ParseCredentials(id, secret)
	if err != nil {
		t.Fatalf("ParseCredentials: %v", err)
	}
	return app
}

func TestMint(t *testing.T) {
	t.Parallel()
	c := fakeLinear(t)

	got, err := c.Mint(t.Context(), credentials(t, "id", "secret"))
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if got.Access.Reveal() != "minted" || !got.Expires.Equal(clock.Add(time.Hour)) {
		t.Errorf("Mint = %q expiring %v, want minted expiring an hour after %v", got.Access.Reveal(), got.Expires, clock)
	}

	if _, err := c.Mint(t.Context(), credentials(t, "id", "wrong")); !errors.Is(err, token.ErrRejected) {
		t.Errorf("Mint with a wrong secret = %v, want ErrRejected", err)
	}
}

func TestRevoke(t *testing.T) {
	t.Parallel()
	c := fakeLinear(t)

	if err := c.Revoke(t.Context(), parse(t, "live")); err != nil {
		t.Errorf("Revoke(live) = %v", err)
	}
	if err := c.Revoke(t.Context(), parse(t, "expired")); !errors.Is(err, token.ErrRejected) {
		t.Errorf("Revoke(expired) = %v, want ErrRejected", err)
	}
}

func TestRotate(t *testing.T) {
	t.Parallel()
	c := fakeLinear(t)

	tests := []struct {
		name     string
		existing string // token file content before; empty means no token yet
		want     token.Previous
	}{
		{"first token", "", token.PreviousNone},
		{"live token is revoked", "live", token.PreviousRevoked},
		{"dead token is only replaced", "expired", token.PreviousInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "agy.token")
			if err := os.WriteFile(file, []byte(tc.existing), 0o600); err != nil {
				t.Fatalf("seed: %v", err)
			}
			got, err := c.Rotate(t.Context(), credentials(t, "id", "secret"), file)
			if err != nil {
				t.Fatalf("Rotate: %v", err)
			}
			if got.Previous != tc.want || !got.Expires.Equal(clock.Add(time.Hour)) {
				t.Errorf("Rotate = %+v, want previous %v and expiry an hour after %v", got, tc.want, clock)
			}
			if stored, err := token.Read(file); err != nil || stored.Reveal() != "minted" {
				t.Errorf("stored token = %q, %v; want minted", stored.Reveal(), err)
			}
		})
	}
}

func TestTransportFailure(t *testing.T) {
	t.Parallel()

	c := token.NewClient(&http.Client{Timeout: time.Second}, "http://127.0.0.1:1", time.Now)
	if _, err := c.Mint(t.Context(), credentials(t, "id", "secret")); !errors.Is(err, token.ErrTransport) {
		t.Errorf("Mint against a closed port = %v, want ErrTransport", err)
	}
	if err := c.Revoke(t.Context(), parse(t, "live")); !errors.Is(err, token.ErrTransport) {
		t.Errorf("Revoke against a closed port = %v, want ErrTransport", err)
	}
}

func TestWriteFailureIsErrStore(t *testing.T) {
	t.Parallel()

	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// A file where the directory should be.
	if err := token.Write(filepath.Join(blocker, "agy.token"), parse(t, "t")); !errors.Is(err, token.ErrStore) {
		t.Errorf("Write under a file = %v, want ErrStore", err)
	}
}

func TestRotateKeepsTheOldTokenWhenMintingFails(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "agy.token")
	if err := token.Write(file, parse(t, "live")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := fakeLinear(t).Rotate(t.Context(), credentials(t, "id", "wrong"), file); !errors.Is(err, token.ErrRejected) {
		t.Fatalf("Rotate = %v, want ErrRejected", err)
	}
	if stored, err := token.Read(file); err != nil || stored.Reveal() != "live" {
		t.Errorf("stored token = %q, %v; want the old one untouched", stored.Reveal(), err)
	}
}
