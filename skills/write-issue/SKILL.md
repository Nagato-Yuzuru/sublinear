---
name: write-issue
description: >-
  Author or update Linear issues for cold handoff across harnesses. Use when
  filing an issue or spike, decomposing an RFC into sequenced sub-issues,
  revising a living spec, or checkpointing mid-flight progress onto an issue.
---

# Write Portable Linear Issues

## Cold-handoff standard

- Write every issue and checkpoint for a **cold reader** in another harness or future session with zero access to the current conversation.
- Anchor claims to durable pointers (branch, commit SHA, PR link, `file:line` or symbol names, and Linear relations `parentId`, `blocks`, `blockedBy`, `relatedTo`) instead of pasting code blocks that drift. Name the commit or branch checked at writing time so the next reader verifies live state before acting.
- Record rejected designs and dead ends alongside the chosen path so the next session skips known traps.
- Redact secrets, tokens, credentials, and private environment values.
- Omit manual origin footers and `agent` tags. `sublinear` appends `*host · repo@branch*` and attaches `agent` plus any existing `repo:<repo>` label automatically (relay any missing-label note from `sublinear` to the person rather than creating labels). Attach the repository's Linear `project` for owned codebases, or existing `repo:*` and `kind:*` labels for external OSS work.

## Card shapes

Match the structure to the kind of work:

- **Implementation unit**
  - `## Behavior` (or `## Problem` and `## Behavior`), stating the observable target behavior and invariants.
  - `## Context`, linking parent RFCs or issues, dated owner decisions, what changes in this unit versus later units, and any legacy symbols to delete or migrate.
  - `## Acceptance`, listing checkable, exhaustive completion criteria (observable outcomes, negative or mutation cases, RFC or doc updates, and exact verification gates).
- **Spike / design fork** (locking high-cost choices before production code)
  - `## Question`, naming each fork and the concrete candidates with their trade-offs.
  - `## Method`, bounding the experiment (where it runs, throwaway rules, and exact metrics or SLOs).
  - `## Done when`, naming where measurements land and which parent RFC records the owner decision.
- **RFC**
  - `## Summary`, `## Goals` and `## Non-goals`, `## Invariants` (`ID | Claim | Mechanism` table), design and policy tables, and `## Open questions` marking human decisions with `[TODO: owner decision]` and the concrete trade-off.
- **RFC decomposition**
  - Split into independently verifiable sub-issues (`Step 1/N` through `Step N/N` under `parentId`), front-loading any Spike card that locks high-cost forks, and wire `blocks` / `blockedBy` where order is strict. Give each sub-issue its own standalone `Behavior / Context / Acceptance` rather than deferring to the parent card.

## Living spec versus checkpoints

- **Living spec (`description` via `patch`)**: Keep `description` as the single authoritative spec so a cold reader never reconstructs scope across a long comment thread. When an owner decision changes scope, add a dated callout (`> [!NOTE] Owner decision of YYYY-MM-DD (<issue>): ...`) and strike through superseded items so history stays auditable.
- **Progress checkpoint (`save_comment`)**: When pausing, switching harnesses, or handing off partial work, post a comment stating verified git and test state (branch, commit SHA, passing or failing checks), what landed, dead ends ruled out, and the exact next entry point.

**Completion criterion:** Every created or updated issue stands alone for a cold reader in any harness, carries durable code pointers and checkable acceptance criteria, wires `project` and `parentId` / `blocks` relations accurately, and exposes zero secrets.
