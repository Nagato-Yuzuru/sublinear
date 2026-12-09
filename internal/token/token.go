// Package token obtains, stores, and revokes the access token of a Linear
// OAuth app acting as itself (the client-credentials grant).
package token

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultEndpoint is the base URL of Linear's OAuth endpoints.
const DefaultEndpoint = "https://api.linear.app/oauth"

// Scope is what an agent identity needs: read and write the workspace, and be
// assignable and mentionable like a member.
const Scope = "read,write,app:assignable,app:mentionable"

// The errors of this package. Causes from the file system and the network
// are described in the message; they are not part of the chain.
var (
	// ErrAbsent is returned when there is no token file.
	ErrAbsent = errors.New("no token file")
	// ErrEmpty is returned where a token or credential is required and the
	// text given holds none.
	ErrEmpty = errors.New("empty")
	// ErrStore is returned when the token file cannot be read or written.
	ErrStore = errors.New("token file inaccessible")
	// ErrRejected is returned when Linear refuses a request; the message
	// carries Linear's reason.
	ErrRejected = errors.New("linear refused")
	// ErrTransport is returned when a request to Linear cannot be completed.
	ErrTransport = errors.New("request to linear failed")
)

// maxResponse bounds how much of an OAuth response is read.
const maxResponse = 1 << 20

const redacted = "[redacted]"

// Token is an access token. It prints as "[redacted]" wherever it is
// formatted or logged; [Token.Reveal] is the one way to the text.
type Token struct{ value string }

// Parse accepts the text of a token, ignoring surrounding space.
// Text with nothing in it is [ErrEmpty].
func Parse(s string) (Token, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Token{}, fmt.Errorf("token: %w", ErrEmpty)
	}
	return Token{value: s}, nil
}

// Reveal returns the token's text, for sending to Linear or storing.
func (t Token) Reveal() string { return t.value }

func (Token) String() string { return redacted }

// GoString keeps %#v from printing the token.
func (Token) GoString() string { return redacted }

// LogValue keeps structured logs from printing the token.
func (Token) LogValue() slog.Value { return slog.StringValue(redacted) }

// Credentials identify a Linear OAuth app. They print as "[redacted]".
type Credentials struct{ id, secret string }

// ParseCredentials accepts an app's client ID and client secret.
// A missing one is [ErrEmpty].
func ParseCredentials(clientID, clientSecret string) (Credentials, error) {
	if clientID == "" || clientSecret == "" {
		return Credentials{}, fmt.Errorf("app credentials: %w", ErrEmpty)
	}
	return Credentials{id: clientID, secret: clientSecret}, nil
}

func (Credentials) String() string { return redacted }

// GoString keeps %#v from printing the credentials.
func (Credentials) GoString() string { return redacted }

// LogValue keeps structured logs from printing the credentials.
func (Credentials) LogValue() slog.Value { return slog.StringValue(redacted) }

// Read returns the token stored in file. The error is [ErrAbsent] when the
// file does not exist, [ErrEmpty] when it holds no token, and [ErrStore] when
// it cannot be read.
func Read(file string) (Token, error) {
	raw, err := os.ReadFile(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Token{}, fmt.Errorf("%w: %s", ErrAbsent, file)
	case err != nil:
		return Token{}, fmt.Errorf("%w: %v", ErrStore, err)
	}
	t, err := Parse(string(raw))
	if err != nil {
		return Token{}, fmt.Errorf("%s: %w", file, err)
	}
	return t, nil
}

// Write stores token in file, readable by the owner only. The file is
// replaced atomically, so a concurrent [Read] sees the old or the new token,
// never a partial one. Every failure is [ErrStore].
func Write(file string, token Token) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: create directory: %v", ErrStore, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(file)+".*") // created with mode 0600
	if err != nil {
		return fmt.Errorf("%w: create temporary file: %v", ErrStore, err)
	}
	_, err = tmp.WriteString(token.Reveal() + "\n")
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) //nolint:errcheck // best effort; the write failure is the one to report
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	return nil
}

// Issued is a freshly minted token.
type Issued struct {
	Access  Token
	Expires time.Time
}

// Client talks to Linear's OAuth endpoints. Create one with [NewClient].
type Client struct {
	http     *http.Client
	endpoint string
	now      func() time.Time
}

// NewClient returns a client for the OAuth endpoints under endpoint,
// normally [DefaultEndpoint]. httpClient makes the requests and must have a
// timeout; now is the clock that dates the tokens it mints.
func NewClient(httpClient *http.Client, endpoint string, now func() time.Time) Client {
	return Client{http: httpClient, endpoint: endpoint, now: now}
}

// Mint obtains a new token for the app. Tokens already issued with the same
// scope stay valid. The error is [ErrRejected] when Linear refuses, for
// example for wrong credentials, and [ErrTransport] when the request cannot
// be completed.
func (c Client) Mint(ctx context.Context, app Credentials) (Issued, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {app.id},
		"client_secret": {app.secret},
		"scope":         {Scope},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Issued{}, fmt.Errorf("mint token: %w: %v", ErrTransport, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	body, err := c.do(req)
	if err != nil {
		return Issued{}, fmt.Errorf("mint token: %w", err)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Issued{}, fmt.Errorf("mint token: %w: response is not the expected JSON", ErrRejected)
	}
	access, err := Parse(out.AccessToken)
	if err != nil {
		return Issued{}, fmt.Errorf("mint token: %w: response carries no access token", ErrRejected)
	}
	return Issued{
		Access:  access,
		Expires: c.now().Add(time.Duration(out.ExpiresIn) * time.Second),
	}, nil
}

// Revoke invalidates token. The error is [ErrRejected] when Linear refuses —
// which it does for a token that is already invalid — and [ErrTransport]
// when the request cannot be completed.
func (c Client) Revoke(ctx context.Context, token Token) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/revoke", http.NoBody)
	if err != nil {
		return fmt.Errorf("revoke token: %w: %v", ErrTransport, err)
	}
	req.Header.Set("Authorization", "Bearer "+token.Reveal())
	if _, err := c.do(req); err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	return nil
}

// do sends req and returns the body of a 2xx response. Its errors are
// [ErrTransport] and [ErrRejected].
func (c Client) do(req *http.Request) ([]byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTransport, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrTransport, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%w: %s: %s", ErrRejected, resp.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// Rotation is the result of [Client.Rotate].
type Rotation struct {
	// Expires is when the new token stops working.
	Expires  time.Time
	Previous Previous
}

// Rotate replaces the token in file with a newly minted one and revokes the
// one it replaces, so that the app keeps a single live token per file.
//
// The new token is stored before the old one is revoked: an interruption
// never leaves the file holding a dead token. If only the revocation fails,
// the error says so, the new token stays in place, and the returned Rotation
// carries its expiry.
//
// The errors are those of [Read] except [ErrAbsent] and [ErrEmpty], which
// mean there is nothing to replace, and those of [Client.Mint], [Write], and
// [Client.Revoke] except [ErrRejected] from the latter, which is reported as
// [PreviousInvalid].
func (c Client) Rotate(ctx context.Context, app Credentials, file string) (Rotation, error) {
	old, err := Read(file)
	replacing := err == nil
	if err != nil && !errors.Is(err, ErrAbsent) && !errors.Is(err, ErrEmpty) {
		return Rotation{}, err
	}

	issued, err := c.Mint(ctx, app)
	if err != nil {
		return Rotation{}, err
	}
	if err := Write(file, issued.Access); err != nil {
		return Rotation{}, err
	}
	rotation := Rotation{Expires: issued.Expires, Previous: PreviousNone}
	if !replacing {
		return rotation, nil
	}

	switch err := c.Revoke(ctx, old); {
	case err == nil:
		rotation.Previous = PreviousRevoked
	case errors.Is(err, ErrRejected):
		rotation.Previous = PreviousInvalid
	default:
		return rotation, fmt.Errorf("new token is in place, but the previous one could not be revoked: %w", err)
	}
	return rotation, nil
}
