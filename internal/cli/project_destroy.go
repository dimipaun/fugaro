package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

// The teardown's seams (docs/issues-6115-6138-6154-5928/teardown-contract.md);
// a test replaces them.
var (
	planTeardown  = infra.PlanTeardown
	quiesce       = infra.Quiesce
	applyTeardown = infra.ApplyTeardown
	// teardownClients are the cloud clients a teardown deletes with; the
	// Firestore one is nil for a project with no database.
	teardownClients = func(ctx context.Context, lc *localcfg.Config, firebase string, hasDB bool) (*infra.Clients, *firestore.Client, error) {
		c, err := newInitClients(ctx, lc)
		if err != nil || !hasDB {
			return c, nil, err
		}
		s, err := (&initRun{}).firestoreStep(ctx, lc, firebase)
		if err != nil {
			return nil, nil, err
		}
		return c, s.FS, nil
	}
)

// teardownTerraform opens terraform on a teardown's workdirs, with init's
// allowlisted environment.
func teardownTerraform(lc *localcfg.Config, out io.Writer, guard func(context.Context) error) func(*infra.Workdir) (*tf.TF, error) {
	return func(wd *infra.Workdir) (*tf.TF, error) {
		if err := refuseHostileEnv(lc); err != nil {
			return nil, err
		}
		bin, err := exec.LookPath("terraform")
		if err != nil {
			return nil, userErr("destroy needs terraform (>= 1.9, < 2) on PATH: %v", err)
		}
		_, t, err := (&initRun{}).terraformAt(bin, wd)
		if err != nil {
			return nil, err
		}
		t.Out, t.Guard = out, guard
		return t, nil
	}
}

func newProjectDestroyCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "destroy --project NAME",
		Short: "Delete a project: what Fugaro made in the cloud, and this machine's files",
		Long: "Delete a project for good: what Fugaro made in the cloud, then this machine's\n" +
			"files for it. What setup adopted is left and named.\n\n" +
			"Only the owner runs it, at a terminal, on the machine that holds the project's\n" +
			"config file, typing the Firebase project's ID. It refuses a coding agent's\n" +
			"session, a workspace owner or member, and runs in flight.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runProjectDestroy(cmd, name)
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "the project to delete (required)")
	return cmd
}

func runProjectDestroy(cmd *cobra.Command, name string) error {
	const kept = "nothing was deleted"
	// The fences that need no config come before anything is read. There is no
	// --json flag, so cobra refuses one (D4843).
	if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
		return userErr("%s: project destroy is the owner's own step: %s", kept, initflow.AgentRefusal(m))
	}
	if !stdinIsTerminal(cmd.InOrStdin()) {
		return userErr("%s: %s", initflow.NeedsTerminal("typing the Firebase project's ID"), kept)
	}
	if name == "" {
		return userErr("%s: name the project: fugaro project destroy --project NAME", kept)
	}
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	ctx, out := cmd.Context(), cmd.OutOrStdout()

	// Only the project's own config file will do: the shared config has none,
	// so a teammate's machine stops here.
	lc, path, err := localcfg.LoadProject(os.Getenv, name)
	if err != nil {
		return userErr("%s: destroy needs project %s's own config file, on the owner's machine: %v", kept, name, err)
	}
	printProjectHeader(cmd.ErrOrStderr(), lc)
	if lc.Workspace != "" {
		return userErr("%s: %s is in workspace %s; remove it first with fugaro workspace project rm %s", kept, name, lc.Workspace, name)
	}
	if lc.WorkspaceMembers != nil && len(*lc.WorkspaceMembers) > 0 {
		return userErr("%s: %s owns a workspace with members; remove each with fugaro workspace project rm", kept, name)
	}

	var db *rtdb.Client
	if lc.Budget != nil && lc.Budget.RTDBURL != "" {
		if _, db, err = budgetDBFor(ctx, lc); err != nil {
			return err
		}
		defer db.Close()
	}
	firebase := lc.GCPProject
	if lc.Budget != nil && lc.Budget.FirebaseProject != "" {
		firebase = lc.Budget.FirebaseProject
	}
	clients, store, err := teardownClients(ctx, lc, firebase, db != nil)
	if err != nil {
		return err
	}
	wd, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return userErr("%s: %v", kept, err)
	}
	// Set after the owner's consent; terraform checks it before each command.
	var lease *infra.UpdateLease
	held := func(ctx context.Context) error { return lease.Held(ctx) }
	plan, err := planTeardown(ctx, infra.TeardownInput{
		Project: lc.Name, GCPProject: lc.GCPProject, Region: lc.Region, FirebaseProject: firebase,
		StateBucket: infra.StateBucketName("", lc), ManagedStateBucket: managedmode.ManagedStateBucketName(lc.GCPProject),
		Clients: clients, RTDB: db, Firestore: store,
		Terraform: teardownTerraform(lc, cmd.ErrOrStderr(), held), Held: held,
		// Under the project's state directory, which forgetMachine removes.
		Workdir: filepath.Join(filepath.Dir(wd), "teardown"),
	})
	if err != nil {
		return remote(fmt.Errorf("%s: %w", kept, err))
	}
	if db == nil && !plan.Pending {
		return userErr("%s: budget.rtdb_url is not set, so runs in flight cannot be read", kept)
	}

	// A project already pending deletion has nothing left to ask.
	var running map[string]map[string]budget.AgentEntry
	if !plan.Pending {
		if running, err = destroyRunsInFlight(ctx, db, lc); err != nil {
			return err
		}
	}
	printTeardownPlan(out, lc, plan)
	if !plan.Pending {
		printOpenPullRequests(ctx, out, lc)
	}
	if n := runsCount(running); n > 0 {
		for _, slug := range slices.Sorted(maps.Keys(running)) {
			for _, id := range slices.Sorted(maps.Keys(running[slug])) {
				e := running[slug][id]
				fmt.Fprintf(out, "running: %s %s %s\n", task.ShortRun(id), oneLine(e.Repo), clipRunes(oneLine(e.Title), 60))
			}
		}
		return userErr("%s: %d run(s) in flight; let them end or cancel them, then destroy", kept, n)
	}

	typed, err := readDestroyConsent(cmd, firebase)
	if err != nil || typed != firebase {
		return userErr("%s: that is not the Firebase project's ID, %s", kept, firebase)
	}

	// No update may apply what is being destroyed. A pending project has
	// nothing left to hold.
	if !plan.Pending {
		holder := infra.UpdateLeaseHolder{Host: hostName(), PID: os.Getpid(), Command: "fugaro project destroy"}
		lease, err = infra.AcquireUpdateLease(ctx, infra.NewUpdateLeaseStore(clients.Storage, plan.Input.StateBucket),
			lc.GCPProject, holder, updateLeaseWait, nil)
		var busy *infra.UpdateLeaseBusyError
		switch {
		case errors.As(err, &busy):
			return userErr("%s: %s holds the update lease of project %s; rerun when it finishes", kept, busy.Holder.Who(), busy.Project)
		case err != nil && !errors.Is(err, infra.ErrNoUpdateLease):
			return remote(fmt.Errorf("%s: could not take the update lease: %w", kept, err))
		}
		// A full destroy takes the lease's bucket with it, so this may fail.
		defer func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = lease.Release(rctx)
		}()
	}

	// The order from here is R2's: daemon off, cloud tick paused, runs read
	// again, the cloud, this machine.
	if lc.OrchestratorDaemon {
		lc.OrchestratorDaemon = false
		data, err := lc.Marshal()
		if err == nil {
			err = localcfg.WriteConfigFile(path, data)
		}
		if err != nil {
			return userErr("%s: could not turn the orchestrator daemon off: %v", kept, err)
		}
	}
	if !plan.Pending {
		if err := quiesce(ctx, plan); err != nil {
			return remote(fmt.Errorf("%s: could not pause the orchestrator: %w", kept, err))
		}
		again, err := destroyRunsInFlight(ctx, db, lc)
		if err != nil {
			return err
		}
		if n := runsCount(again); n > 0 {
			return userErr("%s: %d run(s) started meanwhile; the orchestrator is left paused, destroy again when they end", kept, n)
		}
	}
	if err := applyTeardown(ctx, plan, out); err != nil {
		return remote(fmt.Errorf("the config is kept, run this again to finish: %w", err))
	}
	if err := forgetMachine(lc); err != nil {
		return userErr("the cloud side is done, but this machine's files are not all removed: %v; run this again", err)
	}
	fmt.Fprintf(out, "destroyed project %s\n", lc.Name)
	for _, l := range plan.Left {
		fmt.Fprintf(out, "left in place: %s\n", l)
	}
	for _, s := range plan.OwnerSteps {
		fmt.Fprintf(out, "for you to do: %s\n", s)
	}
	printGitCredentials(out, lc)
	return nil
}

// destroyRunsInFlight is the run registry, after checking the database is not
// another installation's. One with neither a project name nor a mark is let
// through: a teardown that failed late has already deleted them.
func destroyRunsInFlight(ctx context.Context, db *rtdb.Client, lc *localcfg.Config) (map[string]map[string]budget.AgentEntry, error) {
	var owner string
	found, err := db.Get(ctx, budget.PathProject, &owner)
	if err != nil {
		return nil, dbErr(lc, err, false)
	}
	if found && owner != lc.Name {
		return nil, userErr("nothing was deleted: the database at budget.rtdb_url belongs to project %q, not %q", oneLine(owner), lc.Name)
	}
	// The delete checks the mark, GCP project included, so check it up front.
	var mark struct {
		By         string `json:"managed_by"`
		Project    string `json:"project"`
		GCPProject string `json:"gcp_project"`
	}
	found, err = db.Get(ctx, budget.PathMark, &mark)
	if err != nil {
		return nil, dbErr(lc, err, false)
	}
	if found && mark.By != "fugaro" {
		return nil, userErr("nothing was deleted: the mark in the database at budget.rtdb_url is not Fugaro's")
	}
	if found && (mark.Project != lc.Name || mark.GCPProject != lc.GCPProject) {
		return nil, userErr("nothing was deleted: the database at budget.rtdb_url is marked for project %q in %q", oneLine(mark.Project), oneLine(mark.GCPProject))
	}
	return inFlightRegistry(ctx, db, lc)
}

// readDestroyConsent is D4843's one read: the owner types the Firebase
// project's ID. The caller has already refused anything but a person's
// terminal, so it cannot wait on a closed stdin.
func readDestroyConsent(cmd *cobra.Command, firebase string) (string, error) {
	fmt.Fprintf(cmd.ErrOrStderr(), "Type the Firebase project's ID (%s) to delete: ", firebase)
	line, err := readConfirmLine(cmd.InOrStdin())
	return strings.TrimSpace(line), err
}

func printTeardownPlan(out io.Writer, lc *localcfg.Config, plan infra.TeardownPlan) {
	if plan.Created {
		fmt.Fprintf(out, "destroy deletes the whole GCP project %s (restorable for 30 days)\n", lc.GCPProject)
	} else {
		fmt.Fprintf(out, "destroy deletes what Fugaro made in GCP project %s; there is no restore\n", lc.GCPProject)
	}
	list := func(what string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(out, "  %s: %s\n", what, strings.Join(items, ", "))
		}
	}
	list("Terraform roots", plan.Roots)
	list("buckets", plan.Buckets)
	list("state buckets", plan.StateBuckets)
	var jobs []string
	for _, j := range plan.ProtectedJobs {
		jobs = append(jobs, j.Name)
	}
	list("protected jobs", jobs)
	list("secrets", plan.Secrets)
	if !plan.Pending && (!plan.Created || plan.Input.FirebaseProject != "" && plan.Input.FirebaseProject != lc.GCPProject) {
		fmt.Fprintf(out, "  Fugaro's data in the Realtime Database and Firestore of %s is deleted\n", cmp.Or(plan.Input.FirebaseProject, lc.GCPProject))
	}
	list("left in place", plan.Left)
	list("for you to do", plan.OwnerSteps)
}

// forgetMachine removes this machine's files for the project; the config goes
// last, so a failure can be retried.
func forgetMachine(lc *localcfg.Config) error {
	wd, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Dir(wd)); err != nil {
		return err
	}
	return localcfg.ForgetProject(os.Getenv, lc.Name)
}

// printGitCredentials names what only the git host can revoke (R5).
func printGitCredentials(out io.Writer, lc *localcfg.Config) {
	for _, t := range lc.BitbucketTokens {
		fmt.Fprintf(out, "revoke at Bitbucket: access token %s\n", oneLine(t.Name))
	}
	apps := map[string]bool{}
	for _, r := range lc.Repos {
		if r.GitHubAppID != "" {
			apps[r.GitHubAppID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		fmt.Fprintf(out, "revoke at GitHub: GitHub App %s\n", id)
	}
}
