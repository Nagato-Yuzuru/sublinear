package guard

import (
	"slices"
	"strings"
)

// IssueRef names an issue the way Linear's tools accept: an identifier such
// as "YUZ-12", or an ID.
type IssueRef string

// TeamRef names a team: its name, key, or ID.
type TeamRef string

// StateRef names a workflow status the way save_issue accepts: a status
// name, a status ID, or a category name. The zero value means "not given".
type StateRef string

// LabelName is the name of an issue label. Linear compares label names
// without regard to case, and so does this type.
type LabelName string

const agentLabel LabelName = "agent"

// repoLabelPrefix starts the name of every label that says which repository
// an issue belongs to.
const repoLabelPrefix = "repo:"

// Is reports whether l and other name the same label.
func (l LabelName) Is(other LabelName) bool {
	return strings.EqualFold(string(l), string(other))
}

// isRepo reports whether l is one of the labels that say which repository an
// issue belongs to.
func (l LabelName) isRepo() bool {
	return len(l) >= len(repoLabelPrefix) && strings.EqualFold(string(l[:len(repoLabelPrefix)]), repoLabelPrefix)
}

// Labels is a set of label names.
type Labels []LabelName

// Has reports whether the set holds the label.
func (ls Labels) Has(want LabelName) bool {
	return slices.ContainsFunc(ls, want.Is)
}

// With returns the set with the label in it.
func (ls Labels) With(l LabelName) Labels {
	if ls.Has(l) {
		return ls
	}
	return append(slices.Clip(ls), l)
}

// namesRepo reports whether the set already says which repository the issue
// belongs to.
func (ls Labels) namesRepo() bool {
	return slices.ContainsFunc(ls, LabelName.isRepo)
}

// Origin is where a piece of writing comes from: the machine, and the
// checkout the session works in.
type Origin struct {
	Host   string
	Repo   string // short repository name; empty outside a repository
	Branch string
}

// Signature is the line appended to what the agent writes. Linear already
// shows the app as the author; the signature adds what Linear cannot know.
func (o Origin) Signature() string {
	parts := []string{o.Host}
	switch {
	case o.Repo != "" && o.Branch != "":
		parts = append(parts, o.Repo+"@"+o.Branch)
	case o.Repo != "":
		parts = append(parts, o.Repo)
	}
	return "\n\n---\n*" + strings.Join(parts, " · ") + "*"
}

// RepoLabel returns the label of the repository, if the origin is in one.
func (o Origin) RepoLabel() (LabelName, bool) {
	if o.Repo == "" {
		return "", false
	}
	return LabelName(repoLabelPrefix + o.Repo), true
}

// Issue is an issue's place in the work: under a parent or at the top, and
// in which team.
type Issue struct {
	HasParent bool
	Team      TeamRef
}

// AgentMayMoveTo reports whether an agent may put the issue in a status of
// the given category. Completing a top-level issue is the person's
// acceptance of the whole tree, so that one move is theirs.
func (i Issue) AgentMayMoveTo(c Category) bool {
	return i.HasParent || c != CategoryCompleted
}

// Status is one workflow status of a team.
type Status struct {
	ID       string
	Name     string
	Category Category
}

// Workflow is the set of statuses a team uses.
type Workflow []Status

// Resolve finds the category a state reference leads to, reading it the way
// save_issue does: a status's own name or ID first, then a category name.
// It reports false for a reference that names nothing.
func (w Workflow) Resolve(ref StateRef) (Category, bool) {
	for _, s := range w {
		if s.ID == string(ref) || strings.EqualFold(s.Name, string(ref)) {
			return s.Category, true
		}
	}
	category, err := ParseCategory(string(ref))
	return category, err == nil && category != CategoryUnspecified
}

// Verdict is the guard's decision about one call: [Forward] or [Reject].
//
//sumtype:decl
type Verdict interface{ isVerdict() }

// Forward lets the call through.
type Forward struct {
	// Args are the arguments to send, possibly rewritten.
	Args []byte
	// Note, when set, is shown to the agent after the tool's result.
	Note string
}

// Reject stops the call. Reason is shown to the agent in place of a result.
type Reject struct {
	Reason string
}

func (Forward) isVerdict() {}
func (Reject) isVerdict()  {}
