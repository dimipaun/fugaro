// Package managed holds the fact that makes a project Fugaro-managed: the
// object the run that created the project writes at the root of the runs
// bucket, and (the task after this one) the read that fails closed over it.
// The object is the authority for whether confirmations may be skipped
// (docs/managed-projects/spec.md, decisions D56 and D57), so no
// credential a run holds may have a write path to it — the shape of that,
// and the tests that assert it, are in this file's WriteMarker and its
// test.
package managed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/safetext"
)

const (
	// MarkerObject is the creation fact: an object at the root of the runs
	// bucket, beside fugaro/project.json. The root is the whole point — the
	// bucket's grants to a job account, a build account and a launcher are
	// all conditioned to a prefix below it (gcp.JobBucketPrefixes,
	// gcp.BuildBucketPrefixes, gcp.LauncherBucketCondition), so the account
	// a run's agent holds has no write path to this key, and the identity
	// that does is the operator's own.
	//
	// It is an object rather than a Terraform resource for D74's reason:
	// fugaro update rewrites the installation's terraform.tfvars.json from its
	// own flags on every run, so a variable-driven object would be planned
	// to destroy on the next ordinary init — silently, with the apply that
	// follows reading "not managed".
	MarkerObject = "fugaro/managed.json"
	// MarkerVersion is the version of the object written when the creation
	// fact is all there is to record: a run that created the project and
	// chose no budget amount. It is what a run that is not managed writes
	// (Task 4.2: the amount is required for a managed creation and nothing
	// else changes), and it is what the runs before that task wrote, so it
	// stays readable and stays managed.
	MarkerVersion = 1
	// MarkerVersionBudget is the version written when the run also records
	// the monthly budget amount it chose, which a managed creation is
	// required to choose (Task 4.2, and D64's answer: the amount is required
	// at creation, with no silent default). The extension is **a version of
	// the same object rather than a second object** — one thing to find, one
	// thing to prove the bucket for, one thing for a reader to check — which
	// is the shape the plan's Task 4.2 asks for: the read of Task 0.2 is
	// taught this version, and any version it does not know stays refused.
	MarkerVersionBudget = 2
	// MarkerVersionBuilds is the version written when the creation fact also
	// records the bound on the billable image builds one agent-session
	// invocation of `fugaro image refresh` may start (D1013, spec §5). It is
	// the budget version plus one field, and it is a version of the same
	// object for the same reason version 2 is: one thing to find, one thing
	// to prove the bucket for, one thing for a reader to check. The field is
	// what makes the version, in both directions — a version-3 object has to
	// carry the bound (Bytes refuses one without), and a version-1 or
	// version-2 object cannot (the shape check refuses the key), so no
	// object reads as a bound that was never written.
	//
	// An older build refuses a version-3 object rather than reading it as the
	// version-2 shape it partly resembles: its Marker has no such field, its
	// decode refuses unknown fields, and its version switch knows two
	// versions. That is the fail-closed direction D1013 asks for — a project
	// marked by a newer CLI and applied by an older one keeps its
	// confirmations instead of applying with no bound — and
	// TestManagedMarkerBuildsVersionIsRefusedByAnOlderReader pins it.
	MarkerVersionBuilds = 3
	// MarkerVersionNoBuilds is the version written when the creation fact
	// records the budget amount and **no** bound on the billable image builds
	// its applies may start: the count version 3 carried is gone (D1543), and
	// what bounds a build now is the lease it takes from the same budget the
	// runs spend from (T8 of docs/no-prompt-policy's plan, and T10, which
	// removed the count). It is the budget version plus nothing, and it is a
	// version of the same object for the reason versions 2 and 3 are: one
	// thing to find, one thing to prove the bucket for, one thing for a reader
	// to check.
	//
	// Why it is a version and not an edit of version 3: a field was removed,
	// and removing a field from a format bumps that format's version — a
	// version-3 object still means what it always meant (a creation whose
	// applies were held to a recorded count), so this build keeps reading it
	// as exactly that, and a fact written from here on says by its version
	// that there is no count in it. The count a version-3 object carries is
	// read and no longer bounds anything: `fugaro update` converges such a
	// fact to this version in place (ConvergeMarker), and an installation
	// that has not been updated yet keeps working, which the HARD RULE
	// requires.
	//
	// A version-1 or version-2 object is left exactly where it is: version 2
	// already records the amount and no bound, so there is nothing in it to
	// converge, and version 1 records no amount for a version-4 write to
	// carry (WriteFlag is what replaces that one, when its owner runs it).
	MarkerVersionNoBuilds = 4

	// ProjectLabelKey and ProjectLabelValue are the second half of what makes
	// a project managed: a label on the GCP project itself, written by the
	// run that created it, in the same step that writes the object above
	// (Task 3.0; the plan's own spelling, `fugaro_managed=true`, and the
	// design's §5.1 item 3 records the spec's `fugaro-managed` as the name
	// not taken).
	//
	// It is a second mark and never a substitute: the object stays the whole
	// authority (D56/D57), and the label can only ever narrow what the object
	// says — a project is managed only when both agree, so an absent label, a
	// label with any other value and a project the read cannot fetch are all
	// "not managed". A label that could widen would be a way for anything
	// holding resourcemanager.projects.update to talk a run out of its
	// confirmations, which is the boundary this whole feature rests on
	// (design finding 14).
	//
	// It is not gcp.LabelManaged/gcp.ManagedValue, which are the
	// installation's label on the *runs bucket* (internal/backend/gcp) and a
	// different key on a different kind of object. A project label key lives
	// for the life of the project, which is why the two are declared apart.
	ProjectLabelKey   = "fugaro_managed"
	ProjectLabelValue = "true"
)

// Budget is the monthly amount and the currency a managed creation was
// required to choose, as the creation fact records them (Task 4.2). The two
// travel together because an amount is not an amount without the currency it
// is in — the Terraform budget refuses one without the other too
// (deploy/terraform/gcp/modules/installation/variables.tf's budget variable,
// the same three figures) — and what is recorded here is what the owner
// chose at creation, for a later run and a restore to read rather than
// guess. It is never a credential and never an estimate.
type Budget struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// The range a recorded amount lies in, in whole units of its currency — the
// unit the Terraform budget takes (`specified_amount.units`,
// deploy/terraform/gcp/modules/installation/budget.tf) and the one init's
// --budget is given in, not minor units. The floor is the Terraform budget's
// own (a whole amount above 0); the ceiling is Fugaro's: a monthly line of
// ten million whole units is above any budget a managed project is created
// with, and a figure beyond it is a typo or a value written by someone else,
// not a choice — it is what keeps an amount such as 9223372036854775807 from
// being believed as a line anything is compared against.
const (
	MinBudgetAmount int64 = 1
	MaxBudgetAmount int64 = 10_000_000
)

// The range a recorded image build bound lies in — kept for one caller, and
// for one reason: the version-3 fact, and only it. Version 3 was the version
// that carried the bound (D1013), and a version-3 object whose figure is
// outside this range is not a fact this build wrote, so it is refused rather
// than believed. Nothing writes a version-3 object any more (D1543 removed
// the count, and the version this build writes is MarkerVersionNoBuilds), the
// figure no longer bounds any build, and no caller reads it as a bound: the
// read's own answer is a fact of the version alone.
//
// The floor is one and the ceiling is Fugaro's: a bound of zero would permit
// no build at all, which is what not being managed already answers, and a
// thousand images is above any installation's count, so 9223372036854775807
// is a typo or a value written by someone else rather than a bound anything
// was ever measured against.
const (
	MinImageBuilds int64 = 1
	MaxImageBuilds int64 = 1000
)

// CheckImageBuilds refuses a bound a version-3 object may not record: a count
// outside [MinImageBuilds, MaxImageBuilds]. It is a shape check only and it is
// the same rule on both sides — the write (Marker.Bytes, for the version that
// carried the field) and the read (readFactObject) — so a value the write
// would refuse is never believed when read. Zero is refused like any other
// count below the floor, and that is deliberate: the field's zero value is
// also what an object that records no bound decodes to, and both are answers
// this rule must not accept.
func CheckImageBuilds(builds int64) error {
	if builds < MinImageBuilds || builds > MaxImageBuilds {
		return fmt.Errorf("the image build bound %d is outside %d to %d builds", builds, MinImageBuilds, MaxImageBuilds)
	}
	return nil
}

// Check refuses a budget that is not one a managed creation records: an
// amount outside [MinBudgetAmount, MaxBudgetAmount] whole units, or a
// currency that is not exactly three ASCII uppercase letters — the shape of
// an ISO 4217 code (USD, EUR), and the shape the Terraform budget's own
// validation requires. It is a shape check only: there is no embedded list
// of codes, because the code the budget is created with must also be the
// billing account's own currency, which only the Budget API knows, and a
// list here would be a second, staler answer to that. It is the same rule on
// both sides — the write (Marker.Bytes, and init before anything is created)
// and the read (readFact), so a value the write would refuse is never
// believed when read.
func (b Budget) Check() error {
	if b.Amount < MinBudgetAmount || b.Amount > MaxBudgetAmount {
		return fmt.Errorf("the budget amount %d is outside %d to %d whole units of its currency", b.Amount, MinBudgetAmount, MaxBudgetAmount)
	}
	if !isCurrencyCode(b.Currency) {
		return fmt.Errorf("the budget currency %q is not three ASCII uppercase letters (the ISO 4217 code shape, such as USD)", b.Currency)
	}
	return nil
}

// isCurrencyCode is the ISO 4217 code shape: exactly three bytes, each
// A to Z. Byte by byte rather than a Unicode class, so a letter outside
// ASCII, a lower-case one, a space and a newline are all refused.
func isCurrencyCode(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

// Marker is what MarkerObject holds: the fact, the project it is a fact
// about, and — in the version a managed creation writes — the amount that
// creation was required to choose. MaxImageBuilds is the one field outside
// that: version 3's, kept so an object of that version still parses into the
// shape it was written in (D1543). Nothing else: the value is never a
// credential, and the project it names is what keeps a copy of the object in
// another bucket from being believed (with the bucket's own project number,
// which is the read's job and internal/infra/project.go's rule: a bucket name
// is global).
type Marker struct {
	Version    int     `json:"version"`
	GCPProject string  `json:"gcp_project"`
	Budget     *Budget `json:"budget,omitempty"`
	// MaxImageBuilds is the bound version 3 carried, and it is a plain count
	// rather than a pointer because zero is not a bound: the range starts at
	// MinImageBuilds, so "0" and "the key is absent" are the same reading, and
	// a version-3 object is refused for either. It is omitted for every other
	// version, which is what keeps the version-1, version-2 and version-4
	// objects byte for byte what they were (and, for version 4, what it is:
	// the version with no bound in it). Nothing reads this figure as a bound
	// any more — it is here so that a version-3 object still parses into the
	// shape it was written in, and so that the shape check can refuse the key
	// for every version that does not carry it.
	MaxImageBuilds int64 `json:"max_image_builds,omitempty"`
}

// Bytes is the object's content. A marker that does not say which project
// it is about is not one and is refused rather than written; neither is one
// whose version and the figures it carries disagree — version 1 carries
// neither an amount nor a bound (a creation that was not managed never
// records either, whatever budget it asked Terraform for), version 2 carries
// the amount, version 3 carries the amount and the bound, and version 4
// carries the amount alone, because that is the whole of what each version
// means. The refusals are what keep the version a fact rather than a
// decoration: a writer that set a version without the figures that version
// means would record a creation that is not the one it claims to be.
func (m Marker) Bytes() ([]byte, error) {
	switch m.Version {
	case MarkerVersion:
		if m.Budget != nil {
			return nil, fmt.Errorf("%s: version %d records the creation fact alone, and this one carries a budget", MarkerObject, MarkerVersion)
		}
		if m.MaxImageBuilds != 0 {
			return nil, fmt.Errorf("%s: version %d records the creation fact alone, and this one carries an image build bound", MarkerObject, MarkerVersion)
		}
	case MarkerVersionBudget:
		if m.Budget == nil {
			return nil, fmt.Errorf("%s: version %d records the budget amount a managed creation was required to choose, and this one carries none", MarkerObject, MarkerVersionBudget)
		}
		if m.MaxImageBuilds != 0 {
			return nil, fmt.Errorf("%s: version %d records the budget amount alone, and this one carries an image build bound, which only version %d does", MarkerObject, MarkerVersionBudget, MarkerVersionBuilds)
		}
		if err := m.Budget.Check(); err != nil {
			return nil, fmt.Errorf("%s: version %d records a budget the creation could not have chosen: %v", MarkerObject, MarkerVersionBudget, err)
		}
	case MarkerVersionBuilds:
		if m.Budget == nil {
			return nil, fmt.Errorf("%s: version %d records the budget amount and the image build bound a managed creation records, and this one carries no budget", MarkerObject, MarkerVersionBuilds)
		}
		if m.MaxImageBuilds == 0 {
			return nil, fmt.Errorf("%s: version %d records the image build bound a managed apply's refresh is held to, and this one carries none", MarkerObject, MarkerVersionBuilds)
		}
		if err := m.Budget.Check(); err != nil {
			return nil, fmt.Errorf("%s: version %d records a budget the creation could not have chosen: %v", MarkerObject, MarkerVersionBuilds, err)
		}
		if err := CheckImageBuilds(m.MaxImageBuilds); err != nil {
			return nil, fmt.Errorf("%s: version %d records an image build bound a managed creation could not have chosen: %v", MarkerObject, MarkerVersionBuilds, err)
		}
	case MarkerVersionNoBuilds:
		if m.Budget == nil {
			return nil, fmt.Errorf("%s: version %d records the budget amount a managed creation records, and this one carries none", MarkerObject, MarkerVersionNoBuilds)
		}
		if m.MaxImageBuilds != 0 {
			return nil, fmt.Errorf("%s: version %d records the budget amount alone and no image build bound, and this one carries one, which only version %d does", MarkerObject, MarkerVersionNoBuilds, MarkerVersionBuilds)
		}
		if err := m.Budget.Check(); err != nil {
			return nil, fmt.Errorf("%s: version %d records a budget the creation could not have chosen: %v", MarkerObject, MarkerVersionNoBuilds, err)
		}
	default:
		return nil, fmt.Errorf("%s: version %d is not one this package writes (%d, %d, %d and %d)", MarkerObject, m.Version, MarkerVersion, MarkerVersionBudget, MarkerVersionBuilds, MarkerVersionNoBuilds)
	}
	if m.GCPProject == "" {
		return nil, fmt.Errorf("%s: no GCP project, so nothing says what the fact is about", MarkerObject)
	}
	return json.Marshal(m)
}

// ErrAlreadyMarked is what a marker writer returns when the object is already
// there and is not one that write may replace. The two writers mean slightly
// different things by it, and each puts its own sentence around it: for the run
// that created the project, a second creation fact is a fact written once; for
// the owner's flag, the object is either one that already records a budget or
// one this build cannot read as this project's version-1 creation fact. It is a
// sentinel so a caller can tell a refused write from a failed one, and so what
// a person reads is the writer's sentence rather than a shared and vaguer one.
var ErrAlreadyMarked = errors.New("the project already records a marker")

// ErrRefused is what this package's own refusals wrap: the caller asked for a
// write this package will not make, or named a bucket that does not identify
// the project's own. It says nothing about the cloud's answer — a 403 is not
// one of these — so a caller can tell "the operator named the wrong project"
// (their own error to fix) from "the operator's credentials were refused" (an
// operator's or IAM's).
var ErrRefused = errors.New("refused")

// refusedf is a refusal of this package's own (ErrRefused): the caller's
// arguments or the bucket they named, never the cloud's answer.
func refusedf(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, a...)...)
}

// proveRunsBucket reads bucket and reports whether it is gcpProject's own: the
// project number the caller read, and the label the installation sets. A
// bucket name is global, so neither alone is worth anything — and this is the
// read half, an error meaning "do not believe anything in it".
//
// what is the object the caller is about — MarkerObject for the marker's own
// writers and readers — and it appears in the one message that names the read
// that could not be made; the refusal below is about the bucket and names no
// object, because it is the same answer for everybody. It is one function for
// every caller so the rule that decides whether an object in a bucket is about
// this project exists once: three copies of it would be three chances for one
// of them to drift.
func proveRunsBucket(ctx context.Context, s *storage.Service, bucket, gcpProject, what string, number uint64) error {
	b, err := s.Buckets.Get(bucket).Context(ctx).Do()
	if err != nil {
		// A 404 and a 403 are answers rather than failures, the way the read
		// of the marker treats them (readFact): Google answers a bucket the
		// caller may not read the same way it answers one that is not there,
		// so the refusal says which name was looked for instead of guessing
		// which of the two it was. Both directions are fail-closed: nothing
		// is written into a bucket this call could not look at, and nothing
		// in one is believed.
		var ge *googleapi.Error
		if errors.As(err, &ge) && (ge.Code == http.StatusForbidden || ge.Code == http.StatusNotFound) {
			return refusedf("gs://%s is not there, or cannot be read, so %s has no runs bucket to hold %s (an installation that never made its runs bucket has none)",
				bucket, gcpProject, what)
		}
		return fmt.Errorf("reading gs://%s before reading %s for %s: %w", bucket, what, gcpProject, err)
	}
	if b.ProjectNumber != number || b.Labels[gcp.LabelManaged] != gcp.ManagedValue {
		return refusedf("gs://%s is not %s's own runs bucket (project number %d, label %s=%s)",
			bucket, gcpProject, number, gcp.LabelManaged, gcp.ManagedValue)
	}
	return nil
}

// markerAt is MarkerObject as it is now: its bytes, and the generation those
// bytes are. ok is false when nothing is there, which is generation 0 — the
// figure IfGenerationMatch(0) means "write only if nothing is there" — so an
// absent object's generation is the create-only precondition rather than a
// second case for the caller to carry.
//
// The generation comes out of the download's own answer, so the bytes and the
// generation are one reading: through two calls a caller could be handed one
// version's bytes and another's generation, and the write that followed would
// condition on an object it never saw.
//
// An object the caller may not read is an error and never "nothing is there":
// the value of reading before writing is that the write may not clobber what it
// could not look at, and treating an unreadable object as an absent one would
// do exactly that.
func markerAt(ctx context.Context, s *storage.Service, bucket, project string) (data []byte, gen int64, ok bool, err error) {
	resp, err := s.Objects.Get(bucket, MarkerObject).Context(ctx).Download()
	if err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
			return nil, 0, false, nil
		}
		if errors.As(err, &ge) && ge.Code == http.StatusForbidden {
			return nil, 0, false, refusedf("gs://%s/%s cannot be read, so this write cannot tell whether %s already records whether it is managed, and it writes nothing it could not look at",
				bucket, MarkerObject, project)
		}
		return nil, 0, false, fmt.Errorf("reading gs://%s/%s for %s: %w", bucket, MarkerObject, project, err)
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, markerMaxBytes+1))
	if err != nil {
		return nil, 0, false, fmt.Errorf("reading gs://%s/%s for %s: %w", bucket, MarkerObject, project, err)
	}
	g, err := strconv.ParseInt(resp.Header.Get("X-Goog-Generation"), 10, 64)
	if err != nil || g <= 0 {
		// No generation is no precondition: a caller that carried on would
		// either clobber whatever is there or read "create only" out of a
		// zero, and both are writes this package must not make blind.
		return nil, 0, false, fmt.Errorf("reading gs://%s/%s for %s: the answer carries no object generation, so a write cannot be conditioned on the object this read saw", bucket, MarkerObject, project)
	}
	return data, g, true, nil
}

// insertMarker writes data at MarkerObject under a generation precondition: 0
// writes only if nothing is there, and a generation writes only if the object
// is still exactly the version the caller read. A precondition that does not
// hold is ErrAlreadyMarked rather than a failure — someone else wrote first, or
// the object changed under the caller — and the object's own name is carried
// with the sentinel, so each writer says in its own words what that means for
// it.
func insertMarker(ctx context.Context, s *storage.Service, bucket string, gen int64, data []byte) error {
	_, err := s.Objects.Insert(bucket, &storage.Object{Name: MarkerObject, ContentType: "application/json"}).
		IfGenerationMatch(gen).Media(bytes.NewReader(data)).Context(ctx).Do()
	if err == nil {
		return nil
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == http.StatusPreconditionFailed {
		return fmt.Errorf("%w: gs://%s/%s", ErrAlreadyMarked, bucket, MarkerObject)
	}
	return fmt.Errorf("writing gs://%s/%s: %w", bucket, MarkerObject, err)
}

// WriteMarker records the creation fact — "this run created this project" —
// in the runs bucket of that project, for a run that created it.
//
// created is the fact as the run holds it: the ID of the project this run
// created (init's r.res.Created), or "" for a run that created none. It is
// the only thing the write is gated on, and the gate is the first check
// below: a run that created no project writes nothing at all — not the
// object, not a read of the bucket. Adding Firebase is not creating
// (fugaro update --firebase-project does it on projects that already exist,
// D73), so a write gated on anything else would mark the owner's own projects
// and belong.
//
// project is the project the marker would be about, and number the number
// the caller believes that project has (infra.ProjectNumber's answer, which
// the caller reads because this package knows nothing of internal/infra).
// They are the same value as created in the one run that may call this —
// init passes r.res.Created and r.gcpProject — and a call naming another
// project is an error rather than a marker for either: the fact is written
// once, from the one place that knows it, and a second call is an error
// rather than an update (insertMarker's IfGenerationMatch(0)).
//
// Before writing, the bucket must be proved to be that project's own
// (proveRunsBucket): its own project number, and the fugaro=managed label the
// installation sets. A bucket name is global, so a marker planted in a
// stranger's bucket would otherwise read as a fact about this project. A
// bucket that cannot be read is refused rather than treated as an absent one,
// so nothing is written anywhere this call could not look.
//
// budget is the monthly amount and the currency the run was required to
// choose for a managed creation (Task 4.2, D64), or nil for a creation that
// is not managed — an ordinary `fugaro setup --create-project --budget …`
// records no amount, because the fact it writes is the one it wrote before
// this version existed. It chooses the object's version and nothing else: a
// write with a budget is version 4, one without is version 1, and there is
// no third state and no default between them. The image build bound version 3
// carried is no longer written at all (D1543: a build leases its cost from
// the budget the runs spend from, and no count bounds it), so no path asks
// the owner for one and no figure here stands in for one.
//
// The caller warns rather than fails when this returns an error: the
// project exists either way, an unmarked project is the fail-closed
// direction (nothing is skipped for it), and the owner-run flagging of an
// existing project (D58, Task 6.1) is the way back — including for the
// version-1 fact this writes, which WriteFlag may replace with the version
// that records an amount.
// The error is one bounded field (safetext.FieldErr) before it is returned:
// what it carries is a project name out of a configuration, a bucket name and
// the words of an API's answer, and the caller prints it. The bound is on the
// message alone — the chain stays, so a caller that matches a *googleapi.Error
// inside it still does.
func WriteMarker(ctx context.Context, s *storage.Service, bucket, created, project string, number uint64, budget *Budget) error {
	return safetext.FieldErr(writeMarker(ctx, s, bucket, created, project, number, budget))
}

func writeMarker(ctx context.Context, s *storage.Service, bucket, created, project string, number uint64, budget *Budget) error {
	if created == "" {
		return nil
	}
	switch {
	case project == "" || project != created:
		return fmt.Errorf("refusing to mark project %q as managed: this run created %q, and the marker records a creation — add Firebase to an existing project, a project this run did not create, is not one", project, created)
	case bucket == "" || number == 0:
		return fmt.Errorf("refusing to write %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return fmt.Errorf("refusing to write %s for %s: no storage client", MarkerObject, project)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return err
	}
	m := Marker{Version: MarkerVersion, GCPProject: project}
	if budget != nil {
		// The version follows what the creation records rather than being set
		// beside it: Bytes refuses a disagreement either way, and this is the
		// one place that decides, so a caller cannot write version 4 with no
		// amount.
		m.Version, m.Budget = MarkerVersionNoBuilds, budget
	}
	data, err := m.Bytes()
	if err != nil {
		return err
	}
	// Create only, and never a replacement: this is the one write that knows
	// the project is the run's own creation, and a second call — this run's
	// or any other writer's — is ErrAlreadyMarked.
	if err := insertMarker(ctx, s, bucket, 0, data); err != nil {
		if errors.Is(err, ErrAlreadyMarked) {
			return fmt.Errorf("gs://%s/%s is already there: the creation fact is written once, by the run that created the project", bucket, MarkerObject)
		}
		return err
	}
	return nil
}

// WriteManagedLabel writes the other half of the creation fact: the
// ProjectLabelKey=ProjectLabelValue label on the GCP project itself (Task
// 3.0). It is called from the same place and the same moment WriteMarker is —
// the operator-run path that created the project (init's markCreated) — so
// that the two marks are one step and cannot disagree about whether the run
// tried. It is deliberately not reachable from anywhere else: nothing a
// coding agent's session runs writes it (no agent session can create a
// project at all: projectStage.Apply needs a terminal and a typed
// confirmation), and neither does `fugaro managed apply`, which only reads.
//
// created and project are WriteMarker's, with the same gate and for the same
// reason: a run that created no project (created == "") writes nothing, and a
// call naming a project the run did not create is an error rather than a
// label for either. Adding Firebase to an existing project is not creating
// one (D73), so this is not a way to label the owner's own projects — which
// matters more here than it does for the object, because a project label is
// visible to everyone who can read the project. An owner who wants one of
// those projects labelled uses WriteManagedLabelForFlag, below, whose gate is
// the command's own.
//
// It is idempotent in the one direction that is not dangerous: a project that
// already carries exactly this label is left alone (the mark is written once,
// and a second run writing the same value changes nothing). A project
// carrying the key with any other value is refused rather than overwritten —
// a label someone else put there is not this package's to replace, and
// `fugaro_managed=false` is a statement, not an empty slot. The other labels
// the project carries are preserved: a Resource Manager v1 update replaces
// the whole label map, so this reads it, adds its own key and sends the
// result back.
//
// Like WriteMarker, the caller warns rather than fails: the project exists
// either way, and a project with the object and no label is the fail-closed
// direction — the read answers "not managed" for it, with a reason naming the
// label (docs/gcp-setup.md carries the owner-run backfill). And like
// WriteMarker's, the error is one bounded field (safetext.FieldErr) before it
// is returned: what it carries is a project name out of a configuration and the
// words of a Resource Manager answer, and `fugaro update` prints it in a warning.
// The bound is on the message alone, so a *googleapi.Error inside it is still
// matched.
func WriteManagedLabel(ctx context.Context, c *crm.Service, created, project string) error {
	if created == "" {
		return nil
	}
	if project == "" || project != created {
		return safetext.FieldErr(fmt.Errorf("refusing to label project %q as %s: this run created %q, and the label records a creation — adding Firebase to an existing project, a project this run did not create, is not one", project, ProjectLabelKey, created))
	}
	return safetext.FieldErr(writeManagedLabel(ctx, c, project, "the run that created the project"))
}

// WriteManagedLabelForFlag writes the same label under the other gate a
// managed project can be made by: `fugaro managed flag` (Task 6.1), where the
// project is an EXISTING one — the owner's, or a project an earlier run
// created without --managed — and no run of ours ever created it.
//
// That is the one difference from WriteManagedLabel, and it is the whole
// reason this entry point exists: the creation write refuses a project it did
// not create (there, "created" is evidence; here it would be false, and
// requiring it would make the command unable to do the thing it is for). The
// gate that replaces it belongs to the command, not to this package, and it
// is a stronger one than a string comparison: managed_flag.go refuses a
// coding agent's session and any Fugaro run's process before this is reached
// (agentMarker and managedFlagRunMarkers), and the consent is the project's
// exact GCP project ID named as that command's argument — the owner's own
// declaration, with nothing typed at a prompt (D1541, which replaced D58's
// typed confirmation) — and it is the reason the label is written only ever
// by an owner-run command (design finding 14: a label is a write to the
// privilege boundary the feature rests on).
//
// Everything else is writeManagedLabel's, shared and unchanged: the same
// value, the same refusals, the same labels kept, and the same fail-closed
// direction when it cannot write (the object is the authority and the label
// narrows; an unlabelled project reads as not managed). Two callers have this
// entry point and no more, each keeping the gate above in its own command:
// `fugaro managed flag`, where the consent is the PROJECT_ID argument, and
// `fugaro update`'s self-flag (D1553, update_selfflag.go), which reaches this
// write only from the update door, only when the run was given its budget once,
// and only behind both refusals — the agent marker and the run marker. The
// consent of each is a parameter of its command and not of this function, so a
// caller that skips one of those commands skips its gate.
//
// The error is one bounded field (safetext.FieldErr), exactly as
// WriteManagedLabel's is: the project name is the operator's own argument and
// the rest is a Resource Manager answer, and the owner-run command prints it.
func WriteManagedLabelForFlag(ctx context.Context, c *crm.Service, project string) error {
	if project == "" {
		return safetext.FieldErr(fmt.Errorf("refusing to write the %s label: no project name", ProjectLabelKey))
	}
	return safetext.FieldErr(writeManagedLabel(ctx, c, project, "the owner flagging the project"))
}

// writeManagedLabel is the write both gates above end in, so that the label
// itself has exactly one implementation: read the project, leave a project
// that already carries the label alone, refuse one carrying the key with
// another value, keep every other label, write once. who names the writer in
// that refusal — the two callers are the two hands a project becomes managed
// by, and the operator reading it should be told which of them it was.
func writeManagedLabel(ctx context.Context, c *crm.Service, project, who string) error {
	if c == nil {
		return fmt.Errorf("refusing to label %s as managed: no Resource Manager client", project)
	}
	p, err := c.Projects.Get(project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("reading project %s before labelling it %s=%s: %w", project, ProjectLabelKey, ProjectLabelValue, err)
	}
	// Absent is the ordinary case — nothing has ever written this label but
	// this function — and "" is treated as absent: the key with an empty
	// value is not a value this package writes, and it is not the label.
	if v := p.Labels[ProjectLabelKey]; v != "" {
		if v == ProjectLabelValue {
			return nil
		}
		return fmt.Errorf("refusing to label %s as %s=%s: it already carries %s=%s, and the label is written once, by %s", project, ProjectLabelKey, ProjectLabelValue, ProjectLabelKey, v, who)
	}
	labels := make(map[string]string, len(p.Labels)+1)
	for k, v := range p.Labels {
		labels[k] = v
	}
	labels[ProjectLabelKey] = ProjectLabelValue
	// The project read above, with one field changed, is what goes back, and
	// the whole object rather than the labels alone: projects.update replaces
	// the project's editable state — the display name and the label map — with
	// the request's, so a body holding only labels takes the owner's display
	// name off the project. gcloud and Terraform send the object they read for
	// the same reason. The labels go in as the copy built above rather than as
	// p.Labels itself, so that nothing here edits the map the read answered
	// with.
	p.Labels = labels
	if _, err := c.Projects.Update(project, p).Context(ctx).Do(); err != nil {
		return fmt.Errorf("labelling project %s %s=%s: %w", project, ProjectLabelKey, ProjectLabelValue, err)
	}
	return nil
}

// WriteFlag records the owner's statement that an EXISTING project is
// managed (docs/managed-projects/spec.md, D58; the plan's Task 6.1) — the
// second way a project becomes managed, and the only one that does not need
// a creation.
//
// It is the creation fact's object and the creation fact's discipline, and
// the one thing it does not need is the fact: WriteMarker is gated on
// "this run created this project", and this write is gated on nothing but
// the owner having said so — which is D58's answer, and the reason its
// refusal lives in the command rather than here (the operator's own
// terminal, the exact project ID typed, and a coding agent's session
// refused). What DOES live here is everything the object itself must be:
//
//   - the project's own runs bucket, by its number and the installation's
//     fugaro=managed label (proveRunsBucket), exactly as WriteMarker proves it
//     and as the read proves it before believing an object in it. A bucket
//     name is global, so without that proof a mark written into a stranger's
//     bucket would read as a fact about this project.
//   - the version that carries a budget, and never version 1. A managed
//     project whose marker records no amount is refused by the apply-time
//     budget read (Task 4.4: ReadBudget answers ok=false for version 1 and the
//     apply gate stays closed), so a flag that wrote the bare fact would lower
//     the guard on a project Fugaro did not create and buy nothing at all. The
//     amount is the owner's, required and never defaulted (D64), and it is
//     checked by the marker's own Budget.Check before anything is written. The
//     version it writes is MarkerVersionNoBuilds, and it carries no bound: the
//     count D1013 recorded is gone (D1543), and this command asks the owner for
//     no bound either.
//   - one replacement, of one object, and of nothing else. An object that is
//     there and is the version-1 creation fact of THIS project — the state an
//     earlier release's `fugaro setup --create-project` left, before every
//     creating run recorded a budget (D2214), and the state internal/managed's
//     gate refusal names this command as the way out of — is replaced by the
//     managed version, because adding the budget to an
//     existing fact is what this command is for, and a flag that refused it
//     would leave that project with no path at all. Everything else that is
//     there is ErrAlreadyMarked: a marker that already records an amount (this
//     command adds a budget, it does not edit one), an object about another
//     project, and an object this build cannot read as a marker. The
//     replacement is conditioned on the generation this call read
//     (insertMarker), so a writer that got there first is never clobbered.
//
// budget is the monthly amount and the currency the owner states, and it is a
// value rather than a pointer because there is no version of this write
// without one. replaced says which of the two writes happened — the object was
// created, or this project's version-1 fact was replaced — because the
// command's own output has to say what it did.
//
// The error is one bounded field (safetext.FieldErr), as WriteMarker's is: it
// carries the project, the bucket's name, the object's own content and an
// API's words, and the owner-run command prints it. The bound is on the
// message alone, so ErrAlreadyMarked, ErrRefused and a *googleapi.Error inside
// it are still matched.
func WriteFlag(ctx context.Context, s *storage.Service, bucket, project string, number uint64, budget Budget) (replaced bool, err error) {
	replaced, err = writeFlag(ctx, s, bucket, project, number, budget)
	return replaced, safetext.FieldErr(err)
}

func writeFlag(ctx context.Context, s *storage.Service, bucket, project string, number uint64, budget Budget) (replaced bool, err error) {
	switch {
	case bucket == "" || number == 0:
		return false, refusedf("to write %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return false, refusedf("to write %s for %s: no storage client", MarkerObject, project)
	}
	// Before the bucket is read, and before anything else: a pair that is not
	// one writes nothing at all, and it is refused without an API call. The
	// rule is the marker's own rather than a copy of it — Bytes applies it
	// again, which is what makes this an early refusal and not the only one.
	if err := budget.Check(); err != nil {
		return false, refusedf("to flag %s as managed: the budget the flag would record is not a managed creation's: %v", project, err)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return false, err
	}
	// What is there now decides what this write may do, and it is read before
	// the write rather than discovered by it: the one object this may replace
	// is this project's version-1 creation fact, and anything else is refused
	// with what to look at rather than overwritten.
	cur, gen, ok, err := markerAt(ctx, s, bucket, project)
	if err != nil {
		return false, err
	}
	if ok {
		existing, perr := parseMarker(cur, bucket, project)
		if perr != nil || existing.Version != MarkerVersion || existing.GCPProject != project {
			return false, alreadyFlagged(bucket, project, cur)
		}
		replaced = true
	}
	m := Marker{Version: MarkerVersionNoBuilds, GCPProject: project, Budget: &budget}
	data, err := m.Bytes()
	if err != nil {
		return false, err
	}
	if err := insertMarker(ctx, s, bucket, gen, data); err != nil {
		if errors.Is(err, ErrAlreadyMarked) {
			// cur is nil here: the object changed between the read above and
			// this write, so what is there is not what was judged.
			return false, alreadyFlagged(bucket, project, nil)
		}
		return false, err
	}
	return replaced, nil
}

// alreadyFlagged is what the flag says when the object is there and is not the
// version-1 fact it may replace: what is there is named, and so is the command
// that reads it. cur nil is the other case — the object was written between
// this call's read and its write — which is the same answer for a different
// reason, because in both the object is one this command did not write.
func alreadyFlagged(bucket, project string, cur []byte) error {
	what := "is not this project's version-1 creation fact, and this command replaces nothing else"
	if cur == nil {
		what = "was written by someone else between this command's read and its write"
	} else if m, err := parseMarker(cur, bucket, project); err == nil {
		switch {
		case m.GCPProject != project:
			what = fmt.Sprintf("names project %s, not %s", safetext.Field(m.GCPProject), safetext.Field(project))
		case m.Version == MarkerVersionBudget || m.Version == MarkerVersionBuilds || m.Version == MarkerVersionNoBuilds:
			what = "already records whether it is managed and the budget amount it records"
		default:
			what = fmt.Sprintf("is a version %d marker", m.Version)
		}
	}
	return fmt.Errorf("%w: gs://%s/%s %s, so %s was not flagged and nothing was written. This command adds the budget to a project whose marker records none, once; to read what is there, use `gcloud storage cat gs://%s/%s` as the operator",
		ErrAlreadyMarked, bucket, MarkerObject, what, project, bucket, MarkerObject)
}

// FlagFact is the object half of a project's marks as it stands, read WITHOUT
// the label: what gs://<bucket>/fugaro/managed.json holds for gcpProject, with
// no Resource Manager call and no label requirement.
//
// It exists for the one reader the label-bearing read cannot serve. That read
// requires both marks and drops the object when the label is missing
// (readFact), which is right for every caller that asks "is this project
// managed" — but it makes one state unreadable: this project's own fact,
// recording an amount, with the label absent. `fugaro update`'s self-flag
// (internal/cli/update_selfflag.go, D1553) can leave exactly that state — its
// write of the object succeeds and its write of the label then fails — and it
// is the state a second run meets: the label-bearing read answers not managed,
// the flag writer is reached, and the very object the first run wrote refuses
// it with ErrAlreadyMarked. The only way out of that state without this read
// would be a label written by hand, which is the manual repair the `fugaro
// update` rule forbids; with it, the second run can tell "this project's fact
// recording the amount I was given, missing its label" from every other object
// and finish its own write.
//
// Ours is that answer: the object is this project's marker, of a version that
// records an amount, and the amount it records is one this build accepts. When
// Ours is false, the object is either absent or one this build does not
// believe, and Reason says which — in the words the writers and the read
// already use, so a caller prints the answer rather than inventing a second
// account of what is there. An error means the read could not be made at all
// (the bucket could not be looked at, the object could not be read), and never
// "nothing is there".
type FlagFact struct {
	Ours   bool
	Budget Budget
	// Version is the version of the object this answer is about, and it is
	// set only when Ours. It is answered because a caller that finishes the
	// half-written flag has read the object already, and the one thing the
	// completion cannot do — rewrite a fact of the version that carried the
	// image build count (D1543, ConvergeMarker) — needs to know which version
	// it is reading. A caller that took a read of its own for that would pay a
	// second time for an answer this one already has.
	Version int
	Reason  string
}

// ReadFlagFact reads the object half of gcpProject's marks in bucket, without
// the label. The bucket is proved to be gcpProject's own before anything in it
// is believed (proveRunsBucket, exactly as WriteFlag proves it): a bucket name
// is global, so without that proof an object in a stranger's bucket would read
// as a fact about this project.
func ReadFlagFact(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (FlagFact, error) {
	fact, err := readFlagFact(ctx, s, bucket, project, number)
	return fact, safetext.FieldErr(err)
}

func readFlagFact(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (FlagFact, error) {
	switch {
	case bucket == "" || number == 0:
		return FlagFact{}, refusedf("to read %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return FlagFact{}, refusedf("to read %s for %s: no storage client", MarkerObject, project)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return FlagFact{}, err
	}
	data, _, ok, err := markerAt(ctx, s, bucket, project)
	if err != nil {
		return FlagFact{}, err
	}
	if !ok {
		return FlagFact{Reason: fmt.Sprintf("gs://%s/%s is not there", bucket, MarkerObject)}, nil
	}
	m, perr := parseMarker(data, bucket, project)
	if perr != nil {
		return FlagFact{Reason: perr.Error()}, nil
	}
	// The project it names first, as readFactObject judges it: a fact about
	// another project is that, whatever else is wrong with it, so its budget is
	// never handed back as this project's.
	if m.GCPProject != project {
		return FlagFact{Reason: fmt.Sprintf("gs://%s/%s names project %s, not %s", bucket, MarkerObject, safetext.Field(m.GCPProject), safetext.Field(project))}, nil
	}
	// And the versions that record no amount are not this answer either: the
	// write that replaces a version-1 creation fact is WriteFlag's, and a
	// caller here is asking whether this project's fact already records an
	// amount, which is the whole difference between the two.
	if !recordsBudget(m.Version) {
		return FlagFact{Reason: fmt.Sprintf("gs://%s/%s is a version %d marker, which records no budget amount", bucket, MarkerObject, m.Version)}, nil
	}
	if m.Budget == nil {
		return FlagFact{Reason: fmt.Sprintf("gs://%s/%s records no budget amount", bucket, MarkerObject)}, nil
	}
	if err := m.Budget.Check(); err != nil {
		return FlagFact{Reason: fmt.Sprintf("gs://%s/%s records a budget this build refuses (%v)", bucket, MarkerObject, err)}, nil
	}
	// And the other figure the version that carried a bound records, judged by
	// the rule the managed read judges the same key with (CheckImageBuilds): a
	// version-3 object whose figure this build refuses — the zero that is also
	// what an absent key decodes to included — is an object `readFactObject`
	// refuses whole, so believing it here would hand a caller half of a fact the
	// read does not accept, and `fugaro update` would then complete a flag on an
	// object its own migration refuses to rewrite (ConvergeMarker). Nothing
	// bounds a build by the figure (D1543): what this judges is whether the
	// object IS the version-3 fact, which is what the caller is asking.
	if m.Version == MarkerVersionBuilds {
		if err := CheckImageBuilds(m.MaxImageBuilds); err != nil {
			return FlagFact{Reason: fmt.Sprintf("gs://%s/%s records an image build bound this build refuses (%v)", bucket, MarkerObject, err)}, nil
		}
	}
	return FlagFact{Ours: true, Budget: *m.Budget, Version: m.Version}, nil
}

// recordsBudget reports whether a marker version records a budget amount: 2, 3
// and 4 do, and 1 does not. It is one function rather than a list repeated at
// each reader, because a version added later must be answered here once for
// every reader that asks this question to agree.
func recordsBudget(version int) bool {
	return version == MarkerVersionBudget || version == MarkerVersionBuilds || version == MarkerVersionNoBuilds
}

// ConvergeMarker rewrites an installation's creation fact as the version this
// build writes, in place, and reports whether it wrote anything.
//
// It is `fugaro update`'s marker step (internal/cli's update_marker_version.go)
// and D1543's second half: the count version 3 carried is gone, so a fact of
// that version says something this build no longer means by it, and the HARD
// RULE — `fugaro update` is the whole upgrade and the owner runs no second
// command — puts the rewrite inside the update that removed the count rather
// than in the owner's hands. Nothing here is a repair the owner has to know
// about: what a version-3 fact records that still means anything is its amount,
// and the write below carries that amount into a version-4 fact unchanged.
//
// Three states are left exactly where they are, and none of them is written:
//
//   - no object at all: an installation that never wrote a creation fact is not
//     this step's (a run that creates a project writes one, and a project
//     flagged by its owner has one too).
//   - a fact of any version but 3, including the version this build writes:
//     there is nothing in it this build no longer means, so rewriting it would
//     be a write with no content — and for a version-1 fact, which records no
//     amount, there is nothing a version-4 write could carry. `fugaro managed
//     flag` is what replaces that one, when its owner runs it.
//   - an object this build cannot read as a marker, or one about another
//     project: those are ErrRefused, because a rewrite conditioned on an object
//     the caller did not understand is exactly the write this package refuses.
//
// A version-3 object whose own figures this build refuses — no amount, an
// amount outside the shape, or a count outside it — is refused rather than
// converged, and that is deliberate. Such an object is one the managed read
// already refuses whole (readFactObject), so its installation is NOT managed
// and every apply of it keeps the typed confirmation; rewriting it as a valid
// version-4 fact would turn a refused marker into an accepted one and open that
// gate, which is a widening no migration may make on its own. The refusal names
// the object and what to look at, and `fugaro managed unflag` followed by an
// update given the budget is the owner's path out of it.
//
// The write is conditioned on the generation this call read (insertMarker), so
// a writer that got there first — the owner's own flag, or another update — is
// never clobbered: a precondition that does not hold comes back as
// ErrAlreadyMarked, and the caller warns rather than failing, exactly as it
// does for every other refusal here.
func ConvergeMarker(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (wrote bool, err error) {
	wrote, err = convergeMarker(ctx, s, bucket, project, number)
	return wrote, safetext.FieldErr(err)
}

func convergeMarker(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (bool, error) {
	switch {
	case bucket == "" || number == 0:
		return false, refusedf("to converge %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return false, refusedf("to converge %s for %s: no storage client", MarkerObject, project)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return false, err
	}
	data, gen, ok, err := markerAt(ctx, s, bucket, project)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	m, perr := parseMarker(data, bucket, project)
	if perr != nil {
		return false, refusedf("to converge gs://%s/%s for %s: %v", bucket, MarkerObject, project, perr)
	}
	if m.GCPProject != project {
		return false, refusedf("to converge gs://%s/%s: it names project %s, not %s", bucket, MarkerObject, safetext.Field(m.GCPProject), safetext.Field(project))
	}
	if m.Version != MarkerVersionBuilds {
		return false, nil
	}
	// The state the version has to be in for the rewrite to mean anything: a
	// version-3 fact with an amount this build writes. The count is judged by
	// the same rule the read judges it with (CheckImageBuilds), because an
	// object this build refuses whole is not one a migration may quietly make
	// acceptable (the refusal above says why).
	if m.Budget == nil {
		return false, refusedf("to converge gs://%s/%s for %s: it is version %d and records no budget amount, which is not a fact this build wrote — read it with `gcloud storage cat` and write the fact the owner means",
			bucket, MarkerObject, project, MarkerVersionBuilds)
	}
	if err := m.Budget.Check(); err != nil {
		return false, refusedf("to converge gs://%s/%s for %s: it is version %d and records no budget amount a managed creation could have chosen (%v), so it is not a fact this build wrote — read it with `gcloud storage cat` and write the fact the owner means",
			bucket, MarkerObject, project, MarkerVersionBuilds, err)
	}
	if err := CheckImageBuilds(m.MaxImageBuilds); err != nil {
		return false, refusedf("to converge gs://%s/%s for %s: it is version %d and records no image build bound this build accepts (%v), so the marker is one the managed read refuses whole and this step leaving it alone, rather than rewriting it as one that read would accept, is deliberate — read it with `gcloud storage cat` and write the fact the owner means",
			bucket, MarkerObject, project, MarkerVersionBuilds, err)
	}
	converged := Marker{Version: MarkerVersionNoBuilds, GCPProject: project, Budget: m.Budget}
	out, err := converged.Bytes()
	if err != nil {
		return false, err
	}
	if err := insertMarker(ctx, s, bucket, gen, out); err != nil {
		if errors.Is(err, ErrAlreadyMarked) {
			return false, fmt.Errorf("%w: gs://%s/%s was written by someone else between this command's read and its write, so the fact is left as that writer made it and the marker version may still be %d",
				ErrAlreadyMarked, bucket, MarkerObject, MarkerVersionBuilds)
		}
		return false, err
	}
	return true, nil
}

// RewriteBudget replaces the monthly amount and the currency a managed
// project's marker already records, conditioned on the generation this call
// read, and answers with the figures it replaced (D2215,
// docs/managed-flag-ergonomics).
//
// It is the one way a recorded amount changes, and it is needed because the
// amount became writable with a default: every creating run and `fugaro
// managed flag` record a figure when the owner states none (D2212,
// DefaultBudgetAmount), so a project can be recording a number nobody chose,
// and without this write that project could never be given the owner's real
// one — WriteFlag adds a budget to a fact that records none and refuses every
// other object (F7). Two rules keep D64's intent — the amount is evidence a
// budget was chosen — standing: only an EXPLICIT --budget reaches this write,
// and it is never silent. The caller prints the figures this call answers
// with, so what a person reads is the old amount and the new one rather than
// a number that quietly changed; deciding when to call is the callers' rule
// and not this function's (the two fenced call sites, T3 and T4).
//
// What it may write over is this project's marker of a version that records
// an amount: 2, 3 and 4 (F15 — installations carry all three, and
// ConvergeMarker leaves a version-2 fact exactly where it is). Everything the
// marker's own shape says about the object is checked here before the write,
// because a rewrite conditioned on an object the caller did not understand is
// the write this package refuses, and for the same reason ConvergeMarker
// refuses one: a marker this build's managed read refuses WHOLE — a bad
// amount, a version-3 object whose count is outside its rule — is refused
// rather than rewritten. Rewriting it as a fact the read accepts would turn a
// refused marker into an accepted one and open the gate that read keeps
// closed on the installation, which is a widening no rewrite may make on its
// own; refusing the version-1 creation fact is the other half of the same
// rule, and that object is WriteFlag's, because the amount it is missing is
// what this write would have to carry.
//
// The write is version MarkerVersionNoBuilds with the new figures and nothing
// else of the object changed — the same two fields and the same version 4 the
// creation fact has carried since the count went (A3, MarkerVersionNoBuilds)
// — and it is conditioned on the generation this call read (insertMarker), so
// a writer that got there first is never clobbered: it comes back as
// ErrAlreadyMarked, and what is there is its object rather than this call's.
//
// Equal figures write nothing at all, and that is not an optimisation: it is
// what makes the rewrite safe to reach on every update that was given a
// --budget, and it is why no caller has to compare the figures to decide.
// A version-3 fact whose amount is already the one asked for is left to
// ConvergeMarker, whose job that version is.
func RewriteBudget(ctx context.Context, s *storage.Service, bucket, project string, number uint64, budget Budget) (old Budget, err error) {
	old, err = rewriteBudget(ctx, s, bucket, project, number, budget)
	return old, safetext.FieldErr(err)
}

func rewriteBudget(ctx context.Context, s *storage.Service, bucket, project string, number uint64, budget Budget) (old Budget, err error) {
	switch {
	case bucket == "" || number == 0:
		return old, refusedf("to rewrite the budget recorded in %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return old, refusedf("to rewrite the budget recorded in %s for %s: no storage client", MarkerObject, project)
	}
	// Before the bucket is read, as in WriteFlag and for the same reason: the
	// budget the caller states is judged by the marker's own rule before any
	// API call, so a pair that is not one writes nothing and reads nothing.
	if err := budget.Check(); err != nil {
		return old, refusedf("to rewrite the budget recorded in %s for %s: the budget the rewrite would record is not one a managed creation's: %v", MarkerObject, project, err)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return old, err
	}
	data, gen, ok, err := markerAt(ctx, s, bucket, project)
	if err != nil {
		return old, err
	}
	if !ok {
		// Nothing to rewrite, and writing one would not be a rewrite: the fact
		// a project with no object at this key is missing is the creation
		// fact, which is WriteFlag's and is gated on the owner's own command.
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: it is not there, so nothing records an amount to replace — `fugaro managed flag`, run by its owner at their own terminal, is what records one", bucket, MarkerObject, project)
	}
	m, perr := parseMarker(data, bucket, project)
	if perr != nil {
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: %v", bucket, MarkerObject, project, perr)
	}
	// The project it names first, as every reader here judges it: an object
	// about another project is that, whatever else is wrong with it, and is
	// never rewritten as this project's.
	if m.GCPProject != project {
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s: it names project %s, not %s", bucket, MarkerObject, safetext.Field(m.GCPProject), safetext.Field(project))
	}
	switch {
	case m.Version == MarkerVersion:
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: it is the version-%d creation fact, which records no amount, and the write that replaces that one is `fugaro managed flag`, run by its owner at their own terminal", bucket, MarkerObject, project, MarkerVersion)
	case !recordsBudget(m.Version):
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: it is a version %d marker, and this build knows versions %d, %d, %d and %d, so it is not an object this build may write a fact over", bucket, MarkerObject, project, m.Version, MarkerVersion, MarkerVersionBudget, MarkerVersionBuilds, MarkerVersionNoBuilds)
	}
	if m.Budget == nil {
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: it is version %d and records no budget amount, so it is not a fact this build wrote — read it with `gcloud storage cat` and write the fact the owner means", bucket, MarkerObject, project, m.Version)
	}
	if err := m.Budget.Check(); err != nil {
		return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: the amount it records is one this build refuses (%v), so the marker is one the managed read refuses whole and rewriting it as one that read accepts would open a gate on this project rather than carry a figure — read it with `gcloud storage cat` and write the fact the owner means", bucket, MarkerObject, project, err)
	}
	if m.Version == MarkerVersionBuilds {
		if err := CheckImageBuilds(m.MaxImageBuilds); err != nil {
			return old, refusedf("to rewrite the budget recorded in gs://%s/%s for %s: it is version %d and records an image build bound this build refuses (%v), so the marker is one the managed read refuses whole and rewriting it as one that read accepts would open a gate on this project rather than carry a figure — read it with `gcloud storage cat` and write the fact the owner means", bucket, MarkerObject, project, MarkerVersionBuilds, err)
		}
	}
	old = *m.Budget
	if old == budget {
		return old, nil
	}
	rewritten := Marker{Version: MarkerVersionNoBuilds, GCPProject: project, Budget: &budget}
	out, err := rewritten.Bytes()
	if err != nil {
		return old, err
	}
	if err := insertMarker(ctx, s, bucket, gen, out); err != nil {
		if errors.Is(err, ErrAlreadyMarked) {
			// The object changed between the read above and this write, so
			// what the figures above were read from is not what is there, and
			// the amount this call replaced is nobody's: the caller prints the
			// refusal rather than a rewrite it did not make.
			return old, fmt.Errorf("%w: gs://%s/%s was written by someone else between this command's read and its write, so the amount recorded there is that writer's and none of it was replaced", ErrAlreadyMarked, bucket, MarkerObject)
		}
		return old, err
	}
	return old, nil
}

// RemoveMarker removes the creation fact from a project's runs bucket: the
// object half of the revocation `fugaro managed unflag` makes (D1020, spec
// §10), and the write the two marker writers above are undone by.
//
// It is WriteFlag's discipline in the reverse direction, and it is the same
// two steps: the bucket is proved to be gcpProject's own (proveRunsBucket)
// before anything in it is looked at, and the object is read before it is
// removed — an object this call cannot look at is a refusal rather than one it
// deletes blind. The delete is conditioned on the generation that read saw, so
// a writer that replaced the object in between is not clobbered and what is
// removed is the object this call judged.
//
// Whatever the key holds is removed, and that is deliberate: the read refuses
// any object that is not this project's marker (readFactObject), and a
// malformed or foreign object left at this key is a state nothing else clears
// — WriteFlag refuses to replace one, so a project whose object is garbage
// could never be flagged again. The key is the project's own, in the project's
// own bucket, and the gate for removing it is the owner's typed project ID in
// the command, not the object's shape.
//
// removed is false when nothing is there, which is a half already gone and not
// a failure: either mark alone leaves the project unmanaged, so a
// half-removed project converges rather than needing a second command. A
// bucket that is not gcpProject's own and an object the caller may not read
// are ErrRefused — neither of them is "nothing is there", and treating one as
// absent would report a removal this call could not make.
//
// The error is one bounded field (safetext.FieldErr), as the writers' are: it
// carries the project, the bucket's name and an API's words, and the owner-run
// command prints it. The bound is on the message alone, so ErrRefused,
// ErrAlreadyMarked and a *googleapi.Error inside it are still matched.
func RemoveMarker(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (removed bool, err error) {
	removed, err = removeMarker(ctx, s, bucket, project, number)
	return removed, safetext.FieldErr(err)
}

func removeMarker(ctx context.Context, s *storage.Service, bucket, project string, number uint64) (bool, error) {
	switch {
	case bucket == "" || number == 0:
		return false, refusedf("to remove %s for %s: no runs bucket, or no project number to check it against", MarkerObject, project)
	case s == nil:
		return false, refusedf("to remove %s for %s: no storage client", MarkerObject, project)
	}
	if err := proveRunsBucket(ctx, s, bucket, project, MarkerObject, number); err != nil {
		return false, err
	}
	_, gen, ok, err := markerAt(ctx, s, bucket, project)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	if err := s.Objects.Delete(bucket, MarkerObject).IfGenerationMatch(gen).Context(ctx).Do(); err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusPreconditionFailed {
			// The object changed between the read above and this delete, so
			// what is there is not what was judged — and the same sentinel the
			// writers use for the same race, because it is the same answer: a
			// later writer's object is not this command's to remove.
			return false, fmt.Errorf("%w: gs://%s/%s was written by someone else between this command's read and its write, so nothing was removed and what is there is not what this command judged", ErrAlreadyMarked, bucket, MarkerObject)
		}
		return false, fmt.Errorf("removing gs://%s/%s: %w", bucket, MarkerObject, err)
	}
	return true, nil
}

// RemoveManagedLabelForFlag removes the other half of what makes a project
// managed: the ProjectLabelKey=ProjectLabelValue label on the GCP project
// itself, the one WriteManagedLabelForFlag writes (D1020, spec §10).
//
// written is the one label it removes and no other: only the key carrying
// exactly ProjectLabelValue, this package's own mark, is taken off. A project
// with no such label — the key absent, or carrying a value someone else put
// there — is left exactly as it is and answered as removed == false, because
// the read treats any value but ProjectLabelValue as "not managed" already,
// the revocation is complete without touching it, and a statement this
// package did not write is not this package's to edit (writeManagedLabel
// refuses the same value from the other side, so both commands agree about
// it).
//
// The project's other labels and its display name are kept, and by the same
// mechanism the writer keeps them: Resource Manager's update replaces the
// project's editable state with the request's, so the object read here goes
// back with just this one key taken out of its label map.
//
// Like WriteManagedLabelForFlag, the gate is the command's own and not this
// function's: managed_unflag.go refuses a coding agent's session and any
// Fugaro run's process before this is reached (agentMarker and
// managedFlagRunMarker), and the consent is the project's exact GCP project ID
// named as that command's argument — the owner's own declaration, with nothing
// typed at a prompt (D1541, which replaced D58's typed confirmation). Nothing
// but that command may call this.
//
// The error is one bounded field (safetext.FieldErr), exactly as the writer's
// is: the project name is the operator's own argument and the rest is a
// Resource Manager answer, and the owner-run command prints it.
func RemoveManagedLabelForFlag(ctx context.Context, c *crm.Service, project string) (removed bool, err error) {
	removed, err = removeManagedLabelForFlag(ctx, c, project)
	return removed, safetext.FieldErr(err)
}

func removeManagedLabelForFlag(ctx context.Context, c *crm.Service, project string) (bool, error) {
	if project == "" {
		return false, refusedf("to remove the %s label: no project name", ProjectLabelKey)
	}
	if c == nil {
		return false, refusedf("to remove the %s label from %s: no Resource Manager client", ProjectLabelKey, project)
	}
	p, err := c.Projects.Get(project).Context(ctx).Do()
	if err != nil {
		return false, fmt.Errorf("reading project %s before removing its %s label: %w", project, ProjectLabelKey, err)
	}
	if p.Labels[ProjectLabelKey] != ProjectLabelValue {
		return false, nil
	}
	labels := make(map[string]string, len(p.Labels))
	for k, v := range p.Labels {
		if k == ProjectLabelKey {
			continue
		}
		labels[k] = v
	}
	p.Labels = labels
	// An update whose body carries no labels field leaves the project's labels
	// as they are, and this is the one write in this package that can leave the
	// map EMPTY: when the managed label is the project's only label, taking it
	// out leaves nothing to send. `Labels` is tagged omitempty, so an empty map
	// is dropped from the body and the managed label would stay on the project
	// while this function answered removed == true — and the read would not
	// catch it either, because the object half is already gone by then and the
	// managed read requires both halves. ForceSendFields is what puts an empty
	// `"labels": {}` in the body, which is the request that empties the map.
	if len(labels) == 0 {
		p.ForceSendFields = []string{"Labels"}
	}
	if _, err := c.Projects.Update(project, p).Context(ctx).Do(); err != nil {
		return false, fmt.Errorf("removing the %s label from project %s: %w", ProjectLabelKey, project, err)
	}
	return true, nil
}
