# Installing smith

`smith` ships as a single static binary with no runtime dependencies. It runs on
your machine as a control surface, and `machine setup` installs a matching copy
onto each box it provisions ([smith on the box](./on-box.md)).

The current release is **`v0.2.0`**.

> **Fetch with `curl`, not your browser.** smith is unsigned. A browser stamps
> every download with a quarantine flag, so macOS Gatekeeper then refuses to run
> it; `curl` and `wget` don't set that flag, so a curled binary runs untouched.
> The commands below are the supported path for exactly this reason. If you did
> download through a browser, see [Gatekeeper](#gatekeeper-macos).

## Download a release

Run the command for your platform in an **empty directory**. The `v0.2.0` archive includes `LICENSE` and `README` files that could overwrite files in a checkout. Move the binary to a directory on your `PATH` afterwards. On macOS or Linux, prefer a directory you own, such as `~/.local/bin`, so [smith update](#update-smith) can replace the binary.

**macOS** (Apple silicon):

```sh
curl -L https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_darwin_arm64.tar.gz | tar xz
```

**macOS** (Intel):

```sh
curl -L https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_darwin_amd64.tar.gz | tar xz
```

**Linux** (x86-64):

```sh
curl -L https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_linux_amd64.tar.gz | tar xz
```

**Linux** (ARM64):

```sh
curl -L https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_linux_arm64.tar.gz | tar xz
```

**Windows** (x86-64) — download the zip, then extract it (modern `tar` on
Windows 10+ handles zips):

```sh
curl -L -O https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_windows_amd64.zip
tar -xf smith_0.2.0_windows_amd64.zip
```

Confirm it: `smith version` should print `0.2.0`.

These one-liners are for the first install, and for every install on Windows. Once smith is on your `PATH`, [`smith update`](#update-smith) moves it to a newer release.

## Update smith

On macOS and Linux, `smith update` replaces your smith with the latest release, then offers to bring every box in your inventory to the same version:

```sh
smith update                     # the latest release
smith update --version v0.2.0    # a named release, even an older one
smith update --boxes             # upgrade every box without asking
smith update --yes               # the same: --yes answers every [y/N] question
```

It downloads the archive for your platform and its `checksums.txt` from GitHub, and aborts on a checksum mismatch, with no retry. The new binary is written beside the old one and renamed over it, so a failure before the rename leaves the old smith working. When `smith` on your `PATH` is a symlink, the file it points to is replaced and the link stays.

smith never escalates to `sudo`. If you cannot write to the directory smith lives in, such as a root-owned `/usr/local/bin`, `smith update` names the directory and changes nothing. Make the directory yours, or reinstall smith into one you own, such as `~/.local/bin`.

Once the local binary is replaced, smith restarts as the new version and lists your boxes in one question:

```text
Upgrade 3 boxes (alpha, beta, dev) to 0.3.0? [y/N]
```

When your smith is already on that release, `smith update` says `local smith is already 0.3.0`, replaces nothing, and goes straight to the same question, so re-running it upgrades boxes you skipped. A release older than `smith update` itself cannot upgrade boxes: smith installs it, says so, and prints the `smith machine upgrade <box>` command for each box instead of asking.

A yes converges each box in turn, the way [`smith machine upgrade`](./on-box.md#machine-upgrade) does. A box that cannot be reached is reported and the rest still go ahead. A no, or a run with no terminal attached and neither `--boxes` nor `--yes`, upgrades nothing and prints the `smith machine upgrade <box>` command for each box instead. The run ends with one line per box (upgraded, already current, failed or skipped), and exits non-zero if any box failed, even though the local update succeeded.

`smith update` refuses on Windows: download the new release with the one-liner [above](#download-a-release) instead. It also refuses on a box, whose smith version is driven from the operator's machine: run `smith update` there, or `smith machine upgrade <box>`.

## First step: `smith init`

With smith on your `PATH`, scaffold its config home on your machine:

```sh
smith init
smith blueprint check personal
```

`smith init` creates `~/.smith/` and writes three commented starters. It fills in your Git identity in `preferences.yaml` from your global Git config when available. Run `smith blueprint check personal` to see how those preferences combine with `blueprints/personal.yaml`.

The loop file `~/.smith/loop.yaml` starts with work and review unset. To choose a work agent immediately, use one of these commands in place of plain `smith init`. Replace `example` with a model your agent supports.

```sh
smith init --agent codex
smith init --agent codex --model example --effort high
```

Either command creates a preset named `codex` and assigns it to `roles.work`. Review stays off until you assign a preset to `roles.review`. Omitting `--model` or `--effort` lets the agent choose its default.

You can rerun `smith init` to create missing files. It reports existing files as left alone, so edit `loop.yaml` directly to change your choices.

When you are ready, `smith machine setup <login>@<host> --blueprint personal` provisions a box. See [Blueprints and preferences](./blueprints.md) and [Provisioning a box](./provisioning.md).

## Verify the checksum

The `curl | tar` one-liners are the fast path. To verify first, download the
archive to disk instead of piping it, check it against `checksums.txt`, then
unpack — shown here for macOS Apple silicon (substitute your archive name):

```sh
curl -L -O https://github.com/byranZA/smith/releases/download/v0.2.0/smith_0.2.0_darwin_arm64.tar.gz
curl -L -O https://github.com/byranZA/smith/releases/download/v0.2.0/checksums.txt

shasum -a 256 -c checksums.txt --ignore-missing   # macOS
sha256sum   -c checksums.txt --ignore-missing     # Linux

tar xzf smith_0.2.0_darwin_arm64.tar.gz
```

`--ignore-missing` verifies just the archive you downloaded and skips the rest.
Expect a single `... : OK` line.

## Install with `go install`

If you have the Go toolchain (1.26+, matching smith's `go.mod`), build and
install from the module tag directly:

```sh
go install github.com/byranZA/smith/cmd/smith@v0.2.0
```

This resolves the tag, builds from source, and stamps the version from the
module path — `smith version` still reports `0.2.0`, with no ldflags involved.
The binary lands in `$(go env GOBIN)` (or `$(go env GOPATH)/bin`); make sure
that's on your `PATH`.

## Build from source

To build from a checkout instead:

```sh
make build   # produces ./bin/smith
```

A binary built this way reports `smith version` as `dev` — it carries no release
tag. Use `curl` or `go install` for a version-stamped build.

> **A dev build cannot install smith onto a box.** `machine setup` puts a smith
> binary on the box by having it fetch the release matching *your* version, and
> there is no `dev` release — so a from-source build bootstraps a box through
> every phase and then fails at the `install` stage alone. `--smith-version <tag>`
> names a released version to install instead, but that released smith will then
> refuse to relay commands from your dev build, because both sides must match.
> See [smith on the box](./on-box.md#contributing-a-dev-build-cannot-install).

Working on smith itself, rather than just building it? See
[Working on smith](./development.md).

## Gatekeeper (macOS)

If you downloaded through a browser and macOS refuses to open smith — *"smith
cannot be opened because the developer cannot be verified"* — clear the
quarantine flag the browser set, then run it:

```sh
xattr -d com.apple.quarantine ./smith
```

Or just re-fetch with a `curl` one-liner above, which never sets the flag in the
first place.

## Windows / SmartScreen

The Windows story is weaker than the macOS one. SmartScreen keys off
*reputation* as well as Mark-of-the-Web, so a freshly published unsigned binary
can be flagged even when fetched with `curl`, and reputation only builds with
downloads over time. If SmartScreen blocks it, choose **More info → Run anyway**.

## Compatibility

smith is **`v0.x` — there is no compatibility promise.** Flags, config, and
behavior may change between releases without notice. Pin to an exact tag rather
than tracking `latest`. The one exception is the JSON documents the read verbs print under `--json`: renaming or removing a field, or changing the fixed set of tokens a field holds, bumps that document's `schema_version` and is announced in the release notes (`smith help json`, [ADR-0029](./adr/0029-a-json-document-is-a-versioned-contract.md)).

Local smith and on-box smith must be the **same version**: every relayed command
declares the version it was built by, and on-box smith refuses a mismatch.
`smith machine upgrade <box>` converges a box to your version, and `smith update` offers to converge every box once it has updated your own smith — see [smith on
the box](./on-box.md).
