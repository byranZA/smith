# Blueprints and preferences

A **blueprint** declares what kind of box smith builds: which repos it carries,
which runtimes it installs, which files land where, how it is reached. It is
desired state — you re-run setup and smith converges the box to it — and one
blueprint instantiates many boxes.

**Preferences** are the other half: what belongs to *you* rather than to a kind
of box.

Both are optional. Everything smith reads from them can still come from a flag
or fall back to a built-in default.

Worked examples ship with smith and are checked by its test suite, so they
cannot drift out of the schema:

- [`docs/examples/blueprints/acme.yaml`](./examples/blueprints/acme.yaml)
- [`docs/examples/blueprints/loop-box.yaml`](./examples/blueprints/loop-box.yaml) — the smallest box that clones a private repo and runs the loop
- [`docs/examples/preferences.yaml`](./examples/preferences.yaml)
- [`docs/examples/adapters/`](./examples/adapters/) — provider adapters on
  their own, explained field by field in [Provider adapters](./providers.md)

Run `smith init` to create commented starters for `preferences.yaml`, a blueprint named `personal` and your [loop file](./install.md#first-step-smith-init). Smith leaves existing files alone. Fill in the preferences and blueprint using the examples, then run `smith blueprint check personal`.

## The config home

Everything lives under `~/.smith/`:

```text
~/.smith/
  preferences.yaml      # yours, across every box
  loop.yaml             # your presets, roles and limits across repositories
  blueprints/
    acme.yaml           # selected as `acme`
    prod.yaml
  cache/
    boxes.json          # the box inventory: machine-local, gitignored
```

The directory is meant to be committed and shared — that is why no secret value
is ever written into it (see [References, not
values](#references-not-values) below). `cache/` is machine-local and stays out
of the commit; it holds the [box inventory](./inventory.md), the name → address
book smith writes when a setup succeeds.

smith creates `~/.smith/` on its **first write** into it — `smith init`, or
registering a box — and never on a read: `blueprint check` validates without creating anything. The
creation also puts `cache/` into the config home's `.gitignore`, **appending**
to a `.gitignore` you already keep rather than rewriting it.

A blueprint's **name is its filename without the extension**. `acme.yaml` on
disk is the blueprint `acme`, and smith refuses `acme.yaml` as a name rather
than accepting two spellings of one blueprint.

You can also keep a blueprint outside the config home and name it by path.
Anything containing `/`, or starting with `~` or `.`, is a path used verbatim;
anything else is a name resolved under `~/.smith/blueprints/`.

## Which half does a value belong in?

The separating test: **if you built a completely different box tomorrow, should
this value follow?**

Your provider account follows. The name you commit under follows. A list of
repos does not.

Mechanically, preferences hold **fixed-key fields only** — `access`,
`terminal`, `workspace`, `provider`, `git`. The open-ended collections —
`repos`, `placements`, `packages`, `groups`, `tools`, `env` — are **blueprint-only**, and
writing one into `preferences.yaml` is an error.

The reason is reproducibility. A box records which blueprint it was built from
and records nothing about your preferences, so the blueprint pointer has to be
enough to rebuild the box. If repos could come from preferences, a teammate who
clones your `~/.smith` and builds the same blueprint could get a different set
of repos while both boxes truthfully report the same blueprint.

## Precedence

Every field resolves down one chain, most specific first:

**CLI flag → blueprint field → preference → built-in default**

It is resolved **per field**. A blueprint pinning `access` does not wipe the
`workspace` your preferences set.

The built-in defaults are `access: public`, `terminal: tmux`,
`workspace: ~/workspace`.

`terminal` is a one-value choice: `tmux` is the only value, and the terminal every session runs under. Any other value is refused by `blueprint check`.

### Every resolved field reaches the box

Given `--blueprint`, `machine setup` resolves the chain on your machine and stages the result onto the box as the **staged resolution**, `/etc/smith/resolved.json`, beside the verbatim blueprint (see [Config staging](./on-box.md#config-staging)). On-box smith reads `access`, `terminal`, `workspace` and the git identity from there and resolves nothing itself, so the box acts on exactly what `blueprint check` showed you, including a `workspace` set only in your preferences. `provider` is not staged: it is `machine create`'s concern, resolved on your machine. A changed field reaches the box on the next `machine setup`.

Changing `workspace` changes where clones and sessions land from then on. The clones under the old root stay where they are, and nothing reports them: the orphans step scans only the current root.

### The provider block replaces wholesale

One field breaks the per-field rule. A **provider block is a coherent
description of one provider's CLI** — its `create`, `list` and `destroy`
templates, the environment it `requires`, how it stamps and reads back a
marker, how identity is extracted from its JSON. Merging it field by field
would hand one provider's `requires` and `extract` to another provider's
`create`, and the mismatch would surface only when you tried to create a box.

So: a blueprint that names `provider` **at all** replaces the preference block
entirely, and a blueprint silent on `provider` inherits it entirely. Nothing is
taken from both.

### The adapter itself

The rest of the block — the three templates, the four placeholders smith
substitutes, `requires`, `ssh_key`, `marker`, `record` and `extract` — is one
page of its own: [Provider adapters](./providers.md). It covers what an adapter
is, that it is optional, and the worked examples in
[`docs/examples/adapters/`](./examples/adapters/): two verified against a real
provider (both DigitalOcean) and one, `hcloud`, explicitly not.

## Checking before you build

```sh
smith blueprint check              # validate ~/.smith/preferences.yaml alone
smith blueprint check acme         # validate preferences + the blueprint `acme`
smith blueprint check ./team.yaml  # validate a blueprint kept outside ~/.smith
```

`check` writes nothing, touches no box, and needs no network — it answers *what
would setup actually do?* before any box exists. Exit 0 valid, exit 1 invalid or
not found; the resolved configuration goes to stdout and any refusal to stderr,
so the two compose separately.

`--json` prints the resolved configuration, each value with its origin, as one JSON document on stdout. Problems move into the document and the exit code stays 1; a blueprint that cannot be found prints nothing on stdout. `smith help json` documents its shape.

The success case is the resolved configuration, with where each value came
from:

```
$ smith blueprint check acme
blueprint "acme" is valid (/home/ada/.smith/blueprints/acme.yaml)
every reference it declares resolves on this machine

resolved configuration:
access:     tailscale (blueprint)
terminal:   tmux (blueprint)
workspace:  ~/workspace (blueprint)
provider:   doctl (blueprint, replacing the preference)
git:
  user_name:  Ada Lovelace (blueprint)
  user_email: ada@acme.example (blueprint)
repos:
  acme-api (git@github.com:acme/api.git)
    base: develop
    tools:
      node: 22
    env:
      ACME_DB_PASSWORD: file:~/.secrets/acme/db-password
      ACME_REGION: literal:eu-central
    placements:
      file:~/.secrets/acme/api.env -> packages/api/.env (converge, 0600)
      file:~/fixtures/acme.sql -> seed.sql (once, 0644)
  web (git@github.com:acme/web.git)
    base: main
    placements:
      file:~/.secrets/acme/web.env -> .env.local (converge, 0600)
packages:
  ripgrep
  jq
  postgresql-client
  docker.io
  docker-compose-v2
groups:
  docker
tools:
  go: 1.23
  node: 20
env:
  ANTHROPIC_API_KEY: file:~/.secrets/acme/anthropic-key
  GITHUB_TOKEN: env:GH_TOKEN
  LOG_LEVEL: literal:debug
placements:
  file:~/.secrets/acme/id_forge -> ~/.ssh/id_forge (converge, 0600)
  file:~/.config/acme/agent-instructions.md -> ~/.config/acme/agent-instructions.md (once, 0644)
```

A repo's `placements` also reach [local loop runs](./loop.md#task-worktree-placements). Off a box, the loop finds the blueprints in your config home that declare a repo whose `url` names the same repo as your checkout's `origin` (SSH and HTTPS forms match, ignoring case and `.git`), and copies each placement's `to` path from your checkout into every task worktree, with the same `mode` and `perms`. The `from` is not read there. On Windows only the read-only bit of `perms` takes effect, and a read-only placement cannot be replaced by a later `converge`.

check also resolves every `env:` and `file:` reference the blueprint declares — each placement source and env value, at the box and in each repo — exactly as `machine setup` will, and says whether they all resolve on this machine. When some don't, it lists each one with its scope and the reason, as setup's refusal would, and prints no value:

```text
$ smith blueprint check acme
blueprint "acme" is valid (/home/ada/.smith/blueprints/acme.yaml), but `smith machine setup` from here would refuse it:
2 reference(s) will not resolve on this machine:
  ~/.ssh/id_forge from file:~/.secrets/acme/id_forge: read what this placement source names: read secret file "~/.secrets/acme/id_forge": open /home/ada/.secrets/acme/id_forge: no such file or directory
  GITHUB_TOKEN from env:GH_TOKEN: read what this blueprint value names: environment variable "GH_TOKEN": secret reference resolved to nothing
```

An unresolved reference still exits 0: a blueprint is also checked where no box will be set up from it, such as CI or a teammate's machine, and there `file:~/.secrets/…` never resolves. `literal:` values are not references and are never listed among them; an empty one, `literal:` with nothing after it, is listed under its own heading, `literal value(s) declare nothing`, since setup refuses it too.

Fixed-key fields carry the origin of their value; the collections are
blueprint-only, so they are printed as the blueprint declared them. A repo
appears under the name it resolves to — its own, or the last segment of its
clone URL — which is the directory it lands in under the workspace. A field
nobody declared and smith has no default for, such as a git identity, is left
out rather than shown empty. The one exception is `provider`, which reads
`none declared`.

`--access public|tailscale` overrides both the blueprint and your preferences,
which is how you see the top of the precedence chain at work:

```
$ smith blueprint check acme --access public
...
access:     public (flag)
```

The failure case is every problem in the document at once, in the order they
appear, so you fix the file in one pass rather than one line per run:

```
$ smith blueprint check ./bad.yaml
./bad.yaml: blueprint is invalid:
  line 2: unknown field "terminals"
  access: "wireguard" is not recognised here: smith knows "public" and "tailscale"
  repos[0]: a repo needs a url naming the remote to clone
```

## Validation is strict

A key the schema does not define is an **error**, not a warning. A desired-state
document that quietly ignores what you wrote is the worst available failure
mode: nothing tells you the field did nothing.

Three further rules sit on top of the structural pass. Each closes a hole that
otherwise fails *silently* — the reasoning is recorded in
[ADR-0006](./adr/0006-the-blueprint-config-surface.md):

- **Schema field names are reserved inside `tools` and `env`.** A misindented
  `base:` or `url:` would otherwise become a phantom tool or environment
  variable. The rule is case-sensitive, so a real environment variable named
  `URL` or `MODE` is untouched.
- **A placement destination must match the scope it was declared in.** A
  box-scoped placement writes an absolute or `~`-relative path; a repo-scoped
  one is worktree-relative.
- **Every value naming a secret must parse as a known reference scheme.**

- **Each `groups` entry must be a group name, declared once.** A name follows Debian's `adduser` rule for a system group: lowercase letters, digits, `-` and `_`, starting with a letter or `_`, optionally ending in `$`. A repeated entry is refused by name.

One rule spans both files, so it is checked after precedence has run: **a git
identity and a box placement to `~/.gitconfig` are refused together**, because
both claim that file. Choose one and drop the other.

## References, not values

A blueprint points *at* a secret; it never contains one. Every `env` value and
every placement `from` is a `scheme:argument` reference:

| Reference      | Means                                                   |
| -------------- | ------------------------------------------------------- |
| `env:VAR`      | read `VAR` from the environment smith runs in            |
| `file:PATH`    | read the contents of `PATH` on your machine              |
| `literal:TEXT` | the text itself                                          |

A value with no scheme is refused, and an unknown scheme is named as unknown —
`LOG_FORMAT: "json:pretty"` fails as an unknown scheme rather than being taken
as a literal. `literal:` is not valid as a placement source.

`file:` expands a leading `~/` to your home directory; `~user` is refused. A placement source is placed byte for byte, so a key keeps its final newline, while an `env` value read through `env:` or `file:` is trimmed of surrounding whitespace.

This does not stop you committing a secret. It makes doing so **deliberate**,
and makes `grep -r 'literal:'` a complete audit.

References are resolved **on your machine** when `machine setup --blueprint`
runs, and the values are staged onto the box in plaintext under `/etc/smith/`
(see [Config staging](./on-box.md#config-staging)). A changed value reaches the
box on the next `machine setup`, not on `workspace converge`.

## Groups

`groups` lists existing groups the smith user joins on the box, such as the `docker` group that lets it run `docker` without `sudo`:

```yaml
packages:
  - docker.io
  - docker-compose-v2
groups:
  - docker
```

- **A group comes from a package.** smith never creates one: a group the box does not hold fails the workspace's groups step, so declare the package that creates it.
- **Membership is add-only.** Dropping a group from the blueprint leaves the smith user in it, as dropping a package leaves it installed.
- **There is no denylist.** The smith user already has passwordless `sudo`, so no group grants it anything new.

Membership reaches new logins only, and a running tmux server keeps the groups it started with. [The workspace stage](./workspace.md#groups) says what that means for sessions.

### Docker needs nothing declared

If the box has Docker, the blueprint says nothing about its published ports: a `packages` entry such as `docker.io`, and `docker` under `groups` to run it without `sudo`, are all it declares. The workspace stage's docker step runs on every converge and makes ports a container publishes without an address default to loopback, so they stay behind the firewall. It may restart the Docker daemon, and networks that exist keep their old binding until recreated (`docker compose down`, then `up`). An explicit `0.0.0.0` binding is still public. [The workspace stage](./workspace.md#docker) has the detail.

## smith knows no service by name

smith **places files and exports environment variables**. That is the entirety
of its credential story. It provisions no credential for GitHub, GitLab,
Anthropic or npm — the moment it did for GitHub it would owe GitLab, `gh`
version skew, and a choice between auth modes. The two places smith knows a
service by name are [the loop](./loop.md), which reads GitHub Issues through
your own authenticated `gh` and holds no credential of its own
([ADR-0012](./adr/0012-the-repo-file.md)), and the workspace stage's docker step, which knows Docker by name because Docker routes around the firewall smith sets up, and takes no credential either ([ADR-0026](./adr/0026-published-docker-ports-default-to-loopback.md)).

The concrete consequence, worth reading twice:

> A blueprint that declares `GITHUB_TOKEN: env:GH_TOKEN` and clones over
> `https://github.com/acme/api.git` **will not authenticate.** git does not read
> that variable; it needs a credential helper configured to use it. smith will
> not notice, will not warn, and the clone will fail on the box.

What does work is worked end to end in the next section. Whichever path you take, the declaration is yours and it is visible in the blueprint. The first-run cost is real, and the docs and examples are how it is paid.

## A box that can clone and run the loop

A box that runs [the loop](./loop.md) on a private repo needs three things from its blueprint: a way for git to clone and push, a token `gh` can read the tracker with, and the agent's own credential. [`docs/examples/blueprints/loop-box.yaml`](./examples/blueprints/loop-box.yaml) is the whole of it, filled in; this section says why each line is there.

### Default path: HTTPS and one token

One token covers the clone, the push and the tracker. The SSH path needs a key and GitHub's host keys on top of that same token.

- **The token** is a fine-grained personal access token on the blueprint's repos with **contents** and **issues**, both read/write. Add **pull requests** write only if a repo's own prompt has agents open PRs; the loop itself pushes work branches and never opens one. The loop only checks that it can read the tracker, so a token without write access first shows up at the first `smith:working` mark, not at setup.
- **Declare it as `GH_TOKEN`** in box `env`, the variable `gh` reads first. It can't be confused with a `GITHUB_TOKEN` your own shell already holds.
- **Never source it from `gh auth token`.** That puts your own broad token on the box in place of a narrow one chosen on purpose ([ADR-0009](./adr/0009-provisioned-secrets-sit-in-plaintext.md)).
- **`gh` is a box-level tool** (`gh: latest` under `tools`). The clone runs as `mise exec -- git …` before any repo's own tools are in scope, so a `gh` declared on a repo isn't there yet. smith installs neither `gh` nor any agent unless the blueprint declares it.
- **A placement wires git to `gh`.** git ignores `GH_TOKEN`; it needs a credential helper. Keep this file on your machine and place it at `~/.config/git/config`, which git reads beside `~/.gitconfig`. The [git identity](#validation-is-strict) owns `~/.gitconfig`, so a placement there is refused beside one.

  ```ini
  [credential "https://github.com"]
      helper =
      helper = !gh auth git-credential
  ```

  The empty `helper =` clears any helper set before it, so `gh` is the only one asked.

**Prefer `file:` over `env:`** for the token and every other secret. An `env:VAR` reference takes whatever `VAR` holds in your shell when `machine setup` runs, and that fails silently in both directions:

- **You forget to export the box's value.** If your shell already holds the variable for its own use, setup resolves *that* value with no error and stages it onto the box: usually a broader credential than the one meant for it.
- **You source a file to set the box's values.** That terminal now carries the box's credentials instead of yours, and later commands in it run as the wrong identity.

A `file:` reference depends on nothing in your shell, and the variable's name on the box is independent of anything on your machine. Keep `env:` for values you really mean to take from your current environment. The examples keep secrets under `~/.secrets/<blueprint>/`, outside the config home.

How the token reaches each shell on the box is in [What a shell on the box gets](./on-box.md#what-a-shell-on-the-box-gets): a session holds it, and a `git push` typed in a plain SSH shell gets it through the `gh` shim.

### The agent's credential

Declare the loop's agent under the blueprint's box-level `tools`. For Google Antigravity, uncomment `agy: latest` and its `tools:` key in the personal starter, or add the entry to your existing tools. Run `smith machine setup dev --blueprint personal` to apply that blueprint to an existing box named `dev`. Smith installs agy only when you declare it.

The agent needs a way to sign in on the box. For a subscription that way is a login made on the box itself:

```sh
smith machine auth dev claude
```

`machine setup` checks the agents declared in box and repo tools, counting each agent once. It offers login only for a recognised signed-out status. Decline the offer or run without a terminal and smith prints the command for later, such as `smith machine auth dev agy`. A missing login never fails setup.

The agent CLI manages your login credentials on the box. Smith connects Claude and agy directly to your terminal for login. With `claude auth login`, paste back the code from your browser.

For Codex, smith runs `codex login --device-auth`. During login, smith streams stdout and stderr to your terminal and keeps a temporary copy of both in memory. If the login fails, smith checks that copy for a timeout. When device auth times out, smith explains how to enable it in your ChatGPT account.

For login and status, smith uses the box home's mise environment when box tools declare the agent. If only repo tools declare it, smith uses the first such repo in blueprint order. A repo-specific `ANTHROPIC_API_KEY` there can suppress the Claude login offer. The loop runs each agent in its task worktree, so another repo can use different credentials.

For Google Antigravity, `smith machine auth dev agy` runs `agy login --no-browser` on the box. Open the link in your browser and paste the code directly into agy's prompt. The official CLI handles Google OAuth and stores the login on that box. Sign in separately on each box with your own individual entitlement. [Google Antigravity terms, sections 4 and 6](https://antigravity.google/terms/)

Smith reads `agy login --status` without making a model request. A recognised Google OAuth login with exit 0 appears as `agy: signed in · no end date known` with no expiry warning. A recognised signed-out message with exit 1 appears as `agy: not signed in`. Unknown methods, contradictory exits and unavailable status commands give `agy: sign-in could not be read`. Both human and JSON status omit the account identifier.

- **Forms:** `smith machine auth <box> <agent>` always runs the login, over an existing one too. `smith machine auth <box>` shows each agent's sign-in and offers login only for agents reporting signed out. It skips signed-in and unreadable states.
- **Refusals:** an agent the box doesn't carry, and an agent with no login of its own (`pi`), are refused by name; `pi` takes a credential in the box `env`. A login that exits unsuccessfully exits non-zero.
- **No terminal is a usage error.** `machine auth` hands your terminal to the login, so run it from one.
- **A credential in the box `env` wins.** `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN` takes precedence over the login, which smith warns of and still succeeds.

`smith machine status` shows a line per agent, such as `claude: signed in · ends 2027-01-15`, and its JSON document has an `agents` section ([`smith help json`](../internal/cli/help_json.md) has the shape). The line is the agent CLI's own claim, not a test of the login.

**Agent credentials are the alternative** to a login on the box for agents that support them. They are references smith knows nothing about: it places them and never checks them.

| Agent | Credential, and where it goes | How to get it |
| --- | --- | --- |
| `claude` | `ANTHROPIC_API_KEY` in box `env`; or a `CLAUDE_CODE_OAUTH_TOKEN` you made yourself, in box `env` | an API key from the Anthropic console; or `claude setup-token`, which you run and reference yourself |
| `codex` | `CODEX_API_KEY` in box `env`, with codex's env-key loading turned on; or an `auth.json` made for this box alone, placed `from: file:~/.secrets/<blueprint>/codex/auth.json` `to: ~/.codex/auth.json`, `mode: once`, `perms: "0600"` | an API key from the OpenAI platform; or `CODEX_HOME=~/.secrets/<blueprint>/codex codex login`, a login used by no other machine |

Both vendors recommend API keys for automation: see [Anthropic's legal and compliance page](https://code.claude.com/docs/en/legal-and-compliance) and [OpenAI's CI/CD auth guide](https://learn.chatgpt.com/docs/auth/ci-cd-auth.md).

- **A placed codex `auth.json` uses `mode: once`** because codex rewrites the file when it refreshes its token, and `converge` would overwrite that with your stale copy. The cost: setup never replaces the file, so to change it, delete it on the box and run `machine setup` again.
- **Never place your own machine's login.** A login made for one machine and copied to another is likely to stop working at its first refresh; make the file for the box alone.
- **A model belongs to its agent.** Your loop file names each agent with its model in a [preset](./loop.md#presets-and-roles), and `--agent codex` builds a one-off preset that takes no model from the loop file, so a claude model never reaches codex.
- **Codex ignores `OPENAI_API_KEY`.** Only `CODEX_API_KEY`, with env-key loading on, overrides a stored login, so an `OPENAI_API_KEY` in box `env` does nothing for codex. [OpenAI's CI/CD auth guide](https://learn.chatgpt.com/docs/auth/ci-cd-auth.md) covers the setting.
- Other adapters, such as `pi`, read their own credential; declare it the same way.
- smith checks no agent credential. A bad one first shows up when the loop's first agent fails, and the stop report then names `smith machine auth <box> <agent>` if the cause is a sign-in problem.

### Alternative path: SSH

Clone over `git@github.com:…` instead, with two placements:

- **A dedicated key** at `~/.ssh/id_ed25519`, `perms: "0600"`. ssh tries that name by default; a key at any other name needs an `ssh_config` entry too.
- **GitHub's host keys** at `~/.ssh/known_hosts`, `mode: once`, or the first, non-interactive clone stops at the host-key prompt. Build the file from `ssh_keys` in `https://api.github.com/meta`, each line prefixed `github.com `, and check it against [GitHub's published fingerprints](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints) rather than trusting a bare `ssh-keyscan`.

The loop still reads the tracker through `gh`, so this path needs the token and box-level `gh` as well. [`acme.yaml`](./examples/blueprints/acme.yaml) clones over SSH.

## House style

Blueprints are written **uniformly expanded**: one key per line, list entries
written out rather than folded into inline `{ from: ..., to: ... }` maps. Octal
`perms` are quoted, so YAML keeps `"0600"` a string.

This is presentation only. YAML parses both spellings identically and smith
cannot enforce it, which is exactly why the examples and this page are what
carry it.
