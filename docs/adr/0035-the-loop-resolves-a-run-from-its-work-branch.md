# The loop resolves a run from its work branch

Amends [ADR-0013](./0013-the-loop-works-in-task-worktrees.md) and [ADR-0017](./0017-the-loop-starts-its-own-session-on-a-box.md).

## Context

In [#920](https://github.com/byranZA/smith/issues/920), box preflight derived a branch name from the current title and missed a longer name that the local loop found by number. Even an exact match on origin could be hidden by creating a local branch at the base. Locally, the checkout the operator happened to stand in could supply different instructions from the ones committed with the work.

## Decision

Local and box runs read the repo file and both prompts from the commit where the work branch will start the run. The operator’s loop file still supplies presets, roles and limits under [ADR-0034](./0034-the-operator-owns-the-loop-configuration.md).

The loop uses tracker relationships to identify the execution before applying repo-specific triage labels. A child task named alone shares its immediate parent spec’s work branch. A standalone task or spec uses its own number. If admission under the selected labels contradicts that identification, Smith stops and explains the disagreement.

An explicit `--branch` selects an exact name. Otherwise Smith looks for one distinct name by execution number across local branches and origin. Multiple names are ambiguous. Only a missing branch starts from the fetched base. An existing branch keeps its local tip when ahead, takes the origin tip when behind or present only there, and requires human reconciliation when the histories diverge. The base remains the comparison point for warnings and review.

Smith validates the selected commit before creating or advancing a work branch. A failed preflight leaves local branches and worktrees untouched. Startup checks that the expected local state still holds and fast-forwards a clean checkout when needed. A live session blocks startup. A stopped session can hand over its clean worktree. The box session starts the loop at the validated commit even if origin has advanced since preflight. An unexpected local change stops startup.

## Consequences

- `loop list` can fetch to inspect the same source a run would select. It leaves local branches and worktrees untouched.
- Uncommitted edits in the invoking checkout cannot change a run’s instructions. Changes a task commits to the repo file or prompts take effect on the next run. New tasks still start from the advancing work branch.
- An unfinished task keeps its own branch and worktree. Smith checks whether its commits can land when the task closes. A failed fast-forward still stops the run.
