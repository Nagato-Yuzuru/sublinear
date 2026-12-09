// Package guard rewrites and vets the write calls an agent makes to Linear:
// it signs what the agent writes, labels what it creates, and keeps a few
// decisions with the person.
package guard

import (
	"context"
	"fmt"
)

// Linear answers the guard's questions about the workspace's current state.
type Linear interface {
	Issue(ctx context.Context, id IssueRef) (Issue, error)
	Workflow(ctx context.Context, team TeamRef) (Workflow, error)
	LabelExists(ctx context.Context, name LabelName) (bool, error)
}

// Guard vets tool calls. Create one with [New].
type Guard struct {
	origin func(context.Context) Origin
	linear Linear
}

// New returns a guard. origin reports where the session is working at the
// time of a call; linear answers questions about the workspace.
func New(origin func(context.Context) Origin, linear Linear) *Guard {
	return &Guard{origin: origin, linear: linear}
}

// Apply vets a call to tool. Tools the guard has no rule for are forwarded
// unchanged. Arguments that do not fit the tool are [ErrArguments]; other
// errors come from Linear.
func (g *Guard) Apply(ctx context.Context, tool string, args []byte) (Verdict, error) {
	c, err := parseCall(tool, args)
	if err != nil {
		return nil, err
	}
	return c.vet(ctx, g)
}

// mayMove decides whether the agent may move the issue to the state: the
// state is resolved in the team's workflow and the issue rules on it.
func (g *Guard) mayMove(ctx context.Context, issue Issue, state StateRef) (bool, error) {
	workflow, err := g.linear.Workflow(ctx, issue.Team)
	if err != nil {
		return false, fmt.Errorf("look up statuses of team %q: %w", issue.Team, err)
	}
	category, ok := workflow.Resolve(state)
	if !ok {
		return true, nil // a state that names nothing is Linear's to reject
	}
	return issue.AgentMayMoveTo(category), nil
}
