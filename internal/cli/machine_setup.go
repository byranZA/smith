package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/bootstrap"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/inventory"
	"github.com/byranZA/smith/internal/provider"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/secret"
	"github.com/byranZA/smith/internal/shipped"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/status"
	"github.com/byranZA/smith/internal/tailscale"
)

// smithLogin is the login a box smith has provisioned is reached as from now
// on. The bootstrap-in login is dead by the time setup finishes — hardening
// closes root logins — so the ongoing target is the smith user's, and it is
// the one smith proves before writing anything down.
const smithLogin = "smith"

// newSetupCmd builds `smith machine setup <login>@<host>`. It connects, runs the
// preflight gate, and on a pass runs the ordered mutating phases, streaming their
// live progress. The access layer resolves like any other field — --access,
// then the blueprint's, then the preferences', then public — and is read before
// the box is reached, because it decides whether Tailscale is prepared first.
// public leaves hardened SSH open on the public IP; tailscale joins the box to
// the operator's tailnet as a tag:smith node and closes public SSH once a live
// tailnet probe proves reach. --blueprint names the blueprint the box is built from, read
// through the config home resolve locates and staged onto the box. --name names
// the box, stamped onto its marker so the box records what the operator calls
// it and registered in the inventory so they can type it instead of an address.
//
// Once every phase has completed, the run drives the ordered pipeline of named
// stages that sit on top of a provisioned box: the access layer, the smith
// binary, the staged configuration and the workspace. --smith-version names the
// released smith the install stage puts on the box, for a build with no release
// of its own and for an operator pinning a box to an older smith.
//
// A run that gets all the way through ends by proving the target the box is
// reachable by from now on and registering it — the address setup used to print
// once and throw away — and then listing each agent's sign-in, offering a login
// for those not signed in.
func newSetupCmd(resolve homeResolver, exec connection.Exec, signIn setupSignIn, clock provider.Clock) *cobra.Command {
	var accessFlag, authKeyRef, blueprintName, boxName, boxTarget, smithVersion string
	cmd := &cobra.Command{
		Use:         "setup <login>@<host>",
		Annotations: verbTraits(false, true, false),
		Short:       "Provision, secure, and make a fresh box reachable",
		Long: `Connect to a box over its bootstrap login, run the preflight gate, then run
the phases that leave it provisioned, secured and reachable as the smith user,
and the stages on top: the access layer, the smith binary, the staged
blueprint and the workspace it declares. It records what it did in the box's
marker and registers the box in the inventory. Re-run against a box name, it
converges the box again.

A box the preflight gate rejects exits 2 with nothing changed, a box smith
cannot connect to exits 3, and a run that stops after some phases exits 1.

` + exits(0, 1, 2, 3),
		Example: `  smith machine setup root@203.0.113.10 --blueprint personal --name dev
  smith machine setup ubuntu@203.0.113.10 --access tailscale --tailscale-auth-key env:TS_AUTHKEY
  smith machine setup dev`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inv, err := lookupInventory(resolve, args[0])
			if err != nil {
				return reportInvalid(cmd, err)
			}
			target, err := resolveSetupTarget(inv, args[0])
			if err != nil {
				return reportInvalid(cmd, err)
			}
			if accessFlag != "" {
				if err := blueprint.ValidateAccess(accessFlag); err != nil {
					return reportInvalid(cmd, fmt.Errorf("--access %w", err))
				}
			}
			host := hostOf(target)
			ctx := cmd.Context()
			home, err := resolve()
			if err != nil {
				return err
			}
			stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()

			cfg, err := loadSetupConfig(home, accessFlag, blueprintName)
			if err != nil {
				return refuseSetup(stderr, err)
			}
			accessMode := cfg.access.Value
			if _, err := fmt.Fprintf(stdout, "access: %s\n", cfg.access); err != nil {
				return fmt.Errorf("write access: %w", err)
			}

			conn := connection.New(target, exec)
			script := shipped.New(conn, "bootstrap.sh", bootstrap.Script)
			defer script.Close(ctx)
			runner := bootstrap.NewRunner(conn, script)

			// Tailscale up-front, before anything on the box is mutated: acquire the
			// auth key, refuse if this admin machine is not itself on the tailnet
			// (smith could not then verify reach), and print the one-time tailnet
			// prerequisites personalized to the operator.
			var admin *tailscale.AdminDriver
			var acquireKey func() (string, error)
			if accessMode == "tailscale" {
				a, acq, err := prepareTailscale(ctx, exec, host, authKeyRef, stdout)
				if err != nil {
					if _, werr := fmt.Fprintf(stderr, "setup refused: %v\n", err); werr != nil {
						return fmt.Errorf("write refusal: %w", werr)
					}
					return &exitError{code: bootstrap.OutcomeRejected.ExitCode()}
				}
				admin, acquireKey = a, acq
			}

			res, err := runner.Preflight(ctx)
			if err != nil {
				return fmt.Errorf("preflight: %w", err)
			}
			if _, err := fmt.Fprint(stdout, res.Report()); err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			if res.Outcome != bootstrap.OutcomePassed {
				return &exitError{code: res.Outcome.ExitCode()}
			}

			// The box's own marker, read once the preflight gate says the box
			// answers and before the first mutating phase. It carries both the
			// blueprint the box was built from and the name it is already
			// registered under, so one read settles the pointer rule and the
			// name a re-run inherits.
			recorded, _, err := status.ReadMarker(ctx, conn)
			if err != nil {
				return fmt.Errorf("read the box's marker: %w", err)
			}
			if err := staging.Pointer(recorded, blueprintName); err != nil {
				return refuseSetup(stderr, err)
			}

			// The name, by precedence: what the operator passed, then what the
			// box already records, then the blueprint it is built from, then its
			// host. A --name that differs from the marker's is a rename, and the
			// resolved name goes onto the marker so the box records what it is
			// called.
			names := inventory.Naming{
				Flag:      boxName,
				Marker:    recorded.Name,
				Blueprint: blueprintName,
				Host:      host,
			}
			resolvedName, _ := inventory.Name(names)
			if err := tailscale.Downgrade(resolvedName, recorded.AccessMode, cfg.access); err != nil {
				return refuseSetup(stderr, err)
			}

			// Every reference the blueprint declares — each placement's source
			// and the value of every variable its env exports, box-scoped and
			// per-repo alike — is resolved on the operator's machine before the
			// first mutating phase, because staging is resolve-all-then-write: a
			// reference that will not resolve refuses the run with the box
			// untouched, rather than landing a base layer the operator then has
			// to discover is missing its credentials.
			staged, err := resolveStagedConfig(cfg.doc, cfg.resolution, stderr)
			if err != nil {
				return err
			}
			personal, err := staging.OperatorLoop(home)
			if err != nil {
				return refuseSetup(stderr, err)
			}
			if staged == nil && personal.Path != "" {
				staged = &stagedConfig{path: personal.Path}
			}
			if staged != nil {
				staged.tree.Loop = personal
			}

			publicSSH, err := publicSSHTarget(ctx, runner, accessMode)
			if err != nil {
				return fmt.Errorf("derive firewall target: %w", err)
			}

			opts := bootstrap.SetupOptions{
				AccessMode:   accessMode,
				SmithVersion: resolveVersion(),
				BoxName:      resolvedName,
				Blueprint:    blueprintName,
				PublicSSH:    publicSSH,
			}
			setupRes, err := runner.Setup(ctx, opts, stdout, stderr)
			if err != nil {
				return fmt.Errorf("setup: %w", err)
			}
			if setupRes.Failure != nil {
				if _, err := fmt.Fprint(stderr, setupRes.Failure.Report()); err != nil {
					return fmt.Errorf("write failure report: %w", err)
				}
			}
			if setupRes.Reason != "" {
				if _, err := fmt.Fprintf(stderr, "connect failed: %s\n", setupRes.Reason); err != nil {
					return fmt.Errorf("write connect failure: %w", err)
				}
			}
			if setupRes.Outcome != bootstrap.OutcomePassed {
				return &exitError{code: setupRes.Outcome.ExitCode()}
			}

			// Every phase completed, so what is left is the pipeline: the
			// ordered, named stages that run from the operator's machine on top
			// of a box that is already provisioned and secured.
			run := &pipelineRun{
				accessMode:   accessMode,
				host:         host,
				exec:         exec,
				admin:        admin,
				acquireKey:   acquireKey,
				box:          args[0],
				smithVersion: chosenVersion(smithVersion, resolveVersion()),
				localVersion: resolveVersion(),
				staged:       staged,
			}
			if _, err := fmt.Fprintln(stdout, "setup stages:"); err != nil {
				return fmt.Errorf("write stages heading: %w", err)
			}
			if err := bootstrap.RunStages(ctx, run.stages(stdout, stderr), stdout); err != nil {
				return reportStageFailure(stderr, err)
			}

			// The box is provisioned; what is left is writing down the address
			// smith will reach it by from now on, which the operator would
			// otherwise have to remember off a line that scrolls away.
			conclusion := setupConclusion{
				accessMode: accessMode,
				tailnetIP:  run.tailnetIP,
				target:     boxTarget,
				addressed:  target,
				names:      names,
			}
			return concludeSetup(ctx, exec, home, conclusion, signIn, clock, stdout, stderr)
		},
	}
	cmd.Flags().StringVar(&accessFlag, "access", "",
		"how the box is reached: public or tailscale; omitted, the blueprint's, then preferences', then public")
	cmd.Flags().StringVar(&authKeyRef, "tailscale-auth-key", "",
		"reference to the Tailscale auth key for --access=tailscale (env:VAR or file:/path); prompts if omitted on a terminal")
	cmd.Flags().StringVar(&blueprintName, "blueprint", "",
		"the blueprint the box is built from, staged onto it; omitted, nothing is staged")
	cmd.Flags().StringVar(&boxName, "name", "",
		"the name the box is registered and recorded under; omitted, its marker, its blueprint or its host names it. "+
			"A different name on a re-run renames the box; smith machine rename does that without re-running setup")
	cmd.Flags().StringVar(&smithVersion, "smith-version", "",
		"the released smith version the install stage puts on the box; omitted, the box is converged to the version local smith runs")
	cmd.Flags().StringVar(&boxTarget, "target", "",
		"the address to register the box under, stored verbatim and never probed; omitted, smith registers the address it proved")
	return cmd
}

// setupConfig is what setup reads from the operator's config home before it
// reaches the box: the blueprint it is built from, nil when none was named,
// the access mode resolved down the precedence chain with its origin, and the
// resolved fixed-key fields the box is staged with.
type setupConfig struct {
	doc        *config.Document
	access     config.Value
	resolution staging.Resolution
}

// loadSetupConfig reads the named blueprint and the operator's preferences and
// resolves the access mode from them and the --access flag, flag first. An
// absent preferences file falls through to smith's defaults, so a config home
// is still optional; a malformed one, or a blueprint that will not read, is an
// error the caller refuses the run with before the box is touched.
func loadSetupConfig(home config.Home, accessFlag, blueprintName string) (setupConfig, error) {
	var doc *config.Document
	if blueprintName != "" {
		d, err := config.LoadDocument(home, blueprintName)
		if err != nil {
			return setupConfig{}, fmt.Errorf("read blueprint: %w", err)
		}
		doc = &d
	}
	prefs, err := config.LoadPreferences(home)
	if err != nil {
		return setupConfig{}, fmt.Errorf("read preferences: %w", err)
	}
	var b *blueprint.Blueprint
	if doc != nil {
		b = &doc.Blueprint
	}
	resolved := config.Resolve(config.Overrides{Access: accessFlag}, b, &prefs.Declared)
	return setupConfig{doc: doc, access: resolved.Access, resolution: resolutionToStage(resolved)}, nil
}

// resolutionToStage is the resolved configuration as the box is staged with it:
// the value of every fixed-key field but the provider, with the origins left on
// the operator's machine where `blueprint check` shows them.
func resolutionToStage(r config.Resolved) staging.Resolution {
	return staging.Resolution{
		Access:    r.Access.Value,
		Terminal:  r.Terminal.Value,
		Workspace: r.Workspace.Value,
		Git: staging.Identity{
			UserName:  r.Git.UserName.Value,
			UserEmail: r.Git.UserEmail.Value,
		},
	}
}

// stagedConfig holds the tree to stage and the source path to name on failure.
type stagedConfig struct {
	tree staging.Tree
	path string
}

// resolveStagedConfig resolves every reference the blueprint setup read
// declares on the operator's machine: each placement's source, and the value
// of every variable its env exports, at the box scope and inside each repo. The
// resolved configuration rides along, to be staged beside the document.
// It takes no connection and reaches no box, so a refusal here cannot have
// created or modified a byte of /etc/smith.
//
// Both grammars resolve here and neither resolves on the box. env:GH_TOKEN
// names a variable in the operator's shell and file:/home/op/.secrets a path on
// their disk, so what travels is the value and the staged document keeps the
// reference as dead provenance. It runs before the workspace stage is relayed,
// because that stage exports these values through the mise config it generates
// and reads them by name rather than resolving one.
//
// It runs before the first mutating phase because staging is
// resolve-all-then-write: a reference naming a path or a variable this
// machine does not have is a blueprint the operator has to fix, and finding
// that out after the base layer landed would leave a provisioned box configured
// for a session that cannot run. Every unresolvable reference is enumerated in
// one refusal, so a blueprint full of typos is fixed in one pass rather than
// one run per typo, and the refusal exits as a gate rejection -- the code the
// setup family answers a refusal that mutated nothing with.
//
// A run naming no blueprint returns nil so setup can sync the loop file alone.
func resolveStagedConfig(doc *config.Document, resolution staging.Resolution, stderr io.Writer) (*stagedConfig, error) {
	if doc == nil {
		return nil, nil
	}
	tree, err := resolveBlueprint(*doc, resolution)
	if err != nil {
		return nil, refuseSetup(stderr, err)
	}
	return &stagedConfig{tree: tree, path: doc.Path}, nil
}

// resolveBlueprint resolves every placement source and env value doc declares
// on this machine, the one resolution both `machine setup` and `blueprint check`
// run. Any that will not resolve are a wrapped *staging.UnresolvedError.
func resolveBlueprint(doc config.Document, resolution staging.Resolution) (staging.Tree, error) {
	tree, err := staging.Resolve(staging.Plan(doc.Bytes, doc.Blueprint, resolution), blueprint.Source, blueprint.Value)
	if err != nil {
		return staging.Tree{}, fmt.Errorf("stage blueprint %s: %w", doc.Path, err)
	}
	return tree, nil
}

// refuseSetup reports a setup refusal that mutated nothing and exits as a gate
// rejection, the code the setup family already answers such a refusal with.
func refuseSetup(stderr io.Writer, err error) error {
	if _, werr := fmt.Fprintf(stderr, "setup refused: %v\n", err); werr != nil {
		return fmt.Errorf("write refusal: %w", werr)
	}
	return &exitError{code: bootstrap.OutcomeRejected.ExitCode()}
}

// convergeWorkspace runs the workspace stage: it relays `smith workspace
// converge` to the box, which reads the blueprint just staged on it and
// converges the box to the workspace that blueprint declares, streaming the
// box's own progress back to the operator's terminal. It reads the values of
// that blueprint's env by name out of what was staged beside the document, and
// resolves no reference of its own: a variable with no staged value refuses the
// step by name rather than falling back to what the box happens to hold.
//
// It relays rather than reimplements, because the stage clones repos and
// installs runtimes onto the box and so has to run there (docs/adr/0008). The
// relay travels as the smith user, the login the box is reached by from now
// on: the bootstrap-in login is dead by this point, since hardening has closed
// it. box is the box as the operator named it, which the commands the box
// suggests back are spelled with.
//
// A run naming no blueprint converges nothing. There is nothing staged for the
// box to read, and refusing on its absence would break the flag-only path that
// never had a blueprint to begin with. It says so, though: a bare box is a
// legitimate result, but one the operator should not find out about by reading
// the marker.
//
// A stage the box refused is a failed stage, not a failed setup: every phase
// completed and the box is provisioned, secured and configured, so what the
// operator is owed is the pipeline's own partial report — and the box has
// already said what went wrong on their terminal.
func convergeWorkspace(ctx context.Context, exec connection.Exec, target, box, version string, staged *stagedConfig, stdout, stderr io.Writer) error {
	if staged == nil || staged.tree.Document.Path == "" {
		if _, err := fmt.Fprintln(stdout, "no blueprint was staged, so the workspace had nothing to converge: no repos, tools, env or placements"); err != nil {
			return fmt.Errorf("write workspace report: %w", err)
		}
		return nil
	}
	verb := relay.Verb{Target: target, Box: box, Version: version, Args: []string{"workspace", "converge"}}
	local := func() error {
		return errors.New("the workspace stage runs on the box, and setup always names one")
	}
	if err := relay.Run(ctx, exec, verb, local, stdout, stderr); err != nil {
		return fmt.Errorf("the workspace did not converge: %w", err)
	}
	return nil
}

// prepareTailscale performs the up-front, no-mutation tailscale steps: it
// refuses when the admin machine is not on the tailnet, fails fast when a key
// would be needed but there is nothing to prompt and no reference to resolve,
// and prints the two one-time-per-tailnet prerequisites personalized to the
// operator. It returns the admin-side driver and a key-acquiring closure the
// enroll step calls only if the box actually needs enrolling — so a re-run of an
// already-reachable box never resolves (or prompts for) a fresh auth key. The
// Access orchestrator itself is built by the access stage, which reaches the
// box as the smith user rather than over the bootstrap login.
//
// The admin machine's own tailscale and ssh commands run through the same exec
// the command surface was handed, rather than one built here: it is the local
// process boundary the whole command already reaches every binary over.
func prepareTailscale(ctx context.Context, exec connection.Exec, host, authKeyRef string, stdout io.Writer) (*tailscale.AdminDriver, func() (string, error), error) {
	// Fail fast before mutating anything when the key could never be obtained:
	// no reference to resolve and no interactive terminal to prompt. Acquisition
	// itself is deferred to enroll, so an already-satisfied re-run needs no key.
	term := secret.NewStdTerminal()
	if authKeyRef == "" && !term.Interactive() {
		return nil, nil, fmt.Errorf("resolve tailscale auth key: %w", secret.ErrNoReference)
	}

	admin := tailscale.NewAdmin(exec)
	if err := tailscale.CheckAdminOnTailnet(ctx, admin); err != nil {
		return nil, nil, fmt.Errorf("tailnet preflight: %w", err)
	}

	status, err := admin.Status(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read tailnet identity: %w", err)
	}
	if _, err := fmt.Fprint(stdout, tailscale.Prereqs(status.Identity, host)); err != nil {
		return nil, nil, fmt.Errorf("write prerequisites: %w", err)
	}

	acquireKey := func() (string, error) {
		return secret.Acquire(authKeyRef, "Tailscale auth key: ", term)
	}
	return admin, acquireKey, nil
}

// publicSSHTarget derives the access-aware firewall target for public port 22:
// public mode keeps it open, and tailscale mode keeps it open while smith is
// still reached over public SSH but closed on a re-run reached over the tailnet,
// so a tailnet re-run never transiently re-opens public 22.
func publicSSHTarget(ctx context.Context, runner *bootstrap.Runner, accessMode string) (string, error) {
	if accessMode != "tailscale" {
		return tailscale.PublicSSHOpen.String(), nil
	}
	sshConn, err := runner.SSHConnection(ctx)
	if err != nil {
		return "", fmt.Errorf("probe ssh connection: %w", err)
	}
	over := tailscale.ConnectedOverTailnet(sshConn)
	return tailscale.PublicSSHTarget(accessMode, over).String(), nil
}

// establishTailscale runs the probe-gated tailscale access sequence after the
// base layer is in place: enroll the tag:smith node, prove reach with a live
// tailnet ssh probe, and only then close public SSH. A failure leaves public SSH
// open and reports which prerequisite to fix (exit 1, partial but reachable). A
// box already enrolled and reachable is reported as an already-satisfied no-op.
//
// It returns the establish result rather than telling the operator how to get
// back in: the address it proved is the one the box is registered under, so the
// line worth printing names the box, and only the registration knows its name.
func establishTailscale(ctx context.Context, access *tailscale.Access, host string, acquireKey func() (string, error), stdout io.Writer) (tailscale.Result, error) {
	result, err := access.Establish(ctx, tailscale.EstablishOptions{Host: host, AcquireKey: acquireKey})
	if err != nil {
		return tailscale.Result{}, fmt.Errorf("tailscale access not established: %w", err)
	}
	headline := "tailscale reach established over %s; public SSH closed.\n"
	if result.AlreadySatisfied {
		headline = "tailscale access already satisfied over %s; public SSH already closed.\n"
	}
	if _, err := fmt.Fprintf(stdout, headline, result.TailnetIP); err != nil {
		return tailscale.Result{}, fmt.Errorf("write success: %w", err)
	}
	return result, nil
}

// setupConclusion is what a finished setup knows about the box it provisioned:
// the access layer it ran under, the tailnet address tailscale mode
// established, the target the operator pointed smith at with --target, the
// address the run reached the box over, and every source of a name for the box.
type setupConclusion struct {
	accessMode string
	tailnetIP  string
	target     string
	addressed  string
	names      inventory.Naming
}

// concludeSetup proves the ongoing target and registers the box under its name.
// It is an admin-side step after the phases rather than a ninth phase: it runs
// once every phase has completed, touches nothing on the box, and so cannot
// revert or damage what the phases established.
//
// The invariant it keeps is that the inventory only ever holds a target smith
// proved. Public mode opens one connection as the smith user, the reach the
// box's own loopback check says nothing about. Tailscale mode opens none: the
// tailnet address is the one the lock-out-safety probe already came in over, so
// storing it is what keeps a wrong MagicDNS name out of the inventory.
//
// An operator's --target is the one target smith does not prove: they are
// pointing at their own naming scheme — an ssh_config alias, a MagicDNS name, a
// bastion hop — which smith cannot meaningfully verify and should not
// second-guess. It is stored verbatim and no probe is run.
//
// The name is resolved by precedence, and a name that differs from the one the
// box's marker already recorded is a rename: the entry moves rather than a
// second name for one machine appearing beside the first. The entry only moves
// when it is this box's — the marker records the name setup stamped on it, and
// a box whose first registration was refused for a name another machine holds
// carries that name too.
//
// A box that will not answer is provisioned but unregistered: the phases
// genuinely completed, so this reports the partial outcome and names the
// command that registers the box later rather than failing the setup.
func concludeSetup(ctx context.Context, exec connection.Exec, home config.Home, c setupConclusion, signIn setupSignIn, clock provider.Clock, stdout, stderr io.Writer) error {
	name, _ := inventory.Name(c.names)
	target, err := provenTarget(ctx, exec, c)
	if errors.Is(err, connection.ErrConnect) {
		return reportUnregistered(stderr, smithTarget(c.names.Host), c.names.Flag, err)
	}
	if err != nil {
		return err
	}
	moved, err := registerBox(home, registration{
		recorded:  c.names.Marker,
		addressed: c.addressed,
		name:      name,
		target:    target,
	})
	if err != nil {
		return reportUnnamed(stderr, target, err)
	}
	if _, err := fmt.Fprint(stdout, registeredReport(c.names, target, moved)); err != nil {
		return fmt.Errorf("write registration: %w", err)
	}
	if _, err := fmt.Fprintln(stderr, "warning: interactive and unattended agents request maximum permissions. They can use passwordless sudo and reach other repos and provisioned secrets on the box. Use a dedicated box with scoped credentials."); err != nil {
		return fmt.Errorf("write agent authority warning: %w", err)
	}
	return offerSetupSignIn(ctx, exec, signIn, clock, name, reachedTarget(c), stdout, stderr)
}

// provenTarget returns the target the box is reached by from now on, having
// proved it in the one mode where it is not already proved. A --target is the
// operator's own and is returned untouched; a tailscale run returns the tailnet
// address the lock-out-safety probe came in over; a public run opens the
// connection that decides whether there is anything to register at all.
//
// A box smith could not connect to returns the classified error wrapping
// connection.ErrConnect: an unreachable box is a fact about the box, not a
// failure of the probe, and the caller has a partial outcome to report, with
// the reason, rather than an error to raise.
func provenTarget(ctx context.Context, exec connection.Exec, c setupConclusion) (string, error) {
	if c.target != "" {
		return c.target, nil
	}
	if c.accessMode == "tailscale" {
		return smithTarget(c.tailnetIP), nil
	}
	target := smithTarget(c.names.Host)
	if err := connection.New(target, exec).Run(ctx, "true", io.Discard, io.Discard); err != nil {
		if errors.Is(err, connection.ErrConnect) {
			return "", fmt.Errorf("smith could not reach the box as %s: %w", target, err)
		}
		return "", fmt.Errorf("probe %s: %w", target, err)
	}
	return target, nil
}

// reachedTarget is the smith-user address setup itself reached the box at: the
// tailnet address in tailscale mode, the host otherwise. Unlike an operator's
// --target it is one smith knows answers, so the sign-in conclusion uses it.
func reachedTarget(c setupConclusion) string {
	if c.accessMode == "tailscale" {
		return smithTarget(c.tailnetIP)
	}
	return smithTarget(c.names.Host)
}

// smithTarget is the ongoing ssh target for a box reachable at host.
func smithTarget(host string) string { return smithLogin + "@" + host }

// registeredReport renders a successful setup's registration: the rename when
// the entry moved, the name and target the box answers to, and the commands to
// reach it by. Its re-run line always carries --blueprint, naming the staged
// one since a box built from a blueprint refuses a re-run without it, and adds
// --name when the box is named after its host.
func registeredReport(names inventory.Naming, target, moved string) string {
	name, _ := inventory.Name(names)
	blueprint := names.Blueprint
	if blueprint == "" {
		blueprint = "<blueprint>"
	}
	setup := "smith machine setup " + name + " --blueprint " + blueprint
	if inventory.HostNamed(names) {
		setup += " --name <name>"
	}
	var b strings.Builder
	if moved != "" {
		fmt.Fprintf(&b, "renamed %q to %q\n", moved, name)
	}
	fmt.Fprintf(&b, `registered %s as %q

Reach it by name from now on:
  smith machine status %s
  %s
`, target, name, name, setup)
	return b.String()
}

// reportUnregistered reports a box the phases provisioned that smith did not
// register, and exits partial. The setup is not a failure — every phase
// completed and the box is provisioned and secured — so what the operator is
// owed is the state they are in and the command that closes the gap.
func reportUnregistered(stderr io.Writer, target, name string, cause error) error {
	if _, err := fmt.Fprint(stderr, unregisteredReport(target, name, cause)); err != nil {
		return fmt.Errorf("write registration failure: %w", err)
	}
	return &exitError{code: bootstrap.OutcomePartial.ExitCode()}
}

// reportUnnamed reports a box the phases provisioned that smith could not
// write down — most often because the name it resolved to already reaches a
// different box — and exits partial. The box answered, so what is owed is a
// registration command with a name the operator picks, not the one that was
// just refused.
func reportUnnamed(stderr io.Writer, target string, cause error) error {
	if _, err := fmt.Fprint(stderr, unnamedReport(target, cause)); err != nil {
		return fmt.Errorf("write registration failure: %w", err)
	}
	return &exitError{code: bootstrap.OutcomePartial.ExitCode()}
}

// unnamedReport renders the provisioned-but-unnamed outcome: what smith refused
// to write down, what is nonetheless true of the box, and the command that
// registers it under a name that is free.
func unnamedReport(target string, cause error) string {
	return fmt.Sprintf(`the box is provisioned but unregistered: %v

Every setup phase completed, so the box is provisioned and secured; smith just
did not write it down. Register it under a name that is free:
  smith machine add %s --name <name>
`, cause, target)
}

// unregisteredReport renders the provisioned-but-unregistered outcome: what
// went wrong, what is nonetheless true of the box, and the registration command
// to run once it answers.
func unregisteredReport(target, name string, cause error) string {
	add := "smith machine add " + target
	if name != "" {
		add += " --name " + name
	}
	return fmt.Sprintf(`the box is provisioned but unregistered: %v

Every setup phase completed, so the box is provisioned and secured; smith just
has no name it can reach it by. Register it once it answers:
  %s
`, cause, add)
}
