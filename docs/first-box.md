# Run your first issue on a VPS

You'll start a coding agent from your laptop, disconnect and check the result on GitHub. This example calls the server `dev` and uses a repo named `project`. Substitute your own address, repo name and issue number throughout.

## Prepare your laptop and server

[Install a released smith binary](install.md#download-a-release) on your laptop. The server will fetch the matching version during setup. Have a fresh Ubuntu 24.04 VPS ready with SSH on port 22. Check that you can log in as root or a passwordless sudo user without a prompt. Read the [provisioning prerequisites](provisioning.md#prerequisites) before continuing.

```sh
smith init
```

Check your Git name and email in `~/.smith/preferences.yaml`. The agent needs an identity to commit.

## Tell Smith what to install

A **blueprint** is a YAML file describing the tools, files and repos you want on a box. Save the [loop blueprint](examples/blueprints/loop-box.yaml) as `~/.smith/blueprints/loop-box.yaml`. Replace the repo URL and base branch, then follow the [HTTPS setup](blueprints.md#default-path-https-and-one-token) to create the two files on your laptop.

- `~/.secrets/loop-box/gh-token` holds a GitHub token scoped to the repo with read and write access to contents and issues.
- `~/.secrets/loop-box/git-config` tells Git to use `gh` for HTTPS credentials. Without this helper, the token alone won't let Git clone a private repo.

Run `smith machine auth --help` to check whether your version supports agent login. If the command is missing, add a Claude credential to the blueprint before setup. For example, run `claude setup-token` locally and save its token in `~/.secrets/loop-box/claude-token`. Add this line under the existing `env` key, alongside `GH_TOKEN`, and skip the login step below.

```yaml
  CLAUDE_CODE_OAUTH_TOKEN: file:~/.secrets/loop-box/claude-token
```

Check the blueprint before provisioning.

```sh
smith blueprint check loop-box
```

Confirm the resolved repo and tools. If the output says setup would refuse the blueprint, fix each unresolved file or environment reference before continuing. This offline check cannot verify that GitHub accepts your token.

## Provision the box

Setup creates a `smith` user with your SSH key, disables root and password login, enables a firewall, installs Smith and prepares your workspace. This example uses public SSH. For a private connection, follow the [Tailscale setup](provisioning.md#provision-over-tailscale) first.

```sh
smith machine setup root@203.0.113.10 --name dev --blueprint loop-box
smith machine status dev
```

After setup, `dev` points to the address Smith verified. If you already signed in during setup, skip the next command. Otherwise, on versions with [agent login](blueprints.md#the-agents-credential), sign in from your laptop.

```sh
smith machine auth dev claude
```

## Start and watch a run

Choose an open, unblocked GitHub issue labelled `ready-for-agent`. The command below selects Claude for this run. If you use [shared repo settings](loop.md#the-repo-file), make sure they're pushed to the branch the box will read. Omit `--agent claude` to use the configured work preset.

> **Interactive work, unattended work and review request maximum permissions.** The agent can use passwordless sudo and reach other repos and provisioned secrets on the box. A task worktree provides no security boundary. Smith runs preparation and stack commands outside the agent. Use a dedicated box with scoped credentials and review [agent permissions](loop.md#agents). On your personal machine, an interactive agent can reach your files and credentials too. For local isolation, run the loop in a dedicated container or VM with scoped credentials.

```sh
smith loop run dev 42 --repo project --agent claude
smith session list dev
```

A successful start means the session is live. Copy the printed `smith session attach` command to watch it. Press `Ctrl-b` then `d` to detach from tmux. The run continues even if you disconnect.

When the session stops, check `OUTCOME` in `smith session list dev` or read the comment on the issue. If the task closed and the push succeeded, open a pull request from the reported work branch. Otherwise, [look up the outcome](loop.md#smith-loop-run) and rerun the same command once you've resolved the problem.
