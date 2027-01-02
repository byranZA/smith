# The operator owns the loop configuration

## Context

A contributor running [#918](https://github.com/byranZA/smith/issues/918) committed a personal choice of work and review agents to the feature branch. Contributors can have different subscriptions, budgets and review practices. One may rely on a pull request review while another wants the loop to review every execution.

## Decision

[Spec #926](https://github.com/byranZA/smith/issues/926) moves presets, role assignments and limits into the operator’s `~/.smith/loop.yaml`. The repo keeps preparation, stack commands, triage labels and push policy. Smith rejects the retired keys with migration guidance. There is only one preset catalogue to resolve against.

A run requires a valid loop file, even with `--agent`. This makes a missing file visible before a remote run can use stale choices. The commented starter leaves agent selection explicit. An operator can supply `--agent` at initialisation to configure work immediately. Review stays off until the operator assigns its role.

A task’s `preset:<name>` label still selects a work preset by name. The operator labelling a complex task expects a particular preset. An unknown name stops an unpinned run before launch because falling back could hand that task to the wrong agent.

## Alternatives

Keeping repo defaults and adding personal overrides would require rules for colliding preset names and disabling inherited review. Putting the catalogue in a blueprint would require selecting a blueprint for ordinary checkouts and tying a change of agent to provisioning. A dedicated loop file lets the same choices follow an operator across checkouts and boxes.

## Consequences

Machine setup syncs the file when available. A relayed run brings the current file from the operator’s machine. A direct run on a box uses the last synced copy. Each run keeps its own snapshot from preflight through completion, so a later sync cannot change the reviewer partway through a run. One-run flags stay out of the saved copy.

This changes the ownership decisions in [ADR-0012](./0012-the-repo-file.md), [ADR-0022](./0022-presets-and-roles.md), [ADR-0025](./0025-the-loop-files-the-reviews-findings.md) and [ADR-0028](./0028-an-unattended-run-has-no-cap-unless-one-is-set.md). Existing installations need a coordinated upgrade. Smith’s own production repo file stays compatible with the installed binary until the operator cuts the release.
