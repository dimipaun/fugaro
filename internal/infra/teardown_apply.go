package infra

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

func (in TeardownInput) separateFirebase() bool {
	return in.FirebaseProject != "" && in.FirebaseProject != in.GCPProject
}

// roots is what destroying the roots needs. On the created path only a
// separate Firebase project's root is destroyed: the rest go with the project.
func (in TeardownInput) roots(created bool) rootDestroy {
	r := rootDestroy{c: in.Clients, gcpProject: in.GCPProject, region: in.Region, firebaseProject: in.FirebaseProject,
		stateBucket: in.StateBucket, managedStateBucket: in.ManagedStateBucket, workdir: in.Workdir, terraform: in.Terraform}
	if created {
		r.only = []string{}
		if in.separateFirebase() {
			r.only = []string{"firebase"}
		}
	}
	return r
}

// rootNames are the roots of the plan that a teardown destroys.
func (in TeardownInput) rootNames(created bool, plan rootDestroyPlan) []string {
	var out []string
	for _, r := range plan.roots {
		if !created || r.name == "firebase" && in.separateFirebase() {
			out = append(out, r.name)
		}
	}
	return out
}

func (in TeardownInput) held(ctx context.Context) error {
	if in.Held == nil {
		return nil
	}
	return in.Held(ctx)
}

func (in TeardownInput) data() fugaroData {
	fp := in.FirebaseProject
	if fp == "" {
		fp = in.GCPProject
	}
	return fugaroData{db: in.RTDB, fs: in.Firestore, project: in.Project, gcpProject: in.GCPProject, firebaseProject: fp}
}

// PlanTeardown reads what a teardown would do, and refuses what it would not.
func PlanTeardown(ctx context.Context, in TeardownInput) (TeardownPlan, error) {
	t, err := planCreatedTeardown(ctx, in.Clients, in.Project, in.GCPProject, in.FirebaseProject)
	if err != nil {
		return TeardownPlan{}, err
	}
	p := TeardownPlan{Input: in, Created: t.Created, CreatedLabel: t.Label, Marked: t.Marked, Pending: t.Pending, OwnerSteps: t.OwnerSteps}
	if p.Pending {
		if in.separateFirebase() {
			p.OwnerSteps = append(p.OwnerSteps, fmt.Sprintf("check the Firebase project %s for what Fugaro left: its state goes with %s", in.FirebaseProject, in.GCPProject))
		}
		return p, nil
	}
	if in.Firestore != nil && (!p.Created || in.separateFirebase()) {
		if _, err := in.data().firestoreMarked(ctx); err != nil {
			return TeardownPlan{}, err
		}
	}
	// Read on both paths: the orchestrator's tick is in the installation's state.
	rd := in.roots(p.Created)
	roots, err := planRootDestroy(ctx, rd)
	if err != nil {
		return TeardownPlan{}, err
	}
	p.Roots = in.rootNames(p.Created, roots)
	for _, r := range roots.roots {
		for _, j := range r.jobs {
			p.ProtectedJobs = append(p.ProtectedJobs, TeardownJob{j.project, j.region, j.name})
		}
	}
	p.Tick = TeardownJob{roots.tick.project, roots.tick.region, roots.tick.name}
	p.Left = roots.left
	if p.Created {
		if in.separateFirebase() && len(p.Roots) == 0 {
			p.OwnerSteps = append(p.OwnerSteps, fmt.Sprintf("no Firebase state found, so nothing in %s is destroyed; check it", in.FirebaseProject))
		}
		return p, nil
	}
	if len(p.Roots) == 0 {
		p.OwnerSteps = append(p.OwnerSteps, fmt.Sprintf("no Terraform state found, so no root is destroyed; check %s for what remains", in.GCPProject))
	}
	p.Buckets = roots.buckets
	for _, name := range p.Buckets {
		b, err := in.Clients.Storage.Buckets.Get(name).Context(ctx).Do()
		if notFound(err) {
			continue
		}
		if err != nil {
			return TeardownPlan{}, fmt.Errorf("reading gs://%s: %w", name, err)
		}
		if owner, ok := b.Labels[gcp.LabelProject]; ok && owner != in.Project {
			return TeardownPlan{}, userErr("gs://%s is labelled for Fugaro project %q, not %q, so nothing is destroyed", name, owner, in.Project)
		}
	}
	var other []string
	if p.Secrets, other, err = planSecrets(ctx, in.Clients, in.Project, in.GCPProject, roots.secrets); err != nil {
		return TeardownPlan{}, err
	}
	for _, id := range other {
		p.Left = append(p.Left, fmt.Sprintf("the secret %s, not shown to be this project's", id))
	}
	for _, name := range []string{in.StateBucket, in.ManagedStateBucket} {
		if name == "" {
			continue
		}
		exists, err := CheckStateBucket(ctx, in.Clients, in.GCPProject, name)
		if err != nil {
			return TeardownPlan{}, err
		}
		if exists {
			p.StateBuckets = append(p.StateBuckets, name)
		}
	}
	return p, nil
}

// Quiesce pauses the cloud orchestrator's scheduler job, and nothing else.
func Quiesce(ctx context.Context, p TeardownPlan) error {
	return pauseOrchestratorTick(ctx, p.Input.Clients, p.Tick.Project, p.Tick.Region, p.Tick.Name)
}

// ApplyTeardown deletes what the plan names, in the contract's order. It stops
// at the first failure, so the state buckets go only after all the rest.
func ApplyTeardown(ctx context.Context, p TeardownPlan, w io.Writer) error {
	in := p.Input
	// The evidence, read again before anything is deleted on its word.
	if p.Created || p.Pending {
		t, err := planCreatedTeardown(ctx, in.Clients, in.Project, in.GCPProject, "")
		if err != nil {
			return err
		}
		if p.Created && !t.Created || p.Pending && !t.Pending {
			return userErr("GCP project %s changed since it was read, so nothing is deleted; run this again", in.GCPProject)
		}
	}
	if p.Pending {
		if p.Created {
			return deleteCreatedProject(ctx, in.Clients, in.Project, in.GCPProject, w)
		}
		fmt.Fprintf(w, "GCP project %s is already pending deletion; nothing in it is deleted\n", in.GCPProject)
		return nil
	}
	if p.Created && !in.separateFirebase() {
		if err := in.held(ctx); err != nil {
			return err
		}
		return deleteCreatedProject(ctx, in.Clients, in.Project, in.GCPProject, w)
	}
	// The roots are read, and every refusal made, before the first delete.
	rd := in.roots(p.Created)
	roots, err := planRootDestroy(ctx, rd)
	if err != nil {
		return err
	}
	if now := in.rootNames(p.Created, roots); !slices.Equal(now, p.Roots) {
		return userErr("the Terraform states changed since they were read (%v, now %v), so nothing is deleted; run this again", p.Roots, now)
	}
	if !p.Created {
		if err := emptyBuckets(ctx, in.Clients, in.GCPProject, p.Buckets); err != nil {
			return err
		}
	}
	if err := applyRootDestroy(ctx, rd, roots); err != nil {
		return err
	}
	// Terraform checks the lease itself; the deletes outside it are checked here.
	if err := in.held(ctx); err != nil {
		return err
	}
	if err := deleteFugaroData(ctx, in.data(), w); err != nil {
		return err
	}
	if err := in.held(ctx); err != nil {
		return err
	}
	if p.Created {
		return deleteCreatedProject(ctx, in.Clients, in.Project, in.GCPProject, w)
	}
	if err := deleteSecrets(ctx, in.Clients, in.Project, in.GCPProject, p.Secrets); err != nil {
		return err
	}
	if err := in.held(ctx); err != nil {
		return err
	}
	return deleteStateBuckets(ctx, in.Clients, in.GCPProject, p.StateBuckets)
}
