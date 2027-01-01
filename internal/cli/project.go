package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// checkoutProject is resolveCheckout plus the one side effect every command
// that resolves a checkout's project has: the checkout is remembered for
// that project (recordCheckout), best effort.
//
// The split exists for the readers that must not write: `fugaro config list
// --json` re-validates the checkouts it reads and records nothing, so it
// calls resolveCheckout. Everything else wants the checkout remembered and
// calls this one.
func checkoutProject(ctx context.Context, dir string) (*localcfg.Checkout, error) {
	co, err := resolveCheckout(ctx, dir)
	if err != nil || co == nil {
		return co, err
	}
	recordCheckout(ctx, co)
	return co, nil
}

// resolveCheckout is the checkout at dir ("" is the working directory):
// its git toplevel and its fugaro.yaml's project:. Nil when dir is in no
// checkout, or its toplevel holds no fugaro.yaml. The project: is read
// leniently (config.ProjectOf), so a fugaro.yaml that doesn't parse still
// says which project it belongs to; YAML that doesn't decode, or a
// project: that isn't one string, is an error.
func resolveCheckout(ctx context.Context, dir string) (*localcfg.Checkout, error) {
	if dir == "" {
		dir = "."
	}
	out, err := gitCmd(ctx, dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, nil
	}
	root := strings.TrimSpace(string(out))
	data, err := readFugaroYAML(filepath.Join(root, "fugaro.yaml"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, userErr("reading %s: %v", filepath.Join(root, "fugaro.yaml"), err)
	}
	project, err := config.ProjectOf(data)
	if err != nil {
		return nil, userErr("%s can't say which project it belongs to: %v", filepath.Join(root, "fugaro.yaml"), err)
	}
	gcp, err := config.GCPProjectOf(data)
	if err != nil {
		return nil, userErr("%s can't say which GCP project it names: %v", filepath.Join(root, "fugaro.yaml"), err)
	}
	// Refuse a hostile value here, before anything builds a name from it.
	if gcp != "" && !config.GCPProjectRE.MatchString(gcp) {
		return nil, userErr("%s: gcp_project %q is not a GCP project ID", filepath.Join(root, "fugaro.yaml"), gcp)
	}
	// The file's git.provider is not read here, and the Checkout it becomes
	// carries none: this function answers "which project does this checkout
	// belong to", and the provider a checkout is remembered by is the one its
	// origin remote proves (recordCheckout, below). See localcfg.Checkout.
	return &localcfg.Checkout{Root: root, Project: project, GCPProject: gcp}, nil
}

// recordCheckout remembers the checkout a command is running in for the
// project it belongs to (localcfg.RecordCheckout).
//
// It is here, in the one code path that resolves a checkout's project
// (checkoutProject), rather than in each command that wants it recorded:
// `fugaro update`, `fugaro run` and `fugaro validate` all reach this
// function — through selectProject, selectNamed and selectedProjectConfigErr
// — and so does every other command that acts on a checkout, which is what
// makes the remembered set the checkouts the operator actually works in
// rather than the ones three commands happen to name.
//
// It is best effort in every direction: a checkout with no project:, an
// origin git rewrites (readOrigin's Rewritten: the repository a checkout
// resolves to is not the one its own config says), a host no provider lives
// on, a repository the project does not enroll, a linked worktree, a checkout
// path the state file refuses — none of them is an error, and none of them is
// printed. Nothing here can fail the command that runs it, and the path never
// reaches stdout, stderr or a log line: it is local state for `fugaro config
// list --json` and nothing else.
func recordCheckout(ctx context.Context, co *localcfg.Checkout) {
	if consoleRead(ctx) {
		// A read the desktop console spawns changes nothing (see
		// consoleReadPaths): it looks at the checkout and remembers nothing,
		// so a console whose stored checkout directory is one no CLI command
		// has ever been run in stays that way until the operator works there.
		return
	}
	if !config.ProjectNameRE.MatchString(co.Project) {
		return
	}
	oi, ok := readOrigin(ctx, co.Root)
	if !ok || oi.Rewritten {
		return
	}
	// The provider is the origin's host's, and the file's own git.provider is
	// never consulted: see providerForHost.
	provider := providerForHost(oi.Host)
	if provider == "" {
		return
	}
	// And only a repository the project enrolls: the checkout's own
	// fugaro.yaml saying `project: aurora` is a claim the checkout makes, so a
	// fork, a third-party repository or a hostile pull request that copies the
	// line would otherwise be remembered as one of aurora's checkouts — and
	// remembered rows are what the console's first run offers, and what the
	// 20-repository bound is spent on. Enrollment is a local fact
	// (localcfg.Config.Enrolls, the machine's own project config), so this
	// costs one config read and no network. A config that cannot be read
	// proves nothing and records nothing.
	lc, _, err := localcfg.LoadProject(os.Getenv, co.Project)
	if err != nil || !lc.Enrolls(provider, oi.Repo) {
		return
	}
	if linked, known := linkedWorktree(ctx, co.Root); !known || linked {
		return
	}
	_ = localcfg.RecordCheckout(os.Getenv, co.Project,
		localcfg.CheckoutIdentity{Provider: provider, Repo: oi.Repo}, co.Root, time.Now(), checkoutTempRoots())
}

// checkoutTempRoots is the machine's temporary directories as this package
// names them — tempRoots, the list the XDG warnings read — and it is what
// localcfg.RecordCheckout refuses a path under. It is a variable because every
// checkout a test can make is inside the machine's temporary directory, so a
// test states its own list; nothing a repository, a launcher or the
// environment says reaches it.
var checkoutTempRoots = tempRoots

// linkedWorktree reports whether root is a linked git worktree — a second
// working directory of one repository, `git worktree add` — and whether git
// could say at all.
//
// A linked worktree is what a coding agent's scratchpad is: a checkout of the
// operator's own repository, on a branch of its own, in a directory nobody
// works in twice and the agent deletes when it is done. It enrolls like any
// other checkout, so nothing else in this function keeps it out of the
// remembered set, and a remembered path is what the console offers as a
// working directory — the operator's first run would offer a directory that
// will not be there tomorrow. The main checkout of a clone is remembered as it
// always was.
//
// The test is git's own, because there is no other: --git-dir is the
// worktree's own git state (.git/worktrees/<name> under the common directory)
// and --git-common-dir is the repository every worktree of it shares, and in
// the checkout git clone made the two are the same path. Both are read in one
// call and made absolute against root, since git prints the first relative to
// the working directory it was given and the second as the repository was
// configured.
//
// git not answering is a checkout this command cannot describe, and it records
// nothing: the read that got this far already asked git for the origin, so a
// git that has stopped answering is one whose answers are not worth a
// remembered path.
func linkedWorktree(ctx context.Context, root string) (linked, known bool) {
	out, err := gitRead(ctx, root, "rev-parse", "--git-dir", "--git-common-dir")
	if err != nil {
		return false, false
	}
	dir, common, ok := strings.Cut(out, "\n")
	if !ok || dir == "" || common == "" {
		return false, false
	}
	return gitDirAbs(root, dir) != gitDirAbs(root, common), true
}

// gitDirAbs is a path git printed, absolute: git -C root prints a relative one
// relative to root.
func gitDirAbs(root, p string) string {
	p = strings.TrimSpace(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(root, p)
}

// providerForHost is the provider whose repositories live on host
// (internal/gitprov's table, read by KindForHost), "" for a host no provider
// lives on — GitHub Enterprise and self-hosted Bitbucket included, whose
// repositories this tree does not name by provider anywhere.
//
// **It is the only source of the provider a checkout's repository is named
// by, and the origin's host is the only thing that decides it.** A repository
// is known to a provider only when that provider's host is the origin's host
// (repoKnown's rule, the same table), and the console rebuilds provider-host
// links from this pair (design §5.1 rule 2), so a fugaro.yaml that says
// bitbucket over a github.com origin — a copied config, a checkout re-pointed
// at another forge — must not make this machine remember "bitbucket/owner/name":
// a name no provider serves, and one the console would turn into a link on the
// wrong host.
//
// The checkout's own git.provider is not consulted, not even for a host no
// provider lives on (a GitHub Enterprise or self-hosted Bitbucket box): that
// file is written by the checkout, so taking its word would let a hostile
// clone on an arbitrary host (`https://git.evil.example/acme/app.git`, with
// `git.provider: github` and `project: aurora` in its fugaro.yaml) be
// recorded and re-validated as the enrolled github/acme/app, and handed to
// the console as a valid path — the enrolment gate bypassed by a line the
// checkout itself controls. A host no provider lives on therefore records
// nothing, which is the same answer repoKnown gives the run path.
//
// The run path requires every source that names a provider — git.provider,
// the origin URL's host, --provider — to agree, and fails the run with
// infra_error when they do not (docs/git-providers.md). Remembering a
// checkout is best effort and cannot fail the command it rides on, so the
// disagreement is resolved the only way that leaves a name some provider
// actually serves: the origin's host.
func providerForHost(host string) string {
	kind := gitprov.KindForHost(host)
	for _, p := range config.Providers {
		if p == kind {
			return p
		}
	}
	return ""
}

// consoleReadCtxKey marks the commands the desktop console spawns as reads:
// docs/desktop-console/spec.md §5.1's exact-argv allow-list, plus the one
// read that design names for the console and whose allow-list row the console
// task adds (`plan graph --json` for the graph document, V2.2.1).
//
// It is set once, from the command's own path, in NewRootCmd's
// PersistentPreRun, and read in one place: recordCheckout. A console read
// must change nothing on the machine — that is the rule the whole allow-list
// rests on (design §5.1 rule 6, D14: the read-only guarantee is the argv
// table's, since the credential cannot be checked) — and the remembered
// checkouts are a file this machine keeps, so a read must not write it. The
// commands that do work in a checkout (fugaro update, fugaro run,
// fugaro validate, the writers) are not on this list and record as before.
type consoleReadCtxKey struct{}

// withConsoleRead marks ctx as a console read: NewRootCmd's PersistentPreRun
// for the commands below, and userOnboarding, which also writes nothing.
func withConsoleRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, consoleReadCtxKey{}, true)
}

// consoleRead reports whether ctx is a command the console spawns as a read.
// A context that never carried the mark (a test calling a resolver directly,
// a command path nothing named) is not one: recording is the default and the
// console's reads are the exception, so a command added tomorrow records
// until someone says otherwise.
func consoleRead(ctx context.Context) bool {
	v, _ := ctx.Value(consoleReadCtxKey{}).(bool)
	return v
}

// consoleReadPaths is consoleReadCtxKey's table, keyed by cobra's own command
// path (cmd.CommandPath(), e.g. "fugaro budget show") rather than by command
// name: §5.1 rule 6's own warning is that a name is not enough, since
// "ls" is `runs ls` here and `secrets ls` there. A test reads §5.1's table
// out of the design document and fails if an argv it allows is missing here,
// so this list cannot drift from the spawn contract it exists to serve.
var consoleReadPaths = map[string]bool{
	"fugaro watch":       true,
	"fugaro budget show": true,
	"fugaro report":      true,
	"fugaro runs ls":     true,
	"fugaro runs stats":  true,
	// The jobs-free totals read (console 0.119.0, B4/#1580): it counts the
	// budget database's day nodes and the spend history's daily documents and
	// opens no run at all, and it is a cloud read like the rest, so it goes
	// through the resolver every cloud command does and has to be here.
	"fugaro runs summary": true,
	"fugaro diagnose":     true,
	"fugaro logs":         true,
	"fugaro secrets ls":   true,
	"fugaro accounts ls":  true,
	// The read-only models panel (console 0.119.0, the owner's ruling of
	// 2026-11-02): it resolves the selected project config the way every cloud
	// read here does and opens no bucket, no database and no host -- the CLI's
	// own comment says so -- so a console that asks it must remember no
	// checkout either.
	"fugaro models ls":   true,
	"fugaro version":     true,
	"fugaro doctor":      true,
	"fugaro config list": true,
	// plan status resolves the checkout (it is a cloud read of the checkout's
	// own repository's runs) and writes nothing, the remembered checkouts
	// included.
	"fugaro plan status": true,
	// The dependency graph read (the graph plan's CG9a; the command is CG3's,
	// on D1356): one versioned document per scope, and the read is the
	// caller's own database node -- which is why it needs **no checkout at
	// all** -- so the resolver this list goes through has nothing to add to it
	// beyond `--project`. It writes nothing, the remembered checkouts included.
	"fugaro graph": true,
	// The orchestrator map (the console-fixes plan's CG7a; C-ORCH's document,
	// D3221): the project's active orchestrators, their connections and the
	// coordinator's heartbeat, assembled from the caller's own database -- the
	// orchestrator nodes, their leases, the claims and the heartbeat node -- so
	// it needs no checkout and asks the host for nothing. It is a cloud read
	// like the rest, aimed with `--project`/`--config`, and it writes nothing,
	// the remembered checkouts included. The command is registered from `ee/`
	// (`ee/orchestrator/cli/map.go`), and no released CLI carries it yet, which
	// is why the console's own read sits behind `ORCHESTRATOR_MAP_CLI_FLOOR`.
	"fugaro orchestrator map": true,
	// The settings read (the settings-edit plan's C1): the project's settings,
	// each with the layer that decided it and the three writability facts. It
	// writes nothing -- no file, no cache, no cloud object (`newSettingsCmd`'s
	// own comment) -- and it is a read of the installation's records like the
	// rest, aimed with `--project`/`--config`, so it belongs here with them.
	"fugaro settings": true,
	// The managed state and its audit trail (the managed screens' plan's CM3;
	// D1472 to D1477): one closed document about one managed project, read
	// from the two marks and the newest audit record. It writes nothing -- no
	// cloud object, no cache -- and it is a read of the installation's records
	// like the rest, aimed with `--project`/`--config`, so it belongs here
	// with them: a console that asks it must remember no checkout.
	"fugaro managed status": true,
	// The published policy node (the same plan's CM3; D1480 and D1481):
	// `project policy show --json` prints {project, policy} and nothing else,
	// and it is the read the Project tab's policy panel was missing. It reads
	// the project's database node and writes neither it nor the state file.
	"fugaro project policy show": true,
	// The project's two enrolment reads (the repos-management plan's RE5,
	// D2413): `project repos ls --json` prints what the project admits and what
	// each repository runs, and `project repos status --json` prints one row per
	// fact that decides whether a run of a repository can start. Both resolve
	// the project the way every cloud read here does -- so a console that asks
	// either must remember no checkout -- and both write nothing on any path,
	// `--json` included, with the status read reading a credential's presence
	// and never a value. The group's two writes, `repos add` and `repos rm`, are
	// on §5.1's never table and are named by no row there.
	"fugaro project repos ls":     true,
	"fugaro project repos status": true,
	// The effective-craft read (the model-crafts plan's MC8, D1633): per
	// craft, the model and the credential or pool it runs on, with the layer
	// each half came from and whether the pool serves anything yet. It is
	// offline -- the local config, the cached project layer and the checkout
	// the command runs in -- and it writes nothing, the remembered checkouts
	// included, so the console may spawn it.
	"fugaro craft ls": true,
	// The seat estimate (the subscriptions plan's S4.2; D439 and its console
	// half): who launches jobs on this installation and the identities the
	// estimate cannot count, as one closed document. It is the one read here
	// whose child lists the runs bucket -- one `task.json` per run of the
	// command's own 90-day window -- and it writes nothing, the remembered
	// checkouts included, so the console may spawn it.
	"fugaro seats": true,
	// The Members view's read (the roles-and-scopes plan's RS7; roles.md
	// D691(b)): the installation's grants -- each person with the role and the
	// canonical scope they hold at, the repositories a pattern matches among
	// those this machine knows, and, with `--repo`, the role each person holds
	// in one repository. It resolves the checkout the way every cloud read here
	// does -- to name the installation it lists -- and it writes nothing, the
	// remembered checkouts included, so the console may spawn it. It is the
	// read-only half of the roles model: `user grant` and `user revoke` are the
	// writes, and no row of §5.1 admits either.
	"fugaro user ls": true,
	// The pending-steps read (docs/composite-commands, D1569): the console's
	// one view of what a management command saved for later. Its child is
	// `fugaro apply --status --json` and never the bare word -- `--status` is
	// the arm that writes nothing at all, no pending file, no cache and no
	// remembered checkout, which is what makes it the one read the console is
	// admitted to (the command's own comment, `apply.go`) -- and `apply` is
	// the design's row for exactly that argv. The entry is keyed by the
	// command path, as this whole table is, so the bare `fugaro apply` the
	// console will later spawn for the chain (D1572, §5.1's other row for this
	// command) is covered by it too: it is named in consoleLaunchPaths for
	// that reason, and the two tables are read together.
	"fugaro apply": true,
	// The Code tab's two catalogue reads (the console improvements plan's AL,
	// §5.1's rows): `image ls --json` prints the image catalog -- each entry
	// with the environment it builds and the repositories pinned to it -- and
	// `recipes ls --json` prints the recipes this installation can run. Both
	// are offline reads of the installation's own records and write nothing,
	// the remembered checkouts included, so a console that asks either
	// remembers no checkout. Their writers are the never table's: `image
	// add`, `image rm` and `image promote`, `recipes publish` and `recipes
	// validate` -- each as a command and as a word of its group, so no other
	// word of either group is reachable from the console.
	"fugaro image ls":   true,
	"fugaro recipes ls": true,
	// The one the design names and §5.1 has not carried a row for yet (the
	// console task adds it); it resolves no checkout today.
	"fugaro plan graph": true,
}

// selectProject picks the project config a cloud command acts on
// (localcfg.Select), from the flags, the working directory's checkout and
// the environment, and applies --gcp-project and --region to it (announce).
// Every refusal is a user error.
//
// It is also the fence's second call site (required_cli.go, R4). The root hook
// fences the project a command's own flags and environment select, and there is
// nothing to fence when they select none; the shared config this falls back to
// is the project such a command actually acts on, and it is known only here,
// after the fetch. So the check runs on the shared config, before anything of
// the command has been printed, under the verdict the hook recorded for the
// command: an exempt command (doctor) and a console read (runs ls) pass, the
// read with its one stderr line, and a context with no verdict at all — a test
// calling this directly — is not checked.
func selectProject(ctx context.Context, o cloudOptions) (localcfg.Selection, *localcfg.Config, error) {
	co, err := checkoutProject(ctx, "")
	if err != nil {
		return localcfg.Selection{}, nil, err
	}
	// Only here does selection fall back to the shared config: the offline
	// commands and the writers never fetch it.
	o.sharedOK = true
	sel, lc, err := selectWith(ctx, o, co, false, "")
	if err != nil {
		return sel, nil, err
	}
	if v, ok := fenceVerdictFrom(ctx); ok && sel.From == "shared config" && !backend.OnPlatform(os.Getenv) {
		if v.checks() {
			if err := requireCLI(ctx, lc, o.errw()); err != nil {
				return sel, nil, err
			}
		}
		// The address fence (service_fence.go) is the second question a shared
		// selection raises, and it is asked of the commands that act on the
		// installation rather than read it. Any other command meets it where it
		// first sends a token (personIdentity): most reads send none, and a
		// teammate whose reach is the bucket must not meet a Cloud Run read it
		// never needed.
		if v == fenceFenced {
			if err := checkSharedAddress(ctx, configuredCredentialsServiceURL(lc)); err != nil {
				return sel, nil, err
			}
		}
	}
	return sel, lc, announce(o, sel, lc)
}

// selectFrom is localcfg.Select with the checkout given; creating is
// fugaro setup, which may select a project config it has yet to write
// (nil).
func selectFrom(o cloudOptions, co *localcfg.Checkout, creating bool) (localcfg.Selection, *localcfg.Config, error) {
	return selectNamed(o, co, creating, "")
}

// selectNamed is selectFrom with fugaro setup's --name: where nothing else
// selects one of several project configs, it names the project (a first run
// of that name too).
func selectNamed(o cloudOptions, co *localcfg.Checkout, creating bool, name string) (localcfg.Selection, *localcfg.Config, error) {
	// o.sharedOK is set by selectProject alone.
	return selectWith(context.Background(), o, co, creating, name)
}

// sharedFetch is fetchSharedConfig; a test seam.
var sharedFetch = fetchSharedConfig

// selectWith is selectNamed that, with o.sharedOK, falls back to the shared
// config published to the runs bucket where there is no local one (ctx is
// its fetch's).
func selectWith(ctx context.Context, o cloudOptions, co *localcfg.Checkout, creating bool, name string) (localcfg.Selection, *localcfg.Config, error) {
	in := localcfg.SelectInput{
		Config: o.config, Project: o.project, Checkout: co, Name: name, Origin: func() (string, string) { return checkoutOriginAt(o.originDir) },
		EnvProject: os.Getenv("FUGARO_PROJECT"), EnvConfig: os.Getenv("FUGARO_CONFIG"),
		Creating: creating, Getenv: os.Getenv, Terminal: processTerminal(), GCPFlag: o.gcpProject,
	}
	if err := trustNamedLink(o.gcpProject); err != nil {
		return localcfg.Selection{}, nil, err
	}
	if o.sharedOK && !creating {
		// The GCP project is the checkout's committed gcp_project: or
		// --gcp-project, nothing else. They must agree, but only where the
		// shared config is actually looked up: with a local config Override
		// compares the flag with it, and localcfg.Select the checkout's line.
		var fromCheckout string
		if co != nil {
			fromCheckout = co.GCPProject
		}
		// $FUGARO_GCP_PROJECT is the third and last resort, and it exists for
		// the jobs: a container has no checkout (fromCheckout is empty) and no
		// command line, so the variable every job's environment carries
		// (platformEnvFor, installation/spec.go) is the only thing that can
		// name the GCP project the shared config of this installation lives in.
		// Without it, `fugaro licence renew --job` — and every other scheduled
		// job that reads its installation's published config — would have no
		// project to fetch from. It is read after the two a person typed, never
		// before: on a machine that has both, the typed one wins.
		in.GCPProject = cmp.Or(o.gcpProject, fromCheckout, os.Getenv("FUGARO_GCP_PROJECT"))
		in.Shared = func(name, gcpProject string) (*localcfg.Config, string, error) {
			if o.gcpProject != "" && fromCheckout != "" && o.gcpProject != fromCheckout {
				return nil, "", userErr("--gcp-project %s contradicts this checkout's gcp_project %s in fugaro.yaml", o.gcpProject, fromCheckout)
			}
			if o.gcpProject == "" && fromCheckout == "" && in.GCPProject != "" {
				ctx = withJobBootstrap(ctx)
			}
			if o.launch {
				ctx = withoutFreshCache(ctx)
			}
			lc, note, err := sharedFetch(ctx, os.Getenv, time.Now(), name, gcpProject)
			if err != nil {
				return nil, "", err
			}
			lc.MarkPublished()
			noteSharedAddress(lc, o.errw)
			return lc, note, noteSharedProject(o.gcpProject, fromCheckout)
		}
	}
	sel, lc, err := localcfg.Select(in)
	if err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			return sel, nil, err // a fetch's own refusal keeps its exit code
		}
		return sel, nil, userErr("%w", err) // %w: cloudCheck tells a missing local config from a broken one
	}
	// A --config file is the person's own word for its project, and unlike a
	// project config it is not remembered anywhere else (#7291). A record that
	// cannot be written fails no command.
	if sel.From == "--config" && lc != nil {
		if linked, err := localcfg.LinkWritten(os.Getenv, lc.GCPProject); err == nil && !linked {
			_ = localcfg.TrustTokenProject(os.Getenv, lc.GCPProject)
		}
	}
	// Only a cloud command acts on what it selected.
	if o.sharedOK {
		noteLinkedProject(lc)
	}
	registerSession(lc)
	return sel, lc, nil
}

// errSharedWrite is the refusal of a command that would write the local
// project config while the selected one is the shared config.
const errSharedWrite = "this project's config is the shared one published by an operator, so it can't be changed here; run fugaro setup to create your own local config"

// refuseSharedWrite is the refusal for a command about to write the
// selected project config when that is the shared config (which has no
// file).
func refuseSharedWrite(sel localcfg.Selection) error {
	if sel.From == "shared config" {
		return userErr("%s", errSharedWrite)
	}
	return nil
}

// announce prints the project header (when there is a config) and the
// selection's notes to stderr, then applies --gcp-project and --region to
// lc, so a refusal of either comes after the header.
func announce(o cloudOptions, sel localcfg.Selection, lc *localcfg.Config) error {
	if lc != nil {
		printProjectHeader(o.errw(), lc)
		if sel.From == "shared config" {
			fmt.Fprintf(o.errw(), "fugaro: note: no local config for %s: using the shared config published to gs://fugaro-runs-%s\n", lc.Name, lc.GCPProject)
		}
	}
	for _, n := range sel.Notes {
		fmt.Fprintf(o.errw(), "fugaro: note: %s\n", n)
	}
	if lc != nil {
		if err := lc.Override(o.gcpProject, o.region); err != nil {
			return userErr("%v", err)
		}
	}
	return nil
}

// printProjectHeader says which project a command acts on: the first line
// every cloud command writes to stderr. A command run inside another (update's
// refreshes) writes to the same stream, so a line is written once per stream.
func printProjectHeader(w io.Writer, lc *localcfg.Config) {
	line := fmt.Sprintf("project: %s (GCP %s)\n", lc.Name, lc.GCPProject)
	stream := w
	if rw, ok := w.(runWriter); ok {
		stream = rw.out
	}
	if t := reflect.TypeOf(stream); t != nil && t.Comparable() {
		if _, seen := headersPrinted.LoadOrStore(headerKey{stream, line}, true); seen {
			return
		}
	}
	fmt.Fprint(w, line)
}

type headerKey struct {
	w    io.Writer
	line string
}

var headersPrinted sync.Map

// errw is the command's stderr.
func (o cloudOptions) errw() io.Writer {
	if o.stderr != nil {
		return o.stderr()
	}
	return os.Stderr
}

// markerMaxBytes bounds the project marker read: the object is a few
// dozen bytes, and anyone holding objectAdmin on the bucket could replace it.
const markerMaxBytes = 4 << 10

// checkCloudName refuses a project config that doesn't point at its own
// installation: the runs bucket's fugaro/project.json names the project
// and the GCP project, and both must be the config's. A missing object
// (an installation applied before M9a) is a user error naming the fix; a
// read failure is remote (exit 2). A passed check is cached for a day per
// project, keyed by the GCP project and the bucket it was made for.
func checkCloudName(ctx context.Context, b *blobx.Bucket, lc *localcfg.Config, getenv func(string) string, now time.Time) error {
	bucketURL := lc.BucketURL()
	if c, ok := localcfg.CachedNameCheck(getenv, lc.Name, now); ok && c.GCPProject == lc.GCPProject && c.RunsBucket == bucketURL {
		return nil
	}
	r, err := b.Bucket.NewReader(ctx, infra.ProjectMarkerObject, nil)
	if gcerrors.Code(err) == gcerrors.NotFound {
		return userErr("project %s's installation has no project name yet; an operator runs fugaro setup --name %s (see docs/m9-budget-and-dashboard/spec.md §13.1)", lc.Name, lc.Name)
	}
	if err != nil {
		return remote(fmt.Errorf("reading %s from %s: %w", infra.ProjectMarkerObject, bucketURL, err))
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, markerMaxBytes+1))
	if err != nil {
		return remote(fmt.Errorf("reading %s from %s: %w", infra.ProjectMarkerObject, bucketURL, err))
	}
	var m infra.ProjectMarker
	if len(data) > markerMaxBytes || json.Unmarshal(data, &m) != nil || m.Version != 1 || !config.ProjectNameRE.MatchString(m.Name) {
		return userErr("%s in %s is not a version 1 project marker; an operator runs fugaro setup --name %s to write it again", infra.ProjectMarkerObject, bucketURL, lc.Name)
	}
	switch {
	case m.Name != lc.Name:
		return userErr("project config %s points at a GCP project whose Fugaro project is %s (%s in %s says so): check gcp_project in the config", lc.Name, m.Name, infra.ProjectMarkerObject, bucketURL)
	case m.GCPProject != lc.GCPProject:
		return userErr("project config %s says GCP project %s, but its installation's marker (%s in %s) says %s: check gcp_project in the config", lc.Name, lc.GCPProject, infra.ProjectMarkerObject, bucketURL, m.GCPProject)
	}
	// Best effort: the next command checks again if this can't be saved.
	_ = localcfg.SaveNameCheck(getenv, lc.Name, localcfg.NameCheck{GCPProject: lc.GCPProject, RunsBucket: bucketURL, CheckedAt: now})
	return nil
}

// selectedProjectName is the name of the project config a command with no
// cloud flags would act on (from FUGARO_PROJECT, FUGARO_CONFIG, the
// working directory's checkout, or the one project config), or "" when
// none is selectable. It makes no cloud call and prints nothing: it only
// lets `validate` and `config example` name the project.
func selectedProjectName(ctx context.Context) string {
	if lc := selectedProjectConfig(ctx); lc != nil {
		return lc.Name
	}
	return ""
}

// selectedProjectConfig is the project config selectedProjectName names, or
// nil.
func selectedProjectConfig(ctx context.Context) *localcfg.Config {
	lc, _ := selectedProjectConfigErr(ctx)
	return lc
}

// selectedProjectConfigErr is selectedProjectConfig with the reason it found
// none: a nil error for a machine where nothing selects a project config (no
// config at all, or several and nothing picking one — the states the offline
// commands work in, and the ones "this command has none selected" is true of),
// and localcfg.Select's own error for a project config that is there and was
// refused — a real problem with the operator's own config, which
// selectedProjectConfig's nil cannot be told apart from.
//
// The commands that only want the config if there is one keep calling
// selectedProjectConfig; `fugaro validate` calls this one, because it printed
// the second state as the first: a config whose routing switch names a model no
// entry claims fails at load (localcfg's CheckRouting), and validate said "this
// command has none selected" about it and exited 0.
//
// A checkout whose own fugaro.yaml cannot be read is swallowed here too, as it
// always was: that is a problem with the file being validated, which validate
// reports against the file itself, not a selection that failed.
func selectedProjectConfigErr(ctx context.Context) (*localcfg.Config, error) {
	return selectedProjectErr(ctx, cloudOptions{}, checkoutProject)
}

// selectedProjectConfigReadOnly is selectedProjectConfig without the
// recording: the same selection, resolved through resolveCheckout rather
// than checkoutProject, so looking at a checkout does not remember it.
//
// It is for the one caller that asks the question on EVERY command, before
// the command has done anything: the update check's "does this project's
// config say update_check: false" (updateCheckDisabled, reached from
// NewRootCmd's PersistentPreRun). Recording there would make every command
// that runs in a checkout write the remembered checkouts — `fugaro config
// list` among them, and that one is a read the console spawns under a rule
// of its own, that a read the console spawns changes nothing.
// TestTheUpdateCheckLookupRemembersNothing is what pins this: it runs two
// commands the console never spawns and that resolve no checkout of their
// own — bare `fugaro backends` and `fugaro update --check` — from inside an
// unremembered checkout and asserts no state file, and it fails when this
// resolver is swapped for selectedProjectConfig. (A test over the console's
// own reads cannot pin it: consoleReadPaths' context mark stops the recording
// there whatever resolver the pre-run used.) A command that resolves the
// checkout for its own work still records it, because it calls
// checkoutProject.
func selectedProjectConfigReadOnly(ctx context.Context) *localcfg.Config {
	lc, _ := selectedProjectErr(ctx, cloudOptions{}, resolveCheckout)
	return lc
}

// selectedProjectErr is selectedProjectConfigErr with the checkout resolver
// given: checkoutProject remembers the checkout it resolves, resolveCheckout
// does not. o is whose flags select, so a caller holding a command's options
// gets the same project that command will act on.
func selectedProjectErr(ctx context.Context, o cloudOptions, resolve func(context.Context, string) (*localcfg.Checkout, error)) (*localcfg.Config, error) {
	co, err := resolve(ctx, "")
	if err != nil {
		return nil, nil
	}
	if co != nil && co.Project == "" {
		// A checkout without project: would refuse; the file being
		// written is the one that lacks it.
		co = nil
	}
	_, lc, err := selectFrom(o, co, false)
	if err == nil {
		return lc, nil
	}
	var se *localcfg.SelectError
	if errors.As(err, &se) {
		// Nothing selected, or several and nothing picking one: a state, not a
		// broken config.
		return nil, nil
	}
	return nil, err
}

// checkRepoProject refuses a repository whose fugaro.yaml names another
// project than the installation update is adding it to.
func checkRepoProject(fugaroYAML, installation string) error {
	if fugaroYAML == installation {
		return nil
	}
	return userErr("fugaro.yaml names project %s, but this installation is project %s", fugaroYAML, installation)
}

// baseProjectWarning is the warning, or "", about the base branch on
// origin: the runner reads project: from origin/<base>'s fugaro.yaml, not
// from the checkout's, so onboarding from a feature branch works only once
// the base says the same. It fetches the base; any failure to do so is a
// warning, not a refusal. A base without a fugaro.yaml says nothing.
func baseProjectWarning(ctx context.Context, root, base, project string) string {
	repo, err := gitops.Open(root, []string{"GIT_TERMINAL_PROMPT=0"})
	if err == nil {
		err = repo.FetchBase(ctx, base)
	}
	var data []byte
	if err == nil {
		var mode string
		if mode, err = repo.TreeEntryMode(ctx, "origin/"+base, "fugaro.yaml"); err == nil && mode == "" {
			// A base with no fugaro.yaml at all (a repository being
			// onboarded) has no project to disagree about.
			return ""
		}
	}
	if err == nil {
		data, err = repo.ShowFugaroYAML(ctx, "origin/"+base)
	}
	if err != nil {
		return fmt.Sprintf("couldn't check origin/%s's fugaro.yaml for project: %s (%v); runs read it from there", base, project, err)
	}
	got, err := config.ProjectOf(data)
	switch {
	case err != nil:
		return fmt.Sprintf("origin/%s's fugaro.yaml can't say which project it belongs to (%v); runs will refuse until %s's fugaro.yaml says project: %s", base, err, base, project)
	case got == project:
		return ""
	case got == "":
		return fmt.Sprintf("origin/%s's fugaro.yaml has no `project:`; runs will refuse until %s's fugaro.yaml says project: %s", base, base, project)
	}
	return fmt.Sprintf("origin/%s's fugaro.yaml names project %s; runs will refuse until %s's fugaro.yaml says project: %s", base, got, base, project)
}

// checkoutOriginAt is dir's (default: the working directory's) checkout's
// origin host and repository (owner/name), "" with none or one git config
// rewrites (not trusted by name).
func checkoutOriginAt(dir string) (host, repo string) {
	ctx := context.Background()
	if dir == "" {
		dir = "."
	}
	root, err := gitRead(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", ""
	}
	if oi, ok := readOrigin(ctx, root); ok && !oi.Rewritten {
		return oi.Host, oi.Repo
	}
	return "", ""
}
