# Agent guide

This guide is for an agent that drives smith: one that plans work and runs smith commands for the operator. An agent handed a task by the loop runs smith only through the smith tools its prompt lists (`smith tool …`).

Each verb's `--help` has its examples and the exit codes it returns. `smith help exit-codes` lists every code.

The read verbs take `--json` and print one JSON document on stdout instead of prose, for a program to parse. `smith help json` documents each document's shape and the change policy.

## Mental model

The operator brings a **box**, a fresh Ubuntu VPS. `smith machine setup` provisions it: a `smith` user, a firewall, hardened SSH, and smith itself installed on the box. From then on the operator names the box and runs smith verbs against it from their own machine. Verbs that work on a box relay to the box's own smith over SSH.

Work on a box happens in **sessions**: a `tmux` session in a worktree on one branch. A session has one **driver**, a human (`smith session start`) or the loop (`smith loop run <box> <issue>`). Attaching shows either live.

The **loop** works one spec to completion. You write a **spec** on GitHub and split it into **tasks**, one sub-issue each. The loop hands one task at a time to a coding agent, checks afterwards whether the task closed, and merges each task branch into the spec's **work branch**. It pushes that branch by default, and it reports how it ended as an **outcome**. The operator then reviews the work branch and proposes it back to the base branch.

## Glossary

- **Box**: the VPS smith provisions and the operator works on.
- **Session**: a `tmux` session in a worktree on one branch, on a box. The unit of work there.
- **Driver**: who acts in a session, a human or the loop. The verb that creates the session sets it.
- **Loop**: the driver that works one spec to completion, one task per agent run.
- **Spec**: the GitHub issue whose sub-issues are the tasks. The loop never hands a spec itself to an agent.
- **Task**: one unit of work, handed to an agent or a human. An agent gets exactly one task per run.
- **Work branch**: the spec's branch, the one branch the loop pushes. A human may commit to it before a run.
- **Task branch**: the branch one task is worked on, merged into the work branch once the task closes.
- **Outcome**: how a loop run ended, such as `complete`, `waiting on human`, `attempts exhausted`, `agent broken`, `review failed` or `review incomplete`.
- **Triage label**: the label saying what an issue is for: `ready-for-agent`, `ready-for-human` or `spec` by default.
- **Repo file**: `.smith/repo.yaml`, the optional shared preparation, stack, triage labels and push policy. Create it with `smith repo init`.
- **Stack**: the services a repo's checks need, declared as `stack:` with an `up` and a `down` command in the repo file. The loop brings it up before every attempt and the review, and takes it down however the run ends. A **stack lease** lets one run use a repo's stack at a time. Off a box it stays off unless `smith loop run` gets `--stack`.
- **Preset**: a named choice of agent (`agy`, `claude`, `codex` or `pi`) with optional model and effort, chosen whole from the operator’s loop file. Choose the work agent with `--agent` or `--preset` for the run, a task’s `preset:<name>` label or `roles.work` in the loop file. `--model` alone pins work to the work preset. `--effort` alone keeps task labels in effect.

## The issue shape the loop expects

- A **spec** is a GitHub issue with a sub-issue per task, in the order the loop should work them. A spec not yet split into tasks carries the `spec` triage label.
- Every task carries a triage label: `ready-for-agent` for one an unattended run may work, `ready-for-human` for one that needs a person present. A task with neither is not handed out.
- A task's **blockers** are its GitHub "blocked by" links, plus any issue named in a `## Blocked by` section of its body. A task is available when it is open, labelled `ready-for-agent` and every blocker is closed.
- The loop labels a task `smith:working` while an agent runs on it and removes the label afterwards. A task that used up its attempts is moved to `ready-for-human` and labelled `smith:failed`, with a comment saying where its worktree is. Moving it back to `ready-for-agent` sends it back to the loop. These two labels are signals for people; never set them by hand to steer the loop (`smith:reviewed` is the one exception, removed to review again).
- The operator turns on the **review** by setting `roles.review` in `~/.smith/loop.yaml`. An unattended run then reviews the work branch once, after the last task closes: one agent reads the whole branch and writes its findings to a file the loop reads, and the loop posts the review as a comment on the spec, files each finding as a task under it (labelled for an agent or a human as the finding says, in the order Spec, Standards, Quality), then labels the spec `smith:reviewed` and works the agent tasks it filed in the same run, without a second review. The reports name the filed tasks (`smith:reviewing` while it runs). A review that runs out of attempts without a valid findings file, or that commits or leaves changed files, ends the run `review failed` (no label left, a later run reviews again); a review agent that fails on every attempt or cannot start ends it `agent broken`. A `gh` failure while the loop files the findings, edits the review comment or marks the spec ends the run `review incomplete`: the comment is the ledger, and any later run on the spec finishes the filing from it with no review agent (an unparseable ledger stops the run). A child task run on its own and an `--interactive` run never review: a child task that leaves its spec complete and unreviewed ends its report with a hint that `smith loop run <spec>` reviews it (none when `roles.review` is unset). A standalone task reviews as a spec of its own on its own work branch: its review's tasks are filed as its sub-issues and worked in the same run, and the task itself stays closed. `--preset` and `--agent` pin the review to the run's preset. `--model` alone changes the review model and keeps the review agent. `--effort` changes the review effort too. A task's `preset:` label never chooses the review. `loop run --no-review` skips the review for one run: no mark is left, the run ends `complete` and its report says `not reviewed: `--no-review``; it is refused with `--interactive`. The review's prompt is built in: `smith loop prompt review` prints it, and saving that as `.smith/review.md` ejects it (an unknown placeholder there stops the run at start-up). A review on pi needs an ejected prompt pointed at a subagent tool, or `--no-review`, and stops at start-up otherwise. Remove `smith:reviewed` and delete the ledger comment by hand to review again.
- Read a child task together with its immediate parent spec. GitHub’s parent link takes precedence over a `Part of #<number>` line at the top of the task body. A standalone task’s body is the whole brief.

For a run on your machine or a box, use the triage labels in the work branch’s committed `.smith/repo.yaml`. Smith finds the branch from issue relationships first. A child named alone uses its immediate parent’s branch and runs without its siblings. A spec or standalone task uses its own number. If a child without children carries the selected spec label, Smith stops. Resolve the conflicting label or relationship before running again.

## Recipes

### Set up a box

Describe the box, check it offline, then provision it. The operator supplies the address of a fresh Ubuntu box they can reach as root or a passwordless-sudo user.

```sh
smith init
smith blueprint check personal
smith machine setup root@203.0.113.10 --name dev --blueprint personal
smith machine status dev
```

`machine setup` runs long and is safe to re-run. `machine status` reports drift and changes nothing.

### Start a loop on a spec and walk away

Local runs require `~/.smith/loop.yaml` even with an agent flag. Choose the agent for the starter preset with `--agent` when you run `smith init`. The `work` role uses that preset. Both `--model` and `--effort` are optional.

Interactive work, unattended work and review request maximum permissions even locally. Claude uses `--permission-mode bypassPermissions`. Mandatory CLI and environment restrictions still apply. Before starting a run, check that the operator trusts the agent with the whole environment, including other repos and credentials. A task worktree offers no isolation. Use a dedicated environment with scoped credentials for isolation. On a box the agent can use passwordless sudo and reach provisioned secrets. Use `--interactive` in a checkout to pair with the agent.

For example, to use Codex, create the loop file and start the run in a checkout of the repo. If the loop file already exists, `smith init` preserves it.

```sh
smith init --agent codex
smith loop run 42 --agent codex
```

`loop run <box>` starts a loop-driven session on the box and returns; the loop runs on without you. A run in a checkout without a box name runs in the foreground, on this machine. Commit `.smith/repo.yaml` and any ejected prompts to the work branch before running. Smith reads them from the same commit the first new task starts from, using the fetched base for a new branch. Each task starts with the work landed so far. Smith keeps the starting settings and prompts through review, including the prepare and stack commands. Changes a task commits to these files take effect on the next run. The operator’s loop file supplies presets, roles and limits.

### Use Google Antigravity

The operator can add `agy: latest` to the blueprint's box-level `tools` before setup. Setup offers login once for each agent that reports being signed out, even when both box and repo tools declare it. Without a terminal, setup prints the command for later. The operator signs in on the box through Google's browser and paste-code flow and can check the result with `smith machine status dev`.

```sh
smith machine auth dev agy
smith loop run dev 42 --repo app --agent agy
```

The run flag selects agy for every task and any enabled review. To choose it for one task, define a preset such as `agy: {agent: agy, effort: medium}` under `presets` and label the task `preset:agy`. Set `roles.work` or `roles.review` to the preset name to choose it for that role. Agy supports the built-in review.

Both modes use `--no-server --dangerously-skip-permissions`, so agy can write files and run shell commands without asking. Interactive work uses `--prompt-interactive`. Unattended work and review use `--print`. The operator controls access and supervises the run under [Google's terms](https://antigravity.google/terms/).

### Check on a run

```sh
smith session list dev
smith session attach dev app-smith-42-login-flow
smith loop list 42
```

`session list` shows each session's state and outcome. `session attach` watches a loop-driven session read-only. `loop list` shows each task's state on GitHub, where `smith:working` marks the one in progress.

### Pair on a ready-for-human task

Name the task on its own. The loop never works a `ready-for-human` task unattended; naming it at an interactive terminal is the consent.

```sh
smith loop run --interactive 44
```

The agent is attached to your terminal, on the same work branch and task worktree the loop would use. Closed, the task lands and is pushed. Left open, it stays yours.

### Commit a spec's design docs to its work branch before a run

Ask Smith which work branch a run would use. `loop list` may fetch from origin to preview the committed push policy and task availability. It validates the repo file and prompts at the starting commit and leaves local branches, checkouts and sessions untouched.

```sh
smith loop list 42
```

The `branch:` line names the work branch (`smith/<n>-<slug>`) and `base:` the branch a new one is cut from. If the branch does not exist yet, cut it from the base, commit the docs on it and push it to `origin`. Both `loop list` and `loop run` look for a unique branch matching the issue number across local branches and origin, even after a title change. A child named alone uses its immediate parent’s branch. If multiple names match, choose one with `--branch`. Pass `--branch` to `loop list` and `loop run` alike to use a branch of your own naming.

Before a run, commit or stash changes in any checkout of the work branch. Smith keeps a local-only or ahead tip. If origin is ahead, Smith validates the incoming instructions and completes preflight before fast-forwarding the branch and its clean checkout. If the histories diverge, reconcile them before running again. On a box, stop any live session on the branch first. The loop reuses a clean stopped worktree and starts at the commit validated in preflight, even if origin advances during startup. A retry resumes in its retained task worktree. If the task cannot fast-forward the work branch when it closes, Smith stops and keeps that task branch and worktree.

### The attempt report an ejected loop prompt asks for

The loop prompt takes `{{TASK_NUMBER}}`, `{{TASK_TITLE}}` and `{{REPORT_FILE}}`. The agent ends every attempt by writing its attempt report to `{{REPORT_FILE}}`, and the loop posts it as a comment on the task under a header it writes itself: that it is from smith, the attempt, and how it ended (closed at a commit, or left open). The agent neither comments on the task nor writes a `WIP:` note, and closes with `gh issue close {{TASK_NUMBER}}` and no comment. The report has two parts. **The task**, for whoever picks it up or reviews it: `## Done`, `## Deviations / skipped`, `## Left open` (only when the task is not closed) and `## For review`. **The environment** (the repo, its instructions, the prompt, the tools and checks, the machine), for whoever maintains the repo and its setup: `## Friction` and `## Recommendations`, each `None` when there is nothing to say. `{{REPORT_FILE}}` is optional: an ejected prompt without it gets no reports.

### The findings file an ejected review prompt must meet

The review agent never files issues, comments or labels: it writes a JSON file at `{{FINDINGS_FILE}}` and the loop files from it. The file is an object with a `findings` list and a `not_filed` list. Each finding has `axis` (`spec`, `standards` or `quality`), `severity` (`blocker`, `major` or `minor`), `title`, `who` (`agent` or `human`) and `body`, and optionally `blocked_by`, the 1-based positions in `findings` of the findings it depends on. Each `not_filed` entry has a `title` and a `summary`: a restructuring too large for one task, reported and never filed. With nothing found, write `{"findings": [], "not_filed": []}`. The loop refuses the whole file on any error, which fails that attempt.
