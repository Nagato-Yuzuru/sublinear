package guard

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
)

// ErrArguments marks tool arguments that are not what the tool's schema describes.
var ErrArguments = errors.New("malformed arguments")

const (
	toolSaveIssue   = "save_issue"
	toolSaveComment = "save_comment"
)

const (
	rejectComplete = "sublinear: an agent does not complete a top-level issue. " +
		"Move it to In Review and mention the person in a comment; they accept the work."
	rejectReplaceLabels = "sublinear: on an existing issue use addLabels and removeLabels; " +
		"labels replaces the whole set and can drop labels the person relies on."
	rejectRemoveAgent = "sublinear: only the person removes the \"agent\" label; removing it means they verified the issue."
)

// call is a tool call as the guard understands it. Parsing decides which
// kind of call the arguments describe; each kind carries its own rules.
type call interface {
	vet(ctx context.Context, g *Guard) (Verdict, error)
}

// passthrough is a call the guard has no rule for.
type passthrough struct {
	args []byte
}

func (c passthrough) vet(context.Context, *Guard) (Verdict, error) {
	return Forward{Args: c.args}, nil
}

// commentCreate posts a new comment. It is signed.
type commentCreate struct {
	body string
	args object
}

func (c commentCreate) vet(ctx context.Context, g *Guard) (Verdict, error) {
	out, err := c.args.with(map[string]any{"body": c.body + g.origin(ctx).Signature()})
	if err != nil {
		return nil, err
	}
	return Forward{Args: out}, nil
}

// issueCreate creates an issue. It is signed, marked as the agent's, and
// filed under the repository the session works in.
type issueCreate struct {
	issue       Issue    // the place the new issue will have
	state       StateRef // zero when the call leaves the status to Linear
	labels      Labels
	description string
	args        object
}

func (c issueCreate) vet(ctx context.Context, g *Guard) (Verdict, error) {
	if c.state != "" {
		ok, err := g.mayMove(ctx, c.issue, c.state)
		if err != nil {
			return nil, err
		}
		if !ok {
			return Reject{Reason: rejectComplete}, nil
		}
	}

	origin := g.origin(ctx)
	labels, note, err := repoLabelled(ctx, g, c.labels.With(agentLabel), origin)
	if err != nil {
		return nil, err
	}
	out, err := c.args.with(map[string]any{
		"labels":      labels,
		"description": c.description + origin.Signature(),
	})
	if err != nil {
		return nil, err
	}
	return Forward{Args: out, Note: note}, nil
}

// repoLabelled returns the labels with the origin's repository label added,
// unless the agent chose a repo label itself. A label that does not exist in
// Linear is left off and explained in the returned note.
func repoLabelled(ctx context.Context, g *Guard, labels Labels, origin Origin) (Labels, string, error) {
	name, inRepo := origin.RepoLabel()
	if !inRepo || labels.namesRepo() {
		return labels, "", nil
	}
	exists, err := g.linear.LabelExists(ctx, name)
	if err != nil {
		return nil, "", fmt.Errorf("look up label %s: %w", name, err)
	}
	if !exists {
		return labels, fmt.Sprintf("sublinear: the label %q does not exist, so this issue has no repo label. "+
			"Tell the person; do not create the label yourself.", name), nil
	}
	return labels.With(name), "", nil
}

// issueUpdate changes an existing issue. It may not undo the person's
// markers, nor make the move that is theirs.
type issueUpdate struct {
	id             IssueRef
	state          StateRef // zero when the call does not change the status
	setsParent     bool     // the same call gives the issue a parent
	replacesLabels bool     // the call sets the whole label set
	removes        Labels
	args           []byte
}

func (c issueUpdate) vet(ctx context.Context, g *Guard) (Verdict, error) {
	if c.replacesLabels {
		return Reject{Reason: rejectReplaceLabels}, nil
	}
	if c.removes.Has(agentLabel) {
		return Reject{Reason: rejectRemoveAgent}, nil
	}
	if c.state == "" || c.setsParent { // a card being given a parent is not top-level
		return Forward{Args: c.args}, nil
	}
	issue, err := g.linear.Issue(ctx, c.id)
	if err != nil {
		return nil, fmt.Errorf("look up issue %s: %w", c.id, err)
	}
	ok, err := g.mayMove(ctx, issue, c.state)
	if err != nil {
		return nil, err
	}
	if !ok {
		return Reject{Reason: rejectComplete}, nil
	}
	return Forward{Args: c.args}, nil
}

// object is a tool's argument object with every value kept verbatim, so that
// rewriting one member cannot disturb the others.
type object map[string]jsontext.Value

// with returns the object encoded with the given members replaced.
func (o object) with(members map[string]any) ([]byte, error) {
	for key, value := range members {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("%w: encode %s: %v", ErrArguments, key, err)
		}
		o[key] = raw
	}
	out, err := json.Marshal(o, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("%w: encode: %v", ErrArguments, err)
	}
	return out, nil
}

// Pointers distinguish "absent or null" from a given value; a member of the
// wrong JSON type fails the parse.
type commentWire struct {
	ID   *string `json:"id"`
	Body string  `json:"body"`
}

type issueWire struct {
	ID           *string  `json:"id"`
	Team         TeamRef  `json:"team"`
	State        StateRef `json:"state"`
	ParentID     *string  `json:"parentId"`
	Labels       *Labels  `json:"labels"`
	RemoveLabels Labels   `json:"removeLabels"`
	Description  string   `json:"description"`
}

// parseCall turns a tool's raw arguments into the call they describe.
// Arguments that do not fit the tool are [ErrArguments].
func parseCall(tool string, args []byte) (call, error) {
	switch tool {
	case toolSaveComment:
		var w commentWire
		raw, err := decode(args, &w)
		if err != nil {
			return nil, err
		}
		if w.ID != nil { // an edit resends a body that is already signed
			return passthrough{args: args}, nil
		}
		return commentCreate{body: w.Body, args: raw}, nil

	case toolSaveIssue:
		var w issueWire
		raw, err := decode(args, &w)
		if err != nil {
			return nil, err
		}
		if w.ID != nil {
			return issueUpdate{
				id:             IssueRef(*w.ID),
				state:          w.State,
				setsParent:     w.ParentID != nil,
				replacesLabels: w.Labels != nil,
				removes:        w.RemoveLabels,
				args:           args,
			}, nil
		}
		var labels Labels
		if w.Labels != nil {
			labels = *w.Labels
		}
		return issueCreate{
			issue:       Issue{HasParent: w.ParentID != nil, Team: w.Team},
			state:       w.State,
			labels:      labels,
			description: w.Description,
			args:        raw,
		}, nil

	default:
		return passthrough{args: args}, nil
	}
}

// decode reads args twice: into the typed view the rules use, and into the
// verbatim object a rewrite starts from.
func decode(args []byte, view any) (object, error) {
	if len(args) == 0 {
		args = []byte(`{}`)
	}
	raw := object{}
	if err := json.Unmarshal(args, &raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArguments, err)
	}
	if err := json.Unmarshal(args, view); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArguments, err)
	}
	return raw, nil
}
