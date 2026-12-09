package guard_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
)

const signature = "\n\n---\n*mac · oxc@fix-parser*"

// fakeLinear is a workspace with one team, two issues, and one repo label.
type fakeLinear struct {
	err error
}

func (f fakeLinear) Issue(_ context.Context, id guard.IssueRef) (guard.Issue, error) {
	return guard.Issue{HasParent: id == "YUZ-CHILD", Team: "team-1"}, f.err
}

func (f fakeLinear) Workflow(context.Context, guard.TeamRef) (guard.Workflow, error) {
	return guard.Workflow{
		{ID: "s-done", Name: "Done", Category: guard.CategoryCompleted},
		{ID: "s-review", Name: "In Review", Category: guard.CategoryStarted},
		// A team may name a status after another category; the status wins.
		{ID: "s-shipped", Name: "Backlog", Category: guard.CategoryCompleted},
	}, f.err
}

func (f fakeLinear) LabelExists(_ context.Context, name guard.LabelName) (bool, error) {
	return name.Is("repo:oxc"), f.err
}

func newGuard(repo string, linear guard.Linear) *guard.Guard {
	return guard.New(func(context.Context) guard.Origin {
		if repo == "" {
			return guard.Origin{Host: "mac"}
		}
		return guard.Origin{Host: "mac", Repo: repo, Branch: "fix-parser"}
	}, linear)
}

type out struct {
	Body        string   `json:"body"`
	Description string   `json:"description"`
	Labels      []string `json:"labels"`
	Title       string   `json:"title"`
}

func decode(t *testing.T, raw []byte) out {
	t.Helper()
	var o out
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return o
}

// forwarded fails the test unless v lets the call through.
func forwarded(t *testing.T, v guard.Verdict) guard.Forward {
	t.Helper()
	f, ok := v.(guard.Forward)
	if !ok {
		t.Fatalf("verdict = %#v, want Forward", v)
	}
	return f
}

func TestApplyRewrites(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		repo string
		tool string
		args string
		want out
		note string // substring; empty means no note
	}{
		{
			name: "new comment is signed",
			repo: "oxc", tool: "save_comment",
			args: `{"issueId":"YUZ-1","body":"done"}`,
			want: out{Body: "done" + signature},
		},
		{
			name: "edited comment is left alone",
			repo: "oxc", tool: "save_comment",
			args: `{"id":"c1","body":"done"}`,
			want: out{Body: "done"},
		},
		{
			name: "new issue is signed and labelled",
			repo: "oxc", tool: "save_issue",
			args: `{"team":"YUZ","title":"T","description":"D","labels":["kind:build"]}`,
			want: out{Title: "T", Description: "D" + signature, Labels: []string{"kind:build", "agent", "repo:oxc"}},
		},
		{
			name: "labels the agent already gave are not duplicated or overridden",
			repo: "oxc", tool: "save_issue",
			args: `{"team":"YUZ","title":"T","labels":["Agent","repo:ruff-ty"]}`,
			want: out{Title: "T", Description: signature, Labels: []string{"Agent", "repo:ruff-ty"}},
		},
		{
			name: "missing repo label is reported, not invented",
			repo: "unknown", tool: "save_issue",
			args: `{"team":"YUZ","title":"T"}`,
			want: out{Title: "T", Description: "\n\n---\n*mac · unknown@fix-parser*", Labels: []string{"agent"}},
			note: `"repo:unknown" does not exist`,
		},
		{
			name: "outside a repository there is no repo label",
			repo: "", tool: "save_issue",
			args: `{"team":"YUZ","title":"T"}`,
			want: out{Title: "T", Description: "\n\n---\n*mac*", Labels: []string{"agent"}},
		},
		{
			name: "issue update is not signed",
			repo: "oxc", tool: "save_issue",
			args: `{"id":"YUZ-TOP","description":"D","state":"In Review"}`,
			want: out{Description: "D"},
		},
		{
			name: "child issue may be completed",
			repo: "oxc", tool: "save_issue",
			args: `{"id":"YUZ-CHILD","state":"Done"}`,
		},
		{
			name: "a category that is not completed",
			repo: "oxc", tool: "save_issue",
			args: `{"id":"YUZ-TOP","state":"started"}`,
		},
		{
			name: "explicit nulls mean absent",
			repo: "oxc", tool: "save_issue",
			args: `{"id":"YUZ-CHILD","state":"Done","labels":null,"parentId":null}`,
		},
		{
			name: "other tools pass through",
			repo: "oxc", tool: "save_document",
			args: `{"title":"T"}`,
			want: out{Title: "T"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			verdict, err := newGuard(tc.repo, fakeLinear{}).Apply(t.Context(), tc.tool, []byte(tc.args))
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			v := forwarded(t, verdict)
			got := decode(t, v.Args)
			if got.Body != tc.want.Body || got.Description != tc.want.Description ||
				got.Title != tc.want.Title || !slices.Equal(got.Labels, tc.want.Labels) {
				t.Errorf("args = %+v, want %+v", got, tc.want)
			}
			if (tc.note == "") != (v.Note == "") || !strings.Contains(v.Note, tc.note) {
				t.Errorf("note = %q, want substring %q", v.Note, tc.note)
			}
		})
	}
}

func TestApplyKeepsUntouchedArguments(t *testing.T) {
	t.Parallel()

	args := `{"issueId":"YUZ-1","body":"b","parentId":"c0","extra":{"n":1.50,"list":[null,true]}}`
	verdict, err := newGuard("oxc", fakeLinear{}).Apply(t.Context(), "save_comment", []byte(args))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	v := forwarded(t, verdict)
	var got map[string]jsontext.Value
	if err := json.Unmarshal(v.Args, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(got["extra"]) != `{"n":1.50,"list":[null,true]}` || string(got["parentId"]) != `"c0"` {
		t.Errorf("untouched arguments changed: %s", v.Args)
	}
}

func TestApplyRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args string
		want string
	}{
		{"completing a top-level issue by name", `{"id":"YUZ-TOP","state":"done"}`, "top-level"},
		{"completing a top-level issue by id", `{"id":"YUZ-TOP","state":"s-done"}`, "top-level"},
		{"completing a top-level issue by category", `{"id":"YUZ-TOP","state":"completed"}`, "top-level"},
		{"a status name outranks the category it resembles", `{"id":"YUZ-TOP","state":"backlog"}`, "top-level"},
		{"creating a completed top-level issue", `{"team":"YUZ","title":"T","state":"Done"}`, "top-level"},
		{"replacing labels on an existing issue", `{"id":"YUZ-TOP","labels":["x"]}`, "addLabels"},
		{"removing the agent label", `{"id":"YUZ-TOP","removeLabels":["Agent"]}`, "only the person"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v, err := newGuard("oxc", fakeLinear{}).Apply(t.Context(), "save_issue", []byte(tc.args))
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			r, ok := v.(guard.Reject)
			if !ok || !strings.Contains(r.Reason, tc.want) {
				t.Errorf("verdict = %#v, want a rejection mentioning %q", v, tc.want)
			}
		})
	}
}

func TestApplyErrors(t *testing.T) {
	t.Parallel()

	errDown := errors.New("linear down")

	malformed := map[string]string{
		"not an object":            `[1]`,
		"labels not a list":        `{"team":"YUZ","title":"T","labels":"agent"}`,
		"state not a string":       `{"id":"YUZ-TOP","state":7}`,
		"removeLabels not strings": `{"id":"YUZ-TOP","removeLabels":[1]}`,
	}
	for name, args := range malformed {
		t.Run("malformed arguments: "+name, func(t *testing.T) {
			t.Parallel()
			_, err := newGuard("oxc", fakeLinear{}).Apply(t.Context(), "save_issue", []byte(args))
			if !errors.Is(err, guard.ErrArguments) {
				t.Errorf("err = %v, want ErrArguments", err)
			}
		})
	}

	t.Run("lookup failure blocks the completion check", func(t *testing.T) {
		t.Parallel()
		_, err := newGuard("oxc", fakeLinear{err: errDown}).
			Apply(t.Context(), "save_issue", []byte(`{"id":"YUZ-TOP","state":"Done"}`))
		if !errors.Is(err, errDown) {
			t.Errorf("err = %v, want the lookup error", err)
		}
	})
}
