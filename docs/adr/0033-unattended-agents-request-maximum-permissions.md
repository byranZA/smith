# The loop requests maximum permissions for every agent run

> Amends the meaning of fully autonomous in [ADR-0012](./0012-the-repo-file.md). Retains its decision to omit a permission setting.

## Context

An unattended run asks the operator nothing. Claude's auto mode meets that requirement while allowing a classifier to refuse actions. Codex and Antigravity already request bypass. [#716](https://github.com/byranZA/smith/issues/716) arose from a refusal in an interactive session. We have no confirmed case of that refusal blocking unattended work on a box.

During [#876](https://github.com/byranZA/smith/issues/876), Antigravity asked the operator to approve reading the task with `gh issue view`. [#877](https://github.com/byranZA/smith/issues/877) extended this decision to interactive runs. Operators pair with agents to make decisions, provide access and judge results. Approving each command adds friction even before that collaboration begins.

## Decision

**For interactive work, unattended work and review, smith asks each agent CLI for the maximum permissions it supports wherever the loop runs.** The operator chooses an environment where the agent can be trusted with that authority.

- For unattended runs, Claude uses `--permission-mode bypassPermissions`, Codex uses `exec --yolo`, Antigravity uses `--dangerously-skip-permissions` and Pi needs only `--print`.
- The same rule applies on the operator's machine, in a container and on a box. Running a stack changes nothing about agent permissions. The review prompt still tells the reviewer to leave the working tree and tracker alone.
- The CLI and environment enforce their own restrictions. [Claude's permission modes](https://code.claude.com/docs/en/permissions) illustrate why a request cannot guarantee every action will succeed. smith never retries in a weaker mode, works around a restriction or interprets vendor error text. Launch failures and non-zero exits follow [ADR-0020](./0020-the-loop-stops-on-a-broken-agent.md).
- An interactive run keeps the agent's terminal interface and the existing [interactive instructions](../../internal/loop/interactive.md). The agent checks its plan with the operator before changing code, asks about unresolved decisions, seeks approval before committing and closing, and shows its attempt report before closing. Task authors and repos can specify further checkpoints. These instructions rely on the agent following them. smith does not enforce them.

## Considered options

- **Allow tracker reads only.** An exception for `gh issue view` would address the first interruption while leaving routine work subject to different approval rules across agents.
- **Bypass only on a box.** An operator can dedicate a local environment to the same work. Location alone cannot tell smith what the operator trusts.
- **An operator setting for a more restrictive mode.** The agents offer different safeguards. The loop itself executes repo-defined preparation and stack commands outside the agent. A permission setting could give the operator a mistaken impression of what smith isolates. No flag, preference, blueprint field, repo setting or preset selects a mode.

## Consequences

Upgrading expands Claude's unattended authority and can remove command approvals from interactive runs even on a personal machine. The README, loop guide, command help and release notes must explain that `--interactive` offers collaboration with the same authority as unattended work. Those who need isolation can run the whole loop in a dedicated environment with scoped credentials.

A box is one trust boundary. The smith user has passwordless sudo and can reach other repos and [provisioned secrets](./0009-provisioned-secrets-sit-in-plaintext.md) on that box. Machine setup warns the operator without adding a confirmation prompt.
