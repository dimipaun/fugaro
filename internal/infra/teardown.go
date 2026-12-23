package infra

import (
	"context"
	"io"

	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// The contract between `fugaro project destroy` and what deletes the cloud
// side: docs/issues-6115-6138-6154-5928/teardown-contract.md.

// TeardownInput is what planning reads, from the caller's config and clients.
type TeardownInput struct {
	Project, GCPProject, Region string
	// FirebaseProject is the Firebase project; GCPProject or "" means it is
	// not a separate one.
	FirebaseProject string
	// StateBucket is StateBucketName's answer; ManagedStateBucket is
	// managed.ManagedStateBucketName's, which this package cannot import.
	StateBucket, ManagedStateBucket string

	Clients *Clients
	// RTDB and Firestore are the Firebase project's; nil when it has none.
	RTDB      *rtdb.Client
	Firestore *firestore.Client
	// Terraform opens terraform on a prepared workdir.
	Terraform func(*Workdir) (*tf.TF, error)
	// Workdir is where the destroy-only roots are written.
	Workdir string
	// Held is the caller's lease check, an error once it is lost; nil is none.
	Held func(context.Context) error
}

// TeardownJob is a Cloud Run or Scheduler job by its full coordinates.
type TeardownJob struct{ Project, Region, Name string }

// TeardownPlan is what a teardown will do, as PlanTeardown found it.
type TeardownPlan struct {
	Input TeardownInput

	// Created deletes the whole GCP project. It is true only on both pieces
	// of evidence, CreatedLabel "true" and Marked, or on CreatedLabel "true"
	// and Pending, when the mark can no longer be read.
	Created      bool
	CreatedLabel string
	Marked       bool
	// Pending says the GCP project is already pending deletion: nothing in it
	// is read or deleted.
	Pending bool

	Roots []string
	// Buckets are emptied before the roots are destroyed; StateBuckets are
	// deleted last.
	Buckets, StateBuckets []string
	// Secrets are Fugaro's that no state holds, deleted through the API.
	Secrets []string
	// ProtectedJobs are deleted through the Cloud Run API.
	ProtectedJobs []TeardownJob
	// Tick is the cloud orchestrator's scheduler job; zero when there is none.
	Tick TeardownJob
	// Left is what destroy leaves and names; OwnerSteps is what only the owner
	// can do.
	Left, OwnerSteps []string
}

var (
	_ func(context.Context, TeardownInput) (TeardownPlan, error) = PlanTeardown
	_ func(context.Context, TeardownPlan) error                  = Quiesce
	_ func(context.Context, TeardownPlan, io.Writer) error       = ApplyTeardown
)
