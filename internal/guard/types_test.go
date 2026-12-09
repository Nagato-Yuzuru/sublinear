package guard_test

import (
	"errors"
	"testing"

	"github.com/Nagato-Yuzuru/sublinear/internal/guard"
)

func TestParseCategory(t *testing.T) {
	t.Parallel()

	known := map[string]guard.Category{
		"triage": guard.CategoryTriage, "backlog": guard.CategoryBacklog, "unstarted": guard.CategoryUnstarted,
		"started": guard.CategoryStarted, "completed": guard.CategoryCompleted, "Completed": guard.CategoryCompleted,
		"canceled": guard.CategoryCanceled, "duplicate": guard.CategoryDuplicate,
	}
	for name, want := range known {
		if got, err := guard.ParseCategory(name); err != nil || got != want {
			t.Errorf("ParseCategory(%q) = %v, %v; want %v", name, got, err, want)
		}
	}
	for _, name := range []string{"", "done", "In Review"} {
		if _, err := guard.ParseCategory(name); !errors.Is(err, guard.ErrInvalidCategory) {
			t.Errorf("ParseCategory(%q) error = %v, want ErrInvalidCategory", name, err)
		}
	}
}

func TestLabelNameIgnoresCase(t *testing.T) {
	t.Parallel()

	if !guard.LabelName("Agent").Is("agent") || guard.LabelName("agent").Is("agents") {
		t.Error("LabelName.Is does not compare names without regard to case")
	}
}

func TestIssueAgentMayMoveTo(t *testing.T) {
	t.Parallel()

	top, child := guard.Issue{}, guard.Issue{HasParent: true}
	for _, c := range guard.CategoryValues() {
		if !child.AgentMayMoveTo(c) {
			t.Errorf("a child issue may not move to %v; an agent finishes its own sub-issues", c)
		}
		if got, want := top.AgentMayMoveTo(c), c != guard.CategoryCompleted; got != want {
			t.Errorf("top-level issue to %v: allowed = %v, want %v", c, got, want)
		}
	}
}

func TestWorkflowResolve(t *testing.T) {
	t.Parallel()

	w := guard.Workflow{
		{ID: "s1", Name: "Done", Category: guard.CategoryCompleted},
		{ID: "s2", Name: "Backlog", Category: guard.CategoryStarted}, // named after another category
	}
	tests := []struct {
		ref  guard.StateRef
		want guard.Category
		ok   bool
	}{
		{"Done", guard.CategoryCompleted, true},
		{"done", guard.CategoryCompleted, true},
		{"s1", guard.CategoryCompleted, true},
		{"backlog", guard.CategoryStarted, true}, // the status wins over the category name
		{"canceled", guard.CategoryCanceled, true},
		{"Shipped", guard.CategoryUnspecified, false},
		{"unspecified", guard.CategoryUnspecified, false}, // the zero value is not one of Linear's categories
	}
	for _, tc := range tests {
		if got, ok := w.Resolve(tc.ref); got != tc.want || ok != tc.ok {
			t.Errorf("Resolve(%q) = %v, %v; want %v, %v", tc.ref, got, ok, tc.want, tc.ok)
		}
	}
}

func TestOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		origin    guard.Origin
		signature string
		label     guard.LabelName
	}{
		{guard.Origin{Host: "mac", Repo: "oxc", Branch: "main"}, "\n\n---\n*mac · oxc@main*", "repo:oxc"},
		{guard.Origin{Host: "mac", Repo: "oxc"}, "\n\n---\n*mac · oxc*", "repo:oxc"}, // detached HEAD
		{guard.Origin{Host: "mac"}, "\n\n---\n*mac*", ""},
	}
	for _, tc := range tests {
		if got := tc.origin.Signature(); got != tc.signature {
			t.Errorf("%+v Signature = %q, want %q", tc.origin, got, tc.signature)
		}
		if got, ok := tc.origin.RepoLabel(); got != tc.label || ok != (tc.label != "") {
			t.Errorf("%+v RepoLabel = %q, %v; want %q", tc.origin, got, ok, tc.label)
		}
	}
}

func TestLabels(t *testing.T) {
	t.Parallel()

	ls := guard.Labels{"Agent", "kind:build"}
	if !ls.Has("agent") || ls.Has("repo:oxc") {
		t.Errorf("Has is wrong for %v", ls)
	}
	if got := ls.With("AGENT"); len(got) != 2 {
		t.Errorf("With added a label already present: %v", got)
	}
	if got := ls.With("repo:oxc"); len(got) != 3 || len(ls) != 2 {
		t.Errorf("With = %v (receiver now %v), want a new three-label set", got, ls)
	}
}
