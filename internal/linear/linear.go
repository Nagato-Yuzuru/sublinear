// Package linear reads Linear workspace state through the tools of Linear's
// MCP server, turning their text results into values.
package linear

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
)

// ErrResult marks a tool result the client cannot use: a tool-level error, or
// content that is not the JSON text the tool is known to return.
var ErrResult = errors.New("unusable result")

// appEmailDomain is the address Linear gives every OAuth app user.
const appEmailDomain = "@oauthapp.linear.app"

// Caller calls a tool on Linear's MCP server.
type Caller interface {
	CallTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

// Client reads workspace state. It implements [guard.Linear].
//
// Every method returns the caller's error, wrapped, when the call itself
// fails, and [ErrResult] when the tool answers with an error or with
// something other than the JSON it is known to return.
type Client struct {
	caller Caller
}

// New returns a client that reads through caller.
func New(caller Caller) *Client {
	return &Client{caller: caller}
}

// Viewer is the identity a connection acts as.
type Viewer struct {
	Name  string
	Email string
}

// IsApp reports whether the identity is an OAuth app, not a person.
func (v Viewer) IsApp() bool {
	return strings.HasSuffix(v.Email, appEmailDomain)
}

// Viewer returns the identity the connection acts as.
func (c *Client) Viewer(ctx context.Context) (Viewer, error) {
	var who struct {
		User struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"user"`
	}
	if err := c.read(ctx, "whoami", map[string]any{}, &who); err != nil {
		return Viewer{}, err
	}
	return Viewer{Name: who.User.Name, Email: who.User.Email}, nil
}

// Issue implements [guard.Linear].
func (c *Client) Issue(ctx context.Context, id guard.IssueRef) (guard.Issue, error) {
	var issue struct {
		ParentID string `json:"parentId"`
		TeamID   string `json:"teamId"`
	}
	if err := c.read(ctx, "get_issue", map[string]any{"id": string(id)}, &issue); err != nil {
		return guard.Issue{}, err
	}
	return guard.Issue{HasParent: issue.ParentID != "", Team: guard.TeamRef(issue.TeamID)}, nil
}

// Workflow implements [guard.Linear].
func (c *Client) Workflow(ctx context.Context, team guard.TeamRef) (guard.Workflow, error) {
	var statuses []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := c.read(ctx, "list_issue_statuses", map[string]any{"team": string(team)}, &statuses); err != nil {
		return nil, err
	}
	out := make(guard.Workflow, len(statuses))
	for i, s := range statuses {
		category, err := guard.ParseCategory(s.Type)
		if err == nil && category == guard.CategoryUnspecified {
			err = guard.ErrInvalidCategory
		}
		if err != nil {
			return nil, fmt.Errorf("list_issue_statuses: %w: status %q: %v", ErrResult, s.Name, err)
		}
		out[i] = guard.Status{ID: s.ID, Name: s.Name, Category: category}
	}
	return out, nil
}

// LabelExists implements [guard.Linear]. A retired label does not exist.
func (c *Client) LabelExists(ctx context.Context, name guard.LabelName) (bool, error) {
	var page struct {
		Labels []struct {
			Name      guard.LabelName `json:"name"`
			RetiredAt string          `json:"retiredAt"`
		} `json:"labels"`
	}
	if err := c.read(ctx, "list_issue_labels", map[string]any{"name": string(name)}, &page); err != nil {
		return false, err
	}
	for _, label := range page.Labels {
		if label.Name.Is(name) && label.RetiredAt == "" {
			return true, nil
		}
	}
	return false, nil
}

// read calls tool and decodes its JSON text result into out. The caller's
// own errors pass through, wrapped; everything else is [ErrResult].
func (c *Client) read(ctx context.Context, tool string, args map[string]any, out any) error {
	res, err := c.caller.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if len(res.Content) == 0 {
		return fmt.Errorf("%s: %w: no content", tool, ErrResult)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return fmt.Errorf("%s: %w: content is %T, not text", tool, ErrResult, res.Content[0])
	}
	if res.IsError {
		return fmt.Errorf("%s: %w: %s", tool, ErrResult, text.Text)
	}
	if err := json.Unmarshal([]byte(text.Text), out); err != nil {
		return fmt.Errorf("%s: %w: %v", tool, ErrResult, err)
	}
	return nil
}
