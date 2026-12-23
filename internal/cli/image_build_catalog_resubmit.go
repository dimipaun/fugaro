package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// This file is the stage's own submission of a catalog rebuild, kept out of
// init*.go for the reason the manual command's is (image_build_catalog.go): the
// marker read here only wires the session into the gate (openBuildManaged), the
// same read the manual path makes, and the gate's decision and refusal are
// driven where that path's are (image_build_managed_test.go). init's own
// agent-marker census (managed_test.go) scopes itself to init*.go, so a
// submission hook does not belong in it.

// runCatalogResubmit is catalogRebuild's default (B2, D3811): one stale
// entry's rebuild, submitted from anywhere through R1's catalogResubmitter —
// the nightly check's own request, pinned to the definition the runs bucket
// holds and the commit the entry's record names (or the branch head an update
// staged for it, imageBuildOptions.head), as the project's build identity. It opens no checkout and reads no repository, so a machine that is
// not the entry's checkout rebuilds it exactly as one that is.
//
// It is judged and waited for as `fugaro image build <entry>` is: it takes the
// project-admin gate (F19) and, in a managed project, the entry's admission
// (admitEntry) — the same two the manual command takes — and the build is
// waited for before it returns, so the stage's lease covers the whole build. A
// session the gate refuses returns its refusal (initflow.AgentError), and a
// caller the project-admin gate refuses returns catalogNotAdminError; the stage
// prints either as the entry's one-line not-rebuilt refusal rather than as a
// failure (catalogOutcome, D3819 as the owner ruled 2026-12-09).
func runCatalogResubmit(cmd *cobra.Command, name string, o imageBuildOptions) error {
	ctx := cmd.Context()
	env, err := openBuildCloud(ctx, o)
	if err != nil {
		return err
	}
	defer env.Close()
	lc := env.lc
	cat, catErr := effectiveCatalog(ctx, env)
	if catErr != nil {
		// The published node is not what names the entry here — the stage read it
		// from this machine's own configuration (staleCatalog) and hands it in —
		// and effectiveCatalog leaves the local catalog standing when the node
		// cannot be read, so a node this machine cannot read is said out loud and
		// the rebuild goes on from the local catalog. Failing the update over it
		// would stop every other stage for a read this rebuild does not depend on
		// (the same reading runImageBuildCatalogOrDerived makes).
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: could not read the project's published policy (%s), so this machine's own configuration is what names the entry to rebuild\n", oneLine(catErr.Error()))
	}
	if cat == nil || len(cat.Entries) == 0 {
		return userErr("this project has no image catalog, so there is no entry %s to rebuild", pluginwire.Printable(name))
	}
	e, ok := catalogEntryNamed(cat, name)
	if !ok {
		return userErr("this project's image catalog has no entry %s to rebuild", pluginwire.Printable(name))
	}
	at, assigned, err := catalogResubmitAssignment(lc, e)
	if err != nil {
		return userErr("%v", err)
	}
	if !assigned {
		return userErr("the entry %s is built in %s, and this installation cannot build there: the nightly check rebuilds it once its key names a credential", pluginwire.Printable(name), pluginwire.Printable(e.Source.Repo))
	}
	conds := initflow.Conditions{Terminal: stdinIsTerminal(cmd.InOrStdin()), JSON: o.asJSON, Agent: agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))}
	m, head, err := admitAndStage(ctx, cmd, env, cat, e, at, conds, o.head)
	if err != nil {
		return err
	}
	id, src, err := newCatalogResubmitter(lc, cat).ResubmitAt(ctx, e, head)
	if err != nil {
		return userErr("%v", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), src.Line())
	if o.submitted != nil {
		o.submitted(id)
	}
	// The submission IS the write the gate's record is about, so it is written
	// whatever the wait after it did — the build is out and keeps billing, and
	// the record is the audit a managed project has instead of the confirmation
	// (D1025, the manual path's own rule).
	if err := m.recorded(ctx); err != nil {
		return err
	}
	b, err := gcp.NewBuilder(ctx, gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region, Endpoints: checkEndpoints}, lc.BuildRegion())
	if err != nil {
		return remote(err)
	}
	if _, err := b.Wait(ctx, id, 0); err != nil {
		return remote(err)
	}
	return nil
}

// catalogNotAdminError is one update rebuild the caller may not make: a catalog
// build is the project admin's (F19) — the same gate `fugaro image build
// <entry>` takes — so a non-admin's update rebuilds nothing. The stage prints
// the one-line not-rebuilt refusal for it (catalogOutcome) rather than failing
// the update, the way it does for a session the managed gate refuses. cause is
// the gate's own sentence, kept for the error value and never printed.
//
// Only a roster the caller is not in is this error (accessDenied): a roster or
// a credential this machine could not read is a check that did not run, and it
// keeps its own sentence and fails the stage rather than telling its reader to
// ask for a grant that would change nothing.
type catalogNotAdminError struct{ cause error }

func (e *catalogNotAdminError) Error() string {
	return "the catalog rebuild is the project admin's (" + oneLine(e.cause.Error()) + ")"
}

func (e *catalogNotAdminError) Unwrap() error { return e.cause }

// admitCatalogResubmit is the managed gate's judgement of one resubmitted
// rebuild (D3818), made immediately before the submission the way
// runImageBuildCatalog makes it for the manual command: the plan is the one
// entry's, the account is the project's build identity, and the repository the
// row restates is the project's own assignment (D3811). A nil *buildManaged is
// the whole of the answer for every session the gate does not judge
// (openBuildManaged), and its recorded is a no-op.
//
// The project-admin gate comes first, exactly as it does for the manual command
// (runImageBuildCatalog, F19): a catalog build is the project's own, so a
// caller who does not hold admin at project scope rebuilds nothing here, and
// the stage prints the one-line not-rebuilt refusal for the entry
// (catalogOutcome, the owner's ruling of 2026-12-09).
func admitCatalogResubmit(ctx context.Context, cmd *cobra.Command, env *cloudEnv, cat *config.Catalog, e config.Entry, at catalogCheckRepo, conds initflow.Conditions) (*buildManaged, error) {
	if err := accessGateProject(ctx, env.lc, nil, "nothing was built", "rebuilding a catalog entry"); err != nil {
		var denied *accessDenied
		if !errors.As(err, &denied) {
			// The gate did not run — a roster or a credential this machine could
			// not read, or GODEBUG — and its own sentence is what says so. It is
			// the stage's failure, not a caller the roster refuses, and the
			// admin's line would name a cause that is not this one.
			return nil, err
		}
		return nil, &catalogNotAdminError{cause: err}
	}
	m := openBuildManaged(ctx, env, conds)
	if !m.standsIn(conds) {
		return m, nil
	}
	host, err := infra.RegistryHost(env.lc)
	if err != nil {
		return m, userErr("%v", err)
	}
	registry := host + "/" + gcp.SharedRegistryRepoID()
	account := gcp.BuildIdentityEmail(env.lc.GCPProject)
	base := env.lc.BaseImage(config.BaseKind)
	plan := buildPlan{
		Repo: at.Repo, Slug: at.Slug, Origin: at.Repo, Entry: e.Name, Entries: []string{e.Name},
		Kind: config.BaseKind, Base: base, Account: account, Registry: registry,
		Machine: env.lc.Build.MachineType,
		What:    catalogBuildBanner([]config.Entry{e}, env.lc.Build.MachineType, account, registry),
	}
	return m, m.admitEntry(ctx, cmd, conds, cat, e, plan)
}

// admitAndStage is the gate first and the staging after it: a copy is written
// only for a rebuild the gate admitted.
func admitAndStage(ctx context.Context, cmd *cobra.Command, env *cloudEnv, cat *config.Catalog, e config.Entry, at catalogCheckRepo, conds initflow.Conditions, stage func(context.Context, config.Entry) catalogHead) (*buildManaged, catalogHead, error) {
	m, err := admitCatalogResubmit(ctx, cmd, env, cat, e, at, conds)
	if err != nil {
		return nil, catalogHead{}, err
	}
	if stage == nil {
		return m, catalogHead{}, nil
	}
	head := stage(ctx, e)
	return m, head, head.err
}
