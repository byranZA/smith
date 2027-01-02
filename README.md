# smith

Smith is a CLI that turns GitHub issues into a branch you can review. Pick an issue and a coding agent. Smith gives the agent a separate Git worktree for each task, checks GitHub for completion and pushes the work branch as tasks close.

**Try it in a local checkout** or **run it on a VPS**. Smith can set up a fresh Ubuntu server, install your tools and clone your repos. Start a run over SSH and close your laptop. The agent keeps working on the server.

[Try one issue locally](#try-one-issue-locally) · [Set up a VPS](docs/first-box.md) · [Browse the docs](docs/README.md)

![You start a run over SSH. Smith runs the agent on your VPS, pushes the work branch and posts a report on GitHub.](docs/images/remote-run.svg)

## Try one issue locally

[Install smith](docs/install.md#download-a-release) and open a checkout of a GitHub repo you trust. You'll need Git, an authenticated GitHub CLI (`gh`) and a signed-in coding agent. This example uses Claude Code. You can also use [another supported agent](docs/loop.md#agents).

Pick a small, open issue such as “Fix the broken install link”. Give it the `ready-for-agent` label and make sure it has no open blockers. Replace `42` with its number.

```sh
smith version
gh auth status
smith init
smith loop list 42
```

Look for your issue on the `next:` line. This preview creates no branches and starts no agent. `smith init` creates the required loop file if it is missing. The next command chooses the agent for this run.

**Interactive work, unattended work and review request maximum permissions.** Upgrading smith can remove individual command approvals even on your personal machine. The agent can reach your files, credentials and other repos. For isolation, run the whole loop in a dedicated container, VM or machine with scoped credentials.

Work with the agent in your terminal. **This run can still update GitHub issues**, including posting a report and closing the task. `--no-push` keeps the work branch local. A worktree separates Git changes but provides no isolation. Smith also runs any configured preparation commands outside the agent.

```sh
smith loop run 42 --interactive --agent claude --no-push
```

When the issue closes, use `git branch --list 'smith/*'` to find the work branch. For example, compare the fix with its base branch using this command.

```sh
git diff main...smith/42-fix-the-broken-install-link
```

If the issue stays open, the changes remain in the task worktree. Repeat the interactive run to continue. To choose your default agent and an optional reviewer, [set roles in your loop file](docs/loop.md#presets-and-roles).

## Work through a feature

Suppose issue **#42** describes a login flow. Add three GitHub sub-issues to turn it into a **spec**, a plan Smith can work through one task at a time.

| Task | Label | What happens |
| --- | --- | --- |
| #43 Build the login form | `ready-for-agent` | Smith starts here. |
| #44 Test the form | `ready-for-agent` | Mark it blocked by #43. Smith waits for #43 to close before assigning it. |
| #45 Check the copy | `ready-for-human` | Smith leaves this for you. |

Smith calls this process the **loop**. It checks GitHub after each attempt. By default, each closed task advances the same work branch and Smith pushes it to `origin`. When no task is available, the unattended run stops and comments on the spec. In this example the outcome is `waiting on human`. You can [pair on #45](docs/loop.md#--interactive) and open a pull request from the work branch.

![The work branch starts at main and advances in a straight line as #43 and #44 close. Smith pushes after each task.](docs/images/work-branch.svg)

## Run on a VPS

[Set up your first box](docs/first-box.md) to run the loop remotely or [start a development session](docs/sessions.md) for your own work. Once the box named `dev` has the repo `project` and Claude is signed in, run these commands from your laptop.

> **Interactive and unattended agents request maximum permissions.** On a box the agent can use passwordless sudo and reach other repos and provisioned secrets. Use a dedicated machine with scoped credentials for isolation. [Check agent permissions](docs/loop.md#agents) before you start.

```sh
smith loop run dev 42 --repo project --agent claude
smith session list dev
```

The first command returns when the session starts. Use the printed attach command to watch it read-only. You can disconnect and check the GitHub issue later. To pick up newly available tasks, start another run on the same spec.

## Documentation and project status

Smith is in early development. Pin an exact release. The [stable install](docs/install.md) targets **v0.2.0**. These docs follow the development branch, so check [the docs for your installed tag](https://github.com/byranZA/smith/tree/v0.2.0/docs) or `smith help` if a command differs.

- [Documentation index](docs/README.md) covers setup, configuration, commands and examples.
- [Loop reference](docs/loop.md) explains task selection, branches, retries and optional review.
- `smith help agents` gives coding agents a guide to driving the installed CLI. `smith help json` describes its machine-readable output.

Issues are welcome. Smith isn't accepting outside pull requests yet. See [Contributing](CONTRIBUTING.md) and [Working on smith](docs/development.md).

[Apache 2.0](LICENSE)
