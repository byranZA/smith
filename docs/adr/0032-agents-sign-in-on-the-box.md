# Agents sign in on the box

> Adds a second exception to *credential-agnostic*, beside the tracker of [ADR-0012](./0012-the-repo-file.md). Amends [ADR-0020](./0020-the-loop-stops-on-a-broken-agent.md), whose stop report named no credential. Leaves [ADR-0009](./0009-provisioned-secrets-sit-in-plaintext.md) unchanged for agent credentials.

## Context

smith held no agent credential. The docs told the operator to run `claude setup-token` on their own machine and reference the token as `CLAUDE_CODE_OAUTH_TOKEN` in the box `env`, or to place their own `~/.codex/auth.json` on the box. Read on 2026-12-06, both vendors' docs push against that advice:

- Anthropic says developers "may not collect, store, or intermediate Claude.ai credentials or session tokens — sign-in to a Claude account must complete through Anthropic's own flow". It allows "an end user … signing in to the unmodified Claude Code binary with their own Claude subscription, including where a platform hosts Claude Code" ([legal and compliance](https://code.claude.com/docs/en/legal-and-compliance)).
- A Claude refresh token "works once, because the exchange replaces it", so a login copied from one machine to another is likely to revoke itself on the first refresh.
- OpenAI says "Use one `auth.json` per runner" and "Do not share the same file across concurrent jobs or multiple machines" ([CI/CD auth](https://learn.chatgpt.com/docs/auth/ci-cd-auth.md)).

## Decision

**A subscription login is made on the box, through the agent CLI's own flow, and smith never sees it.** An agent adapter knows how to start its CLI's login and how to ask the CLI which sign-in it is using. That knowledge is the second deliberate exception to *credential-agnostic*. Like the tracker, the adapter holds no credential.

- **`smith machine auth <box> [agent]`** relays over the SSH door with a TTY, as `session attach` does, to smith on the box ([ADR-0008](./0008-smith-runs-on-the-box.md)). smith on the box finds the agent CLI the way the loop does, so the login lands where the loop's agent reads it, and runs the CLI's own login:
  - claude runs `claude auth login`, and the operator pastes back the code from their browser.
  - codex runs `codex login --device-auth`.
  - With an agent named, the login always runs, including over an existing one. With none named, the command offers every agent on the box that isn't signed in.
  - Without a terminal it is a usage error.
- **The agents on a box** are the box-level and repo-level `tools` that name an adapter able to log in. `pi` cannot, and is refused by name.
- **`machine setup` ends by offering a login** for each of those agents that isn't signed in. Without a terminal it prints the `machine auth` command and still succeeds. A missing login never fails setup.
- **smith only reads login state.** It reads `claude auth status` and `codex login status` on the box:
  - `machine status` and its JSON document show each agent's sign-in, its method, and claude's end window where the CLI reports one.
  - `loop run` and `machine setup` warn without blocking when a claude login ends within 10 days.
  - smith warns, without blocking, when an agent credential in the box `env` takes precedence over the login.
  - Codex reports no end date, so it gets no warning.
- **The `agent broken` stop report names the fix for a sign-in problem.** For an agent that can log in, it adds a line saying that if the failure is a sign-in problem, `smith machine auth <box> <agent>` fixes it. smith does not try to recognise an auth failure in the agent's output, because that text belongs to the CLI and changes with its releases.
- **A sign-in status is the CLI's claim, not proof.** `claude auth status` passes a revoked credential (#297), so `machine status` repeats what the CLI says and never tests the login with a model request.
- **Agent credentials are unchanged.** An API key, a token the operator made with `claude setup-token`, or a box-only codex `auth.json` stays a reference in the box `env` or a placement, and smith knows nothing about it. smith never runs `setup-token` or captures its output.

## Considered options

- **Docs only: the operator SSHes in and logs in.** Rejected: setup would end with every box missing a step, and smith could not report sign-in state or say why an agent broke.
- **smith runs `claude setup-token` on the box and writes the token into `env`.** Rejected: smith would then capture and store a session token, which is the intermediation Anthropic's terms bar.
- **Keep copying the operator's own login.** Rejected: the vendors advise against sharing one login across machines, and refresh-token rotation makes it fragile.
- **A `login` verb.** Rejected in favour of `auth`, because "login" reads as logging in to the box.

## Consequences

- The docs, the starter blueprint and the worked examples stop suggesting a copied laptop login. They name the box login as the subscription path, document a self-made setup-token and a box-only codex `auth.json` as agent credentials, and add one neutral sentence saying both vendors recommend API keys for automation, with links to their pages.
- Turning on codex device auth is a setting in the operator's ChatGPT account, so smith prints how to enable it when `--device-auth` fails. The wording waits on a check against a real account.
- `loginExpiresAt` needs claude v2.1.318 or later. An older claude shows "end unknown" and is not gated.
- smith has no daemon, so a login that lapses between commands surfaces at the next smith command or as an agent failure.

## Amendment on 2026-12-30 — Google Antigravity

[Google's Antigravity terms, sections 4 and 6](https://antigravity.google/terms/), read on 2026-12-30, permit another harness to call the unmodified CLI through supported interfaces, including headless mode. They prohibit using Antigravity OAuth credentials outside its runtime, turning the harness into a raw model proxy and sharing individual entitlements across users. The operator remains responsible for what the agent can access and for supervising production use.

smith delegates whole tasks and reviews to `agy`. The operator signs in on the box through [`agy login --no-browser`](https://antigravity.google/docs/cli/reference/). Only the official CLI handles the Google authorization code and manages OAuth credentials. smith never copies a Google login between machines or uses it to call a model directly.

smith reads `agy login --status` and reports a recognised Google OAuth login with no known end date, a recognised signed-out response, or an unreadable status. It discards the account identifier. Other sign-in methods remain unreadable until smith recognises them.

Login commands inherit the terminal directly by default so smith need not buffer sign-in URLs. Only an adapter that diagnoses a specific login failure opts into copying terminal output in memory. Codex needs that copy for its device authentication timeout. Claude and agy do not.
