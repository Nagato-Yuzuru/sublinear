---
name: work-issue
description: >-
  Execute and close out Linear issues. Use when picking up an issue, driving
  sub-issues through their lifecycle, escalating blockers or decisions to the
  person's Linear Inbox or another agent, or proving completion at In Review.
---

# Work and Close Out Linear Issues

## 1. Reality-check the card on pickup

- Treat every claim in the issue and thread as a point-in-time snapshot. Read the issue, its comments (`list_comments`), and any visual attachments (`extract_images` or `get_attachment`), then verify every claim against current `HEAD` / `main (<sha>)`.
- Check whether the `agent` label is still present (unconfirmed agent-authored spec; pause for human confirmation if an unresolved `[TODO: owner decision]` or one-way door blocks safe execution) or already removed (human-verified spec).
- Move the card to `In Progress` and set `delegate` to `"me"` while keeping the human `assignee` intact.

**Completion criterion:** Every discrepancy between the card's description and current `<branch> (<sha>)`, plus every open comment or `[TODO: owner decision]`, is accounted for before production edits begin.

## 2. Run sub-issues as autonomous checkpoints

- When a card spans multiple verifiable units without sub-issues yet, file standalone sub-issues under `parentId` (following `write-issue`).
- Own the full lifecycle of sub-issues directly. Move each sub-issue through `In Progress` to `Done` (`Completed`) once its verification gates pass, or `Canceled` with a one-line reason comment if superseded, keeping routine sub-step churn out of the person's Inbox.

**Completion criterion:** Every sub-issue's status matches verified repository state.

## 3. Route escalations to Inbox or another agent

- **Reach the person's Linear Inbox**: `@displayName` inside an issue `description` is silent in Linear and sends no notification. Whenever a blocker, `[TODO: owner decision]`, or missing workspace label requires the person, post a **`save_comment` mentioning `@<displayName>`** (resolved from the card's `assignee`, creator, or `list_users`) and ensure the person is set as `assignee`. Limit the comment to three items:
  1. **Blocker / Fork**: exact constraint or failure observed (`file:line` or command output).
  2. **Candidates**: viable options with trade-offs and your recommendation.
  3. **Decision needed**: the single answer or action that unblocks work.
- **Collaborate with another agent**: Write cold-handoff state onto the card first (`write-issue`), set `delegate` to the target app while keeping the human `assignee` (or `@mention` the app in a comment), and wire `blocks` / `blockedBy` dependencies.

**Completion criterion:** The person has an Inbox-notifying comment with a decision-ready prompt, or the target agent holds `delegate` with standalone cold-handoff context.

## 4. Close out with high-density proof

- **Sub-issue task** (when working only a single sub-issue): move the sub-issue to `Done` and post a terse proof comment.
- **Top-level issue**: move the issue to `In Review` (keeping `agent` intact; moving top-level cards to `Done` or `Canceled` and removing `agent` belong to the person's acceptance) and post a closing `save_comment` mentioning `@<displayName>` so it lands in their Inbox.
- Structure the closing comment for fast human verification, skipping preambles and chronological narration:
  - **Reality check & design delta**: Any differences found between the description and `main (<sha>)`, the smallest structural view of the change (diff-sketch, call/file tree, or state transitions), and any plausible first design that failed and why.
  - **Evidence**: Concrete before/after proof (failing-then-passing test names, exact verification gates run with key output, or visuals uploaded via `prepare_file_upload`).
  - **State & merge danger**: Branch or PR stack status, **Door** (one-way or two-way) and **Blast radius**, any RFC or sibling issues updated or ready to close, and the 1 to 2 points requiring human judgement.

**Completion criterion:** All acceptance gates pass, a sub-issue is `Done` or a top-level issue sits in `In Review` with `agent` intact, and the closing comment delivers structural delta, observable proof, and an Inbox `@mention`.
