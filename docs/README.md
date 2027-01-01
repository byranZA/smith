# Smith documentation

## Start here

| I want to… | Start with |
| --- | --- |
| See what Smith does | [How a GitHub issue becomes a branch](../README.md) |
| Try an agent in my checkout | [Preview an issue and work interactively](../README.md#try-one-issue-locally) |
| Keep a run going after I disconnect | [Run your first issue on a VPS](first-box.md) |
| Work on the box myself | [Start and attach to a session](sessions.md#the-working-loop) |
| Find out why a run stopped | [Outcomes and stop reports](loop.md#smith-loop-run) |
| Upgrade an existing installation | [Update Smith](install.md#update-smith) and [read the v0.3.0 upgrade guide](releases/v0.3.0.md#upgrading) |

For help matching your installed version, use a command's `--help`. Current builds also include `smith help agents` for coding agents, `smith help json` for automation and `smith help exit-codes` for scripts.

## Configuration and command reference

| Guide | What you'll find |
| --- | --- |
| [Installation](install.md) | Platform downloads, checksums, source builds and updates |
| [The loop](loop.md) | GitHub labels and blockers, work branches, agent permissions, presets, limits, preparation, stacks, Smith tools, attempt reports and review |
| [Blueprints and preferences](blueprints.md) | Repo and tool declarations, credentials, file placement and agent login |
| [Provider adapters](providers.md) | Create a server with your provider's CLI |
| [Provisioning](provisioning.md) | SSH prerequisites, Tailscale, hardening, memory and Docker ports |
| [Box inventory](inventory.md) | List, add, rename and forget boxes |
| [Workspace](workspace.md) | Apply changes to packages, tools, files and repo clones |
| [Sessions](sessions.md) | Start a worktree, watch an agent and check for unpushed work before teardown |
| [Smith on the box](on-box.md) | SSH relay, matching versions and machine upgrades |

## Examples

- [A full blueprint](examples/blueprints/acme.yaml) and matching [preferences](examples/preferences.yaml)
- [A box that clones a private repo and runs the loop](examples/blueprints/loop-box.yaml)
- Provider adapters for [doctl](examples/adapters/doctl.yaml), [doctl with a name marker](examples/adapters/doctl-name-marker.yaml) and [hcloud](examples/adapters/hcloud.yaml)

## Project and development

- [Release notes and documentation audits](releases/) explain what changed and how to upgrade.
- [Architecture decisions](adr/) explain the reasons behind Smith's behaviour.
- [Contributing](../CONTRIBUTING.md) explains how to report issues. [Working on smith](development.md) covers developer setup, checks and how changes land.
- [Agent workflows](agents/) cover the [issue tracker](agents/issue-tracker.md), [triage labels](agents/triage-labels.md), [domain docs](agents/domain.md) and [standards audit ledger](agents/standards-ledger.md).
- [Research](research/) collects primary sources used during development.
