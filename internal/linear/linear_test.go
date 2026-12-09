package linear_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
	"github.com/Nagato-Yuzuru/sublinear/internal/linear"
)

// fakeCaller answers each tool with a canned result and records the calls.
// The canned texts are results captured from Linear's MCP server, trimmed.
type fakeCaller struct {
	results map[string]*mcp.CallToolResult
	err     error
	calls   []*mcp.CallToolParams
}

func (f *fakeCaller) CallTool(_ context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	f.calls = append(f.calls, params)
	if f.err != nil {
		return nil, f.err
	}
	return f.results[params.Name], nil
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func client(tool, result string) (*linear.Client, *fakeCaller) {
	f := &fakeCaller{results: map[string]*mcp.CallToolResult{tool: text(result)}}
	return linear.New(f), f
}

func TestViewer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		result  string
		want    linear.Viewer
		wantApp bool
	}{
		{
			name:    "app",
			result:  `{"user":{"id":"a6e6","name":"Claude Agent","email":"6d37@oauthapp.linear.app","isAdmin":false},"workspace":{"name":"W"}}`,
			want:    linear.Viewer{Name: "Claude Agent", Email: "6d37@oauthapp.linear.app"},
			wantApp: true,
		},
		{
			name:   "person",
			result: `{"user":{"id":"u1","name":"Yuzuru","email":"person@example.com","isAdmin":true}}`,
			want:   linear.Viewer{Name: "Yuzuru", Email: "person@example.com"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, _ := client("whoami", tc.result)
			got, err := c.Viewer(t.Context())
			if err != nil || got != tc.want {
				t.Fatalf("Viewer = %+v, %v; want %+v", got, err, tc.want)
			}
			if got.IsApp() != tc.wantApp {
				t.Errorf("IsApp = %v, want %v", got.IsApp(), tc.wantApp)
			}
		})
	}
}

func TestIssue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result string
		want   guard.Issue
	}{
		{
			name:   "child",
			result: `{"id":"YUZ-222","title":"T","status":"Backlog","labels":[],"parentId":"YUZ-210","team":"Yuzuru Solo","teamId":"aa80"}`,
			want:   guard.Issue{HasParent: true, Team: "aa80"},
		},
		{
			name:   "top-level, parent omitted",
			result: `{"id":"YUZ-289","title":"T","team":"Yuzuru Solo","teamId":"aa80"}`,
			want:   guard.Issue{Team: "aa80"},
		},
		{
			name:   "top-level, parent null",
			result: `{"id":"YUZ-289","parentId":null,"teamId":"aa80"}`,
			want:   guard.Issue{Team: "aa80"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, f := client("get_issue", tc.result)
			got, err := c.Issue(t.Context(), "YUZ-1")
			if err != nil || got != tc.want {
				t.Fatalf("Issue = %+v, %v; want %+v", got, err, tc.want)
			}
			if args, ok := f.calls[0].Arguments.(map[string]any); !ok || args["id"] != "YUZ-1" {
				t.Errorf("get_issue called with %v, want id YUZ-1", f.calls[0].Arguments)
			}
		})
	}
}

func TestWorkflow(t *testing.T) {
	t.Parallel()

	c, f := client("list_issue_statuses",
		`[{"id":"4100","type":"started","name":"In Review"},{"id":"f3f6","type":"completed","name":"Done"}]`)
	got, err := c.Workflow(t.Context(), "aa80")
	want := guard.Workflow{
		{ID: "4100", Name: "In Review", Category: guard.CategoryStarted},
		{ID: "f3f6", Name: "Done", Category: guard.CategoryCompleted},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Workflow = %+v, %v; want %+v", got, err, want)
	}
	if args, ok := f.calls[0].Arguments.(map[string]any); !ok || args["team"] != "aa80" {
		t.Errorf("list_issue_statuses called with %v, want team aa80", f.calls[0].Arguments)
	}
}

func TestWorkflowRejectsUnknownCategory(t *testing.T) {
	t.Parallel()

	c, _ := client("list_issue_statuses", `[{"id":"1","type":"paused","name":"On Hold"}]`)
	if _, err := c.Workflow(t.Context(), "aa80"); !errors.Is(err, linear.ErrResult) {
		t.Errorf("Workflow error = %v, want ErrResult: a category the guard cannot classify must not pass as not-completed", err)
	}
}

func TestLabelExists(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result string
		want   bool
	}{
		{"present", `{"labels":[{"id":"43d5","name":"repo:oxc","archivedAt":null}],"hasNextPage":false}`, true},
		{"present in another case", `{"labels":[{"id":"43d5","name":"Repo:OXC","archivedAt":null}]}`, true},
		{"absent", `{"labels":[],"hasNextPage":false}`, false},
		{"only a similar name", `{"labels":[{"id":"1","name":"repo:oxc-fork"}]}`, false},
		{"retired", `{"labels":[{"id":"0b42","name":"repo:oxc","retiredAt":"2026-09-10T08:17:11.539Z"}]}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, _ := client("list_issue_labels", tc.result)
			got, err := c.LabelExists(t.Context(), "repo:oxc")
			if err != nil || got != tc.want {
				t.Errorf("LabelExists = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestUnusableResults(t *testing.T) {
	t.Parallel()

	errDown := errors.New("connection lost")
	tests := []struct {
		name   string
		caller *fakeCaller
		want   error
	}{
		{"caller error passes through", &fakeCaller{err: errDown}, errDown},
		{"no content", &fakeCaller{results: map[string]*mcp.CallToolResult{"whoami": {}}}, linear.ErrResult},
		{"tool error", &fakeCaller{results: map[string]*mcp.CallToolResult{
			"whoami": {IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Entity not found"}}},
		}}, linear.ErrResult},
		{"not text", &fakeCaller{results: map[string]*mcp.CallToolResult{
			"whoami": {Content: []mcp.Content{&mcp.ImageContent{}}},
		}}, linear.ErrResult},
		{"not JSON", &fakeCaller{results: map[string]*mcp.CallToolResult{"whoami": text("Linear is down")}}, linear.ErrResult},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := linear.New(tc.caller).Viewer(t.Context()); !errors.Is(err, tc.want) {
				t.Errorf("Viewer error = %v, want %v", err, tc.want)
			}
		})
	}
}
