package managed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// The fakes' project and its runs bucket, named as the installation module
// names one (fugaro-runs-<gcp project>); the same figures internal/infra's
// tests use.
const (
	testProject       = "proj-1234"
	testBucket        = "fugaro-runs-proj-1234"
	testProjectNumber = 123456789012
)

var testManaged = map[string]string{gcp.LabelManaged: gcp.ManagedValue}

// markerJSON is the object's whole shape, byte for byte: the fixture a
// person reads and the read of this package parses. Two fields, a version
// and the project the fact is about — no token, no key, no email: the
// marker's value is never a credential (Task 0.1's rule), and anything
// added to it has to come through this constant.
const markerJSON = `{"version":1,"gcp_project":"proj-1234"}`

func newStorage(t *testing.T) (*storage.Service, *gcpfake.GCS) {
	t.Helper()
	f := gcpfake.NewGCS(t)
	s, err := storage.NewService(context.Background(), option.WithoutAuthentication(), option.WithEndpoint(f.URL+"/storage/v1/"))
	if err != nil {
		t.Fatal(err)
	}
	return s, f
}

// readMarker is the object's bytes and whether it is there at all.
func readMarker(t *testing.T, s *storage.Service, bucket string) ([]byte, bool) {
	t.Helper()
	resp, err := s.Objects.Get(bucket, MarkerObject).Download()
	if err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
			return nil, false
		}
		t.Fatalf("reading gs://%s/%s: %v", bucket, MarkerObject, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b, true
}

// objects is every object in the bucket: what a refusal must leave untouched.
func objects(t *testing.T, s *storage.Service, bucket string) []string {
	t.Helper()
	l, err := s.Objects.List(bucket).Do()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range l.Items {
		names = append(names, o.Name)
	}
	return names
}

// The object's shape and its round trip, against the fixture above.
func TestMarkerJSONShape(t *testing.T) {
	m := Marker{Version: MarkerVersion, GCPProject: testProject}
	b, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != markerJSON {
		t.Errorf("Bytes() = %q, want %q", b, markerJSON)
	}
	var back Marker
	if err := json.Unmarshal([]byte(markerJSON), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, m) {
		t.Errorf("the fixture parses as %+v, want %+v", back, m)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(markerJSON), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 {
		t.Errorf("the object holds %d fields (%v): a fact, not a credential", len(fields), fields)
	}
	if _, err := (Marker{Version: MarkerVersion}).Bytes(); err == nil {
		t.Error("a marker that names no project was encoded")
	}
	if _, err := (Marker{Version: MarkerVersion + 1, GCPProject: testProject}).Bytes(); err == nil {
		t.Error("a marker of another version was encoded")
	}
}

// markerBudgetJSON is the version-2 object, byte for byte: the same fact,
// with the monthly amount and the currency a managed creation was required
// to choose (Task 4.2). Three fields, and the budget's own two inside it —
// still no token, no key, no email: the amount is a figure the owner chose,
// never a credential, and this is the constant anything added to it has to
// come through.
const markerBudgetJSON = `{"version":2,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"}}`

// markerBuildsJSON is the version-3 object, byte for byte: the same fact and
// the same amount, with the bound on billable image builds a managed
// project's refresh was held to (M5, D1013). Four fields, the budget's own two
// inside it — still no token, no key, no email, and the count is a figure an
// installation recorded, never a credential.
const markerBuildsJSON = `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":1}`

// markerNoBuildsJSON is the version-4 object, byte for byte: the version this
// build writes, which records the amount and no count at all (D1543). It is
// what `fugaro update` converges a version-3 object into.
const markerNoBuildsJSON = `{"version":4,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"}}`

// v3Builds is the count the version-3 fixtures carry: the one build per
// invocation D1013's default was, which is the figure every installation that
// recorded one has. It is a literal rather than a constant of the package
// because the package no longer has one — nothing bounds a build by this
// figure, and a version-3 object carries it only because that is the shape
// version 3 was written in.
const v3Builds = 1

// The budget version's shape: the version follows the budget and nothing
// else does, so a marker whose version and budget disagree is refused rather
// than written. The two refusals are what make the version a fact the read
// can believe — the read takes version 2 to mean "this creation chose an
// amount", and a writer that set the version without one would record a
// managed project with no line to compare a spend against.
func TestMarkerBudgetVersionShape(t *testing.T) {
	m := Marker{Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}}
	b, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != markerBudgetJSON {
		t.Errorf("Bytes() = %q, want %q", b, markerBudgetJSON)
	}
	var back Marker
	if err := json.Unmarshal([]byte(markerBudgetJSON), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, m) {
		t.Errorf("the fixture parses as %+v, want %+v", back, m)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(markerBudgetJSON), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Errorf("the object holds %d fields (%v): a fact and an amount, not a credential", len(fields), fields)
	}
	if budget, ok := fields["budget"].(map[string]any); !ok || len(budget) != 2 {
		t.Errorf("the budget is %v, want the amount and the currency and nothing else", fields["budget"])
	}

	for name, tc := range map[string]Marker{
		"version 1 with a budget":    {Version: MarkerVersion, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}},
		"version 2 with no budget":   {Version: MarkerVersionBudget, GCPProject: testProject},
		"an amount of 0":             {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Currency: "USD"}},
		"a negative amount":          {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: -1, Currency: "USD"}},
		"an amount with no currency": {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 7}},
		"a lower-case currency":      {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "usd"}},
		"a currency with a newline":  {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "XXXXXXXX\n"}},
		"an amount above the range":  {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: MaxBudgetAmount + 1, Currency: "USD"}},
		"the largest int64 amount":   {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 9223372036854775807, Currency: "USD"}},
		"a version this build does not know": {
			Version: MarkerVersionBuilds + 1, GCPProject: testProject,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if b, err := tc.Bytes(); err == nil {
				t.Fatalf("Bytes() = %q, want a refusal", b)
			}
		})
	}
}

// The builds version's shape: version 3 carries the amount AND the bound, so
// the version follows both figures and neither follows it. The refusals are
// what make the version a fact the read can believe in the direction that
// matters — a version-3 object without a bound is refused rather than read as
// a version-2 object with no bound recorded, which is the difference between a
// project held to the default of one and a project whose recorded bound
// nothing could read (D1013's table).
func TestMarkerBuildsVersionShape(t *testing.T) {
	m := Marker{Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}, MaxImageBuilds: v3Builds}
	b, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != markerBuildsJSON {
		t.Errorf("Bytes() = %q, want %q", b, markerBuildsJSON)
	}
	var back Marker
	if err := json.Unmarshal([]byte(markerBuildsJSON), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, m) {
		t.Errorf("the fixture parses as %+v, want %+v", back, m)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(markerBuildsJSON), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 4 {
		t.Errorf("the object holds %d fields (%v): a fact, an amount and a bound, not a credential", len(fields), fields)
	}

	for name, tc := range map[string]Marker{
		"version 3 with no budget":    {Version: MarkerVersionBuilds, GCPProject: testProject, MaxImageBuilds: 1},
		"version 3 with no bound":     {Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}},
		"version 3 with a bound of 0": {Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}, MaxImageBuilds: 0},
		"version 3 with a negative bound": {
			Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}, MaxImageBuilds: -1,
		},
		"version 3 with a bound above the range": {
			Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}, MaxImageBuilds: MaxImageBuilds + 1,
		},
		"version 2 with a bound": {Version: MarkerVersionBudget, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "USD"}, MaxImageBuilds: 1},
		"version 1 with a bound": {Version: MarkerVersion, GCPProject: testProject, MaxImageBuilds: 1},
		"version 3 with a budget that is not one": {
			Version: MarkerVersionBuilds, GCPProject: testProject, Budget: &Budget{Amount: 7, Currency: "usd"}, MaxImageBuilds: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if b, err := tc.Bytes(); err == nil {
				t.Fatalf("Bytes() = %q, want a refusal", b)
			}
		})
	}
}

// The write, read back through the API a person and the read of this
// package both use; and a second call, which is an error rather than an
// update: the fact is written once, from the one place that knows it.
func TestWriteMarkerRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	if err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, nil); err != nil {
		t.Fatal(err)
	}
	b, ok := readMarker(t, s, testBucket)
	if !ok || string(b) != markerJSON {
		t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, markerJSON)
	}
	err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, nil)
	if err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("second write: %v, want a refusal naming the object as already there", err)
	}
	if b, _ := readMarker(t, s, testBucket); string(b) != markerJSON {
		t.Errorf("the second call changed the object to %q", b)
	}
}

// The same write for a managed creation: WriteMarker with a budget writes the
// version that carries it, which is the version that carries the amount alone
// (D1543) — and a call with a budget that is not an amount — no currency, an
// amount of 0 — is refused with nothing written, which is the fail-closed
// direction of a fact the read believes.
func TestWriteMarkerRecordsTheBudgetItWasGiven(t *testing.T) {
	ctx := context.Background()
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	budget := &Budget{Amount: 7, Currency: "USD"}
	if err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, budget); err != nil {
		t.Fatal(err)
	}
	b, ok := readMarker(t, s, testBucket)
	if !ok || string(b) != markerNoBuildsJSON {
		t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, markerNoBuildsJSON)
	}
	// Once, like version 1: the amount is what the creation was required to
	// choose, and a later run's budget flags change the Terraform budget
	// rather than rewriting the record of what was chosen.
	err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, budget)
	if err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("second write: %v, want a refusal naming the object as already there", err)
	}

	// What must not happen is a version-2 object with no amount in it, or
	// with an amount that is not one. (nil is not this table: it writes
	// version 1, the object TestWriteMarkerRoundTrip asserts.)
	for name, bad := range map[string]*Budget{
		"no amount":     {Currency: "USD"},
		"no currency":   {Amount: 7},
		"a zero amount": {Currency: "USD"},
	} {
		t.Run("a write with "+name+" is refused", func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			if err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, bad); err == nil {
				t.Fatal("want a refusal: the amount and the currency are a pair, above 0")
			}
			if names := objects(t, s, testBucket); len(names) != 0 {
				t.Errorf("a refused call wrote %v", names)
			}
		})
	}
}

// A run that created no project records nothing, whatever else it did, and
// touches nothing at all: created is "" in every row here, the call returns
// before it reads the bucket, and the object, the bucket's labels and its
// number are never looked at. This is the property the task exists for: the
// marker is what turns the confirmations off, so a write that does not read
// the fact would mark every project init touches, belong and the owner's own
// included.
//
// The rows are therefore the arguments that would otherwise decide, each one
// wrong a different way, with the first row the call that would succeed if
// the fact were set: the project's own runs bucket, labelled and numbered as
// WriteMarker demands, the project and the created project the same value.
// That none of them writes anything is the point — with the fact set, the
// same arguments on the same bucket are the two tests below, where a bucket
// or a number that is not the project's own is a refusal.
func TestWriteMarkerWritesNothingWithoutTheFact(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		bucket, project string
		number          uint64
	}{
		"everything the write would need, but the fact": {testBucket, testProject, testProjectNumber},
		"a bucket that is not there":                    {"fugaro-runs-elsewhere", testProject, testProjectNumber},
		"the project's own bucket, numbered wrong":      {testBucket, testProject, 999},
		"another project named":                         {testBucket, "belong", testProjectNumber},
		"no bucket named and no number":                 {"", testProject, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			// created is "" here: the project this run installs into.
			if err := WriteMarker(ctx, s, tc.bucket, "", tc.project, tc.number, nil); err != nil {
				t.Fatalf("err = %v, want a silent no-op", err)
			}
			// Not one request, before the reads below make their own: a run
			// that created nothing does not read the bucket to find out
			// whether it may write to it.
			if reqs := f.Requests(); len(reqs) != 0 {
				t.Errorf("the call touched the API: %v", reqs)
			}
			if _, ok := readMarker(t, s, testBucket); ok {
				t.Error("the object was written")
			}
			if names := objects(t, s, testBucket); len(names) != 0 {
				t.Errorf("the bucket holds %v, want nothing", names)
			}
		})
	}
}

// The one thing a run must not be able to do with the fact it holds: mark a
// project it did not create. init passes the project this run created and
// the project it is installing into (r.res.Created and r.gcpProject), which
// are the same value in the one run that reaches here; a pair that differs
// is a refusal naming both, never a marker for either.
func TestWriteMarkerRefusesAProjectThisRunDidNotCreate(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct{ created, project string }{
		"another project": {testProject, "belong"},
		"nothing to mark": {testProject, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			err := WriteMarker(ctx, s, testBucket, tc.created, tc.project, testProjectNumber, nil)
			if err == nil {
				t.Fatal("want a refusal")
			}
			// Both names, quoted, in every row including the one that names
			// nothing: the refusal is about the fact this run holds, so it
			// says what that was — and what it was asked to write instead.
			for _, want := range []string{tc.created, tc.project} {
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", want)) {
					t.Errorf("err = %v, want it to name %q", err, want)
				}
			}
			if names := objects(t, s, testBucket); len(names) != 0 {
				t.Errorf("a refused call wrote %v", names)
			}
		})
	}
}

// The bucket the fact goes into must be the created project's own, proved
// the way ReadProjectMarker proves one (internal/infra/project.go): its own
// project number, and the label the installation sets. A bucket name is
// global, so neither alone is worth anything — and a marker written into
// somebody else's bucket is a fact about the wrong project.
func TestWriteMarkerNeedsTheProjectsOwnRunsBucket(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		bucket string
		number uint64
		labels map[string]string
	}{
		"no bucket number":                  {testBucket, 0, testManaged},
		"another project's":                 {testBucket, 999, testManaged},
		"an unlabelled bucket":              {testBucket, testProjectNumber, nil},
		"a bucket labelled by someone else": {testBucket, testProjectNumber, map[string]string{gcp.LabelManaged: "managed-by-someone"}},
		"no bucket named":                   {"", testProjectNumber, testManaged},
		"a bucket that is not there":        {"fugaro-runs-elsewhere", testProjectNumber, testManaged},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, tc.labels)
			err := WriteMarker(ctx, s, tc.bucket, testProject, testProject, tc.number, nil)
			if err == nil {
				t.Fatal("want a refusal")
			}
			if _, ok := readMarker(t, s, testBucket); ok {
				t.Error("a refused call wrote the object")
			}
		})
	}
	// The labelled bucket with the right number is the one case that works,
	// so the table above is not passing for the wrong reason.
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	if err := WriteMarker(ctx, s, testBucket, testProject, testProject, testProjectNumber, nil); err != nil {
		t.Fatalf("the project's own runs bucket was refused: %v", err)
	}
	// And the client the rows above all have: a call with none is a refusal
	// rather than a panic.
	if err := WriteMarker(ctx, nil, testBucket, testProject, testProject, testProjectNumber, nil); err == nil {
		t.Error("the write was made with no storage client")
	}
}

// WriteManagedLabel is the other half of the same fact (Task 3.0), on the
// project itself rather than in its bucket: the gate is WriteMarker's, the
// write is idempotent in the one direction that is not dangerous (the label
// already says what this package writes), and a label someone else put there
// is refused rather than overwritten — `fugaro_managed=false` is a statement,
// and this package does not get to replace it. A Resource Manager v1 update
// replaces the whole label map, so the other labels the project carries are
// the third thing the rows below pin: a writer that sent only its own key
// would drop them.
func TestWriteManagedLabel(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		created, project string
		labels           map[string]string // the project's labels as the fake has them
		missing          bool              // the project is not in the fake at all
		refuse           int               // a status for every Resource Manager call
		noUpdate         bool              // the read is readable and the update is refused
		want             string            // a substring the refusal must carry, "" for no refusal
		wantLabels       map[string]string // what the project carries afterwards
		wantCalls        int               // Resource Manager calls the write may make
	}{
		"the project this run created": {
			created: testProject, project: testProject,
			labels:     map[string]string{"environment": "prod"},
			wantLabels: map[string]string{"environment": "prod", ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2, // the read and the update
		},
		"a project with no labels at all": {
			created: testProject, project: testProject,
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2,
		},
		"a project that already carries the label": {
			created: testProject, project: testProject,
			labels:     map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  1, // the read, and no update: the mark is written once
		},
		"a project carrying the key with another value": {
			created: testProject, project: testProject,
			labels:     map[string]string{ProjectLabelKey: "false"},
			want:       "already carries",
			wantLabels: map[string]string{ProjectLabelKey: "false"},
			wantCalls:  1,
		},
		"an empty value is not the label": {
			created: testProject, project: testProject,
			labels:     map[string]string{ProjectLabelKey: ""},
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2,
		},
		"another project": {
			created: testProject, project: "belong",
			want:      "did not create",
			wantCalls: 0,
		},
		"nothing to mark": {
			created: testProject, project: "",
			want:      "did not create",
			wantCalls: 0,
		},
		"the project read is refused": {
			created: testProject, project: testProject, refuse: http.StatusForbidden,
			want:      "reading project",
			wantCalls: 1,
		},
		"the project is not there": {
			created: testProject, project: testProject, missing: true,
			want:      "reading project",
			wantCalls: 1,
		},
		// The shape every credential a run holds is in: the project can be
		// read and its label cannot be written (no
		// resourcemanager.projects.update). The object may already be in the
		// bucket by then — this is
		// the half-mark of Task 3.0's point 4, and the read answers "not
		// managed" for it.
		"the update is refused": {
			created: testProject, project: testProject,
			labels:     map[string]string{"environment": "prod"},
			noUpdate:   true,
			want:       "labelling project",
			wantLabels: map[string]string{"environment": "prod"},
			wantCalls:  2,
		},
		"the read fails": {
			created: testProject, project: testProject, refuse: http.StatusInternalServerError,
			want:      "reading project",
			wantCalls: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, cf := newCRM(t)
			if !tc.missing {
				cf.AddProject(testProject, testProjectNumber)
				if tc.labels != nil {
					cf.SetLabels(testProject, tc.labels)
				}
			}
			if tc.refuse != 0 {
				cf.Refuse(tc.refuse, "PERMISSION_DENIED", "", "refused")
			}
			if tc.noUpdate {
				cf.DenyUpdate(testProject)
			}
			err := WriteManagedLabel(ctx, c, tc.created, tc.project)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("err = %v, want the label written", err)
			case tc.want != "" && err == nil:
				t.Fatalf("want a refusal carrying %q", tc.want)
			case tc.want != "" && !strings.Contains(err.Error(), tc.want):
				t.Errorf("err = %v, want it to carry %q", err, tc.want)
			}
			if n := len(cf.Requests()); n != tc.wantCalls {
				t.Errorf("the write made %d Resource Manager calls, want %d: %v", n, tc.wantCalls, cf.Requests())
			}
			// Every call is a read or the one update, and the update is a
			// projects update: a writer reaching for anything else (a policy,
			// a create) is not this function.
			for _, r := range cf.Requests() {
				if r.Method != http.MethodGet && r.Method != http.MethodPut {
					t.Errorf("the write made a %s %s", r.Method, r.Path)
				}
			}
			if tc.wantLabels != nil {
				if got := cf.Labels(testProject); !maps.Equal(got, tc.wantLabels) {
					t.Errorf("the project carries %v, want %v", got, tc.wantLabels)
				}
			}
		})
	}

	// A run that created no project writes nothing at all — not a read, not a
	// label — exactly as WriteMarker does not: adding Firebase to an existing
	// project (D73) and every ordinary run of an existing installation come
	// through here with created == "", and the owner's own projects, belong
	// among them, must come out of it untouched.
	c, cf := newCRM(t)
	cf.AddProject(testProject, testProjectNumber)
	if err := WriteManagedLabel(ctx, c, "", testProject); err != nil {
		t.Fatalf("err = %v, want a silent no-op", err)
	}
	if reqs := cf.Requests(); len(reqs) != 0 {
		t.Errorf("the call touched the API: %v", reqs)
	}
	if got := cf.Labels(testProject); len(got) != 0 {
		t.Errorf("the project carries %v, want nothing", got)
	}

	// And the client the rows above all have: a call with none is a refusal
	// rather than a panic (WriteMarker's own nil-client branch).
	if err := WriteManagedLabel(ctx, nil, testProject, testProject); err == nil {
		t.Error("the write was made with no Resource Manager client")
	}
}

// TestWriteManagedLabelForFlag is the other gate on the same label: the one
// `fugaro managed flag` holds (D58's owner, their own terminal, the GCP
// project ID typed), for a project no run created. What it must do that
// WriteManagedLabel must not is exactly that — label a project this run did
// not create — and everything else is the same write: the same value, the
// same refusals, the same labels kept.
//
// The gate itself is not in this function and cannot be: it is the command's
// (an agent's session and a run's process are refused before it reads
// anything, and the typed ID is the confirmation), which is why the test that
// pins it is managed_flag_test.go's. What is pinned here is that this entry
// point asks for none of WriteManagedLabel's creation evidence.
func TestWriteManagedLabelForFlag(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		project    string
		labels     map[string]string // the project's labels as the fake has them
		missing    bool              // the project is not in the fake at all
		refuse     int               // a status for every Resource Manager call
		noUpdate   bool              // the read is readable and the update is refused
		want       string            // a substring the refusal must carry, "" for no refusal
		wantLabels map[string]string // what the project carries afterwards
		wantCalls  int               // Resource Manager calls the write may make
	}{
		// The row this entry point exists for: no run created this project —
		// it is the owner's, flagged by hand — and the label lands on it
		// anyway, with the label it already carried kept.
		"a project no run created": {
			project:    testProject,
			labels:     map[string]string{"environment": "prod"},
			wantLabels: map[string]string{"environment": "prod", ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2, // the read and the update
		},
		"a project with no labels at all": {
			project:    testProject,
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2,
		},
		"a project that already carries the label": {
			project:    testProject,
			labels:     map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  1, // the read, and no update: the mark is written once
		},
		// Refused, and the refusal says which of the two writes this label
		// is, because the flag's message for it is the operator's: the label
		// is not this command's to replace, whatever put it there.
		"a project carrying the key with another value": {
			project:    testProject,
			labels:     map[string]string{ProjectLabelKey: "false"},
			want:       "already carries",
			wantLabels: map[string]string{ProjectLabelKey: "false"},
			wantCalls:  1,
		},
		"an empty value is not the label": {
			project:    testProject,
			labels:     map[string]string{ProjectLabelKey: ""},
			wantLabels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			wantCalls:  2,
		},
		"no project to label": {
			project:   "",
			want:      "no project name",
			wantCalls: 0,
		},
		"the project read is refused": {
			project: testProject, refuse: http.StatusForbidden,
			want:      "reading project",
			wantCalls: 1,
		},
		"the project is not there": {
			project: testProject, missing: true,
			want:      "reading project",
			wantCalls: 1,
		},
		"the update is refused": {
			project:    testProject,
			labels:     map[string]string{"environment": "prod"},
			noUpdate:   true,
			want:       "labelling project",
			wantLabels: map[string]string{"environment": "prod"},
			wantCalls:  2,
		},
		"the read fails": {
			project: testProject, refuse: http.StatusInternalServerError,
			want:      "reading project",
			wantCalls: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, cf := newCRM(t)
			if !tc.missing {
				cf.AddProject(testProject, testProjectNumber)
				if tc.labels != nil {
					cf.SetLabels(testProject, tc.labels)
				}
			}
			if tc.refuse != 0 {
				cf.Refuse(tc.refuse, "PERMISSION_DENIED", "", "refused")
			}
			if tc.noUpdate {
				cf.DenyUpdate(testProject)
			}
			err := WriteManagedLabelForFlag(ctx, c, tc.project)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("err = %v, want the label written", err)
			case tc.want != "" && err == nil:
				t.Fatalf("want a refusal carrying %q", tc.want)
			case tc.want != "" && !strings.Contains(err.Error(), tc.want):
				t.Errorf("err = %v, want it to carry %q", err, tc.want)
			}
			if n := len(cf.Requests()); n != tc.wantCalls {
				t.Errorf("the write made %d Resource Manager calls, want %d: %v", n, tc.wantCalls, cf.Requests())
			}
			// One read and one update, and the update is a projects update:
			// the same shape WriteManagedLabel's own test pins.
			for _, r := range cf.Requests() {
				if r.Method != http.MethodGet && r.Method != http.MethodPut {
					t.Errorf("the write made a %s %s", r.Method, r.Path)
				}
			}
			if tc.wantLabels != nil {
				if got := cf.Labels(testProject); !maps.Equal(got, tc.wantLabels) {
					t.Errorf("the project carries %v, want %v", got, tc.wantLabels)
				}
			}
		})
	}

	// The refusal that names who writes the label is this entry point's own
	// text: the creation path's would tell a flagged project's owner about a
	// run that created it, which is not what happened.
	c, cf := newCRM(t)
	cf.AddProject(testProject, testProjectNumber)
	cf.SetLabels(testProject, map[string]string{ProjectLabelKey: "false"})
	err := WriteManagedLabelForFlag(ctx, c, testProject)
	if err == nil || !strings.Contains(err.Error(), "the owner flagging the project") {
		t.Errorf("err = %v, want it to say who writes the label", err)
	}
	if err := WriteManagedLabel(ctx, c, testProject, testProject); err == nil || !strings.Contains(err.Error(), "the run that created the project") {
		t.Errorf("err = %v, want the creation path's own text", err)
	}

	// And the client the rows above all have: a call with none is a refusal
	// rather than a panic.
	if err := WriteManagedLabelForFlag(ctx, nil, testProject); err == nil {
		t.Error("the write was made with no Resource Manager client")
	}
}

// TestWriteManagedLabelKeepsTheProjectsDisplayName is the round-2 review's
// should-fix, and it is about the request and not about the label: Resource
// Manager v1 projects.update replaces the project's editable state with what
// the request carries — the display name and the whole label map — so a writer
// that sends a Project holding only the labels it computed takes the owner's
// display name off the project, silently, on every project it labels. gcloud
// and Terraform both read the project, change the field they mean to change
// and send the whole object back for exactly this reason.
//
// The fake models that replacement (gcpfake.CRM, and its own test pins it), so
// the assertion here is the API's: after each writer has run, the project
// still has the display name it had. It covers both writers, because both end
// in the same update and a fix in one would leave the other clearing names.
func TestWriteManagedLabelKeepsTheProjectsDisplayName(t *testing.T) {
	ctx := context.Background()
	const name = "Belong production"
	for what, write := range map[string]func(context.Context, *crm.Service) error{
		"the creating run's write": func(ctx context.Context, c *crm.Service) error {
			return WriteManagedLabel(ctx, c, testProject, testProject)
		},
		"the owner's flag": func(ctx context.Context, c *crm.Service) error {
			return WriteManagedLabelForFlag(ctx, c, testProject)
		},
	} {
		t.Run(what, func(t *testing.T) {
			c, cf := newCRM(t)
			cf.AddProject(testProject, testProjectNumber)
			cf.SetDisplayName(testProject, name)
			cf.SetLabels(testProject, map[string]string{"environment": "prod"})
			if err := write(ctx, c); err != nil {
				t.Fatalf("the write = %v, want the label written", err)
			}
			if got := cf.DisplayName(testProject); got != name {
				t.Errorf("the project's display name is %q after the label write, want %q: an update replaces the project's editable fields, so the writer has to send the project it read", got, name)
			}
			if got, want := cf.Labels(testProject), map[string]string{"environment": "prod", ProjectLabelKey: ProjectLabelValue}; !maps.Equal(got, want) {
				t.Errorf("the project carries %v, want %v", got, want)
			}
		})
	}
}

// TestRemoveManagedLabelSendsTheLabelsFieldWhenItEmpties is the other side of
// the same request, and the case is the removal's own: it is the one write in
// this package that can leave the label map EMPTY, and a projects.update whose
// body carries no labels field leaves the project's labels as they are. The
// client's own field is `Labels map[string]string`, tagged with omitempty, so
// an empty map is dropped from the body unless the call names it in
// ForceSendFields — and the failure that follows is silent exactly where it
// matters: the object half is already gone by then, and the managed read
// requires both halves, so a project still carrying the managed label reads
// unmanaged while this function answered removed == true and the command says
// the label was removed.
//
// The fake cannot catch it: gcpfake.CRM's update takes a body with no labels
// field as an empty map and clears the project either way, where the API keeps
// what the body did not name. So the assertion is the request's own body, and
// the labels the project keeps are asserted beside it so that a fix which
// emptied the field would not take the owner's other labels with it.
func TestRemoveManagedLabelSendsTheLabelsFieldWhenItEmpties(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		labels map[string]string // what the project carries before the removal
		want   map[string]any    // the labels field the update must carry
	}{
		"the managed label is the project's only label": {
			labels: map[string]string{ProjectLabelKey: ProjectLabelValue},
			want:   map[string]any{},
		},
		"the project carries a label of its own": {
			labels: map[string]string{ProjectLabelKey: ProjectLabelValue, "environment": "prod"},
			want:   map[string]any{"environment": "prod"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, cf := newCRM(t)
			cf.AddProject(testProject, testProjectNumber)
			cf.SetLabels(testProject, tc.labels)
			removed, err := RemoveManagedLabelForFlag(ctx, c, testProject)
			if err != nil || !removed {
				t.Fatalf("RemoveManagedLabelForFlag = %v, %v, want the label removed", removed, err)
			}
			var body []byte
			for _, r := range cf.Requests() {
				if r.Method == http.MethodPut {
					body = r.Body
				}
			}
			if body == nil {
				t.Fatal("the removal made no projects update")
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatalf("the update's body is not JSON (%v): %s", err, body)
			}
			raw, ok := fields["labels"]
			if !ok {
				t.Fatalf("the update carries no labels field, so the API leaves the project's labels as they are and the managed label stays on it: %s", body)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("the update's labels field is not an object (%v): %s", err, raw)
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("the update carries labels %v, want %v: %s", got, tc.want, body)
			}
			if _, still := cf.Labels(testProject)[ProjectLabelKey]; still {
				t.Errorf("the project still carries %s after the removal", ProjectLabelKey)
			}
		})
	}
}

// The write half of Global Constraint 4 (design D57): no credential a run
// holds may have a write path to the marker. The agent of a run holds a job
// account and a build holds a build account, and the grant each is given on
// the runs bucket is roles/storage.objectUser under a name-prefix
// condition; this is the assertion that no such condition reaches the
// bucket's root, where fugaro/managed.json sits beside fugaro/project.json.
//
// It covers the two sources of every grant: the Go that builds the
// conditions the modules are handed (gcp.BucketCondition and
// gcp.LauncherBucketCondition, whose prefixes are asserted here), and the
// Terraform under deploy/terraform — the modules and the roots — where every
// role granted to anyone who is not a set of people must be on an explicit
// allowlist (runAccountGrants, the grants made today, pinned whole), every
// grant of a write role on the runs bucket to a run's own credential must be
// a conditioned one that this test can read, no member may hold a storage
// write role on the project, which the bucket's policy does not bound
// (SECURITY.md:56) — with one exception, read rather than assumed: Task 1.5's
// binding (2), the project-level grant of the storage half of the scoped
// deployer role, whose condition is the managed prefix and is matched here
// clause for clause against the fence of the role it grants
// (managedPrefixFence, deployerFenceClauses) — and a block the scan cannot
// read is a finding. The live
// bindings are Check 68, owner-run, because Global Constraint 12 forbids a
// live IAM read from a test. A known residual no check in the tree settles
// either: the build account may submit builds across the project, and a build
// that names no service account may run as the default build or compute
// account, which this scan cannot see. (Check 68 is the fence's own live
// check and does not look at it; the transitive-reach half is Check 67, still
// unwritten.)
func TestRunAccountsHaveNoWritePathToTheMarker(t *testing.T) {
	// The object at the bucket's root that a run must never write: the
	// creation fact this task writes.
	root := []string{MarkerObject}
	for name, expr := range map[string]string{
		"a job account's grant": gcp.BucketCondition(testBucket, gcp.JobBucketPrefixes, "web-a1b2c3"),
		// A project job's widened grant (phase 3, Task 3.2): no slug, but
		// still the three prefixes, so never the bucket's root.
		"a project job account's grant": gcp.ProjectBucketCondition(testBucket, gcp.JobBucketPrefixes),
		// A project job's read-only tokens/ grant (phase 3, Task 3.2): the
		// whole prefix, and still not the bucket's root.
		"a project job account's tokens grant": gcp.ProjectTokenBucketCondition(testBucket),
		"a job account's tokens grant":         gcp.TokenBucketCondition(testBucket, "web-a1b2c3"),
		"a build account's grant":              gcp.BucketCondition(testBucket, gcp.BuildBucketPrefixes, "web"),
		"a launcher's grant":                   gcp.LauncherBucketCondition(testBucket),
		// The reports job's two (slice P, ruling E4): the runs it summarises,
		// read-only, and the reports it writes. Each is one prefix of the
		// bucket and neither is its root — and the listing half each carries
		// names no object at all, so it cannot reach the marker either.
		"a reports job's read grant":  gcp.ReportsReadCondition(testBucket),
		"a reports job's write grant": gcp.ReportsWriteCondition(testBucket),
	} {
		prefixes := startsWithPrefixes(expr, testBucket)
		if len(prefixes) == 0 {
			t.Fatalf("%s: %q names no prefix, so this assertion is vacuous", name, expr)
		}
		for _, object := range root {
			if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(object, p) }) {
				t.Errorf("%s reaches %s: %s", name, object, expr)
			}
		}
	}
	// The prefixes the fakes and the modules agree on, named here so a
	// widening of one is a visible diff: a job writes runs/, cache/ and
	// locks/, a build writes builds/, a launcher writes runs/ and, since the
	// sealed budget token moved there, tokens/ (budget-token-channel.md §7.2,
	// D16: the deliberate widening), and, since the shared issue store, issues/
	// (docs/troubleshoot-issue/reconciliation.md D1727: the launcher who files
	// an issue writes it with their own credential). tokens/ and issues/ are
	// not a run account's write prefix — the job's grant on tokens/ is
	// objectViewer, checked by runAccountGrants and by the scan's write-role
	// rules, and no run account holds issues/ at all.
	if !slices.Equal(gcp.JobBucketPrefixes, []string{"runs", "cache", "locks"}) {
		t.Errorf("gcp.JobBucketPrefixes = %v", gcp.JobBucketPrefixes)
	}
	if !slices.Equal(gcp.BuildBucketPrefixes, []string{"builds"}) {
		t.Errorf("gcp.BuildBucketPrefixes = %v", gcp.BuildBucketPrefixes)
	}
	if got := startsWithPrefixes(gcp.LauncherBucketCondition(testBucket), testBucket); !slices.Equal(got, []string{"runs/", "tokens/", "issues/"}) {
		t.Errorf("the launcher condition grants %v", got)
	}
	// The project's catalog check job (D1148) writes one repository's check
	// state beside that repository's build records, and this is the assertion
	// that the condition which lets it is the narrow one: the repository's own
	// catalog area, never the repository's whole prefix (which is the daily
	// check's) and never the bucket's root. The module is handed this
	// condition in its tfvars (narrowingConditions below reads it), so these
	// bytes are what stands between the grant and the root.
	if got := startsWithPrefixes(gcp.CatalogRecordsCondition(testBucket, "web"), testBucket); !slices.Equal(got, []string{"builds/web/catalog/"}) {
		t.Errorf("the catalog records condition grants %v", got)
	}

	scan := scanModuleIAM(moduleFiles(t))
	// The compute module's grants are refused, and that refusal is expected
	// for 0.8.5 (knownComputeRefusals): every other finding is a failure.
	for _, f := range otherThanComputeRefusals(t, scan.findings) {
		t.Errorf("%s", f)
	}
	// Non-vacuity, one count per shape of grant the scan exists for. The
	// modules condition the job account's, the build account's and the
	// launchers' writes on the runs bucket; the operators' own unconditioned
	// grant is the documented limit; and the project-level and custom-role
	// shapes are the ones a scan of google_storage_bucket_iam_member alone
	// would miss.
	if scan.writes < 4 {
		t.Errorf("the scan found %d write grants on the runs bucket, want the job account's, the build account's, the launchers' and the operators'", scan.writes)
	}
	if scan.saWrites < 2 || scan.narrowed < 3 {
		t.Errorf("the scan found %d write grants to a run account and %d narrowing conditions, want 2 and 3 (the job account's, the build account's and the launchers')", scan.saWrites, scan.narrowed)
	}
	if scan.projectGrants < 10 {
		t.Errorf("the scan read %d project-level grants, want the modules' (the firebase, history, build and vertex bindings)", scan.projectGrants)
	}
	if scan.runAccountGrants != len(runAccountGrants) || scan.runAccountGrants < 20 {
		t.Errorf("the scan matched %d of the allowlist's %d grants, want every one (the modules' grants to run, history and scheduler accounts)", scan.runAccountGrants, len(runAccountGrants))
	}
	if scan.customRoles < 5 {
		t.Errorf("the scan read %d custom roles, want the modules'", scan.customRoles)
	}
	// Task 3.0's rule, and the count that keeps it from passing vacuously:
	// every grant to a member that is not a set of people, whose role this
	// scan could resolve, was read for the two permissions that set or remove
	// the project's own label — and none of them holds one. Without the
	// first count the second is an assertion about nothing, which is exactly
	// what a scan of the bucket's grants alone would give.
	if scan.labelChecked < 20 {
		t.Errorf("the scan read %d grants for a path to the %s label, want every grant the modules make to a member that is not a set of people (the run, history and scheduler accounts)", scan.labelChecked, ProjectLabelKey)
	}
	if scan.labelGrants != 0 {
		t.Errorf("the scan found %d of those grants reaching the %s label, want none: no run account may set or remove it (Task 3.0)", scan.labelGrants, ProjectLabelKey)
	}
	// The one project-level storage write this scan admits, and the reason it
	// admits it: binding (2)'s fence, which the scan read out of the module
	// and matched clause for clause against the role the binding grants. The
	// runs bucket's own name is outside it — that is what the fence is for —
	// and the fence names the reserved prefix in its storage clauses, so the
	// admission is not vacuous. One, and not seven: of the seven conditioned
	// deployer roles only the storage one holds a storage write, so the other
	// six bindings are not project-level write grants this scan counts at all.
	if scan.fencedWrites != 1 {
		t.Errorf("the scan admitted %d project-level write grants under the deployer fence, want exactly the scoped storage deployer role's binding (2)", scan.fencedWrites)
	}
	if strings.HasPrefix(testBucket, tf.ManagedPrefix) {
		t.Errorf("the runs bucket %q carries the reserved prefix %q, so binding (2) reaches it", testBucket, tf.ManagedPrefix)
	}
	for _, clauses := range deployerFenceClauses {
		for _, c := range clauses {
			if strings.Contains(c, "storage.googleapis.com/") && !strings.Contains(c, "projects/_/buckets/"+tf.ManagedPrefix) {
				t.Errorf("storage clause %q does not name the reserved prefix %q", c, tf.ManagedPrefix)
			}
			// An extract template is the form the design's C6 records — literal
			// text around ONE placeholder (a reading the design marks UNVERIFIED)
			// — and the multi-placeholder form is what the first
			// cut wrote and what IAM refuses. TestDeployerFenceClausesAreTheModules
			// pins this copy to the module's own text; this reads the copy.
			if strings.Contains(c, "extract(") && strings.Count(c, "{") != 1 {
				t.Errorf("clause %q carries %d placeholders, and the extract form C6 records carries one", c, strings.Count(c, "{"))
			}
		}
	}
	// Each of the three condition variables is the one the Go side builds
	// (internal/infra/spec.go:652 and :809 set the first two from
	// gcp.BucketCondition, installation/iam.tf's precondition pins the
	// launcher's): one that stops being used is a diff here, not a silent
	// narrowing of this assertion.
	for _, v := range []string{"var.workflow.bucket_condition.expression", "var.repo.build_bucket_condition.expression", "var.launcher_bucket_condition.expression", "var.job.bucket_condition.expression"} {
		if scan.conditions[v] == 0 {
			t.Errorf("no write grant on the runs bucket carries %s: the scan accepted a condition variable nothing uses", v)
		}
	}
}

// TestTheModuleScanCatchesTheMutations is the red step of the scan below: an
// independent review made each of these edits to the modules and found the
// test above still passing. They are fixtures here, the modules as they are
// plus one edit each, and each must be a finding: a mutation that reaches
// the creation fact is exactly what this test exists to refuse.
func TestTheModuleScanCatchesTheMutations(t *testing.T) {
	for name, mutate := range map[string]func(files map[string]string){
		// A project-level storage role on a service account: only
		// google_storage_bucket_iam_member used to be scanned, and a bucket
		// policy does not bound the project's (SECURITY.md:56). The same
		// shape with a custom role is the fixture after it.
		"a project-level storage role to a run account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_project_iam_member" "job_storage" {
  project = var.project
  role    = "roles/storage.objectAdmin"
  member  = google_service_account.job.member
}
`
		},
		// A custom project role holding storage.objects permissions, granted
		// at the project level.
		"a custom role with storage permissions at the project level": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_project_iam_custom_role" "job_storage" {
  project     = var.project
  role_id     = "jobStorageWriter"
  title       = "job storage writer"
  permissions = ["storage.objects.create", "storage.objects.delete"]
}

resource "google_project_iam_member" "job_custom_storage" {
  project = var.project
  role    = google_project_iam_custom_role.job_storage.name
  member  = google_service_account.job.member
}
`
		},
		// each.value used to be read as "a person": a for_each over a
		// service account's member makes each.value the service account.
		"a for_each over a run account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_iam_member" "job_batch" {
  for_each = toset([google_service_account.job.member])

  bucket = var.runs_bucket
  role   = "roles/storage.objectAdmin"
  member = each.value
}
`
		},
		// The binding form, which takes members instead of a member.
		"a bucket binding to a run account with no condition": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_iam_binding" "job_batch" {
  bucket  = var.runs_bucket
  role    = "roles/storage.objectAdmin"
  members = ["serviceAccount:job@example.iam.gserviceaccount.com"]
}
`
		},
		// The policy form: its bindings live in a policy_data document this
		// scan does not read, and a shape it cannot read is a finding rather
		// than a pass.
		"a bucket policy to a run account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_iam_policy" "job" {
  bucket      = var.runs_bucket
  policy_data = data.google_iam_policy.job.policy_data
}
`
		},
		// A bucket this test cannot identify used to be skipped instead of
		// reported: a literal name that is the runs bucket — or any name the
		// scan does not know — must be a finding, or the one shape it cannot
		// read is the one shape that passes.
		"a bucket named by a literal": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_iam_member" "job_literal" {
  bucket = "fugaro-runs-proj-1234"
  role   = "roles/storage.objectAdmin"
  member = google_service_account.job.member
}
`
		},
		// A for_each that is a set of people and a literal service account:
		// each.value is whichever member the grant is for, and the literals
		// in the expression used to be ignored.
		"a for_each mixing people with a literal member": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_iam_member" "job_mixed" {
  for_each = setunion(toset(var.operators), toset(["serviceAccount:job@example.iam.gserviceaccount.com"]))

  bucket = var.runs_bucket
  role   = "roles/storage.objectAdmin"
  member = each.value
}
`
		},
		// The viewer list (RS4 of docs/roles-scopes) is a member list the
		// modules read, and not a set of people: the write exemption is the
		// operators' and the launchers' alone (SECURITY.md:56 — the bucket
		// they hold is their own access, and the storage rules read it), and
		// a viewer holds a read of every run and nothing that writes.
		// Widening the operators' own unconditioned write to the viewer list
		// is how a reader is handed a writer's reach, so the scan must
		// refuse it: the mutation is what pins var.viewers out of
		// peopleVars, and it is the operators' grant itself rather than a
		// new one, so nothing but the exemption can admit it.
		"the operators' write widened to the viewer list": func(f map[string]string) {
			f["modules/installation/iam.tf"] = strings.Replace(f["modules/installation/iam.tf"],
				"resource \"google_storage_bucket_iam_member\" \"runs\" {\n  for_each = toset(var.operators)",
				"resource \"google_storage_bucket_iam_member\" \"runs\" {\n  for_each = toset(concat(var.operators, var.viewers))", 1)
		},
		// A condition that is not narrowing: "true" is a condition and
		// narrows nothing, and a variable this test does not recognise is no
		// better — the job grant's own two are the ones the Go side builds.
		"a condition that is true": func(f map[string]string) {
			f["modules/workflow/sa.tf"] = strings.Replace(f["modules/workflow/sa.tf"],
				"expression = var.workflow.bucket_condition.expression", `expression = "true"`, 1)
		},
		"a condition this test does not recognise": func(f map[string]string) {
			f["modules/workflow/sa.tf"] = strings.Replace(f["modules/workflow/sa.tf"],
				"expression = var.workflow.bucket_condition.expression", "expression = var.wider_bucket_condition.expression", 1)
		},

		// The second review's mutations: roles that are not storage roles
		// but give the job account a way to one. The scan used to read any
		// role it did not recognise as harmless; a run account's roles are
		// now an allowlist, and each of these is off it.
		"projectIamAdmin to the job account (grant itself storage.admin)": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job_iam_admin", `"roles/resourcemanager.projectIamAdmin"`)
		},
		"a custom role with setIamPolicy to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_project_iam_custom_role" "job_policy" {
  project     = var.project
  role_id     = "jobPolicy"
  title       = "job policy"
  permissions = ["resourcemanager.projects.setIamPolicy"]
}
` + projectGrantToJob("job_policy", "google_project_iam_custom_role.job_policy.name")
		},
		"serviceAccountTokenCreator at the project to the job account (impersonate the editor compute account)": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job_token_creator", `"roles/iam.serviceAccountTokenCreator"`)
		},
		"cloudbuild.builds.builder to the job account (holds storage.objects.create)": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job_builder", `"roles/cloudbuild.builds.builder"`)
		},
		"firebase.admin to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job_firebase", `"roles/firebase.admin"`)
		},
		"tokenCreator on the default compute account to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_service_account_iam_member" "job_compute" {
  service_account_id = "projects/${var.project}/serviceAccounts/123456789012-compute@developer.gserviceaccount.com"
  role               = "roles/iam.serviceAccountTokenCreator"
  member             = google_service_account.job.member
}
`
		},
		// The build account already holds serviceAccountUser on itself:
		// the same role on the default compute account would let it submit
		// a build that runs as that account (roles/editor).
		"actAs on the default compute account to the build account": func(f map[string]string) {
			f["modules/repo/build.tf"] = strings.Replace(f["modules/repo/build.tf"],
				"  service_account_id = google_service_account.build[0].name\n  role               = \"roles/iam.serviceAccountUser\"\n  member             = google_service_account.build[0].member",
				"  service_account_id = \"projects/${var.project}/serviceAccounts/123456789012-compute@developer.gserviceaccount.com\"\n  role               = \"roles/iam.serviceAccountUser\"\n  member             = google_service_account.build[0].member", 1)
		},
		"a folder-level grant to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_folder_iam_member" "job" {
  folder = "folders/123"
  role   = "roles/storage.admin"
  member = google_service_account.job.member
}
`
		},
		"an organization-level grant to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_organization_iam_member" "job" {
  org_id = "123"
  role   = "roles/viewer"
  member = google_service_account.job.member
}
`
		},
		"a project binding whose members are references": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_project_iam_binding" "job" {
  project = var.project
  role    = "roles/iam.serviceAccountTokenCreator"
  members = [google_service_account.job.member]
}
`
		},
		"a service account policy": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_service_account_iam_policy" "job" {
  service_account_id = google_service_account.job.name
  policy_data        = data.google_iam_policy.job.policy_data
}
`
		},
		"an allowlisted custom role widened with a storage write": func(f map[string]string) {
			f["modules/installation/iam.tf"] = strings.Replace(f["modules/installation/iam.tf"],
				`permissions = ["cloudbuild.builds.create", "cloudbuild.builds.get"]`,
				`permissions = ["cloudbuild.builds.create", "cloudbuild.builds.get", "storage.objects.create"]`, 1)
		},
		"an allowlisted role to another member": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_project_iam_member" "vertex_build" {
  project = var.project
  role    = "roles/aiplatform.user"
  member  = "serviceAccount:123456789012-compute@developer.gserviceaccount.com"
}
`
		},
		"an ACL on the runs bucket": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
resource "google_storage_bucket_access_control" "job" {
  bucket = var.runs_bucket
  role   = "WRITER"
  entity = "user-job@example.iam.gserviceaccount.com"
}
`
		},

		// Resources the parser could not read used to be skipped: each of
		// these was a storage write on the runs bucket that passed.
		"a hyphenated resource name": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job-storage", `"roles/storage.admin"`)
		},
		"two spaces after resource": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += strings.Replace(projectGrantToJob("job_storage", `"roles/storage.admin"`), `resource "`, `resource  "`, 1)
		},
		"unquoted labels": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += strings.Replace(projectGrantToJob("job_storage", `"roles/storage.admin"`),
				`resource "google_project_iam_member" "job_storage"`, `resource google_project_iam_member job_storage`, 1)
		},
		"an indented resource": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += strings.ReplaceAll(projectGrantToJob("job_storage", `"roles/storage.admin"`), "\n", "\n  ")
		},
		"a new file whose first line is the grant": func(f map[string]string) {
			f["modules/workflow/zz.tf"] = `resource "google_storage_bucket_iam_member" "job_root" {
  bucket = var.runs_bucket
  role   = "roles/storage.objectAdmin"
  member = google_service_account.job.member
}
`
		},
		"a grant in a root": func(f map[string]string) {
			f["roots/repo/main.tf"] += `
resource "google_storage_bucket_iam_member" "job_root" {
  bucket = var.runs_bucket
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:job@example.iam.gserviceaccount.com"
}
`
		},
		"a module from outside the modules": func(f map[string]string) {
			f["roots/repo/main.tf"] += `
module "grants" {
  source = "github.com/example/grants"
}
`
		},
		"a JSON-syntax Terraform file": func(f map[string]string) {
			f["modules/workflow/zz.tf.json"] = `{"resource": {"google_project_iam_member": {"job": {"role": "roles/storage.admin"}}}}`
		},
		// The parser's own cross-check: a resource keyword it did not read
		// as a top-level resource block (here, inside another block), and a
		// file it cannot lex at all.
		"a resource keyword the parser does not read as a block": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
terraform {
resource "google_project_iam_member" "job_nested" {
  role   = "roles/storage.admin"
  member = google_service_account.job.member
}
}
`
		},
		"a file the lexer cannot read": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += `
locals {
  open = "a string that does not end
}
` + projectGrantToJob("job_storage", `"roles/storage.admin"`)
		},
		// Task 1.5's fence is the only reason a storage write at the project
		// level is admitted: the mutations below are what that admission must
		// not survive, and since 0.10.0 the fence is one condition per service,
		// each the fence of the role its binding names.
		"the scoped deployer grant without its condition": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.Replace(f["modules/installation/deployer.tf"], `  condition {
    title      = local.deployer_condition_title
    expression = local.deployer_condition_storage
  }

`, "", 1)
		},
		"the scoped deployer grant under a fence widened to every bucket": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.ReplaceAll(f["modules/installation/deployer.tf"], "projects/_/buckets/fmgd-", "projects/_/buckets/")
		},
		"a fence clause that names no resource type": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.ReplaceAll(f["modules/installation/deployer.tf"],
				`(resource.type == \"storage.googleapis.com/Bucket\" && resource.name.startsWith(\"projects/_/buckets/fmgd-\"))`,
				`(resource.name.startsWith(\"projects/_/buckets/fmgd-\"))`)
		},
		// A binding whose condition is another service's: a real fence, and
		// the wrong one. The storage role would then be admitted wherever the
		// API key's fence admits, which is the whole reason the condition is
		// read against the role the binding grants and not on its own.
		"the scoped storage role bound under another service's fence": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.Replace(f["modules/installation/deployer.tf"],
				`    expression = local.deployer_condition_storage`,
				`    expression = local.deployer_condition_apikey`, 1)
		},
		// A fence with one of its clauses dropped: the remaining clause is a
		// clause of this role's own fence, so only a clause-for-clause
		// comparison sees it.
		"a clause dropped from a service's fence": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.Replace(f["modules/installation/deployer.tf"],
				`    "(resource.type == \"storage.googleapis.com/Bucket\" && resource.name.startsWith(\"projects/_/buckets/fmgd-\"))",
`, "", 1)
		},
		"a storage write added to the unconditioned deployer role": func(f map[string]string) {
			f["modules/installation/deployer.tf"] = strings.Replace(f["modules/installation/deployer.tf"],
				`    "storage.buckets.create",`, `    "storage.buckets.create",
    "storage.objects.create",`, 1)
		},
		// Task 3.0's rule, in the three spellings a grant of the label
		// permission could come in: a predefined role that carries it, and a
		// custom role holding each of the two permissions (setIamPolicy
		// matters on its own — it is how a holder grants itself the update).
		// Each is a project-level grant to the job account, the credential a
		// run's agent holds: the one that must never be able to put a project
		// into managed mode, or take it out. None of them touches the runs
		// bucket, which is the point — the label is not in the bucket, so
		// neither the bucket's conditions nor the deployer's prefix fence
		// bounds this permission.
		"roles/editor to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += projectGrantToJob("job_editor", `"roles/editor"`)
		},
		"a custom role holding resourcemanager.projects.update, to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += customRole("job_labeller", "jobLabeller", `"resourcemanager.projects.update"`) +
				projectGrantToJob("job_label", `google_project_iam_custom_role.job_labeller.name`)
		},
		"a custom role holding resourcemanager.projects.setIamPolicy, to the job account": func(f map[string]string) {
			f["modules/workflow/sa.tf"] += customRole("job_policy_labeller", "jobPolicyLabeller", `"resourcemanager.projects.setIamPolicy"`) +
				projectGrantToJob("job_policy_label", `google_project_iam_custom_role.job_policy_labeller.name`)
		},
		"a grant inside a comment-looking string": func(f map[string]string) {
			// A block comment opened inside a string does not hide what
			// follows the string.
			f["modules/workflow/sa.tf"] += `
locals {
  note = "/*"
}
` + projectGrantToJob("job_storage", `"roles/storage.admin"`) + `
locals {
  note2 = "*/"
}
`
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := moduleFiles(t)
			mutate(files)
			// The compute module's refusals are in every scan of the modules
			// (knownComputeRefusals), so a mutation is only caught when the
			// scan finds something BESIDE them: reading scan.findings here
			// would make every fixture below pass on the compute module's
			// findings alone, whatever the mutation did.
			if rest := otherThanComputeRefusals(t, scanModuleIAM(files).findings); len(rest) == 0 {
				t.Error("the scan found nothing in this mutation, so it reaches the creation fact")
			}
		})
	}
	// The project's catalog check job's account (D1148): its grant set is
	// pinned whole by runAccountGrants, which is the only thing that can be.
	// A tftest cannot enumerate a module's resources, so an extra grant
	// resource beside the reviewed rows is invisible to it; this is the
	// mechanical half that catches one — the mutation adds a project-level
	// role to that very account, and the finding has to name the grant and the
	// object this whole test exists for, not merely be some other refusal.
	t.Run("a further grant to the catalog check account", func(t *testing.T) {
		files := moduleFiles(t)
		files["modules/installation/catalogcheck.tf"] += `
resource "google_project_iam_member" "catalog_check_viewer" {
  count = var.catalog_check == null ? 0 : 1

  project = var.project
  role    = "roles/viewer"
  member  = google_service_account.catalog_check[0].member
}
`
		scan := scanModuleIAM(files)
		if !slices.ContainsFunc(scan.findings, func(f string) bool {
			return strings.Contains(f, "catalog_check_viewer") && strings.Contains(f, MarkerObject)
		}) {
			t.Errorf("a sixth grant to the catalog check account is not refused for what it reaches:\n%s", strings.Join(scan.findings, "\n"))
		}
	})
	// And the other direction: the set is exact, so dropping one of the
	// reviewed grants leaves an allowlist entry that no module grants any
	// more, which the scan reports rather than keeping the reviewed row as if
	// it were still there.
	t.Run("a reviewed catalog check grant that is gone", func(t *testing.T) {
		files := moduleFiles(t)
		path := "modules/installation/catalogcheck.tf"
		mutated := strings.Replace(files[path],
			`"catalog_check_build_submitter" {
  count = var.catalog_check == null ? 0 : 1

  project = var.project
  role    = "projects/${var.project}/roles/fugaroBuildSubmitter"`,
			`"catalog_check_build_submitter" {
  count = var.catalog_check == null ? 0 : 1

  project = var.project
  role    = "projects/${var.project}/roles/fugaroTagMover"`, 1)
		if mutated == files[path] {
			t.Fatal("the mutation changed nothing: this fixture is not reading the grant it means to drop")
		}
		files[path] = mutated
		if !slices.ContainsFunc(scanModuleIAM(files).findings, func(f string) bool {
			return strings.Contains(f, "which no module grants any more")
		}) {
			t.Error("dropping a reviewed grant leaves its allowlist row standing, so the row would admit the grant coming back unreviewed")
		}
	})
	// Task 3.0's rule fires by itself, and not only beside the allowlist.
	// Every mutation above is also a new grant to a non-people member, which
	// runAccountGrants refuses whatever it grants — so a mutation being
	// caught says nothing yet about the label rule. What says something is
	// the finding itself: each of these names the project's label, so the
	// scan refused it for the permission it carries and not only for being
	// new. That is the rule a future task needs when it adds an entry to the
	// allowlist without reading it.
	for name, role := range map[string]string{
		"roles/editor":                          `"roles/editor"`,
		"roles/owner":                           `"roles/owner"`,
		"roles/resourcemanager.projectIamAdmin": `"roles/resourcemanager.projectIamAdmin"`,
		"roles/iam.securityAdmin":               `"roles/iam.securityAdmin"`,
		"a custom role with projects.update":    `google_project_iam_custom_role.labeller.name`,
		"a custom role with projects.setIamPol": `google_project_iam_custom_role.policy_labeller.name`,
	} {
		t.Run("the label rule refuses "+name, func(t *testing.T) {
			files := moduleFiles(t)
			files["modules/workflow/sa.tf"] += labelRoleFor(role) + projectGrantToJob("job_label_rule", role)
			scan := scanModuleIAM(files)
			if scan.labelGrants == 0 {
				t.Errorf("the label rule counted no grant for %s: %v", role, scan.findings)
			}
			if !slices.ContainsFunc(scan.findings, func(f string) bool { return strings.Contains(f, ProjectLabelKey) }) {
				t.Errorf("%s: no finding names the %s label, so it was refused for another reason:\n%s", role, ProjectLabelKey, strings.Join(scan.findings, "\n"))
			}
		})
	}
	// The other half: the label rule reads the modules' own grants and finds
	// nothing there, which is only worth saying beside a count of what it
	// read (TestRunAccountsHaveNoWritePathToTheMarker asserts that count).
	if scan := scanModuleIAM(moduleFiles(t)); scan.labelGrants != 0 {
		t.Errorf("the modules as they are: %d grant(s) reach the %s label", scan.labelGrants, ProjectLabelKey)
	}

	// The modules as they are are the other half of the fixture: the scan
	// above must find nothing in them, or the mutations would be passing for
	// a reason that has nothing to do with them.
	// The compute module's grants are the one known exception: the scan
	// refuses them, on purpose for 0.8.5 (knownComputeRefusals), so they are
	// set aside by name and every other finding still fails this.
	if rest := otherThanComputeRefusals(t, scanModuleIAM(moduleFiles(t)).findings); len(rest) != 0 {
		t.Errorf("the modules as they are: %v", rest)
	}
}

// knownComputeRefusals are the compute module's grants (main's Cloud Batch
// backend, deploy/terraform/gcp/modules/compute/iam.tf and — Task 11's —
// reaper.tf) that this scan refuses: every one is a grant to a run, reaper,
// preload or scheduler-agent account (or to a Google service agent) that
// runAccountGrants does not list. For 0.8.5 the refusal stands (the owner's
// ruling of 2026-10-17/18 on the merge of main into next-0.8.5): nobody has
// reviewed these grants for a write path to fugaro/managed.json, so they are
// not allowlisted, and the managed cover keeps refusing the compute module.
// Reviewing them and moving them into runAccountGrants is a decision for a
// later release, and this list is what that decision deletes.
var knownComputeRefusals = []string{
	"run_agent_reporter", "run_log_writer", "run_registry_reader", "launcher_user",
	"reaper", "preload_builder", "preload_build_submitter", "preload_log_writer",
	"preload_scheduler_agent", "preload_cloud_build_agent", "preload_self_user", "preload_run_account_user",
	// The reaper's invocation (Task 11, reaper.tf): the job-scoped
	// roles/run.invoker held by the reaper account itself (the Scheduler job
	// starts the job with that account's OAuth token) and the actAs the
	// Scheduler's own agent needs to mint it. Both are refusals for
	// runAccountGrants's reason and not a judgement about them: the member is
	// an account, not a set of people, so nobody has reviewed it for a write
	// path to the creation fact. The operator actAs grant in the same file is
	// a for_each over people and is not refused.
	"reaper_runner", "reaper_scheduler_agent",
}

// computeRefusalFile is where every known compute refusal is found: the
// module's iam.tf, and the reaper's own file, which Task 11 added and which
// makes grants of its own (the job's invoker and the two actAs bindings the
// Scheduler token needs) — the same kind of grant, refused for the same
// reason, and so part of the same known limit.
var computeRefusalFiles = []string{
	"modules/compute/iam.tf: ",
	"modules/compute/reaper.tf: ",
}

// otherThanComputeRefusals returns the findings that are not one of the
// known compute refusals, and fails the test when the known refusals are not
// all there: a compute grant that stops being refused is a change to this
// known limit, made on purpose or not, and either way it must be looked at.
func otherThanComputeRefusals(t *testing.T, findings []string) []string {
	t.Helper()
	var rest []string
	seen := map[string]bool{}
	for _, f := range findings {
		name, ok := computeRefusalName(f)
		if !ok {
			rest = append(rest, f)
			continue
		}
		seen[name] = true
	}
	for _, name := range knownComputeRefusals {
		if !seen[name] {
			t.Errorf("the scan no longer refuses the compute module's %s grant: the known limit (knownComputeRefusals) changed, so review it", name)
		}
	}
	return rest
}

// computeRefusalName is the compute grant a finding refuses, when it is one
// of knownComputeRefusals, in one of the compute module's own files.
func computeRefusalName(f string) (string, bool) {
	rest, ok := "", false
	for _, file := range computeRefusalFiles {
		rest, ok = strings.CutPrefix(f, file)
		if ok {
			break
		}
	}
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, " ")
	return name, slices.Contains(knownComputeRefusals, name)
}

// TestTheScanRefusesTheComputeModulesGrantsAsAKnownLimit names the known
// limit of 0.8.5: the run-account grant scan refuses every grant the compute
// module (main's Cloud Batch backend) makes to an account that is not a set
// of people, and nothing else in the modules. The refusal is the expected
// answer, not a failure to fix by allowlisting: the grants have not been
// reviewed for a write path to the creation fact.
func TestTheScanRefusesTheComputeModulesGrantsAsAKnownLimit(t *testing.T) {
	findings := scanModuleIAM(moduleFiles(t)).findings
	refused := map[string]bool{}
	for _, f := range findings {
		if name, ok := computeRefusalName(f); ok {
			if !strings.Contains(f, "not on the allowlist") && !strings.Contains(f, "cannot resolve") {
				t.Errorf("the compute grant %s is refused for another reason than the allowlist: %s", name, f)
			}
			refused[name] = true
		} else if strings.HasPrefix(f, "modules/compute/") {
			t.Errorf("a compute finding outside the known limit: %s", f)
		}
	}
	for _, name := range knownComputeRefusals {
		if !refused[name] {
			t.Errorf("the compute module's %s grant is not refused: the known limit says it is", name)
		}
	}
}

// labelRoleFor is the custom role a grant of role needs before the grant can
// be said to reach the project label, or nothing when role names one of
// Google's own — which carries the permission in its title, not in the file.
func labelRoleFor(role string) string {
	switch role {
	case `google_project_iam_custom_role.labeller.name`:
		return customRole("labeller", "jobLabeller", `"resourcemanager.projects.update"`)
	case `google_project_iam_custom_role.policy_labeller.name`:
		return customRole("policy_labeller", "jobPolicyLabeller", `"resourcemanager.projects.setIamPolicy"`)
	}
	return ""
}

// customRole is a project-level custom role holding one permission.
func customRole(name, roleID, perm string) string {
	return `
resource "google_project_iam_custom_role" "` + name + `" {
  project     = var.project
  role_id     = "` + roleID + `"
  title       = "` + roleID + `"
  permissions = [` + perm + `]
}
`
}

// projectGrantToJob is a project-level grant of role to the job account,
// named name: the shape of most of the mutations above.
func projectGrantToJob(name, role string) string {
	return `
resource "google_project_iam_member" "` + name + `" {
  project = var.project
  role    = ` + role + `
  member  = google_service_account.job.member
}
`
}

// moduleFiles is every Terraform source under deploy/terraform: the modules
// and the roots that call them, path (relative to deploy/terraform/gcp) →
// content. A .tf.json file is read too, so the scan can refuse it: it is a
// syntax this test does not parse.
func moduleFiles(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..", "..", "deploy", "terraform", "gcp")
	files := map[string]string{}
	err := filepath.WalkDir(filepath.Join(root, ".."), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".terraform" {
				return filepath.SkipDir // a local terraform init's provider cache
			}
			return nil
		}
		if !strings.HasSuffix(path, ".tf") && !strings.HasSuffix(path, ".tf.json") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 10 {
		t.Fatalf("read %d module files, want the modules' own", len(files))
	}
	return files
}

// startsWithPrefixes is the object prefixes an IAM condition expression
// grants on bucket.
func startsWithPrefixes(expr, bucket string) []string {
	var out []string
	for _, m := range startsWithRE.FindAllStringSubmatch(expr, -1) {
		if m[1] != bucket {
			continue
		}
		out = append(out, m[2])
	}
	return out
}

// startsWithRE reads an object-path prefix condition: the bucket it names
// and what follows objects/ in it.
var startsWithRE = regexp.MustCompile(`startsWith\("projects/_/buckets/([^/]+)/objects/([^"]*)"\)`)

// iamScan is what a scan of the modules' IAM found: findings, empty being
// the property the test asserts, and the counts and names that keep the
// findings from being vacuous.
type iamScan struct {
	findings []string

	// writes is every grant of a write role on the runs bucket; saWrites the
	// ones to a run's own credential (a service account); narrowed the
	// grants whose condition this scan recognised as keeping the grant off
	// the bucket's root; projectGrants every project-level grant read;
	// customRoles every custom role read; conditions how often each accepted
	// condition variable was used.
	writes, saWrites, narrowed, projectGrants, customRoles int

	// fencedWrites is every project-level grant of a write role the scan
	// admitted under the deployer fence (binding (2)): one, today.
	fencedWrites int

	// runAccountGrants is how many of runAccountGrants the scan matched.
	runAccountGrants int

	// labelChecked is every grant to a member that is not a set of people
	// whose role this scan could resolve, and labelGrants the ones that give
	// that member a way to set or remove the project's own label (Task 3.0):
	// the first is what makes the second's zero an assertion rather than a
	// vacuous pass.
	labelChecked, labelGrants int

	conditions map[string]int
}

func (s *iamScan) failf(format string, a ...any) {
	s.findings = append(s.findings, fmt.Sprintf(format, a...))
}

// scanModuleIAM reads every Terraform source under deploy/terraform (path →
// content: the modules and the roots that call them) and reports what may
// give a run's credential a write path to the creation fact at the runs
// bucket's root.
//
// It reads the sources with a lexer of its own (strings, interpolations,
// heredocs and all three comment forms) rather than a pattern per block, and
// a block it cannot read is a finding, not a skip: so is a .tf.json file, a
// top-level block of a kind it does not know, a module whose source is not
// one of the modules here, and any difference between the resource and
// module keywords in a file and the blocks it handled.
//
// Two rules over what it reads. First, every grant to anyone who is not one
// of the people sets (the operators, launchers and admins, the variables a
// person is configured into) — a run's job or build account, any service
// account, any literal member — must be one of runAccountGrants below, the
// grants the modules make today pinned whole (resource type, role, the
// resource it is on, the member, its for_each, and a custom role's
// permissions): a role nobody has reviewed for a run account is a finding,
// whatever API it belongs to, because a role that is not a storage role can
// still reach the bucket (projectIamAdmin grants storage.admin; tokenCreator
// on the default compute account is roles/editor). This covers every
// _iam_member, _iam_binding and _iam_policy resource type, the folder's and
// the organization's included, and an ACL resource is refused outright.
// Second, the storage-specific checks the first rule does not replace: a
// write role on the runs bucket is accepted only when it is granted to a set
// of people (the operators' own access, the documented limit) or when the
// grant's condition is one this test recognises as keeping it off the
// bucket's root; and no member may hold a storage write role at the project
// level, which the bucket's policy does not bound (SECURITY.md:56).
func scanModuleIAM(files map[string]string) iamScan {
	s := iamScan{conditions: map[string]int{}}
	resources, locals := s.parseFiles(files)
	roles := s.customRolePermissions(resources)
	seen := map[string]bool{}
	for _, r := range resources {
		dir := path.Dir(r.path)
		switch {
		case r.typ == "google_project_iam_custom_role" || r.typ == "google_organization_iam_custom_role":
			s.customRoles++
		case iamGrantTypeRE.MatchString(r.typ):
			s.checkRunAccountGrant(r, roles, locals[dir], seen)
			s.checkLabelGrant(r, roles, locals[dir])
			switch strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(r.typ, "_member"), "_binding"), "_policy") {
			case "google_storage_bucket_iam":
				s.checkBucketGrant(r, roles, locals[dir])
			case "google_project_iam", "google_folder_iam", "google_organization_iam":
				s.checkProjectGrant(r, roles, locals[dir])
			}
		case accessTypeRE.MatchString(r.typ):
			s.failf("%s: %s is a %s, a grant this test does not read: a run's credential must have no write path to %s, so name what it grants in runAccountGrants's terms (an _iam_member) or extend this test",
				r.path, r.name, r.typ, MarkerObject)
		}
	}
	// The allowlist is the modules' grants, not a superset of them: an entry
	// nothing makes any more is dropped from it, so it cannot stand ready for
	// a grant to come back without a review.
	for _, k := range slices.Sorted(maps.Keys(runAccountGrants)) {
		if !seen[k] {
			s.failf("runAccountGrants has %q, which no module grants any more: drop it", k)
		}
	}
	s.runAccountGrants = len(seen)
	return s
}

// iamGrantTypeRE is every IAM grant resource type of the Google provider:
// the member, binding and policy forms of a project, folder, organization,
// bucket, service account, secret, repository, job, ...
var iamGrantTypeRE = regexp.MustCompile(`^google_[a-z0-9_]+_iam_(member|binding|policy)$`)

// accessTypeRE is any other resource type that may grant access: an IAM
// type of a form the scan does not read (an audit config, a type of the
// google_iam_ family) and the ACL resources, which a bucket without uniform
// access would honour.
var accessTypeRE = regexp.MustCompile(`_iam_|_iam$|^google_iam_|_acl$|_acl_|access_control`)

// runAccountGrants is every grant the modules make to a member that is not
// a set of people, pinned whole: resource type | role | the resource it is
// on | member | for_each | the custom role's permissions. These are the run
// accounts' roles (the job's, the build's), the history and scheduler
// accounts', and the operators' grants built from a for_each this test does
// not resolve to people. A new grant to any of them, a role changed, a
// target changed or a custom role widened is a key that is not here, which
// is a finding: add it only after reviewing that it gives none of them a
// way to write the runs bucket's root (directly, by granting itself a role,
// by acting as or minting tokens for another account, or by running a build
// as one).
var runAccountGrants = setOf(
	// The job account's (a run's own credential): the runs bucket under its
	// condition and its secrets one by one. Vertex AI is not here any more:
	// X8's release 2 plans no job's account roles/aiplatform.user in any
	// budget mode, the credentials service holding the permission instead.
	// Reviewed for C1.18 (the credentials service) and C2.3 (the App key's
	// grant moves): the set is still exactly the workflow's own secret_env
	// values, and on an installation that has opted in it is those values minus
	// the credentials the service holds — the two named model env vars
	// (ANTHROPIC_API_KEY, CLAUDE_CODE_OAUTH_TOKEN), every FUGARO_PROVIDER_KEY_*
	// and, by logical name, the installation's GitHub App private key — which
	// the job then reads from the service instead. Nothing else is dropped
	// (Bitbucket's token and a workflow's own secrets stay, D145/F7), the
	// account is the same, and the target is still the secret-level container:
	// with the opt-in off (credentials_service unset, the default) the set is
	// unchanged. Reviewed again for B3.8: the third clause drops the names Go
	// answered in var.workflow.vault_secret_names — the workflow secrets whose
	// values the run fetches from the service instead (the S3 flip, B3.4) — and
	// it is empty for every repository whose own root was not re-applied with
	// the switch on, so what it takes from this account is exactly what the row
	// below gives the service, on the same container. Reviewed again for IS9
	// (D3326 as amended by F17): the first clause reads local.service_serves —
	// the block AND the fact beside it — instead of the block alone, so the one
	// repository handed the ADDRESS without being served (a `vertex` one) keeps
	// every accessor here. That narrows this account's reach and never widens
	// it: the clause can only turn a drop off, and it does so exactly where the
	// row below grants the service nothing. Reviewed again for IS6 (D3324,
	// D3326): the two clauses carry two gates, because the flip is the
	// address's and not the service's — local.service_addressed drops the
	// workflow secrets the run fetches from the service even for the `vertex`
	// repository the clause before it keeps everything of. The set this account
	// holds shrinks by exactly the names var.workflow.vault_secret_names
	// carries, which is what the row below stops granting too.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=var.secrets[each.value] | google_service_account.job.member | for_each=local.job_secret_names [local.job_secret_names=toset([ for env, logical in var.workflow.secret_env : logical if !(local.service_serves && local.is_service_held[env]) && !(local.service_addressed && contains(local.vault_secret_names, logical)) ])] | perms=`,
	// Reviewed for D2074 (B3.3): the SAME account the row above is about, the
	// other way round — the credentials service's own account reads each
	// container the workflow's job still mounts, so that the value a run asks
	// the service for (B3.4) is one the service can read at all. The set is the
	// job's mounts and not the job's accessors: a mount whose logical name the
	// service holds (the App key, C2.2) or that is a proxied git credential
	// (G9) is dropped from local.job_mounts in the same plan, so the container
	// set is the job's declared mounts exactly
	// (TestServiceWorkflowSecretGrantsMatchTheJobsMounts holds the two sets
	// equal, in both directions).
	//
	// roles/secretmanager.secretAccessor carries no storage permission, no
	// permission to grant a role, no actAs and no token minting: it reads the
	// VALUE of a container that already exists. The containers are
	// var.secrets[each.value] — the repository's own workflow secrets, resolved
	// by the operator's own update into this root's tfvars — and none of them
	// is the runs bucket, which is a Cloud Storage bucket and not a Secret
	// Manager secret at all, so fugaro/managed.json is not something this
	// reaches. What it is, deliberately, is a REACH: the account that can
	// already read the bundle can now read the workflow secrets of every
	// repository whose root carries the switch, which is the decision (D2074,
	// with G19 fencing the service to each repository's own job account and
	// workflow at fetch time). The for_each is empty on an installation whose
	// outputs carry no account, and empty while the opt-in is off, so nothing
	// is granted where the service is not. Reviewed again for B3.8: the concat
	// adds local.vault_secret_names, the workflow secrets whose mounts the job
	// gave up and whose values the run fetches from the service instead, so the
	// set is the job's mounts plus exactly the containers this account has to go
	// on reading — the one flip that does not narrow it (D2074). The variable is
	// empty unless that repository's own root was re-applied with the switch on
	// and the class is fetched, so nothing is added where the flip is off.
	// Reviewed again for IS9 (D3326 as amended by F17): the set is empty for a
	// repository the service does not SERVE, which a `vertex` one never is —
	// local.service_serves reads the fact beside the block, so a vertex
	// repository's containers are granted to no one here even though its root
	// carries the block for its address. That narrows this account's reach.
	// Reviewed again for IS6 (D3324, D3326): the concat's second half is gone,
	// because the job no longer mounts the class the run fetches — the set is
	// the job's mounts, and D2074's rule (one accessor per container the job
	// mounts) leaves the service nothing to hold on a container the job gave
	// up. That narrows this account's reach: it reads exactly the containers
	// the job's own account can read, and no container of the fetched class on
	// any repository.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=var.secrets[each.value] | "serviceAccount:${var.credentials_service.account}" | for_each=local.service_secret_names [local.service_secret_names=local.service_serves && try(var.credentials_service.account, "") != "" ? toset(values(local.job_mounts)) : toset([])] | perms=`,
	// Reviewed for C1.18: the credentials service's own account, on the one
	// bundle container C1.18 creates, and on nothing else. secretAccessor on
	// a secret the installation creates is not a write path to the marker:
	// the bundle holds model credentials, and its container is the
	// installation's own (it is not the runs bucket and not a prefix the
	// deployer's fence admits).
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=google_secret_manager_secret.credentials_bundle[0].secret_id | google_service_account.credentials[0].member | for_each= | perms=`,
	// Reviewed for P5.3.5 (the voice hop's forwarding half, the voice design's
	// section 4.4 point 4): the hop's own account, on the ONE provider-key
	// container the installation module creates for it (secrets.tf's
	// google_secret_manager_secret.voice_provider_keys, the literal ID
	// gcp.VoiceProviderKeysSecret, count-gated on the same var.voice_service as
	// the account) and on nothing else. It is the row above in every respect —
	// roles/secretmanager.secretAccessor carries no storage permission, nothing
	// that grants itself a role, no actAs and no token minting; it reads the
	// VALUE of a container that already exists — and the target is neither the
	// runs bucket nor a prefix any fence of this tree admits: the container is
	// the installation's own, created empty by `fugaro update`, carrying the
	// keys an operator typed by hand and never a value Terraform, a repository
	// or a job wrote.
	//
	// What it deliberately IS, and what this row is the record of: the account
	// behind an endpoint anyone on the internet may call can read every
	// admitted provider's key (voice.tf's allUsers binding, SECURITY.md's voice
	// section). That reach is the design's — the device holds no provider
	// credential, the owner's ruling of 2026-10-19 — and what bounds it is the
	// container being this one, the process's own code (internal/voicesvc's
	// callLog, which logs no byte of any header or body) and the register of
	// what each provider's terms are. A second container, a wider role or a
	// second member on this one is the finding this allowlist is for.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=google_secret_manager_secret.voice_provider_keys[0].secret_id | google_service_account.voice[0].member | for_each= | perms=`,
	// Reviewed for 0.10.1: the credentials service's own account, on its own
	// custom role in the Firebase project the database lives in
	// (modules/installation/credentials.tf, D6's cross-project grant: the
	// account is the installation project's, the role is the database's
	// project's). The role's whole permission list is the database's two data
	// permissions — get and update, read and write of database *nodes* — with
	// no instance lifecycle (create/delete/disable/reenable/undelete): no
	// storage permission at all, nothing that grants itself a role or acts as
	// another account, and a target that is neither the runs bucket nor the
	// installation project. It is bound to that one account and to no other,
	// and the member is the ID this scan already knows from the bundle
	// container's grant above.
	`google_project_iam_member | "projects/${var.credentials_service.firebase_project}/roles/fugaroCredentialsDatabase" | project=var.credentials_service.firebase_project | google_service_account.credentials[0].member | for_each= | perms=firebasedatabase.instances.get,firebasedatabase.instances.update`,
	// Reviewed for CS11 (the chain-serving plan's cloud half, D3174): the
	// credentials service's own account, on its own one-permission role
	// aiplatform.endpoints.predict, in the INSTALLATION's project — where the
	// Vertex API is enabled, and not the Firebase project the row above lives
	// in. The chain-serving model call goes out as this service (never as a
	// job), so the account that already holds every model credential of the
	// installation gains one call: a :rawPredict on one of this project's
	// endpoints. It is not a custom role chosen loosely — roles/aiplatform.user
	// would carry the platform's reads, the model registry, the tuning jobs and
	// the pipelines, and this row is why they are not here. The permission
	// carries no storage noun, no IAM write, no actAs and no token minting, and
	// its target is the installation project rather than the runs bucket: no
	// Vertex call writes an object, so this reaches neither fugaro/managed.json
	// nor the owner's delete list. The role's whole list is pinned by
	// internal/infra/tf's RolePermissions and by deploy/terraform's
	// TestTheServiceVertexRoleIsItsOwn, and the gate (the service deployed AND
	// the API enabled) is what keeps it off every other installation.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroCredentialsVertex" | project=var.project | google_service_account.credentials[0].member | for_each= | perms=aiplatform.endpoints.predict`,
	// Reviewed for BR5 (docs/batch-run-identity, D3102 as amended, R16): the
	// credentials service's own account, on the compute module's two
	// one-permission read roles — the whole of what the Batch link reads, and
	// the reason the account is granted anything in that module at all. The
	// job role is batch.jobs.get ALONE (roles/batch.jobEditor, which the
	// launchers hold, also creates, cancels and deletes jobs), and it is
	// conditioned on the Fugaro job-name prefix, the same condition the
	// launchers' row carries: the link reads no job this backend did not
	// launch. The instance role is compute.instances.get ALONE — the
	// cross-check that the VM which presented the token is the one the claim
	// names — with no lifecycle permission, no list, no serial port and no
	// actAs. Neither role carries a storage noun, an IAM write or a token
	// mint, and both are granted at the installation project rather than on
	// the runs bucket: no link read writes an object, so neither reaches
	// fugaro/managed.json nor the owner's delete list. The module plans both
	// only where Batch is provisioned (count over var.skip_batch_grants), and
	// the R16 withdrawal drops both rows while the roles stay; their whole
	// permission lists are pinned by internal/infra/tf's RolePermissions and
	// by deploy/terraform's custom-role snapshot, and by
	// TestTheComputeRootsNewTypesAreCovered against the plan.
	`google_project_iam_member | "projects/${var.project}/roles/${var.names.link_job_role_id}" | project=var.project | local.credentials_account | for_each= | perms=batch.jobs.get`,
	`google_project_iam_member | "projects/${var.project}/roles/${var.names.link_instance_role_id}" | project=var.project | local.credentials_account | for_each= | perms=compute.instances.get`,
	// Reviewed for P5 (the public mobile service; D2782 as amended by F31, O1,
	// O8): the second Cloud Run service of the credentials image, running beside
	// the private one on the same switch, and the three rows that are the whole
	// of what it and its account reach. The account is created in the
	// installation's project (modules/installation/mobile_service.tf) and the
	// service runs as it; the database row is the SAME custom role on the SAME
	// whole-instance binding as the row above, written in credentials.tf beside
	// it; the signJwt is on the DEVICE-ONLY signer the Firebase root creates,
	// and it is written in THAT module's own iam.tf beside the account — not in
	// the installation root that creates the service, because `fugaro update`
	// applies the installation root before the Firebase stage and a row naming
	// an account of the later root would 404 the apply that first carried it.
	// The member is therefore the installation's own account as a tfvars string
	// (var.mobile_account) rather than a reference to a resource this module
	// creates; the signer holds no roles at all ("It is granted NO roles, in the
	// FP or anywhere"); and the invoker row is the tree's third
	// allUsers binding, the front door's and the hop's shape.
	//
	// Why none of the three is a write path to the marker, re-derived here
	// because this list is where that sentence has to hold. The database row is
	// the two data permissions of the instance and no instance lifecycle: what it
	// writes is Firebase database nodes, and fugaro/managed.json is an object at
	// the runs bucket's root, which Realtime Database IAM never reaches. The
	// signJwt row signs as an account that holds nothing — signing as the device
	// signer gives its holder an identity with no permissions — and the mobile
	// account cannot be signed as in turn: nobody is granted actAs,
	// serviceAccountTokenCreator or serviceAccountKeys.create on it (history.tf's
	// rule, restated in mobile_service.tf's header), so the public endpoint
	// reaches no account that could. roles/run.invoker carries no storage
	// permission, no permission to grant a role, no actAs and no token minting at
	// all; what the member reaches THROUGH it is a container, and the container's
	// account is the one the other two rows describe. Nothing here submits a
	// build, grants itself a role, or acts as a job, build or deployer account.
	//
	// What the rows deliberately ARE, and the record these are: the account
	// behind an endpoint anybody may call holds an instance-wide database role
	// and one signJwt, and iam.serviceAccounts.signJwt cannot be limited to a
	// claim set — what holds it to device tokens is the process's route
	// allowlist, not this grant (O8; SECURITY.md states the residual risk). The
	// owner weighed that cost and confirmed it, and a second member on either
	// row, a second grant to this account, or a wider role here is the finding
	// this list is for.
	`google_project_iam_member | "projects/${var.credentials_service.firebase_project}/roles/fugaroCredentialsDatabase" | project=var.credentials_service.firebase_project | google_service_account.mobile[0].member | for_each= | perms=firebasedatabase.instances.get,firebasedatabase.instances.update`,
	`google_service_account_iam_member | "projects/${var.project}/roles/fugaroTokenMinter" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-device-signer@${var.project}.iam.gserviceaccount.com" | "serviceAccount:${var.mobile_account}" | for_each= | perms=?`,
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_service.mobile[0].name | "allUsers" | for_each= | perms=`,
	// Reviewed for O16b (D2020 (a)) and, for the row after it, for P5.3.3:
	// the two readers' own accounts, on the get-only role the same module
	// declares for them both (modules/installation/state_read.tf), in the
	// Firebase project the database belongs to (D6) — where the orchestrator's
	// node lives (D1220) — which the module's state_read_firebase_project
	// local names, and which is where the role is declared. The front door's
	// binding is the ONE grant that lets the state group's two read tools
	// answer; the voice hop's is the ONE that lets the hop read the device
	// node and the project's voice policy before a phone's speech leaves it.
	//
	// Both are admitted for the same reason, and the role's whole permission
	// list is firebasedatabase.instances.get: no storage permission at all,
	// nothing that grants itself a role, nothing that acts as or mints for
	// another account, and a target that is neither the runs bucket nor the
	// installation's own project. The write is deliberately not in the list —
	// firebasedatabase.instances.update, the only one there is, because a node
	// write is an update: apply_patch is served by nothing (D2021) and the
	// state's writes stay with `fugaro orchestrator patch` and the person's own
	// credential (D1223, D1241) — so neither reader can reach the runs bucket's
	// root through this role.
	//
	// What this row does NOT claim is that either reader is confined to its own
	// nodes: RTDB IAM has no path-level scope, so the grant is a read of every
	// node of the instance, `creds/` and the mailbox included, and what narrows
	// each reader is its own code (internal/voicesvc's paths for the hop, which
	// voice.tf's header and SECURITY.md state). A binding of this role to a
	// THIRD account is the finding this allowlist is for.
	//
	// Three tests refuse a widening of the front door's half: this one,
	// internal/infra's TestFrontDoorHoldsNoDatabaseWrite, and the module's own
	// TestFrontDoorStateRoleHoldsNoDatabaseWrite.
	`google_project_iam_member | "projects/${local.state_read_firebase_project}/roles/fugaroStateRead" | project=local.state_read_firebase_project | google_service_account.mcp_server[0].member | for_each= | perms=firebasedatabase.instances.get`,
	`google_project_iam_member | "projects/${local.state_read_firebase_project}/roles/fugaroStateRead" | project=local.state_read_firebase_project | google_service_account.voice[0].member | for_each= | perms=firebasedatabase.instances.get`,
	// Reviewed for C1.18: each job's account may invoke the credentials
	// service. roles/run.invoker carries no storage permission at all — it is
	// the right to send a request to a Cloud Run service — and the target is
	// the service, not a job and not the runs bucket.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.name | google_service_account.job.member | for_each= | perms=`,
	// ... and the same grant in the project module's own terms (B5.2): a shared
	// project job's account invokes the credentials service its profile is
	// served by (modules/project/sa.tf), on the profile's own switch. It is the
	// row above in every respect — the right to send a request to that one
	// Cloud Run service, no storage permission, nothing that grants itself a
	// role and no actAs or token minting — to an account THIS module creates,
	// and its target is the service and not the runs bucket. The service's own
	// class check is what decides what the account is served (B5.1, G21).
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=local.credentials_grant.name | google_service_account.job.member | for_each= | perms=`,
	// Reviewed for CSR14 (the verifier account, D1068): the account's whole
	// reach, and it is these two rows. The first is the job's row above again —
	// the same role on the same service, to an account THIS module creates on
	// the service's own switch: roles/run.invoker carries no storage
	// permission, no permission to grant a role, no actAs and no token minting,
	// and it is the right to send a request to that one Cloud Run service.
	// Without it the front end refuses the verifier's ID token before the
	// container runs, which is the one caller class the verify route exists for.
	//
	// The second is the account's other half: the operators may mint an ID token
	// for it, which is what the owner's live check and the launcher's own mint
	// (CSR15) call the verify route with. It is the second site of
	// roles/iam.serviceAccountTokenCreator in the tree, beside D75's one-time
	// grant on the deployer (deployer.tf), and both guards that refused a second
	// site were widened to exactly these two on purpose
	// (deploy/terraform/terraform_test.go's
	// TestServiceAccountTokenCreatorIsTheDeployersImpersonationGrant, and
	// internal/infra/tf's deployerTokenCreator, which without the widening
	// refuses the plan that creates the account). It is pinned whole here for
	// the reason the read mint's row below is: the for_each is a conditional
	// over var.operators, a set of people this test does not resolve.
	//
	// Neither row is a write path to the runs bucket's root for anybody. The
	// account has no other grant anywhere in the tree (verifier.tf: no secret,
	// no bucket, no project role, no job), so calling the service as it, or
	// minting its token, reaches the credentials service and nothing else — and
	// the operators already hold the runs bucket's own grants, the rows above,
	// so the impersonation adds nothing to what they can reach.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | google_service_account.fugaro_verifier[0].member | for_each= | perms=`,
	// Reviewed for B5 (the project's build identity, D2301): the job's row once
	// more — the same role on the same service, to the account THIS module
	// creates beside it (modules/installation/build_identity.tf), which is the
	// one identity a shared repository's catalog build runs as. roles/run.invoker
	// carries no storage permission, no permission to grant a role, no actAs and
	// no token minting; the target is that one Cloud Run service.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | google_service_account.build_identity[0].member | for_each= | perms=`,
	// Reviewed for B4.4: a repository's build account invokes the service too,
	// on the same switch the job rows above read (modules/repo/build.tf, which
	// reads var.installation.credentials_service where the workflow module
	// reads its own var.credentials_service). It is the same row once more —
	// the same role on the same service, to an account the repository's root
	// creates — and roles/run.invoker carries no storage permission, no
	// permission to grant a role, no actAs and no token minting; the target is
	// that one Cloud Run service, not a job and not the runs bucket. Inert
	// until B4.5 points the build's clone and its secret fetch at the service:
	// today the build reads its credential exactly as it did before, and this
	// row is the grant that makes the move possible.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.installation.credentials_service.name | google_service_account.build[0].member | for_each= | perms=`,
	// Reviewed for J2a (the one service account every profile job runs as,
	// design docs/job-model/spec.md item 5): the job's row once more — the same
	// role, on the same service, to the account the installation ROOT creates
	// (roots/installation/main.tf, this tree's one grant outside a module,
	// gated on the credentials service as the module's rows are).
	// roles/run.invoker carries no storage permission at all — it is the right
	// to send a request to one Cloud Run service — and the target is the
	// service and not the runs bucket, the project or a job. The member is the
	// derived address of the fixed ID internal/identitywire spells for both
	// sides (ProfileJobAccount), and it is the account's WHOLE reach: no
	// secret grant, no bucket grant and no project role anywhere in the tree,
	// which deploy/terraform's TestSharedAccountHasNoGrants pins in the other
	// direction.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | "serviceAccount:fugaro-profile-job@${var.project}.iam.gserviceaccount.com" | for_each= | perms=`,
	// Reviewed for B6: the identity's other reach, and the whole of it — the
	// writer and the installation's tag mover on the ONE shared registry every
	// catalog image is pushed into, which are the two roles the per-repository
	// build account held there before this task (modules/repo/registry.tf's
	// build_shared and build_shared_tag_mover, whose rows above read the same
	// way), and the READER on the two registries every build pulls its own
	// steps from, fugaro-base and the ghcr remote (modules/repo/build.tf's
	// build_base and build_ghcr, whose rows above read the same way): a Cloud
	// Build step pulls its image as the build's service account, so without
	// the reader the credential step's own base image would not start the
	// container it runs as, and the derived build's step image and its FROM
	// would not come through the proxy. No one of the three roles carries a
	// storage permission, nothing that grants a role, acts as or mints for
	// another account; the tag mover's whole permission list is
	// artifactregistry.tags.delete (pinned by perms); and every target is one
	// registry repository — never the project and never the runs bucket, so
	// none is a write path to the marker. What the identity deliberately does
	// NOT hold is the reader on the SHARED registry (its write already reads
	// what it pushes) or any role on a repository's own registry. Their five
	// rows are the top half of its reach here; the rows below are the rest.
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.writer" | repository=google_artifact_registry_repository.shared.repository_id | google_service_account.build_identity[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | "projects/${var.project}/roles/fugaroTagMover" | repository=google_artifact_registry_repository.shared.repository_id | google_service_account.build_identity[0].member | for_each= | perms=artifactregistry.tags.delete`,
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=google_artifact_registry_repository.base.repository_id | google_service_account.build_identity[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=google_artifact_registry_repository.ghcr.repository_id | google_service_account.build_identity[0].member | for_each= | perms=`,
	// Reviewed for B6's review (a catalog build's own steps): the identity's
	// reach inside the runs bucket, which is what a build that ran as the
	// per-repository build account had there and lost when the build moved
	// onto this one account — the definition its pin step describes and the
	// record its record step writes back. Without them every catalog build,
	// the operator's and the nightly check's alike, fails on the first of the
	// two it reaches. The third thing that account held, the provider
	// credential its clone step resolved through Cloud Build's
	// AvailableSecrets, is gone from this identity entirely (IS8, D3330): a
	// catalog build asks the credentials service for it, so there is no
	// secretAccessor row below and no secret for the identity to reach.
	//
	// Neither of the two is a write path to the marker. The definitions read is
	// objectViewer, and its condition is the input's own byte for byte —
	// builds/catalog/ of the runs bucket and nothing else (gcp.CatalogReadCondition),
	// which does not contain fugaro/managed.json; objectViewer grants no write
	// at all, so nothing here can rewrite ANY object, the marker's included. The records write is objectUser, which is a write role on the
	// runs bucket, so what keeps it off the marker is the condition: ONE
	// repository's builds/<slug>/catalog/ per grant (gcp.CatalogRecordsCondition,
	// the condition the catalog check job's own row above carries), never the
	// bucket's root and never a project-wide builds/ prefix, and the set of
	// slugs is the catalog check's own input rather than a second list. Neither
	// role carries a permission to grant a role, to act as another account or
	// to mint a token, and the runs bucket is not a storage write of the
	// managed configuration's own object path.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.build_identity[0].member | for_each= | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=google_storage_bucket.runs.name | google_service_account.build_identity[0].member | for_each=local.credentials_service_on && var.catalog_check != null ? { for r in var.catalog_check.repositories : r.slug => r } : {} [local.credentials_service_on=var.credentials_service != null] | perms=`,
	// Reviewed for B6's other half: the project's catalog check job may act as
	// that identity, which is what makes every build it submits run as the
	// project's one build account rather than a repository's. actAs on ONE
	// account is not actAs on the project and not a role on anything: it lets
	// the job mint that account's token and submit a build that names it, so
	// what the check reaches through it is exactly that account's rows above —
	// and it reaches them already, holding cloudbuild.builds.create. The target is
	// the literal path of the identity this module creates (a computed
	// service_account_id is a grant internal/infra/tf's cover cannot read), and
	// the member is the module's own catalog check account.
	//
	// The repository root's half of the same actAs (on that repository's own
	// build account) is still in the module tree above and leaves with the root
	// when M2 retires it; this row is the one that survives, which is why B6
	// moved it into the installation module.
	`google_service_account_iam_member | "roles/iam.serviceAccountUser" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-build-identity@${var.project}.iam.gserviceaccount.com" | google_service_account.catalog_check[0].member | for_each= | perms=`,
	// The identity's own OpenID token minting, on itself and held by itself:
	// Cloud Build serves a build its ID token from the metadata server only to
	// the user-specified account that holds iam.serviceAccounts.getOpenIdToken
	// (without it the endpoint answers 404), and the catalog build's credential
	// step presents that token to the credentials service. The role is on the
	// identity's own account and on no other; it reaches no run's record.
	`google_service_account_iam_member | "roles/iam.serviceAccountOpenIdTokenCreator" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-build-identity@${var.project}.iam.gserviceaccount.com" | google_service_account.build_identity[0].member | for_each= | perms=`,
	// Reviewed for B6's third review, and these are the identity's last two:
	// the operators' actAs on it, which is what makes a MANUAL catalog build
	// possible — `fugaro image build <entry>` submits as the identity
	// (internal/cli/image_build_catalog.go names BuildIdentityEmail), and Cloud
	// Build refuses a caller holding no iam.serviceAccounts.actAs on the
	// account the build runs as, so without this row every operator's build
	// fails with PERMISSION_DENIED at CreateBuild. It is the repository root's
	// own operator_build one account over, and the same kind of grant as the
	// check's row above: actAs on ONE account, whose reach it therefore adds
	// nothing to — it lets a listed operator mint that account's token and
	// submit a build naming it, and an operator already holds the runs bucket's
	// own grants.
	//
	// The second is the one project-level role the identity holds, and the
	// reason it has to: Cloud Build writes a build's step logs as the account
	// the build runs as, and a catalog build submits with
	// Logging: CLOUD_LOGGING_ONLY (internal/backend/gcp/catalog.go), so an
	// account without logging.logWriter either has the build refused or loses
	// every step log — the log an operator reads when a nightly rebuild fails.
	// It is the project level because Cloud Logging offers the write no
	// narrower, it is the role the per-repository build account this identity
	// replaces held at the same level (modules/repo/build.tf's `build` row,
	// whose own key is further down this list), and what it grants is
	// appending log entries: no storage permission, nothing that grants a
	// role, no actAs, no token minting and no read of any log — so it is not a
	// write path to the marker.
	`google_service_account_iam_member | "roles/iam.serviceAccountUser" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-build-identity@${var.project}.iam.gserviceaccount.com" | each.value | for_each=local.credentials_service_on ? toset(var.operators) : toset([]) [local.credentials_service_on=var.credentials_service != null] | perms=`,
	`google_project_iam_member | "roles/logging.logWriter" | project=var.project | google_service_account.build_identity[0].member | for_each= | perms=`,
	`google_service_account_iam_member | "roles/iam.serviceAccountTokenCreator" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-verifier@${var.project}.iam.gserviceaccount.com" | each.value | for_each=local.credentials_service_on ? toset(var.operators) : toset([]) [local.credentials_service_on=var.credentials_service != null] | perms=`,
	// Reviewed for the resident orchestrator (#3650): the operators' token
	// creation on the orchestrator daemon's account, the verifier row's shape
	// and the same members (the conditional keeps the for_each out of what
	// this test resolves, so it is pinned whole). The member is var.operators
	// and nobody else, people who already write the marker themselves, and no
	// run, history or scheduler account is added to it. What it lets an
	// operator do is act as the daemon's account, whose own runs-bucket grant
	// (orchestrator_runs_launcher) is this scan's to judge on its own row, not
	// this row's.
	`google_service_account_iam_member | "roles/iam.serviceAccountTokenCreator" | service_account_id="projects/${var.project}/serviceAccounts/fugaro-orch@${var.project}.iam.gserviceaccount.com" | each.value | for_each=local.orchestrator_on ? toset(var.operators) : toset([]) [local.orchestrator_on=var.orchestrator != null] | perms=`,
	// Reviewed for M4 (the coordinator's front door): D920 makes the front
	// door public, and this is therefore the one grant in the tree whose
	// member is not an identity at all — everyone on the network, including
	// callers with no Google account and no relation to the project.
	//
	// What it grants is roles/run.invoker, which carries no storage
	// permission, no permission to grant a role, no actAs and no token
	// minting: it is the right to send a request to one Cloud Run service.
	// The target is the front door's own service and not the runs bucket,
	// the installation project, the credentials service or a job, so the
	// holder reaches none of the resources this test is about.
	//
	// What the member reaches THROUGH it is a container and not a
	// permission, and the account that container runs as is the front door's
	// OWN (M4's "its own service account", entry below): it is deliberately
	// not the coordinator's, whose account holds the App key, a Bitbucket
	// read at the credentials service and the FP's database admin, none of
	// which may sit behind a public endpoint. That account's whole grant list
	// is the two rows below, the runs bucket's read and its own store's
	// objectAdmin — no secret, no project role and no database role — so the
	// container behind the port reaches those two buckets and nothing else. The
	// process itself holds no model credential and no forge credential, which is
	// asserted at both layers (modules/installation/coordinator_service_test.go and
	// ee/coordinator/service.go's own refusal), and every path behind the
	// port is refused without a bearer token this service mints (spec.md §8).
	// The endpoint exists only on an installation whose owner asked for it
	// (D934), and the plan that creates it is refused by init's cover
	// (internal/infra/tf), so the owner confirms this binding in so many
	// words.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_service.coordinator_front_door[0].name | "allUsers" | for_each= | perms=`,
	// Reviewed for P5.3.3: the voice hop is the SECOND memberless binding in
	// the tree, and the reason is the front door's own written the other way
	// round. The front door mints a bearer token and every path behind the
	// port is refused without one (spec.md §8); the hop's caller is a phone,
	// whose only identity is a Firebase Auth ID token minted for the
	// installation's Firebase project — it has no Google account and no
	// relation to this project, so there is no `user:` and no
	// `serviceAccount:` a binding could name, and Cloud Run's own IAM check
	// cannot read the token the device presents. The gate is therefore the
	// process: internal/voicesvc verifies the ID token as a device and refuses
	// anything that is not one, then checks the device node this same database
	// read reaches.
	//
	// What the member reaches is roles/run.invoker on the hop's own service:
	// no storage permission, no permission to grant a role, no actAs and no
	// token minting. The container behind the port runs as the hop's OWN
	// account, whose whole reach in this tree is the one row above (the
	// instance-wide database read) — not the coordinator's, whose account
	// holds the App key, a Bitbucket read and the FP's database admin, none of
	// which may sit behind a public endpoint. The process holds the provider
	// key (the forwarding half, P5.3.5) and no model or forge credential
	// beyond it. The service exists only on an installation whose owner asked
	// for it (var.voice_service), and the plan that creates it is one init's
	// cover does not classify: `allUsers` is a member no kind of its grant
	// table carries, exactly as the front door's own binding is not, so the
	// update that carries this binding shows the finding and applies it —
	// while deploy/terraform's TestAllUsersIsRefusedOnEveryOtherResource is
	// what refuses it anywhere else, and this allowlist is what refuses a
	// public member on a resource it does not name.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_service.voice[0].name | "allUsers" | for_each= | perms=`,
	// Reviewed for M4: the front door's own account's whole reach, and it is
	// two grants. objectViewer on the runs bucket is what a run's recorded
	// artefacts — its logs and its diff (D932) — are read with; it carries no
	// create, delete or update, and the bucket's root is something no read
	// changes. The member is the account the service above runs as, created
	// with the front door's own opt-in (D934) and not the coordinator's: the
	// sweep's account reaches the App key, the credentials service and the FP
	// database, and this one reaches none of them. The second grant is D935's
	// store (the row below), which this installation owns and no run's
	// credential can reach — it is not the runs bucket, so nothing here bounds
	// it, and the store holds no object at the bucket's root at all. Apart
	// from those two the account has no grant anywhere in this tree — no
	// secret, no project role, no database role — so the public endpoint's
	// identity is bounded by these rows.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.mcp_server[0].member | for_each= | perms=`,
	// Reviewed for M4's store half (D935): the front door's own account is the
	// store's single member, and objectAdmin on that bucket is what it writes
	// its token records, its client registrations and its audit with. The
	// bucket is `fugaro-mcpauth-<gcp-project>`, created by this installation
	// and never adopted, and it is not the runs bucket: the store holds no
	// `fugaro/` root, the marker and the delete list are not in it, and the
	// grant is conditioned by nothing because the bucket is its own fence —
	// its whole content is the one account's. `otherBucketSources` names it so
	// that this scan reads the grant as one on another bucket rather than as
	// one it cannot identify.
	`google_storage_bucket_iam_member | "roles/storage.objectAdmin" | bucket=google_storage_bucket.mcpauth_store[0].name | google_service_account.mcp_server[0].member | for_each= | perms=`,
	// Reviewed for RS3 (D3601, D3613): the credentials service's own account,
	// objectAdmin on the runs bucket — the reach the storage token route cuts
	// a run's token down from, because a Credential Access Boundary token is a
	// subset of its subject's and an account that could not reach the bucket
	// would mint a token that reaches nothing. It is a write role, so what
	// keeps it off fugaro/managed.json and the delete list is the CONDITION,
	// which the module sets and this scan reads: the bucket's four run roots
	// (runs/, locks/, tokens/, cache2/) and no repository, the per-repository
	// cut being the boundary token's own (internal/credsvc's
	// storageBoundaryRule, pinned by TestStorageTokenBoundary). The account is
	// the one identity the installation hands the bucket, and it is not a run
	// account: no job, build or launcher holds this row.
	`google_storage_bucket_iam_member | "roles/storage.objectAdmin" | bucket=google_storage_bucket.runs.name | google_service_account.credentials[0].member | for_each= | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=var.runs_bucket | google_service_account.job.member | for_each= | perms=`,
	// The same account's read-only grant on the budget token objects, in the
	// workflow module (tokens/<slug>/, one repository) and in the project
	// module (the whole of tokens/, a shared job; phase 3, modules/project/
	// sa.tf). objectViewer carries no create, no delete and no update, so
	// neither can write, replace or remove a token object — and what the
	// shared job reads is sealed ciphertext (budget-token-channel.md §7.2).
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=var.runs_bucket | google_service_account.job.member | for_each= | perms=`,
	// A project job account's (phase 3, modules/project/sa.tf): the same
	// shape, its secrets keyed by the profile's mounts — less the model
	// credentials a profile the credentials service serves gives up, which is
	// the comprehension local.job_secret_names holds since B5.7's flip (the
	// class list and the two clauses that read it are pinned by
	// deploy/terraform's TestSharedJobServedClassesMatchTheModule) — and its
	// bucket grant is the workflow job's key above, under the widened
	// condition.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=var.secrets[each.value] | google_service_account.job.member | for_each=local.job_secret_names [local.job_secret_names=toset([ for env, logical in var.job.secret_env : logical if !local.is_shared_job_served_model[env] ])] | perms=`,

	// The build account's (a build's credential): its secrets, its own
	// registry, the shared ones read-only, builds/ under its condition, actAs
	// on itself alone, and log writing and build submission on the project
	// (the residual: a build that names no account may run as the default
	// one, Check 68).
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=var.installation.base_registry | google_service_account.build[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=var.installation.ghcr_registry | google_service_account.build[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.writer" | repository=google_artifact_registry_repository.images[0].repository_id | google_service_account.build[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | var.installation.role_ids.tag_mover | repository=google_artifact_registry_repository.images[0].repository_id | google_service_account.build[0].member | for_each= | perms=artifactregistry.tags.delete`,
	// Reviewed for C8b-tf (the installation's shared image registry, design
	// docs/forge-authorship-images/shared-images.md §2.6, §11): the build
	// account writes the one repository every repository's shared images live
	// in, and each job account reads it. Neither role carries a storage
	// permission, neither can grant a role or act as or mint tokens for
	// another account, and the target is that registry repository, never the
	// project and never the runs bucket. The writer is this repository's own
	// build account — the same account and the same role as on the
	// repository's own registry above, on the shared one beside it — and the
	// readers are this repository's job accounts, the set the workflow module
	// resolves, spelled as members here so the key pins them.
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.writer" | repository=var.installation.shared_registry | google_service_account.build[0].member | for_each= | perms=`,
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=var.installation.shared_registry | each.value | for_each={ for name, w in module.workflow : name => "serviceAccount:${w.service_account}" } | perms=`,
	// Reviewed for PIC4b: the build account's tag mover on that same shared
	// registry, beside the writer above — moving an existing tag is
	// gcloud artifacts docker tags add, which deletes the old tag first, and
	// writer lacks artifactregistry.tags.delete, so a shared image's promote
	// and a catalog build's promote and content tag need it. The role is the
	// installation's own fugaroTagMover, whose whole permission list is
	// artifactregistry.tags.delete: no version or package delete, no storage
	// permission, and nothing that grants a role, acts as or mints tokens for
	// another account. The target is that registry repository — never the
	// runs bucket, whose root this test exists for, and never the project —
	// and it is the same account, role and target shape as the row on the
	// repository's own registry above.
	`google_artifact_registry_repository_iam_member | var.installation.role_ids.tag_mover | repository=var.installation.shared_registry | google_service_account.build[0].member | for_each= | perms=artifactregistry.tags.delete`,
	`google_project_iam_member | "roles/logging.logWriter" | project=var.project | google_service_account.build[0].member | for_each=var.repo.derived_image ? { log_writer = "roles/logging.logWriter" build_submitter = var.installation.role_ids.build_submitter } : {} | perms=`,
	`google_project_iam_member | var.installation.role_ids.build_submitter | project=var.project | google_service_account.build[0].member | for_each=var.repo.derived_image ? { log_writer = "roles/logging.logWriter" build_submitter = var.installation.role_ids.build_submitter } : {} | perms=cloudbuild.builds.create,cloudbuild.builds.get`,
	// Since B4.9 (the S4 flip) the list goes whole for a repository whose build
	// carries the credentials service's address: the build's credential and its
	// workflow secrets come from the service, so the request names no secret and
	// this accessor list is empty. A repository with no block keeps every
	// accessor — var.installation.credentials_service is null for it, which is
	// what the gate reads (G9). Reviewed again for IS6's widening (D3326 as
	// amended by F17): the gate reads the block alone, so a `vertex` repository —
	// the one handed the address without being served — gives up every accessor
	// too, because the container its request would otherwise name is the
	// installation's fugaro_p_<name> copy, which this release stopped deriving
	// (D3324) and the next update retires. That widens this account's reach on
	// the address and narrows its accessors to nothing.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=local.secrets[each.value] | google_service_account.build[0].member | for_each=toset(var.repo.derived_image && !local.build_mounts_served ? var.repo.build_secrets : []) [local.build_mounts_served=var.installation.credentials_service != null && contains(local.build_served_secret_classes, "build")] | perms=`,
	`google_service_account_iam_member | "roles/iam.serviceAccountUser" | service_account_id=google_service_account.build[0].name | google_service_account.build[0].member | for_each= | perms=`,
	// The operators' own grants on the build account and its registry, which
	// IM3/R4 gated on var.repo.derived_image: the same role, the same member
	// set and the same targets as before — operators submit this repository's
	// builds, so they act as its account and pull its images — but the
	// conditional for_each is no longer a people set this scan resolves, so the
	// two are pinned whole here rather than exempted. Neither role writes the
	// runs bucket's root: the reader reaches this repository's images alone,
	// and the actAs reaches this repository's own build account (the operator
	// already holds it by design, SECURITY.md). A repository the catalog covers
	// plans neither.
	`google_artifact_registry_repository_iam_member | "roles/artifactregistry.reader" | repository=google_artifact_registry_repository.images[0].repository_id | each.value | for_each=var.repo.derived_image ? toset(var.installation.operators) : toset([]) | perms=`,
	`google_service_account_iam_member | "roles/iam.serviceAccountUser" | service_account_id=google_service_account.build[0].name | each.value | for_each=var.repo.derived_image ? toset(var.installation.operators) : toset([]) | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=var.installation.runs_bucket | google_service_account.build[0].member | for_each= | perms=`,
	// Reviewed for PIC4, the project image catalog: the same account's
	// read-only grant on the catalog's copied definitions, builds/catalog/
	// of the runs bucket (gcp.CatalogReadCondition), which the repository
	// module computes from the bucket's own name because the copies belong
	// to no repository. objectViewer carries no create, no delete and no
	// update, so a build reads the definition the operator copied and cannot
	// write one — which is the property that keeps one repository's build
	// from choosing the definition every other repository's jobs run — and
	// the condition names a prefix under objects/, never the bucket's root.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=var.installation.runs_bucket | google_service_account.build[0].member | for_each= | perms=`,

	// The project's catalog check job and its own account (D1148, task (ii);
	// PIC4). Reviewed whole, because it is the one account in the installation
	// that decides a build for EVERY repository and then submits it as that
	// repository's own build account: the thing to read is that the account
	// itself reaches no repository's rights and nothing at the bucket's root.
	//
	// The one project-level member it holds is the installation's existing
	// fugaroBuildSubmitter, whose whole list is cloudbuild.builds.create and
	// cloudbuild.builds.get (pinned by the perms column) — submitting a build
	// and reading its status, the two operations each repository's build
	// account holds it for. Cloud Build offers no narrower scope than the
	// project for either. It grants no role, acts as no account, mints no
	// token and touches no bucket, so it is not a write path to the marker.
	// No roles/logging.logWriter beside it: the installation's coordinator and
	// history jobs hold none, and the log lines the alert policies match are
	// Cloud Run's own.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroBuildSubmitter" | project=var.project | google_service_account.catalog_check[0].member | for_each= | perms=cloudbuild.builds.create,cloudbuild.builds.get`,
	// The catalog's copied definitions, builds/catalog/ (gcp.CatalogReadCondition),
	// read-only: the same project-wide copy the build accounts read, under the
	// same reasoning as the entry above it. A job that could rewrite a
	// definition could make every repository run an image of its choosing.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.catalog_check[0].member | for_each= | perms=`,
	// One repository's build records and check state, builds/<slug>/catalog/
	// (gcp.CatalogRecordsCondition, whose prefix is asserted at the top of this
	// test): objectUser because the check writes its own check.json beside the
	// record a build wrote, and nothing else — not builds/<slug>/<workflow>/,
	// which is the repository's daily check's, and never the bucket's root,
	// which the condition's prefix keeps it off. The grant is per repository,
	// so the job reaches one repository's records per member and its own
	// account reaches no other repository's.
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=google_storage_bucket.runs.name | google_service_account.catalog_check[0].member | for_each=var.catalog_check == null ? {} : { for r in var.catalog_check.repositories : r.slug => r } | perms=`,
	// Scheduler's call to run the job, on that job alone: roles/run.invoker,
	// the same grant and the same reason as the repository check job's. The
	// member is the installation's scheduler account, not the catalog check
	// account: the job cannot invoke itself, and this is the one row in this
	// block that is not the new account's.
	`google_cloud_run_v2_job_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_job.catalog_check[0].name | google_service_account.scheduler.member | for_each= | perms=`,
	// The job's database reach (D1554): the installation's own role
	// fugaroCatalogLease, created in the FIREBASE project and bound to this
	// account there, whose whole permission list is the instance's two DATA
	// permissions (pinned by perms, and by
	// TestCatalogCheckLeaseRoleIsTheTwoDataPermissions beside tf.RolePermissions
	// and tf.CatalogLeaseRole). It exists because each build the job submits
	// reserves its estimated cost before Cloud Build is asked for it, and that
	// reservation is a lease under buildleases/<slug>/<id> — a family the
	// installation's rules deny whole to every client token, so the writer can
	// only be an IAM identity with these two permissions on the database.
	//
	// What it is not: no instance LIFECYCLE (create, delete, disable, reenable,
	// undelete) and no list, so a scheduled job nobody is watching cannot
	// delete the database or the leases that hold every other build's cost,
	// and no read or write of the runs bucket, the marker's root included.
	// Realtime Database IAM has no path-level scope, so these two permissions
	// reach the whole instance — which is exactly what the two other accounts
	// with a database reach already hold (the coordinator's and the history
	// job's roles/firebasedatabase.admin), and strictly less than they do. It
	// is a second role and not a second binding of the credentials service's
	// so that neither account's reach can grow by the other's needs.
	`google_project_iam_member | "projects/${var.catalog_check.firebase_project}/roles/fugaroCatalogLease" | project=var.catalog_check.firebase_project | google_service_account.catalog_check[0].member | for_each= | perms=firebasedatabase.instances.get,firebasedatabase.instances.update`,
	// And the repository root's half: roles/iam.serviceAccountUser on this
	// repository's BUILD account, which is what makes a build of this
	// repository's catalog entry run as this repository (D1148's whole point —
	// the same build account, the same BuildKit secret path, the same smoke and
	// the same record as `fugaro image build`). actAs on the build account is
	// not actAs on the project, and it is not actAs on anything else: the
	// module writes no second member on the build account, no secret for this
	// account, and no role on this repository's bucket prefix (asserted in
	// roots/repo/tests/catalog_check.tftest.hcl). It is granted in the
	// repository root because that is where the build account lives, gated on
	// the installation having a job at all (the count), the way check.tf's
	// deploy_job is.
	`google_service_account_iam_member | "roles/iam.serviceAccountUser" | service_account_id=google_service_account.build[0].name | "serviceAccount:${var.installation.catalog_check_service_account}" | for_each= | perms=`,

	// The reports job and its own account (slice P, rulings E1 and E4): the
	// project's one reports job, which reads every repository's run records and
	// writes the stored reports. Reviewed whole for the reason the catalog
	// check's block above is — a tftest cannot enumerate a module's resources —
	// and it is two bucket rows and one invoker, the account's whole reach in
	// the tree.
	//
	// The write is objectUser on runs/ under gcp.ReportsWriteCondition, whose
	// prefix is asserted above to be reports/ alone and not the bucket's root;
	// the read is objectViewer on runs/ under gcp.ReportsReadCondition, the
	// same read the launchers and the front door hold. Neither is a project
	// role, a secret, an actAs or a token minting: the account mounts no
	// credential of any kind (reports.tf), so nothing here reaches the marker,
	// and the invoker row is the scheduler account's, the same roles/run.invoker
	// the check job's row above is.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.reports[0].member | for_each= | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=google_storage_bucket.runs.name | google_service_account.reports[0].member | for_each= | perms=`,
	`google_cloud_run_v2_job_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_job.reports[0].name | google_service_account.scheduler.member | for_each= | perms=`,

	// The licence renewal job and its own account (plan K4.2 of
	// docs/licence-key-v2): the scheduled `fugaro licence renew --job` of an
	// installation whose coordinator job is deployed, which reads the
	// installation's marker and published config to find WHICH installation it
	// renews for, replaces the one object the licence is, and holds four calls
	// on the single Secret Manager container `fugaro licence set` writes the
	// renewal secret into. Reviewed whole, for the reason the reports job's
	// block above is (a tftest cannot enumerate a module's resources): two
	// bucket rows, one secret row and one invoker are the account's whole
	// reach in the tree.
	//
	// The write is objectUser on the runs bucket under
	// gcp.LicenceWriteCondition, whose ONE object is the licence and never the
	// bucket's root the marker lives at (internal/backend/gcp builds the bytes
	// and internal/infra/tf compares them byte for byte for a plan, and the
	// installation root's own tftest reads what the module does with them); the
	// read is objectViewer under gcp.LicenceReadCondition, three named objects
	// with no listing, which is a List request naming no object and therefore
	// reaching none. The secret row is the module's custom role and its four
	// permissions are the key's own list — get the container's metadata, list
	// its versions, access the newest one, add the next after a renewal that
	// succeeded: no versions.destroy, versions.enable or versions.disable (the
	// whole reason the role is not secretVersionManager), no project role, no
	// actAs and no token minting, and the target is the installation's own
	// container and not the runs bucket. The invoker row is the scheduler
	// account's, the same roles/run.invoker the reports and check jobs' rows
	// above are.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.licence[0].member | for_each= | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=google_storage_bucket.runs.name | google_service_account.licence[0].member | for_each= | perms=`,
	`google_secret_manager_secret_iam_member | "projects/${var.project}/roles/fugaroLicenceRenewal" | secret_id=var.licence.renewal_secret | google_service_account.licence[0].member | for_each= | perms=secretmanager.secrets.get,secretmanager.versions.access,secretmanager.versions.add,secretmanager.versions.list`,
	`google_cloud_run_v2_job_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_job.licence[0].name | google_service_account.scheduler.member | for_each= | perms=`,

	// The history account's: the Firebase databases, its run listing, and a
	// read of the runs bucket.
	`google_project_iam_member | "roles/datastore.user" | project=var.project | "serviceAccount:${var.history_account}" | for_each= | perms=`,
	`google_project_iam_member | "roles/firebaseauth.admin" | project=var.project | "serviceAccount:${var.history_account}" | for_each= | perms=`,
	`google_project_iam_member | "roles/firebasedatabase.admin" | project=var.project | "serviceAccount:${var.history_account}" | for_each= | perms=`,
	`google_project_iam_member | "roles/serviceusage.serviceUsageConsumer" | project=var.project | "serviceAccount:${var.history_account}" | for_each= | perms=`,
	// Task 1.5's step 5 writes this role as the literal projects/<project>
	// /roles/<id>, known at plan time, so a plan that creates a deployer role
	// can refuse every project grant of a role known only after apply.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroHistory" | project=var.project | google_service_account.history[0].member | for_each= | perms=run.executions.get,run.executions.list,run.jobs.get,run.jobs.list,run.operations.get`,
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.history[0].member | for_each= | perms=`,

	// The credentials service's own row on the runs' signer (launcher-does-not-mint
	// plan task LM11; D3121, F7, F8, F33): the ONE grant this design adds, and
	// the one that makes the people's row above removable. The member is the
	// credentials service's account (var.issuer_account, empty until the update
	// that hands the account over, LM13), the role is the Firebase module's own
	// iam.serviceAccounts.signJwt, and the target is the runs' signer account
	// and never the project.
	//
	// What it costs is stated and not softened: signJwt signs ANY claim set for
	// ANY uid as the account it is on, so this account becomes the one identity
	// that mints every run's and every launcher's token — the honest size of the
	// amendment to .claude/rules/credentials-service.md's sentence on this
	// account's grants, taken knowingly by the owner (D3121), and a single point
	// of every launch. What it is NOT is a write path to fugaro/managed.json:
	// signJwt reaches IAM's sign API and no Cloud Storage object, the account
	// holds no storage role on the project or the runs bucket anywhere in this
	// tree, and the reach a signed token buys is bounded by the database rules
	// and by the service's own route allowlist and auditing, which is what the
	// rule file and the independent review are for. A second member on this row,
	// a second grant to this account, or a wider role here is the finding this
	// list is for — and the row's account and role are literals of the plan
	// (deploy/terraform's TestIssuerMinterIsOneSpelling holds them to the two
	// resources), so the review screen names both.
	`google_service_account_iam_member | "projects/${var.project}/roles/fugaroTokenMinter" | service_account_id="projects/${var.project}/serviceAccounts/${var.names.signer_account_id}@${var.project}.iam.gserviceaccount.com" | "serviceAccount:${var.issuer_account}" | for_each= | perms=?`,

	// The coordinator's writer (coordinator plan task P3): the history
	// account's database grant above, for the second identity that holds one —
	// the aggregation job's account, which writes the coordinator's subtree
	// under the rules' floor. Reviewed as the history account's was:
	// firebasedatabase.admin reaches the FP's databases and no storage at all,
	// so it is no write path to this object or to the delete list, both of
	// which are the runs bucket's. What the role does reach is the database's
	// own rules, which it bypasses: the writer's code is what keeps it to the
	// coordinator's subtree, and this test cannot bound it.
	`google_project_iam_member | "roles/firebasedatabase.admin" | project=var.project | "serviceAccount:${var.coordinator_account}" | for_each= | perms=`,
	// The same account's three reads (coordinator plan P5, the job P5 deploys,
	// and BB5's third): the runs bucket, which the view is computed from —
	// objectViewer, the history account's own read, so no create, delete or
	// update and no way to replace the marker or the delete list at the
	// bucket's root — the GitHub App's key, the reader credential P2 defines,
	// on the one secret container the job mounts and at the secret level,
	// never project-wide, and the credentials service's read mint (BB5), which
	// is the front door to a read-scoped Bitbucket token and where the sweep is
	// the second caller class after the installation's people. Reviewed as the
	// people's grant above is: the role reaches Cloud Run services and nothing
	// else, and the service's own admission refuses every caller that is not
	// one of those people or this one account. It is pinned whole because the
	// member is the module's own created account, which this test reads as an
	// expression and never as a set to resolve.
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.coordinator[0].member | for_each= | perms=`,
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=var.project_secrets[var.coordinator.app_key_secret] | google_service_account.coordinator[0].member | for_each= | perms=`,
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | google_service_account.coordinator[0].member | for_each= | perms=`,

	// The workspace's read of this member's ledger (W7,
	// docs/workspaces/spec.md §5): the account the member's own workspace_pin
	// names — another project's Fugaro installation, which this module cannot
	// create, does not know and never derives — holding one permission on this
	// project and nothing else. Reviewed for the write path this allowlist
	// exists to stop: firebasedatabase.instances.get reads the instance and the
	// role carries no firebasedatabase.instances.update, no storage permission
	// of any kind, no IAM and no serviceAccount actAs, so it can neither write
	// this bucket's root nor grant, mint or act as anything that could. It
	// exists only on an installation whose pin names a workspace (the count)
	// and a managed project's own plan gate refuses it, being a grant to a
	// principal that is not this installation's — which is why it is bound here
	// by the member's own `fugaro update` and not by a covered apply.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroWorkspaceRead" | project=var.project | "serviceAccount:${var.workspace_service_account}" | for_each= | perms=firebasedatabase.instances.get`,

	// The scheduler account's: starting the history and check jobs, and the
	// coordinator's sweep (coordinator plan P5, the same custom role and the
	// same member, on the coordinator job alone).
	`google_cloud_run_v2_job_iam_member | "roles/run.invoker" | name=google_cloud_run_v2_job.check[0].name | "serviceAccount:${var.installation.scheduler_service_account}" | for_each= | perms=`,
	`google_cloud_run_v2_job_iam_member | google_project_iam_custom_role.job_runner.name | name=google_cloud_run_v2_job.history[0].name | google_service_account.scheduler.member | for_each= | perms=run.jobs.run,run.jobs.runWithOverrides`,
	`google_cloud_run_v2_job_iam_member | google_project_iam_custom_role.job_runner.name | name=google_cloud_run_v2_job.coordinator[0].name | google_service_account.scheduler.member | for_each= | perms=run.jobs.run,run.jobs.runWithOverrides`,

	// The deployer account's (D75, Task 1.5): the identity an agent-authored
	// root is applied as, and the only project-level grant of a storage write
	// role this test admits. The unconditioned role holds no storage
	// permission but storage.buckets.create (storageNeutralPerms: creating a
	// bucket cannot touch the runs bucket), and the storage half of the
	// conditioned permissions is fenced by binding (2), which the scan reads
	// clause for clause against the role the binding names
	// (managedPrefixFence, deployerFenceClauses) and which the runs bucket's
	// own name is outside. since 0.10.0 the conditioned half is seven roles,
	// one per service, each bound once under its own condition: the seven
	// lines after the unconditioned one, whose permissions partition the 31
	// the single fugaroDeployerScoped role held before it (deployerFenceClauses
	// carries each one's fence).
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployer" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=apikeys.keys.create,apikeys.keys.get,apikeys.keys.list,artifactregistry.repositories.create,artifactregistry.repositories.get,artifactregistry.repositories.getIamPolicy,artifactregistry.repositories.list,cloudscheduler.jobs.create,cloudscheduler.jobs.get,cloudscheduler.jobs.list,iam.serviceAccounts.create,iam.serviceAccounts.get,iam.serviceAccounts.getIamPolicy,iam.serviceAccounts.list,run.jobs.create,run.jobs.get,run.jobs.getIamPolicy,run.jobs.list,secretmanager.secrets.create,secretmanager.secrets.get,secretmanager.secrets.getIamPolicy,secretmanager.secrets.list,serviceusage.services.enable,serviceusage.services.get,serviceusage.services.list,storage.buckets.create`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerStorage" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=storage.buckets.delete,storage.buckets.get,storage.buckets.setIamPolicy,storage.buckets.update,storage.objects.create,storage.objects.delete,storage.objects.get,storage.objects.list,storage.objects.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerSecret" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=secretmanager.secrets.delete,secretmanager.secrets.setIamPolicy,secretmanager.secrets.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerAccount" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=iam.serviceAccounts.actAs,iam.serviceAccounts.delete,iam.serviceAccounts.setIamPolicy,iam.serviceAccounts.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerApiKey" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=apikeys.keys.delete,apikeys.keys.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerRepository" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=artifactregistry.repositories.delete,artifactregistry.repositories.setIamPolicy,artifactregistry.repositories.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerRunJob" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=run.jobs.delete,run.jobs.run,run.jobs.runWithOverrides,run.jobs.setIamPolicy,run.jobs.update`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroDeployerSchedulerJob" | project=var.project | google_service_account.fugaro_deployer.member | for_each= | perms=cloudscheduler.jobs.delete,cloudscheduler.jobs.enable,cloudscheduler.jobs.pause,cloudscheduler.jobs.run,cloudscheduler.jobs.update`,

	// The operators' and launchers' grants whose for_each this test does not
	// resolve to a set of people (a conditional, a merge of pairs): pinned
	// whole, so a member slipped into one is a different key. The log view's
	// is the one the viewer list reaches too (RS4): the role is
	// roles/logging.viewAccessor on the isolated view, which is a read of the
	// runs' logs and of nothing else — the view is the module's own, the role
	// carries no storage permission and no permission to grant one, and the
	// member is a member of one of these three sets.
	`google_cloud_run_v2_job_iam_member | var.job_runner_role | name=google_cloud_run_v2_job.this[0].name | each.value | for_each=var.workflow.deploy_job ? toset(var.launchers) : toset([]) | perms=?`,
	`google_logging_log_view_iam_member | "roles/logging.viewAccessor" | name=google_logging_log_view.runs[0].name | each.value | for_each=var.log_isolation ? toset(concat(var.launchers, var.operators, var.viewers)) : toset([]) | perms=`,
	// The people's minter row stood here — every launcher's and every
	// operator's iam.serviceAccounts.signJwt on the runs' signer, which was
	// the documented limit roles.md §4 states rather than a gap this scan
	// could close. LM18 of launcher-does-not-mint took the row and its switch
	// out of the Firebase module (D3121), and this scan's own rule drops an
	// entry no module grants any more, so nothing here names it: the signer's
	// one remaining grant is the credentials service's own row, further up.

	// The viewer list's own grants (RS4 of docs/roles-scopes): the viewer is
	// a member list of its own, and peopleVars deliberately does not carry
	// it, so none of these is admitted by the write exemption — each is a
	// key here, reviewed as the read it is. They are pinned whole because
	// every one is a grant to toset(var.viewers), through a local this test
	// does not resolve to a set of people: the read-only job role (the
	// launcher's list minus run.executions.cancel, its permissions in the
	// key), the runs bucket's objectViewer — unconditioned by design, since
	// listing runs/ needs storage.objects.list, which a condition on an
	// object's name cannot grant (D683) — and the Firebase project's three:
	// the database viewer, the spend history's datastore.viewer and the
	// serviceusage consumer its Firestore calls need.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroViewer" | project=var.project | each.value | for_each=toset(var.viewers) | perms=run.executions.get,run.executions.list,run.jobs.get,run.jobs.list,run.operations.get,secretmanager.secrets.list,secretmanager.versions.list`,
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | each.value | for_each=local.bucket_readers [local.bucket_readers=setunion(local.launchers_only, local.viewers_only)] | perms=`,
	`google_project_iam_member | "roles/firebasedatabase.viewer" | project=var.project | each.value | for_each=local.readers [local.readers=setunion(local.people, toset(var.viewers))] | perms=`,
	`google_project_iam_member | "roles/datastore.viewer" | project=var.project | each.value | for_each=setunion(local.readers, local.admins) [local.admins=toset(concat(var.admins, var.budget_admins))] [local.readers=setunion(local.people, toset(var.viewers))] | perms=`,
	`google_project_iam_member | "roles/serviceusage.serviceUsageConsumer" | project=var.project | each.value | for_each=setunion(local.readers, local.admins) [local.admins=toset(concat(var.admins, var.budget_admins))] [local.readers=setunion(local.people, toset(var.viewers))] | perms=`,
	`google_secret_manager_secret_iam_member | each.value.role | secret_id=google_secret_manager_secret.project[each.value.secret].secret_id | each.value.member | for_each=merge( { for k, v in local.operator_project_secrets : "${k} secretVersionAdder" => merge(v, { role = "roles/secretmanager.secretVersionAdder" }) }, { for k, v in local.operator_project_secrets : "${k} viewer" => merge(v, { role = "roles/secretmanager.viewer" }) }, ) [local.operator_project_secrets={ for p in setproduct(keys(var.project_secrets), var.operators) : "${p[0]} ${p[1]}" => { secret = p[0], member = p[1] } }] | perms=?`,
	`google_secret_manager_secret_iam_member | each.value.role | secret_id=google_secret_manager_secret.this[each.value.secret].secret_id | each.value.member | for_each=merge( { for k, v in local.operator_secrets : "${k} secretVersionAdder" => merge(v, { role = "roles/secretmanager.secretVersionAdder" }) }, { for k, v in local.operator_secrets : "${k} viewer" => merge(v, { role = "roles/secretmanager.viewer" }) }, ) [local.operator_secrets={ for p in setproduct(keys(var.repo.secrets), var.installation.operators) : "${p[0]} ${p[1]}" => { secret = p[0], member = p[1] } }] | perms=?`,

	// The read mint's own front door (BB4, widened by F31 for DS2.2): the
	// roster's launchers over the user: members among them, holding
	// roles/run.invoker on the credentials service so a person can call it at
	// all — a launcher who is not an operator was refused at IAM before any
	// class inside the process could decide. Its for_each is a conditional over
	// a people set the module filters to those members, which this test cannot
	// resolve to a set of people, so it is pinned whole like the three above.
	// Until DS2.2 the set was the operators' own (local.credentials_read_members)
	// and no wider: the launchers ARE the operators on an installation whose
	// roster names nobody else (internal/infra's launchersWithOperators), so the
	// widening is exactly the people the roster names. Reviewed as a grant to
	// one of them rather than to a run's credential — each.value is a member the
	// module already grants the runs bucket to — and the role reaches run
	// services alone: invoking this one hands the caller a short-lived,
	// read-scoped Bitbucket token for one repository, and the admission inside
	// the service (G4, F36) refuses every caller that is not one of the class
	// the roster names.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | each.value | for_each=local.credentials_service_on ? local.launcher_invoker_members : toset([]) [local.credentials_service_on=var.credentials_service != null] [local.launcher_invoker_members=toset([for m in var.launchers : m if startswith(m, "user:")])] | perms=`,
	// ... and the roster's own SERVICE ACCOUNTS (LM12 of
	// docs/launcher-does-not-mint, D3123): the same role on the same service,
	// to a pipeline's identity rather than a person's, which the row above can
	// never admit — its set is the roster's user: members, and the class lists
	// inside the process refuse an account's address by construction. Without
	// this row such an account is refused at IAM before the container runs, so
	// a pipeline that launches runs reaches nothing (F4). Its for_each is a
	// conditional over the local the module builds the account members from and
	// this test cannot resolve to a set of people, so it is pinned whole like
	// the four above it.
	//
	// Reviewed as a grant to a member that is not a run's credential and not an
	// account this module creates: the addresses come from
	// var.credentials_service.roster_service_accounts, which is the roster's own
	// `serviceAccount:` entries — the machine the owner admitted — and each is
	// also the value the service admits it by (credentials.tf's
	// FUGARO_ROSTER_SERVICE_ACCOUNTS, D3137's unscoped class), so the identity
	// that may knock and the identity that is served are one value read twice.
	// roles/run.invoker carries no storage permission at all, no permission to
	// grant a role, no iam.serviceAccounts.actAs and no token minting: what the
	// member reaches through it is a container, and the class inside the process
	// is what decides what it is served.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | each.value | for_each=local.credentials_service_on ? local.roster_service_account_members : toset([]) [local.credentials_service_on=var.credentials_service != null] [local.roster_service_account_members=toset([for a in try(var.credentials_service.roster_service_accounts, []) : "serviceAccount:${a}"])] | perms=`,

	// Reviewed for D1931 (the dynamic secret class, DS2.2): the intake's own
	// account and the credentials service's two new reaches. Every one of these
	// rows is a grant on Secret Manager or on one Cloud Run service, and none of
	// them is a write path to the runs bucket's root or to the marker at
	// fugaro/managed.json.
	//
	// The two class roles are permissions no account of a run holds:
	// fugaroIntakeSecrets is create, delete and versions.add of the containers
	// in the grammar's two namespaces and nothing else — no secrets.get, no
	// versions.access, no setIamPolicy, no iam.* — and the lister is
	// secretmanager.secrets.list alone, the name-and-metadata read the service
	// needs because a name condition cannot fence list (F30, Check 510). Neither
	// role carries a storage permission, a permission to grant a role, an actAs
	// or a token minting, and each is bound to ONE account: the module narrows
	// both bindings to its own account and the class's name-prefix condition is
	// what bounds where the write role reaches (internal/infra/tf's
	// dynamicSecretsGrant reads that condition byte for byte). A container the
	// intake creates is not the runs bucket, and the marker object is not a
	// secret: secretmanager.secrets.create in a project whose condition admitted
	// every name would still not reach fugaro/managed.json.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroIntakeSecrets" | project=var.project | google_service_account.intake[0].member | for_each= | perms=secretmanager.secrets.create,secretmanager.secrets.delete,secretmanager.versions.add`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroSecretLister" | project=var.project | google_service_account.intake[0].member | for_each= | perms=secretmanager.secrets.list`,
	// The service's project-level accessor is the read half of the same class,
	// under the same name-prefix condition (credentials.tf): it reads the values
	// of the containers the intake wrote and of no other secret of the project —
	// the bundle's accessor stays the secret-level grant above. secretAccessor
	// carries no storage permission and no write of any kind.
	`google_project_iam_member | "roles/secretmanager.secretAccessor" | project=var.project | google_service_account.credentials[0].member | for_each= | perms=`,
	`google_project_iam_member | "projects/${var.project}/roles/fugaroSecretLister" | project=var.project | google_service_account.credentials[0].member | for_each= | perms=secretmanager.secrets.list`,
	// The intake's read of the derived admin list (DS2.0): objectViewer on the
	// runs bucket under the condition that names that ONE object, so it carries
	// no create, no delete and no update, and the bucket's root is not an object
	// it may read (the condition admits `objects/<access.PathAdminList>` and
	// nothing else; the object itself is written by the operator's own update,
	// not by this account).
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | google_service_account.intake[0].member | for_each= | perms=`,
	// ... and the intake's own front door: roles/run.invoker on the intake
	// service to the installation's launchers AND, on a workspace's own project,
	// the people of the workspace's roster (WC3, R5, D3143 — the union below,
	// which is one expression shared with the class the process reads). It is the
	// intake's grant and NEITHER the credentials service's nor its grant route's:
	// that service's invoker set stays local.launcher_invoker_members (the row
	// above) because its read mint reaches the installing person's whole
	// workspace, which is not what a roster person may be given (F10). Invoking
	// the intake hands the caller a write of a secret of THEIR OWN name (the
	// service derives it from the verified sub), the class inside the service
	// refuses every caller the list does not name, and a caller on it reaches the
	// `fugaro_u_` half alone — the shared prefix is the derived admin list's.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.intake.service | each.value | for_each=local.intake_on ? local.intake_invoker_members : toset([]) [local.intake_invoker_members=setunion(local.launcher_invoker_members, toset([for e in local.intake_people : "user:${e}"]))] [local.intake_on=var.intake != null] | perms=`,

	// Reviewed for W3 (the workspace's own project): the workspace root's own
	// grant, the only resource the tree gives that project's service account.
	// Its role is the custom role this same root creates, holding the
	// instance's two DATA permissions and nothing else — get and update, which
	// is what reading the record at workspaces/<name> and reserving and
	// settling the meter take (the credentials service's database role is the
	// same pair for the same reason, the row above).
	//
	// It is not a write path to the runs bucket's root or to the marker at
	// fugaro/managed.json: firebasedatabase.instances.get and .update reach a
	// Realtime Database instance and no Cloud Storage object, carry no
	// permission to grant a role, no actAs, no token minting and no build or
	// job execution, and the account holds nothing else anywhere in the tree but
	// the two grants reviewed below (roots/workspace/main.tf declares the role,
	// the account, this grant and WS6's service half, and internal/infra/tf's
	// WorkspaceNotCovered refuses any other resource or any other member in a
	// plan of it). The role is deliberately not
	// roles/firebasedatabase.admin: that adds the instance lifecycle, which
	// this tree refuses outside the Firebase module
	// (deploy/terraform/terraform_test.go's backendRoleRE).
	`google_project_iam_member | "projects/${var.project}/roles/fugaroWorkspaceDatabase" | project=var.project | google_service_account.workspace.member | for_each= | perms=firebasedatabase.instances.get,firebasedatabase.instances.update`,
	// Reviewed for WS6 (the workspace's own credentials service, D2980): the two
	// grants the service half of the workspace root makes, and neither of them
	// reaches the installation's runs bucket and its marker.
	//
	//   - the bundle accessor reads ONE secret of the workspace's OWN project,
	//     unconditioned and per-secret rather than per-credential because every
	//     model credential the workspace holds is one YAML document the loader
	//     reads in one go (F4, Q6). secretmanager.versions.access on that
	//     container's payloads carries no storage permission, no write of any
	//     kind, no actAs and no token minting, so fugaro/managed.json — an
	//     object of the installation's runs bucket — is not a thing this grant
	//     can reach, and the container it does read is the workspace's own;
	//   - the invoke grant is roles/run.invoker on the workspace's own service,
	//     and its members are the job accounts of a member's OWN runs, which is
	//     the identity the service resolves a caller by (F17). Invoking it
	//     reaches that process's front door and no project resource: the model
	//     and forge routes a member's run calls, and a typed refusal for
	//     everything else (R14). It is a member resource and never a binding,
	//     which is what makes a member leaving the table a deletion and nothing
	//     else — one of the TWO deletions internal/infra/tf's WorkspaceNotCovered
	//     admits (F25) — so no operator repair is ever the answer here.
	//
	// Neither is bound to a named person, so no row above covers it: the
	// accessor's member is terraform's own computation of the workspace account
	// (google_service_account.workspace.member) and the invoker's is the member
	// table's job accounts, each of them resolved at apply rather than written
	// here.
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=var.credentials_service.bundle_secret | google_service_account.workspace.member | for_each= | perms=`,
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | "serviceAccount:${each.value}" | for_each=local.credentials_service_on ? local.member_job_accounts : toset([]) [local.credentials_service_on=var.credentials_service != null] [local.member_job_accounts=toset(flatten([for m in values(var.members) : m.job_service_accounts]))] | perms=`,
	// Reviewed for WC2 (the workspace root admits the roster's people, R6,
	// D2971): the two grants the workspace root makes to the people of the
	// workspace's own roster, and neither of them reaches the installation's runs
	// bucket and its marker.
	//
	//   - the person's invoke grant is the row above with another member class:
	//     roles/run.invoker on the workspace's own service, bound to a `user:`
	//     address the roster names rather than to a member's job account. It is
	//     the same reach and the same refusal — that process's front door, the
	//     model and forge routes and a typed refusal for everything else (R14) —
	//     carries no storage permission, no permission to grant a role, no actAs
	//     and no token minting, and is a member resource, so a person the roster
	//     drops is the second deletion WorkspaceNotCovered admits (F25, WC2) and
	//     no operator repair;
	//   - the conditioned accessor is the bundle accessor's row under a
	//     condition: roles/secretmanager.secretAccessor on the workspace's OWN
	//     project, fenced to the per-person prefix AND the one name the
	//     workspace's credentials half serves (fugaro_u_…_claude-oauth-token,
	//     R6). secretmanager.versions.access carries no storage permission, no
	//     write of any kind, no actAs and no token minting, the fence is what
	//     keeps it off every other secret of the project (and off the
	//     project-shared class), and the project it is in is the workspace's own
	//     and not the installation's — so fugaro/managed.json is not a thing
	//     either grant can reach.
	//
	// Neither is bound to a named person in the plan, so no row above covers
	// them: the person's invoker member is a `user:` address resolved from
	// var.people at apply, and the accessor's member is terraform's own
	// computation of the workspace account, exactly as the two rows above.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | "user:${each.value}" | for_each=local.credentials_service_on ? local.roster_people : toset([]) [local.credentials_service_on=var.credentials_service != null] [local.roster_people=toset(var.people)] | perms=`,
	`google_project_iam_member | "roles/secretmanager.secretAccessor" | project=var.project | google_service_account.workspace.member | for_each= | perms=`,
	// Reviewed for P5.1b (the installation's resident orchestrator, the mobile
	// design's section 4.3). The account is the installation's own, it exists on
	// no installation that has not opted in — var.orchestrator is null by
	// default and the module counts every resource it creates on that null
	// check, so an installation that never asked for one plans and applies
	// exactly what it did before the file existed — and it is NEVER a member of
	// var.launchers (the design's eleventh never-rule: that list is what the
	// Firebase root binds roles/firebasedatabase.viewer with, an IAM read that
	// bypasses the Realtime Database rules). Its reach is therefore here one
	// grant at a time, and none of the nine reaches fugaro/managed.json:
	//
	//   - the launcher project role (fugaroLauncher) is metadata: run.jobs.get,
	//     run.jobs.list, run.executions.get/list/cancel, run.operations.get and
	//     the two secretmanager list permissions, which are names, labels and
	//     version counts and never a secret value. No storage permission, no
	//     run.jobs.create/update/delete (it cannot change what a launch would
	//     run), no IAM write of any kind (nothing that grants itself a role) and
	//     no iam.serviceAccounts.actAs;
	//   - the runs bucket's objectUser carries the launchers' OWN condition, the
	//     same title and expression the launcher list's write carries, pinned in
	//     modules/installation/orchestrator.tf by a precondition — so its
	//     create, delete and update are runs/, tokens/ and issues/, and the
	//     bucket's root, where the marker is, is outside every one of the
	//     condition's prefixes;
	//   - the runs bucket's objectViewer carries no create, no delete and no
	//     update at all: it is the launcher's read, unconditioned because
	//     storage.objects.list cannot be fenced by an object name (D683);
	//   - the token-minter grant on the budget signer is
	//     iam.serviceAccounts.signJwt on that one account, and deliberately not
	//     roles/iam.serviceAccountTokenCreator: what it mints is a Firebase
	//     custom token, a Realtime Database identity under the rules, never a
	//     GCP access token as the signer. It reaches no Cloud Storage object, and
	//     the reach itself is the one every launcher already holds — the design
	//     states it rather than claiming a narrower one (section 4.5 E4);
	//   - the job runner role (run.jobs.run and run.jobs.runWithOverrides) on
	//     each of the installation's project jobs: a launch executes as the
	//     JOB's own account, whose grants this list already holds above, and
	//     overrides change a run's arguments rather than its identity — the
	//     orchestrator is never the account a job runs as. The role holds no
	//     run.jobs.create/update/delete, so it cannot change the job it starts;
	//   - and the per-secret accessor P5.1e adds (the mobile design's section
	//     4.2 and its section 4.7 step 2b): the third copy of a pairing's MAC
	//     key — the tag is a symmetric HMAC, so the consumer that verifies one
	//     holds the key the phone signs with — in the installation's own
	//     container `fugaro-orch-pairing`, one version per pairing, written by
	//     `fugaro pair` and destroyed by `fugaro pair revoke`. The grant is the
	//     SECRET row and not the project row, and the role reads the VALUE of a
	//     container that already exists: no storage permission at all, nothing
	//     that grants a role, no actAs and no token minting. The target is a
	//     Secret Manager container and not the runs bucket — fugaro/managed.json
	//     is an object at that bucket's root, which this reaches no more than the
	//     two list permissions above do — and the container holds pairing keys
	//     and nothing else.
	//   - and the credentials-service invoker grant F19 and O2 add
	//     (docs/forge-labels): the daemon presents its own identity at that
	//     service for every label read and write, so the module grants this
	//     account the row every job's own account already holds above —
	//     roles/run.invoker on the credentials service, the right to send a
	//     request to that one Cloud Run service. It carries no storage
	//     permission at all, no permission to grant a role, no
	//     iam.serviceAccounts.actAs and no token minting, and its target is the
	//     service and not the runs bucket, the project or a job. The grant is
	//     made only where the installation carries BOTH switches — its own
	//     orchestrator block and the credentials service (orchestrator.tf's
	//     orchestrator_credentials_on) — so an installation with either off
	//     plans exactly what it planned before.
	//   - and the database read P5.1c's finding A adds (the tick that wakes the
	//     service reads this installation's node and, with no grant, took a 401):
	//     the tree's one-permission custom role `fugaroStateRead`, whose whole
	//     permission list is firebasedatabase.instances.get. Realtime Database
	//     IAM has no path-level scope and a service-account bearer bypasses the
	//     rules, so the read is the whole database — and the only write this API
	//     has is instances.update, which the role withholds by absence. It
	//     carries no storage permission, nothing that grants a role, no
	//     iam.serviceAccounts.actAs and no token minting, and its target is the
	//     installation's Firebase database rather than the runs bucket, the
	//     project or a job.
	`google_project_iam_member | "projects/${var.project}/roles/fugaroLauncher" | project=var.project | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=run.executions.cancel,run.executions.get,run.executions.list,run.jobs.get,run.jobs.list,run.operations.get,secretmanager.secrets.list,secretmanager.versions.list`,
	`google_storage_bucket_iam_member | "roles/storage.objectUser" | bucket=google_storage_bucket.runs.name | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=`,
	`google_storage_bucket_iam_member | "roles/storage.objectViewer" | bucket=google_storage_bucket.runs.name | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=`,
	`google_service_account_iam_member | "projects/${var.orchestrator.firebase_project}/roles/fugaroTokenMinter" | service_account_id="projects/${var.orchestrator.firebase_project}/serviceAccounts/${var.orchestrator.signer_account_id}@${var.orchestrator.firebase_project}.iam.gserviceaccount.com" | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=?`,
	`google_cloud_run_v2_job_iam_member | "projects/${var.project}/roles/fugaroJobRunner" | name=module.project[each.key].job | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each=var.orchestrator == null ? {} : var.project_jobs | perms=?`,
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.credentials_service.service | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=`,
	// Reviewed for P5.1c (the resident orchestrator's service and the tick that
	// wakes it, the mobile design's section 4.1). This row is the one of the
	// block that is not a grant to var.orchestrator.account_id: it is made TO
	// the installation's own scheduler account — the fixed account that already
	// holds the history, reports, coordinator and catalog-check ticks' invoker
	// grants, in the module's own terms — and it is what lets this tick call
	// the service at all: Cloud Run's front end refuses a caller without
	// roles/run.invoker before the container runs, which is the whole of "no
	// public ingress" on a service whose ingress is INGRESS_TRAFFIC_ALL.
	//
	// What it grants is roles/run.invoker on the orchestrator's own service:
	// the right to send a request to that one Cloud Run service. It carries no
	// storage permission at all (no objectUser, no objectViewer), no permission
	// to grant a role, no iam.serviceAccounts.actAs and no token minting, and
	// its target is the service rather than the runs bucket, the project or a
	// job. The scheduler account's reach through it is the POST the module
	// configures and nothing else, and the container behind it runs as the
	// orchestrator's own account — whose five rows are the block above — so
	// nothing here widens what any run credential can reach.
	`google_cloud_run_v2_service_iam_member | "roles/run.invoker" | name=var.orchestrator.service | google_service_account.scheduler.member | for_each= | perms=`,
	`google_secret_manager_secret_iam_member | "roles/secretmanager.secretAccessor" | secret_id=google_secret_manager_secret.pairing_key[0].secret_id | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=`,
	// Reviewed for J6 (mobile-identity-pairing O17): the account's ONE grant on
	// the installation's consumer signing key, and the whole of what it reaches
	// through it. The role is the module's own custom role, whose entire
	// permission list is cloudkms.cryptoKeyVersions.useToSign — a signature
	// made with a key whose material is in Cloud KMS, no material to read or
	// export, no version to create, disable or destroy — and the target is the
	// one key mailbox_key.tf creates (local.mailbox_crypto_key_id resolves at
	// plan time to the literal that file composes; internal/infra/tf's
	// mailboxSignerGrant is what holds a plan to that one key).
	//
	// Why none of it is a write path to the marker: useToSign carries no
	// storage permission at all, nothing that grants a role, no
	// iam.serviceAccounts.actAs and no token minting, and what it signs is the
	// mailbox's own canonical bytes — the key and its ring are Cloud KMS
	// resources in the installation's project and neither is the runs bucket
	// nor a prefix any fence of this tree admits. The account itself is the
	// resident orchestrator, whose six rows are the block above; this is the
	// sixth, and it adds a signature the phones verify to what it could do,
	// nothing it could reach.
	`google_kms_crypto_key_iam_member | "projects/${var.project}/roles/fugaroMailboxSigner" | crypto_key_id=local.mailbox_crypto_key_id | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=cloudkms.cryptoKeyVersions.useToSign`,
	// Reviewed for P5.1c's finding A (the resident tick's 401 reading its own
	// node): the account's ONE grant on the Realtime Database, and the whole of
	// what it reaches through it. The role is the tree's one-permission custom
	// role `fugaroStateRead` (state_read.tf, the same role the MCP front door and
	// the voice hop hold), whose entire permission list is
	// firebasedatabase.instances.get — the whole-instance read a
	// service-account bearer has, since Realtime Database IAM has no path-level
	// scope and the rules are bypassed by it. That is why the tick reached its
	// node with nothing before: no grant, no read.
	//
	// Why none of it is a write path to the marker: instances.get is a read of
	// the whole database and carries no write of any kind — the only write this
	// API has is instances.update, which this role deliberately does not hold
	// (the design withholds the write by the role's absence, D2021) — and no
	// storage permission, nothing that grants a role, no
	// iam.serviceAccounts.actAs and no token minting. The target is the
	// installation's own Firebase database and not the runs bucket, whose root
	// is where fugaro/managed.json lives, nor the project nor a job. The grant
	// is made only where the installation carries the orchestrator block
	// (local.orchestrator_on), so an installation without one plans exactly what
	// it planned before.
	`google_project_iam_member | "projects/${local.state_read_firebase_project}/roles/fugaroStateRead" | project=local.state_read_firebase_project | "serviceAccount:${var.orchestrator.account_id}@${var.project}.iam.gserviceaccount.com" | for_each= | perms=firebasedatabase.instances.get`,
)

// setOf is a set of strings.
func setOf(keys ...string) map[string]bool {
	m := map[string]bool{}
	for _, k := range keys {
		m[k] = true
	}
	return m
}

// checkRunAccountGrant is the allowlist rule of scanModuleIAM, for one grant.
func (s *iamScan) checkRunAccountGrant(r tfResource, roles map[string][]string, locals map[string]string, seen map[string]bool) {
	members, ok := grantMembers(r)
	if !ok {
		s.failf("%s: %s is a %s whose members this test cannot read (a policy_data document, or a members list that is not a list literal): use the member form, or extend this test",
			r.path, r.name, r.typ)
		return
	}
	rolesOf := grantRoles(r, roles)
	if len(rolesOf) == 0 {
		s.failf("%s: %s is a grant with no role this test can read", r.path, r.name)
		return
	}
	forEach := field(r.body, "for_each")
	target := grantTarget(r.body)
	for _, role := range rolesOf {
		for _, m := range members {
			if isPersonSet(m, forEach, locals) {
				continue
			}
			key := grantKey(r.typ, role, target, m, forEach, roles, locals)
			if !runAccountGrants[key] {
				s.failf("%s: %s grants %s on %s to %s, which is not a set of people and not on the allowlist (runAccountGrants): a role nobody reviewed for this member may give it a write path to %s\n\tkey: %q",
					r.path, r.name, role, target, m, MarkerObject, key)
				continue
			}
			seen[key] = true
		}
	}
}

// labelWritePerms are the permissions that set, change or remove the
// project's own fugaro_managed label — the second half of the creation fact,
// written by the owner-run command that creates the project and required by
// the read (Task 3.0, design finding 14). Both are on the list because
// either one is enough: resourcemanager.projects.update writes the label
// directly, and resourcemanager.projects.setIamPolicy is how a holder grants
// itself the first (Project IAM Admin does not carry update; Owner and Editor
// carry both, which is why labelWriteRoles exists as well).
//
// A run's credential holding either is a finding however it is spelled, and
// that is what makes this rule different from the storage rules above: the
// label is not in the runs bucket, so no bucket condition and no prefix fence
// can bound it. The permission is the whole of what it takes to put a project
// into managed mode, or to take it out.
var labelWritePerms = map[string]bool{
	"resourcemanager.projects.update":       true,
	"resourcemanager.projects.setIamPolicy": true,
}

// labelWriteRoles are the predefined roles this test knows carry one of the
// permissions above, and **the list is not claimed to be exhaustive**. It is
// a list rather than a permission check because a test cannot ask Google what
// roles/xyzzy carries (Global Constraint 12: no live IAM read), and a role
// whose contents this test cannot resolve is not silently passed: it lands in
// runAccountGrants, which pins every grant to a non-people member whole, so a
// predefined role reaching a run account is a finding there whether or not it
// is named here. What naming one adds is the second, independent reason for
// the roles whose contents are not in doubt — the rule still refuses them if
// a future task widens runAccountGrants without reading what it admitted.
//
// The four are chosen by what they carry and nothing else: Owner and Editor
// carry resourcemanager.projects.update (and setIamPolicy with it), and
// Project IAM Admin and Security Admin carry
// resourcemanager.projects.setIamPolicy, which is how a holder grants itself
// the update. A role this test does not know is left to the allowlist rather
// than guessed at: a wrong guess here would be a rule that refuses nothing.
var labelWriteRoles = map[string]bool{
	"roles/owner":                           true,
	"roles/editor":                          true,
	"roles/resourcemanager.projectIamAdmin": true,
	"roles/iam.securityAdmin":               true,
}

// checkLabelGrant refuses a grant that would let a credential a run holds set
// or remove the project's fugaro_managed label. It is the third rule over the
// same grants checkRunAccountGrant and checkBucketGrant read, and it is the
// plan's Open item 2 answered by meeting it rather than by falling back to
// it: the fixture could be written, so the label is not refused for want of
// one (docs/managed-projects/task-3.0-decisions.md §6).
//
// Members that are a set of people are skipped, exactly as they are above:
// the operators' own accounts hold resourcemanager.projects.update by
// construction — the owner-run command that writes the label runs on one —
// and that is the documented limit rather than a hole (SECURITY.md).
func (s *iamScan) checkLabelGrant(r tfResource, roles map[string][]string, locals map[string]string) {
	members, ok := grantMembers(r)
	if !ok {
		return // checkRunAccountGrant reports a shape this test cannot read
	}
	forEach := field(r.body, "for_each")
	for _, role := range grantRoles(r, roles) {
		why, resolved := labelGrantWhy(role, roles)
		if !resolved {
			continue // not a role this test can resolve: checkRunAccountGrant's finding
		}
		for _, m := range members {
			if isPersonSet(m, forEach, locals) {
				continue
			}
			s.labelChecked++
			if why == "" {
				continue
			}
			s.labelGrants++
			s.failf("%s: %s grants %s on %s to %s, and %s: no credential a run holds may set or remove the project's %s label, which is what puts a project into managed mode (Task 3.0; the label is written by the run that creates the project or by the owner's own flag command, and by no credential a run holds)",
				r.path, r.name, role, grantTarget(r.body), m, why, ProjectLabelKey)
		}
	}
}

// labelGrantWhy says why a grant of role would let its holder set or remove
// the project's label, and whether the role could be resolved at all: a
// predefined role by the two names above, and a custom role by the
// permissions this scan read for it (customRolePermissions). A predefined
// role that carries the permission but is not named above is not resolved
// here — runAccountGrants is where it would be caught.
func labelGrantWhy(role string, roles map[string][]string) (why string, resolved bool) {
	ref := unquote(strings.TrimSpace(role))
	if labelWriteRoles[ref] {
		return ref + " carries resourcemanager.projects.update", true
	}
	if strings.HasPrefix(ref, "roles/") {
		return "", true
	}
	perms, ok := roles[customRoleRef(role)]
	if !ok {
		return "", false
	}
	for _, p := range perms {
		if labelWritePerms[p] {
			return fmt.Sprintf("the custom role %s holds %s", ref, p), true
		}
	}
	return "", true
}

// grantTarget is the resource a grant is on: the first of the attributes
// that name one, most specific first.
func grantTarget(body string) string {
	for _, k := range []string{"service_account_id", "secret_id", "crypto_key_id", "repository", "name", "bucket", "project", "folder", "org_id"} {
		if v := field(body, k); v != "" {
			return k + "=" + v
		}
	}
	return "?"
}

// grantKey is a grant as runAccountGrants keys it. A local its for_each
// reads is part of it, so the set the grant iterates cannot change under the
// key.
func grantKey(typ, role, target, member, forEach string, roles map[string][]string, locals map[string]string) string {
	perms := ""
	if !strings.HasPrefix(unquote(role), "roles/") {
		if p, ok := roles[customRoleRef(role)]; ok {
			p = slices.Clone(p)
			slices.Sort(p)
			perms = strings.Join(p, ",")
		} else {
			perms = "?"
		}
	}
	fe := strings.Join(strings.Fields(forEach), " ")
	refs := tfRefRE.FindAllString(forEach, -1)
	slices.Sort(refs)
	for _, ref := range slices.Compact(refs) {
		if name, ok := strings.CutPrefix(ref, "local."); ok {
			fe += " [" + ref + "=" + strings.Join(strings.Fields(locals[name]), " ") + "]"
		}
	}
	return strings.Join([]string{typ, role, target, member, "for_each=" + fe, "perms=" + perms}, " | ")
}

// tfResource is one Terraform resource block; body is its text between the
// braces, comments blanked.
type tfResource struct{ path, typ, name, body string }

// parseFiles is every resource block in files, in path order, and every
// module directory's locals (directory → name → expression). What it cannot
// read is a finding.
func (s *iamScan) parseFiles(files map[string]string) ([]tfResource, map[string]map[string]string) {
	var out []tfResource
	locals := map[string]map[string]string{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasSuffix(p, ".tf") {
			s.failf("%s: a Terraform file in a syntax this test does not read: write it as .tf, or extend this test", p)
			continue
		}
		clean, braces, err := lexHCL(files[p])
		if err != nil {
			s.failf("%s: %v: a file this test cannot read may hold a grant it cannot see", p, err)
			continue
		}
		blocks, err := topBlocks(clean, braces)
		if err != nil {
			s.failf("%s: %v: a file this test cannot read may hold a grant it cannot see", p, err)
			continue
		}
		dir := path.Dir(p)
		var resources, modules int
		for _, b := range blocks {
			switch b.typ {
			case "resource":
				if len(b.labels) != 2 {
					s.failf("%s: a resource block with labels %q", p, b.labels)
					continue
				}
				resources++
				out = append(out, tfResource{path: p, typ: b.labels[0], name: b.labels[1], body: b.body})
			case "module":
				modules++
				s.checkModule(p, b, locals)
			case "locals":
				if locals[dir] == nil {
					locals[dir] = map[string]string{}
				}
				for _, k := range attrNames(b.body) {
					locals[dir][k] = field(b.body, k)
				}
			case "data", "variable", "output", "terraform", "provider", "moved", "removed", "import", "check":
			default:
				s.failf("%s: a top-level %q block, a kind this test does not know", p, b.typ)
			}
		}
		// The cross-check of the parser itself: every resource and module
		// keyword in the file is a block it handled.
		if n := len(resourceKeywordRE.FindAllString(clean, -1)); n != resources {
			s.failf("%s: %d resource keyword(s) but %d resource block(s) read: a resource this test cannot read may hold a grant it cannot see", p, n, resources)
		}
		if n := len(moduleKeywordRE.FindAllString(clean, -1)); n != modules {
			s.failf("%s: %d module keyword(s) but %d module block(s) read", p, n, modules)
		}
	}
	return out, locals
}

var (
	resourceKeywordRE = regexp.MustCompile(`(?m)^\s*resource(?:\s+["A-Za-z_]|")`)
	moduleKeywordRE   = regexp.MustCompile(`(?m)^\s*module(?:\s+["A-Za-z_]|")`)
)

// checkModule is one module call: its source must be one of the modules
// this test scans (anything else could grant what it likes), and what it
// passes as a member list — the people's or the viewers' — must be one.
func (s *iamScan) checkModule(p string, b hclBlock, locals map[string]map[string]string) {
	src := unquote(field(b.body, "source"))
	target := path.Join(path.Dir(p), src)
	if !strings.HasPrefix(src, "../") || !strings.HasPrefix(target, "modules/") || strings.Contains(strings.TrimPrefix(target, "modules/"), "/") {
		s.failf("%s: module %q has source %q, which is not one of the modules this test scans: whatever it grants is unread", p, strings.Join(b.labels, " "), src)
	}
	for _, k := range []string{"operators", "launchers", "admins", "budget_admins", "viewers"} {
		v := field(b.body, k)
		if v == "" {
			continue
		}
		if !memberVars[v] && !memberSet(v, locals[path.Dir(p)]) {
			s.failf("%s: module %q passes %s = %s, which is not a member list this test reads (memberVars): the module grants that set whatever it grants its members", p, strings.Join(b.labels, " "), k, v)
		}
	}
}

// hclBlock is one top-level block: its type, its labels and its body.
type hclBlock struct {
	typ    string
	labels []string
	body   string
}

// lexHCL is src with every comment (#, // and /* */) and every heredoc's
// text blanked, newlines kept so offsets and lines stay, and the offsets of
// the braces that are structure: not inside a string or an interpolation.
func lexHCL(src string) (string, []int, error) {
	b := []byte(src)
	blank := func(from, to int) {
		for k := from; k < to; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	type frame struct {
		str   bool // a quoted string, or else an interpolation's code
		depth int  // an interpolation's own open braces
	}
	var stack []frame
	var braces []int
	at := func(i int, s string) bool { return bytes.HasPrefix(b[i:], []byte(s)) }
	for i := 0; i < len(b); {
		c := b[i]
		if n := len(stack); n > 0 && stack[n-1].str {
			switch {
			case c == '\\':
				i += 2
			case c == '"':
				stack = stack[:n-1]
				i++
			case at(i, "$${") || at(i, "%%{"):
				i += 3
			case at(i, "${") || at(i, "%{"):
				stack = append(stack, frame{})
				i += 2
			case c == '\n':
				return "", nil, fmt.Errorf("line %d: a string that does not end on its line", 1+bytes.Count(b[:i], []byte("\n")))
			default:
				i++
			}
			continue
		}
		switch {
		case c == '#' || at(i, "//"):
			j := bytes.IndexByte(b[i:], '\n')
			if j < 0 {
				j = len(b) - i
			}
			blank(i, i+j)
			i += j
		case at(i, "/*"):
			j := bytes.Index(b[i+2:], []byte("*/"))
			if j < 0 {
				return "", nil, fmt.Errorf("a /* comment that does not end")
			}
			blank(i, i+2+j+2)
			i += 2 + j + 2
		case c == '"':
			stack = append(stack, frame{str: true})
			i++
		case at(i, "<<"):
			m := heredocRE.FindSubmatch(b[i:])
			if m == nil {
				return "", nil, fmt.Errorf("line %d: a << this test does not read", 1+bytes.Count(b[:i], []byte("\n")))
			}
			end := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(string(m[1])) + `[ \t]*$`).FindIndex(b[i+len(m[0]):])
			if end == nil {
				return "", nil, fmt.Errorf("a heredoc %s that does not end", m[1])
			}
			stop := i + len(m[0]) + end[1]
			blank(i, stop)
			i = stop
		case c == '{' || c == '}':
			if n := len(stack); n > 0 {
				switch {
				case c == '{':
					stack[n-1].depth++
				case stack[n-1].depth == 0:
					stack = stack[:n-1] // back into the string
				default:
					stack[n-1].depth--
				}
			} else {
				braces = append(braces, i)
			}
			i++
		default:
			i++
		}
	}
	if len(stack) != 0 {
		return "", nil, fmt.Errorf("a string or interpolation that does not end")
	}
	return string(b), braces, nil
}

var heredocRE = regexp.MustCompile(`^<<-?([A-Za-z_][A-Za-z0-9_-]*)\r?\n`)

// topBlocks splits lexed text into its top-level blocks. Anything at the
// top level that is not a block header followed by its body is an error:
// there is nowhere for a grant to hide in text this does not read.
func topBlocks(clean string, braces []int) ([]hclBlock, error) {
	var out []hclBlock
	depth, prev, open := 0, 0, 0
	var header string
	for _, p := range braces {
		if clean[p] == '{' {
			if depth == 0 {
				header, open = clean[prev:p], p
			}
			depth++
			continue
		}
		depth--
		if depth < 0 {
			return nil, fmt.Errorf("line %d: a } with no {", 1+strings.Count(clean[:p], "\n"))
		}
		if depth > 0 {
			continue
		}
		m := blockHeaderRE.FindStringSubmatch(header)
		if m == nil {
			return nil, fmt.Errorf("line %d: %q is not a block header this test reads", 1+strings.Count(clean[:open], "\n"), strings.TrimSpace(header))
		}
		var labels []string
		for _, l := range blockLabelRE.FindAllStringSubmatch(m[2], -1) {
			labels = append(labels, l[1]+l[2])
		}
		out = append(out, hclBlock{typ: m[1], labels: labels, body: clean[open+1 : p]})
		prev = p + 1
	}
	if depth != 0 {
		return nil, fmt.Errorf("a block that does not end")
	}
	if rest := strings.TrimSpace(clean[prev:]); rest != "" {
		return nil, fmt.Errorf("%q after the last block", rest)
	}
	return out, nil
}

var (
	blockHeaderRE = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_-]*)((?:[ \t]+(?:"[^"\n]*"|[A-Za-z_][A-Za-z0-9_-]*))*)[ \t]*$`)
	blockLabelRE  = regexp.MustCompile(`"([^"\n]*)"|([A-Za-z_][A-Za-z0-9_-]*)`)
)

// topLevel is a block body with its nested blocks' and literals' insides
// blanked, offsets kept: the text where its own attributes are.
func topLevel(body string) string {
	_, braces, err := lexHCL(body)
	if err != nil {
		return ""
	}
	b := []byte(body)
	depth, open := 0, 0
	for _, p := range braces {
		if b[p] == '{' {
			if depth == 0 {
				open = p
			}
			depth++
			continue
		}
		depth--
		if depth == 0 {
			for k := open + 1; k < p; k++ {
				if b[k] != '\n' {
					b[k] = ' '
				}
			}
		}
	}
	return string(b)
}

// nestedBlocks is the bodies of a block body's nested blocks named name.
func nestedBlocks(body, name string) []string {
	_, braces, err := lexHCL(body)
	if err != nil {
		return nil
	}
	var out []string
	depth, open := 0, 0
	for _, p := range braces {
		if body[p] == '{' {
			if depth == 0 {
				open = p
			}
			depth++
			continue
		}
		depth--
		if depth == 0 {
			line := body[strings.LastIndexByte(body[:open], '\n')+1 : open]
			if strings.TrimSpace(line) == name {
				out = append(out, body[open+1:p])
			}
		}
	}
	return out
}

// attrNames is the attributes a block body sets at its own level.
func attrNames(body string) []string {
	var out []string
	for _, m := range attrNameRE.FindAllStringSubmatch(topLevel(body), -1) {
		out = append(out, m[1])
	}
	return out
}

var attrNameRE = regexp.MustCompile(`(?m)^\s*([A-Za-z_][A-Za-z0-9_-]*)\s*=[^=]`)

// runsBucketSources are the expressions that are the runs bucket in the
// modules: the installation module's own resource, and the bucket the
// installation's outputs hand the other modules.
var runsBucketSources = map[string]bool{
	"google_storage_bucket.runs.name": true,
	"var.runs_bucket":                 true,
	"var.installation.runs_bucket":    true,
}

// otherBucketSources are the bucket-level grants' other buckets, named one by
// one so that the runs bucket is not the only expression this test knows
// what to do with: the installation's Terraform state bucket, which holds no
// object at a fugaro/ root (the creation fact and the delete list are in the
// runs bucket alone), and the front door's store D935 moves the token records
// into, whose whole content is the front door's own account's and which holds
// no fugaro/ root either. Any other expression is a bucket this test cannot
// identify, which is a finding: a grant on the runs bucket under a name the
// scan does not know — a literal, a local, a new variable — would otherwise
// be the one shape that passes the assertion by being unreadable.
var otherBucketSources = map[string]bool{
	"var.state_bucket": true,
	"google_storage_bucket.mcpauth_store[0].name": true,
}

// customRolePermissions maps every custom role the modules define to its
// permissions, under two names: the resource it is (the modules refer to it
// as google_project_iam_custom_role.launcher.name, say) and the last segment
// of its role_id (var.installation.role_ids.launcher, say, which is how the
// repository module reaches the installation's roles). Two roles under one
// name is a finding: which of them a grant means would be a guess.
func (s *iamScan) customRolePermissions(resources []tfResource) map[string][]string {
	roles := map[string][]string{}
	add := func(r tfResource, k string, perms []string) {
		if old, ok := roles[k]; ok && !slices.Equal(old, perms) {
			s.failf("%s: %s: two custom roles answer to %q, so which one a grant names is a guess", r.path, r.name, k)
		}
		roles[k] = perms
	}
	for _, r := range resources {
		if r.typ != "google_project_iam_custom_role" && r.typ != "google_organization_iam_custom_role" {
			continue
		}
		perms, ok := stringList(r.body, "permissions")
		if !ok {
			s.failf("%s: %s is a custom role whose permissions this test cannot read", r.path, r.name)
		}
		key := r.typ + "." + r.name
		add(r, key, perms)
		id := lastSegment(unquote(field(r.body, "role_id")))
		if id != "" {
			add(r, id, perms)
		}
		for lit, ref := range literalRoleIDs {
			if ref != key {
				continue
			}
			// The mapping has to be the resource it names: the role_id this
			// resource carries must end in the literal id (fugaroLauncher
			// and var.names.role_ids.launcher's last segment, launcher).
			if id == "" || !strings.HasSuffix(roleIDKey(lit), roleIDKey(id)) {
				s.failf("%s: %s has role_id %q, but literalRoleIDs maps the id %q to it: the id a grant names and the role the module creates have to agree",
					r.path, r.name, id, lit)
				continue
			}
			add(r, lit, perms)
		}
	}
	return roles
}

// literalRoleIDs are the role ids a grant names as a literal, and the custom
// role resource that creates each, for the roles whose role_id the module
// takes from var.names.role_ids.*: the value is a Go constant written into the
// root's tfvars (internal/infra's RoleLauncher, RoleBuildSubmitter and
// RoleTagMover), so the Terraform text carries only the variable. The
// installation module's two literal grants of fugaroLauncher and
// fugaroBuildSubmitter are Task 1.5's step 5; fugaroTagMover's is B6's (the
// project's build identity's tag mover on the shared registry), which spells
// the same role the repository module reads from var.installation.role_ids. The
// mapping is stated here and checked against the resource's own role_id
// above, so mapping an id to the wrong resource is a finding rather than a
// grant read against another role's permissions. The roles whose role_id is a
// literal — fugaroHistory and Task 1.5's two deployer roles — need no entry:
// the scan reads their id from the resource itself.
var literalRoleIDs = map[string]string{
	"fugaroLauncher":       "google_project_iam_custom_role.launcher",
	"fugaroBuildSubmitter": "google_project_iam_custom_role.build_submitter",
	"fugaroTagMover":       "google_project_iam_custom_role.tag_mover",
}

// roleIDKey is a role id compared the way the two spellings differ: the
// module's variable is a last segment (build_submitter) and the id a grant
// names is the id itself (fugaroBuildSubmitter).
func roleIDKey(id string) string { return strings.ToLower(strings.ReplaceAll(id, "_", "")) }

// peopleVars are the variables a set of people is built from: the only
// member sets the modules may grant an unconditioned write on the runs
// bucket to (operators hold the bucket's root by design, SECURITY.md:56, and
// the launchers' own write is conditioned), as a module reads them and as
// the repository module reads the installation's. checkModule holds every
// module call to passing a set of people where a module expects one.
var peopleVars = map[string]bool{
	"var.operators": true, "var.launchers": true, "var.admins": true, "var.budget_admins": true,
	"var.installation.operators": true, "var.installation.launchers": true,
}

// memberVars are the member lists a module call may be handed: the people's,
// and the viewer list (RS4 of docs/roles-scopes, roles.md §4), which is a
// member list of its own and holds a read of the runs and their logs. The
// split is the point of the two maps: checkModule reads memberVars — a call
// that passes viewers is passing a list the modules mean to read — while
// memberSet, and so the write exemption of checkRunAccountGrant and
// checkBucketGrant, reads peopleVars alone. An unconditioned write role
// granted to toset(var.viewers) is therefore a finding rather than the
// operators' own documented limit: a viewer's every grant is read-only, and
// the storage rules that read the operators' grant are not a reason for it.
var memberVars = map[string]bool{
	"var.operators": true, "var.launchers": true, "var.admins": true, "var.budget_admins": true,
	"var.installation.operators": true, "var.installation.launchers": true,
	"var.viewers": true,
}

// peopleSet reports whether a for_each expression is a set of people:
// the variables in peopleVars, directly or through a locals block. A
// reference to anything else — a service account, a literal, a variable this
// test does not know — is not one, so each.value over it is not a person.
func peopleSet(expr string, locals map[string]string) bool {
	return knownSetDepth(expr, locals, peopleVars, 0)
}

// memberSet is peopleSet over the member lists a module call may be handed
// (memberVars): the same expression, read for what a call passes rather than
// for what a grant may write.
func memberSet(expr string, locals map[string]string) bool {
	return knownSetDepth(expr, locals, memberVars, 0)
}

// knownSetDepth reads expr against the member variables known: the sets of
// people as a write exemption and as a module call's argument are the same
// expression read against different lists.
func knownSetDepth(expr string, locals map[string]string, known map[string]bool, depth int) bool {
	expr = strings.TrimSpace(expr)
	// A quoted member anywhere in the expression makes it not a set of
	// people, whatever variables it also names: setunion(toset(var.operators),
	// toset(["serviceAccount:job@…"])) is the operators and a service
	// account, and each.value over it is whichever member the grant is for.
	// Every set of people in the modules is built from variables and locals
	// alone.
	if strings.Contains(expr, `"`) {
		return false
	}
	refs := tfRefRE.FindAllString(expr, -1)
	if len(refs) == 0 || depth > 8 {
		return false
	}
	for _, ref := range refs {
		switch {
		case strings.HasPrefix(ref, "local."):
			v, ok := locals[strings.TrimPrefix(ref, "local.")]
			if !ok || !knownSetDepth(v, locals, known, depth+1) {
				return false
			}
		case known[ref]:
		default:
			return false // a service account, or a variable nothing here knows
		}
	}
	return true // every reference is one of the known member sets
}

// tfRefRE reads the references a Terraform expression makes: a variable, a
// local, a resource.
var tfRefRE = regexp.MustCompile(`\b(?:var|local|data|google_[a-z0-9_]+|each)\.[a-z0-9_.\[\]-]+`)

// roleKind is what a role can do to the runs bucket: write it, read it,
// or nothing this test is about.
type roleKind int

const (
	roleOther   roleKind = iota // a role of another API: it cannot reach storage
	roleRead                    // storage reads, which take nothing from the bucket policy
	roleWrite                   // storage writes, which are the whole question
	roleUnknown                 // a role this test cannot resolve
)

var (
	storageWriteRoles = map[string]bool{
		"roles/storage.objectAdmin": true, "roles/storage.objectUser": true, "roles/storage.objectCreator": true,
		"roles/storage.admin": true, "roles/storage.legacyBucketOwner": true, "roles/storage.legacyBucketWriter": true,
		"roles/owner": true, "roles/editor": true,
	}
	storageReadRoles = map[string]bool{
		"roles/storage.objectViewer": true, "roles/storage.legacyBucketReader": true, "roles/storage.legacyObjectReader": true,
		"roles/storage.objectLister": true,
	}
)

// classifyRole resolves a role reference: a standard role by name, a custom
// role the modules define by its permissions (only a storage permission
// matters here — a custom role without one cannot write the bucket), and
// everything else by whether it names storage at all. A reference this test
// cannot resolve is roleUnknown, which is a finding wherever it is used.
func classifyRole(role string, roles map[string][]string) roleKind {
	role = strings.TrimSpace(role)
	switch {
	case role == "":
		return roleUnknown
	case strings.HasPrefix(role, `"`):
		return classifyRole(unquote(role), roles)
	case storageWriteRoles[role]:
		return roleWrite
	case storageReadRoles[role]:
		return roleRead
	case strings.HasPrefix(role, "roles/"):
		if strings.Contains(role, "storage") {
			return roleUnknown // a storage role this test has not classified
		}
		return roleOther
	}
	perms, ok := roles[customRoleRef(role)]
	if !ok {
		return roleUnknown
	}
	kind := roleOther
	for _, p := range perms {
		if !strings.HasPrefix(p, "storage.") {
			continue
		}
		if storageNeutralPerms[p] {
			continue // neither a read nor a write of anything that exists
		}
		if storageReadPerms[p] {
			if kind == roleOther {
				kind = roleRead
			}
			continue
		}
		return roleWrite // storage.objects.* or storage.buckets.*, minus the reads below
	}
	return kind
}

// storageNeutralPerms are storage permissions that are neither a read nor a
// write path to a bucket that exists: creating a bucket makes a new one, and
// the one name that matters (the runs bucket's) is taken, so a role holding
// this and nothing else in the storage API cannot write the bucket's root.
// Task 1.5's unconditioned deployer role holds exactly this one storage
// permission; adding another to it makes the role a write again, which this
// test then refuses unless the grant carries the fence below.
var storageNeutralPerms = map[string]bool{"storage.buckets.create": true}

// storageReadPerms are the only storage permissions a custom role may hold
// and stay a read: anything else in the storage API (create, delete, update,
// a wildcard) is a write.
var storageReadPerms = map[string]bool{
	"storage.objects.get": true, "storage.objects.list": true,
	"storage.buckets.get": true, "storage.buckets.list": true,
	"storage.objects.getIamPolicy": true, "storage.buckets.getIamPolicy": true,
}

// customRoleRef is a custom role reference as customRolePermissions keys it:
// google_project_iam_custom_role.history[0].name is the resource,
// var.installation.role_ids.build_submitter the role_id's last segment, and
// the literal projects/<project>/roles/<id> Task 1.5's step 5 writes the id —
// a grant whose role the plan knows, so that a plan which creates a deployer
// role can refuse every project grant of a role known only after apply
// (internal/infra/tf, checkGrant). The compute module writes the same literal
// with the id still inside its names object (var.names.link_job_role_id,
// BR5): that variable IS the role_id's last segment, so the interpolation
// resolves to the key customRolePermissions filed the role under.
func customRoleRef(role string) string {
	role = unquote(role)
	// The names object is read first: the .name replacement below eats the
	// "e" of "names", so by then the interpolation is unrecognisable.
	if _, id, ok := strings.Cut(role, "/roles/"); ok {
		if name, ok := strings.CutPrefix(id, "${var.names."); ok {
			if name, ok = strings.CutSuffix(name, "}"); ok {
				return name
			}
		}
	}
	role = strings.ReplaceAll(strings.ReplaceAll(role, "[0]", ""), ".name", "")
	if strings.HasPrefix(role, "google_project_iam_custom_role.") || strings.HasPrefix(role, "google_organization_iam_custom_role.") {
		return role
	}
	if _, id, ok := strings.Cut(role, "/roles/"); ok {
		return id
	}
	return lastSegment(role)
}

// lastSegment is the last dot-separated segment of a Terraform reference.
func lastSegment(s string) string {
	if i := strings.LastIndex(s, "."); i >= 0 {
		return s[i+1:]
	}
	return s
}

// checkBucketGrant is one grant on the runs bucket's own policy: who it is
// to, and whether what they are given can reach the bucket's root.
func (s *iamScan) checkBucketGrant(r tfResource, roles map[string][]string, locals map[string]string) {
	bucket := field(r.body, "bucket")
	switch {
	case runsBucketSources[bucket]:
	case otherBucketSources[bucket]:
		return // another bucket, named above: it holds no fugaro/ root
	default:
		s.failf("%s: %s is a grant on %q, a bucket this test cannot identify: if it is not the runs bucket, name it in otherBucketSources, and if it is, a write grant here may reach %s",
			r.path, r.name, bucket, MarkerObject)
		return
	}
	members, ok := grantMembers(r)
	if !ok {
		s.failf("%s: %s is a grant whose bindings live in a policy_data document this test does not read, so nothing here says who may write %s; use the member or the binding form, or extend this test",
			r.path, r.name, MarkerObject)
		return
	}
	cond := conditionExpr(r.body)
	forEach := field(r.body, "for_each")
	for _, role := range grantRoles(r, roles) {
		kind := classifyRole(role, roles)
		switch kind {
		case roleRead:
			// Nothing to say: the reads the bucket policy already gives.
		case roleWrite:
			s.writes++
			for _, member := range members {
				person := isPersonSet(member, forEach, locals)
				if member == "each.value" && !person {
					s.failf("%s: %s grants %s on the runs bucket over for_each = %s, so each.value is whoever that is, not a set of people: a run's own credential must have no write path to the bucket's root (%s)",
						r.path, r.name, role, forEach, MarkerObject)
				}
				if !person && cond == "" {
					s.failf("%s: %s grants %s on the runs bucket to %q with no condition: only the operators' own identities hold an unconditioned grant there (SECURITY.md:56)",
						r.path, r.name, role, member)
					continue
				}
				if cond != "" && !s.narrowing(cond) {
					s.failf("%s: %s grants %s on the runs bucket and conditions it with %q, which this test does not read as keeping the grant off the bucket's root (%s)",
						r.path, r.name, role, cond, MarkerObject)
					continue
				}
				if !person {
					s.saWrites++
				}
				if cond != "" {
					s.narrowed++
				}
			}
		default:
			s.failf("%s: %s grants %q on the runs bucket, which this test cannot classify as a read or a write grant: classify it here (or drop it) before it ships",
				r.path, r.name, role)
		}
	}
}

// checkProjectGrant is one project-level grant. The project's policy is not
// bounded by the runs bucket's (SECURITY.md:56): a storage write role there
// reaches the bucket's root whatever the bucket says, so no member may hold
// one.
func (s *iamScan) checkProjectGrant(r tfResource, roles map[string][]string, locals map[string]string) {
	rolesOf := grantRoles(r, roles)
	if len(rolesOf) == 0 {
		s.failf("%s: %s is a project-level grant this test cannot read: give it a role, or extend this test", r.path, r.name)
		return
	}
	s.projectGrants++
	for _, role := range rolesOf {
		switch classifyRole(role, roles) {
		case roleWrite:
			// One exception, and it is read rather than assumed: Task 1.5's
			// binding (2) is a project-level grant of a role holding storage
			// writes, and the condition is the whole fence that keeps it off
			// the runs bucket (the managed prefix, which fugaro-runs-<project>
			// does not carry). A write role under any other condition, or
			// under none, is still a finding.
			if why := s.managedPrefixFence(r, role, locals); why != "" {
				s.failf("%s: %s grants the storage write role %s at the project level, where the runs bucket's policy does not bound it (SECURITY.md:56): %s",
					r.path, r.name, role, why)
				continue
			}
			s.fencedWrites++
		case roleUnknown:
			s.failf("%s: %s grants %q at the project level, which this test cannot resolve to what it can do: resolve it here before it ships",
				r.path, r.name, role)
		}
	}
}

// deployerFenceClauses is the fence of each conditioned deployer binding,
// role ID -> its clauses, as installation/deployer.tf writes them (the
// local.deployer_condition_<service> the binding names) and as
// internal/infra/tf builds them (DeployerConditionClauses, which cover_test.go
// pins against the module). It is pinned here too — against the module's own
// text, by TestDeployerFenceClausesAreTheModules — so a widening of any one
// fence is a diff in this file and not only in the package that builds it.
//
// The split into one role per service is what makes this checkable at all: the
// condition a binding carries has to be the fence of the role that binding
// grants, so a storage role bound under, say, the API key's fence is a finding
// rather than a grant read against another role's clauses. Each entry names
// the resource type(s) its role reaches and the reserved managed prefix
// (tf.ManagedPrefix, fmgd-); the five extract forms carry the template the
// design's C6 records — literal text around ONE placeholder, anchored at the
// collection segment the resource's own name follows (C6 marks the grammar
// UNVERIFIED: it is the design's reading of the reference, uncited in this
// tree) — because the segment before that
// name carries a value no plan knows (a project number, a location). The
// multi-placeholder form ("projects/{project}/secrets/{secret}") is not that
// form: it is what the first cut wrote, IAM would refuse the expression and
// stop the owner-run apply, and TestDeployerExtractTemplatesAreTheRecordedForm
// (internal/infra/tf) is what refuses it. The account clause is the module's
// text, interpolation and all.
var deployerFenceClauses = map[string][]string{
	"fugaroDeployerStorage": {
		`(resource.type == "storage.googleapis.com/Bucket" && resource.name.startsWith("projects/_/buckets/fmgd-"))`,
		`(resource.type == "storage.googleapis.com/Object" && resource.name.startsWith("projects/_/buckets/fmgd-"))`,
	},
	"fugaroDeployerSecret": {
		`(resource.type == "secretmanager.googleapis.com/Secret" && resource.name.extract("/secrets/{secret}").startsWith("fmgd-"))`,
	},
	"fugaroDeployerAccount": {
		`(resource.type == "iam.googleapis.com/ServiceAccount" && resource.name.startsWith("projects/${var.project}/serviceAccounts/fmgd-"))`,
	},
	"fugaroDeployerApiKey": {
		`(resource.type == "apikeys.googleapis.com/Key" && resource.name.extract("/keys/{key}").startsWith("fmgd-"))`,
	},
	"fugaroDeployerRepository": {
		`(resource.type == "artifactregistry.googleapis.com/Repository" && resource.name.extract("/repositories/{repository}").startsWith("fmgd-"))`,
	},
	"fugaroDeployerRunJob": {
		`(resource.type == "run.googleapis.com/Job" && resource.name.extract("/jobs/{job}").startsWith("fmgd-"))`,
	},
	"fugaroDeployerSchedulerJob": {
		`(resource.type == "cloudscheduler.googleapis.com/Job" && resource.name.extract("/jobs/{job}").startsWith("fmgd-"))`,
	},
}

// TestDeployerFenceClausesAreTheModules is the pin deployerFenceClauses claims,
// and it reads the module's own text rather than internal/infra/tf's copy of
// it: every one of the seven entries is the fence
// deploy/terraform/gcp/modules/installation/deployer.tf writes for that role,
// clause for clause and in order, and the map holds no role the module does not
// condition.
//
// Without it six of the seven entries are data nothing compares: only
// fugaroDeployerStorage holds a storage write, so only its entry is ever reached
// by managedPrefixFence (the other six are not project-level write grants this
// scan counts at all), and a fence recorded here that the module does not write
// — the rejected multi-placeholder extract form, say — would read as a guard
// while admitting nothing.
func TestDeployerFenceClausesAreTheModules(t *testing.T) {
	src, ok := moduleFiles(t)["modules/installation/deployer.tf"]
	if !ok {
		t.Fatal("deploy/terraform/gcp/modules/installation/deployer.tf is not among the module files")
	}
	// The module's locals: deployer_condition_<suffix> = join(" || ", [ ... ]),
	// each clause an HCL string literal whose own quotes the file escapes.
	joinRE := regexp.MustCompile(`(?s)deployer_condition_([a-z0-9_]+)\s*=\s*join\(" \|\| ", \[(.*?)\]\)`)
	clauseRE := regexp.MustCompile(`"((?:[^"\\]|\\.)*resource\.type(?:[^"\\]|\\.)*)"`)
	locals := map[string][]string{}
	for _, jm := range joinRE.FindAllStringSubmatch(src, -1) {
		var clauses []string
		for _, c := range clauseRE.FindAllStringSubmatch(jm[2], -1) {
			clause, err := strconv.Unquote(`"` + c[1] + `"`)
			if err != nil {
				t.Fatalf("unquoting the clause %q: %v", c[1], err)
			}
			clauses = append(clauses, clause)
		}
		if len(clauses) == 0 {
			t.Errorf("deployer.tf's local deployer_condition_%s is not a join of clause literals", jm[1])
		}
		if _, dup := locals["deployer_condition_"+jm[1]]; dup {
			t.Errorf("deployer.tf declares deployer_condition_%s twice", jm[1])
		}
		locals["deployer_condition_"+jm[1]] = clauses
	}
	roles := tf.DeployerServiceRoles()
	if len(deployerFenceClauses) != len(roles) {
		t.Errorf("this test records %d fences and the module conditions %d roles, want one fence per role", len(deployerFenceClauses), len(roles))
	}
	for role := range deployerFenceClauses {
		if !slices.Contains(roles, role) {
			t.Errorf("this test records a fence for %s, which is not one of the deployer's conditioned roles", role)
		}
	}
	for _, role := range roles {
		name := "deployer_condition_" + strings.ToLower(strings.TrimPrefix(role, "fugaroDeployer"))
		got, ok := locals[name]
		if !ok {
			t.Errorf("deployer.tf has no local.%s, and this test records the fence of %s", name, role)
			continue
		}
		delete(locals, name)
		if want := deployerFenceClauses[role]; !slices.Equal(got, want) {
			t.Errorf("deployer.tf's %s fence is\n%v\nand the fence this test records for %s is\n%v", name, got, role, want)
		}
	}
	for name := range locals {
		t.Errorf("deployer.tf declares %s, which is no conditioned deployer role's fence", name)
	}
}

// managedPrefixFence is why a project-level grant of a write role is admitted,
// or "" when it is the conditioned deployer binding exactly: the grant's role
// must be one of the seven conditioned deployer roles, the condition must be a
// module local this scan can resolve, that local must be a join(" || ", [...])
// of exactly that role's clauses in deployerFenceClauses (not another
// service's — a fence read off the wrong role says nothing about this one),
// every clause must carry a resource.type term (a clause with none applies to
// every type the role reaches), and every storage clause must name a prefix
// under the reserved managed prefix. A fence that fails any of these is a
// sentence saying which, and the caller reports it.
func (s *iamScan) managedPrefixFence(r tfResource, role string, locals map[string]string) string {
	if r.typ != "google_project_iam_member" {
		return "this scan reads the fence on the member form alone, and this is a " + r.typ
	}
	// The role's own ID: the last path segment of projects/<project>/roles/<id>
	// (not lastSegment, which cuts at a dot for resource references, and this
	// role carries ${var.project}).
	id := unquote(role)
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	want, known := deployerFenceClauses[id]
	if !known {
		return fmt.Sprintf("its role is %s, which is not one of the conditioned deployer roles this test knows (deployerFenceClauses)", id)
	}
	expr := conditionExpr(r.body)
	if expr == "" {
		return "it carries no condition"
	}
	local, ok := strings.CutPrefix(expr, "local.")
	if !ok {
		return fmt.Sprintf("its condition is %q, not a module local this scan can resolve", expr)
	}
	resolved := strings.Join(strings.Fields(locals[local]), " ")
	if resolved == "" {
		return fmt.Sprintf("its condition is local.%s, which this scan cannot resolve", local)
	}
	clauses, ok := joinClauses(resolved)
	if !ok {
		return fmt.Sprintf("its condition is %q, not a join of clause literals", resolved)
	}
	if !slices.Equal(clauses, want) {
		return fmt.Sprintf("its condition is not the fence this test knows for %s (deployerFenceClauses), clause for clause", id)
	}
	for _, c := range clauses {
		if !strings.Contains(c, `resource.type == "`) {
			return fmt.Sprintf("clause %q carries no resource.type term, so it applies to every type the role reaches", c)
		}
		if strings.Contains(c, "storage.googleapis.com/") && !strings.Contains(c, "projects/_/buckets/"+tf.ManagedPrefix) {
			return fmt.Sprintf("storage clause %q does not name the reserved prefix %s, so it can reach the runs bucket", c, tf.ManagedPrefix)
		}
	}
	return ""
}

// joinRE is a join(" || ", [ ... ]) expression, its list's text captured;
// clauseLitRE a Terraform string literal inside it, escapes and all.
var (
	joinRE      = regexp.MustCompile(`^join\(" \|\| ", \[(.*)\]\)$`)
	clauseLitRE = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// joinClauses is the elements of a join(" || ", [ ... ]) of string literals,
// unquoted: the shape the module writes its fence in. ok is false for
// anything else, which is a finding wherever it is used as a condition.
func joinClauses(expr string) ([]string, bool) {
	m := joinRE.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return nil, false
	}
	var out []string
	for _, lit := range clauseLitRE.FindAllString(m[1], -1) {
		c, err := strconv.Unquote(lit)
		if err != nil {
			return nil, false
		}
		out = append(out, c)
	}
	return out, len(out) > 0
}

// narrowing is whether a condition expression keeps a grant off the bucket's
// root: one of the condition variables the Go side builds — the input byte
// for byte to the modules (internal/infra/spec.go:652 and :809 build the
// job's and the build's from gcp.BucketCondition, installation/iam.tf's
// lifecycle precondition pins the launcher's to gcp.LauncherBucketCondition,
// and the prefixes all three hold are asserted at the top of the test
// above) — or a literal startsWith naming a prefix under objects/.
//
// "true" is a condition and narrows nothing; a variable nothing here knows
// could be anything. Neither is one.
func (s *iamScan) narrowing(expr string) bool {
	expr = strings.TrimSpace(expr)
	if narrowingConditions[expr] {
		s.conditions[expr]++
		return true
	}
	ms := startsWithRE.FindAllStringSubmatch(expr, -1)
	if len(ms) == 0 {
		return false
	}
	for _, m := range ms {
		if m[2] == "" {
			return false // the bucket's root itself, where the marker is
		}
	}
	return true
}

// narrowingConditions are the condition expressions the Go side builds: the
// job account's, the build account's and the launchers'. A condition that
// differs is a different binding, and one this test has not been taught to
// read.
var narrowingConditions = map[string]bool{
	"var.workflow.bucket_condition.expression":   true,
	"var.repo.build_bucket_condition.expression": true,
	"var.launcher_bucket_condition.expression":   true,
	// gcp.ProjectBucketCondition, set by internal/infra/projectjobs.go.
	"var.job.bucket_condition.expression": true,
	// One repository's records condition, which the installation's input
	// carries per repository (gcp.CatalogRecordsCondition, internal/backend/
	// gcp): the project's catalog check job writes one repository's check
	// state beside its build records, under builds/<slug>/catalog/. That the
	// bytes this names are the narrow ones is asserted above, on the builder
	// itself.
	"each.value.records_condition.expression": true,
	// The reports job's write grant (slice P, ruling E4): the module is handed
	// gcp.ReportsWriteCondition, the objects under reports/ joined to the
	// listing of reports/ itself. That the bytes this names are the narrow ones
	// — one prefix, never the bucket's root — is asserted above, on the builder
	// itself, and the module's own plan is read by the installation root's test.
	"var.reports.write_condition.expression": true,
	// The credentials service's own account's grant on the runs bucket (RS3,
	// D3613, F18), the one write grant in the tree whose condition lives in
	// the MODULE rather than in a tfvars variable: the bucket it names is the
	// module's own var.runs_bucket, and the condition is a constant of the
	// module (the four run roots, no repository) rather than a value the
	// deploy computes, so there is no variable to hand in and no tfvars key
	// for an installation's on-disk vars to be missing. The bytes are a plain
	// literal in modules/installation/credentials.tf (the local
	// credentials_runs_condition), pinned by deploy/terraform's
	// TestCredentialsServiceRunsGrantIsTheFourRoots and by
	// internal/infra/tf's credentialsRunsBucketGrant, which reads the same
	// four prefixes back off the plan. What it narrows to is what the scan
	// needs: the four run roots, never the bucket's root, where the creation
	// fact lives.
	"local.credentials_runs_condition": true,
	// The licence renewal job's write grant (plan K4.2): the module is handed
	// gcp.LicenceWriteCondition, the ONE object the job renews and not a prefix
	// at all. That the bytes this names are the narrow ones is asserted above,
	// on the builder itself (internal/backend/gcp), the cover compares them
	// byte for byte for a plan, and the installation root's tftest reads which
	// grant carries them.
	"var.licence.write_condition.expression": true,
}

// grantMembers is who a grant is to: the member attribute, or the members of
// the binding form. ok is false for a grant whose bindings this test cannot
// read (the policy form's policy_data document).
func grantMembers(r tfResource) (members []string, ok bool) {
	if m := field(r.body, "member"); m != "" {
		return []string{m}, true
	}
	if m := field(r.body, "members"); m != "" {
		ms, ok := stringList(r.body, "members")
		if !ok {
			return nil, false
		}
		return ms, true
	}
	return nil, false
}

// grantRoles is a grant's roles: the role attribute, or every value of the
// for_each when the role is each.value over a map literal (the repository
// module's build grants two roles from one block: a log writer and the
// installation's build submitter).
func grantRoles(r tfResource, roles map[string][]string) []string {
	if rs := field(r.body, "roles"); rs != "" {
		if list, ok := stringList(r.body, "roles"); ok {
			return list
		}
		return []string{rs}
	}
	role := field(r.body, "role")
	if role == "" {
		return nil
	}
	if role != "each.value" {
		return []string{role}
	}
	if values, ok := mapValues(field(r.body, "for_each")); ok {
		return values
	}
	return []string{role}
}

// mapValues is the values of a Terraform map literal, one per key: the
// for_each a grant takes its roles from. A conditional whose branches are map
// literals — a gate that empties the map when its feature is off — contributes
// the values of whichever branch holds a map, so the roles stay resolvable.
// ok is false for anything else.
func mapValues(expr string) ([]string, bool) {
	expr = strings.TrimSpace(expr)
	if yes, no, ok := ternary(expr); ok {
		a, aok := mapValues(yes)
		b, bok := mapValues(no)
		if !aok && !bok {
			return nil, false
		}
		return append(append([]string{}, a...), b...), true
	}
	if !strings.HasPrefix(expr, "{") || !strings.HasSuffix(expr, "}") {
		return nil, false
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(expr, "{"), "}"), "\n") {
		if i := strings.Index(l, "#"); i >= 0 {
			l = l[:i]
		}
		if _, v, ok := strings.Cut(l, "="); ok {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out, len(out) > 0
}

// ternary splits a conditional at its top-level ? and :, so a gate that
// empties a for_each when a feature is off still yields the branch that holds
// the map. ok is false when expr is not a conditional.
func ternary(expr string) (yes, no string, ok bool) {
	q, colon, nest := -1, -1, 0
	walkExpr(expr, 0, func(i, depth int) bool {
		if depth != 0 {
			return true
		}
		switch expr[i] {
		case '?':
			if q < 0 {
				q = i
			} else {
				nest++
			}
		case ':':
			switch {
			case nest > 0:
				nest--
			case q >= 0:
				colon = i
				return false
			}
		}
		return true
	})
	if q < 0 || colon < 0 {
		return "", "", false
	}
	return strings.TrimSpace(expr[q+1 : colon]), strings.TrimSpace(expr[colon+1:]), true
}

// isPersonSet is whether a member is one of the operators', launchers' or
// viewers' own identities: each.value over a set of people, or a variable that
// is one.
func isPersonSet(member, forEach string, locals map[string]string) bool {
	if member == "each.value" {
		return peopleSet(forEach, locals)
	}
	return peopleVars[member]
}

// stringList is a Terraform list literal's elements, a quoted one unquoted
// and a reference as written, and whether the value was a list literal at
// all: a members list of references is as much a list as one of strings.
func stringList(body, key string) ([]string, bool) {
	v := field(body, key)
	if !strings.HasPrefix(v, "[") || !strings.HasSuffix(v, "]") {
		return nil, false
	}
	var out []string
	for _, e := range splitTop(v[1 : len(v)-1]) {
		e = strings.TrimSpace(e)
		switch {
		case e == "":
		case len(e) >= 2 && e[0] == '"' && e[len(e)-1] == '"' && !strings.Contains(e[1:len(e)-1], `"`):
			out = append(out, e[1:len(e)-1])
		default:
			out = append(out, e)
		}
	}
	return out, true
}

// splitTop splits an expression at its own commas, not those inside a
// string, a call, a list or a map.
func splitTop(s string) []string {
	var out []string
	start := 0
	walkExpr(s, 0, func(i int, depth int) bool {
		if depth == 0 && s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
		return true
	})
	return append(out, s[start:])
}

// exprEnd is where the expression starting at from ends: the first newline
// outside a string, a call, a list or a map.
func exprEnd(s string, from int) int {
	end := len(s)
	walkExpr(s, from, func(i int, depth int) bool {
		if depth <= 0 && s[i] == '\n' {
			end = i
			return false
		}
		return true
	})
	return end
}

// walkExpr calls fn on each byte of s from from that is outside any string,
// with the bracket depth there, until fn returns false.
func walkExpr(s string, from int, fn func(i, depth int) bool) {
	type frame struct {
		str   bool
		depth int
	}
	var stack []frame
	depth := 0
	for i := from; i < len(s); i++ {
		c := s[i]
		if n := len(stack); n > 0 {
			top := &stack[n-1]
			switch {
			case top.str && c == '\\':
				i++
			case top.str && c == '"':
				stack = stack[:n-1]
			case top.str && (strings.HasPrefix(s[i:], "$${") || strings.HasPrefix(s[i:], "%%{")):
				i += 2
			case top.str && (strings.HasPrefix(s[i:], "${") || strings.HasPrefix(s[i:], "%{")):
				stack = append(stack, frame{})
				i++
			case !top.str && c == '"':
				stack = append(stack, frame{str: true})
			case !top.str && c == '{':
				top.depth++
			case !top.str && c == '}':
				if top.depth == 0 {
					stack = stack[:n-1]
				} else {
					top.depth--
				}
			}
			continue
		}
		switch c {
		case '"':
			stack = append(stack, frame{str: true})
			continue
		case '(', '[', '{':
			depth++
			continue
		case ')', ']', '}':
			depth--
			continue
		}
		if !fn(i, depth) {
			return
		}
	}
}

// conditionExpr is a grant's condition expression, "" when it has none or
// when its condition is not a plain condition block this test reads (a
// dynamic one, say): no condition read is the strict reading.
func conditionExpr(body string) string {
	blocks := nestedBlocks(body, "condition")
	if len(blocks) != 1 {
		return ""
	}
	return field(blocks[0], "expression")
}

// field is one attribute of a block body at the body's own level (not a
// nested block's), its whole expression however many lines it spans; ""
// when the body does not set it.
func field(body, key string) string {
	re, ok := fieldREs[key]
	if !ok {
		re = regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(key) + `[ \t]*=[ \t]*`)
		fieldREs[key] = re
	}
	loc := re.FindStringIndex(topLevel(body))
	if loc == nil || (loc[1] < len(body) && body[loc[1]] == '=') {
		return ""
	}
	return strings.TrimSpace(body[loc[1]:exprEnd(body, loc[1])])
}

// unquote drops the quotes of a Terraform string attribute.
func unquote(s string) string { return strings.Trim(s, `"`) }

// fieldREs are field's patterns, one per attribute name. The tests that use
// them do not run in parallel.
var fieldREs = map[string]*regexp.Regexp{}

// Budget.Check is the one rule the write and the read share: an amount in
// [MinBudgetAmount, MaxBudgetAmount] whole units of its currency, and a
// currency of exactly three ASCII uppercase letters (the ISO 4217 code
// shape). The rows on each side of each bound are the ones a mutation of the
// bound moves; the probes are the values a review read back as a valid
// budget before the rule existed.
func TestBudgetCheck(t *testing.T) {
	for _, b := range []Budget{
		{Amount: MinBudgetAmount, Currency: "USD"},
		{Amount: MaxBudgetAmount, Currency: "EUR"},
		{Amount: 50, Currency: "JPY"},
		{Amount: 7, Currency: "AZZ"},
	} {
		if err := b.Check(); err != nil {
			t.Errorf("%+v.Check() = %v, want nil", b, err)
		}
	}
	for name, b := range map[string]Budget{
		"an amount of 0":         {Amount: 0, Currency: "USD"},
		"a negative amount":      {Amount: -1, Currency: "USD"},
		"one above the ceiling":  {Amount: MaxBudgetAmount + 1, Currency: "USD"},
		"the largest int64":      {Amount: 9223372036854775807, Currency: "USD"},
		"no currency":            {Amount: 7},
		"a lower-case currency":  {Amount: 7, Currency: "usd"},
		"a mixed-case currency":  {Amount: 7, Currency: "Usd"},
		"two letters":            {Amount: 7, Currency: "US"},
		"four letters":           {Amount: 7, Currency: "USDX"},
		"the probe XXXXXXXX\\n":  {Amount: 7, Currency: "XXXXXXXX\n"},
		"a newline inside":       {Amount: 7, Currency: "U\nS"},
		"a trailing newline":     {Amount: 7, Currency: "US\n"},
		"a digit":                {Amount: 7, Currency: "US1"},
		"a letter outside ASCII": {Amount: 7, Currency: "\u00dcS"},
		"a byte just before A":   {Amount: 7, Currency: "@SD"},
		"a byte just after Z":    {Amount: 7, Currency: "US["},
		"a space":                {Amount: 7, Currency: "US "},
	} {
		if err := b.Check(); err == nil {
			t.Errorf("%s: %+v.Check() = nil, want a refusal", name, b)
		}
	}
}

// --- WriteFlag: the owner's statement about an existing project (D58, the
// plan's Task 6.1) ---
//
// The flag is the second writer of MarkerObject and the only one that does
// not need a creation: the owner names a project Fugaro did not create, and
// the object it writes is the version that carries a budget, because a
// marked project whose marker records no amount is refused by the apply-time
// budget read (Task 4.4) — a flag that wrote version 1 would lower a guard
// and buy nothing.

// TestWriteFlagRoundTrip is the write half of the command: the object is
// MarkerObject, it is the version that carries the amount the owner chose,
// and a project that already
// records an amount is refused rather than rewritten — this command adds a
// budget, it does not edit one.
func TestWriteFlagRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	replaced, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if replaced {
		t.Error("the flag reported a replacement with nothing there to replace")
	}
	b, ok := readMarker(t, s, testBucket)
	if !ok || string(b) != markerNoBuildsJSON {
		t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, markerNoBuildsJSON)
	}
	// Once a budget is recorded: a project that already records one is not
	// flagged again — the amount is the owner's decision at the time it was
	// taken, and this command is not an editor of it — and the second call
	// says so rather than overwriting.
	replaced, err = WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 9, Currency: "EUR"})
	if err == nil || !errors.Is(err, ErrAlreadyMarked) {
		t.Fatalf("second flag: %v, want ErrAlreadyMarked", err)
	}
	if replaced {
		t.Error("the refused second call reported a replacement")
	}
	if b, _ := readMarker(t, s, testBucket); string(b) != markerNoBuildsJSON {
		t.Errorf("the second call changed the object to %q", b)
	}
}

// TestReadFlagFactReadsTheObjectWithoutTheLabel is the read the self-flag
// finishes a half-written flag with (internal/cli/update_selfflag.go, whose
// object write can succeed and whose label write then fail): the object half of
// the marks on its own, which the label-bearing read cannot answer, because
// readFact drops the object when the label is missing. Ours is the one state
// that completion acts on — this project's fact, of a version that records an
// amount, with a figure this build accepts — and every other state is a reason
// instead, so a caller prints what is there rather than writing the label on
// the strength of an object it did not recognise.
//
// Both of the figures a version-3 object carries are answered, and the bound is
// not the amount: a caller that completes a half-written flag with the label
// completes the object as it stands, so it has to be able to see a bound other
// than the one the flag writes — and ReadImageBuilds' own rule is the one that
// judges it, including the default a version-2 object is held to because it
// records none (D1013).
func TestReadFlagFactReadsTheObjectWithoutTheLabel(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		seed   string
		ours   bool
		budget Budget
		want   string
	}{
		{name: "nothing there", ours: false, want: "is not there"},
		{name: "the creation fact that records no amount", seed: markerJSON, ours: false, want: "records no budget amount"},
		{
			name: "a fact about another project",
			seed: `{"version":3,"gcp_project":"another-project","budget":{"amount":7,"currency":"USD"},"max_image_builds":1}`,
			ours: false, want: "names project another-project",
		},
		{
			name: "a figure this build refuses",
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":0,"currency":"USD"},"max_image_builds":1}`,
			ours: false, want: "records a budget this build refuses",
		},
		{
			name: "a bound this build refuses",
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":0}`,
			ours: false, want: "records an image build bound this build refuses",
		},
		{name: "this project's fact recording an amount", seed: markerBuildsJSON, ours: true, budget: Budget{Amount: 7, Currency: "USD"}},
		{
			// The count is read and judged by nothing: a fact of that version
			// recording any count in the range is this project's fact recording
			// the amount, which is the whole of what this read answers (D1543).
			name: "this project's fact recording another bound",
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":1000}`,
			ours: true, budget: Budget{Amount: 7, Currency: "USD"},
		},
		{name: "the version that records no bound", seed: markerBudgetJSON, ours: true, budget: Budget{Amount: 7, Currency: "USD"}},
		{name: "the version this build writes", seed: markerNoBuildsJSON, ours: true, budget: Budget{Amount: 7, Currency: "USD"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			if tc.seed != "" {
				f.Put(testBucket, MarkerObject, []byte(tc.seed))
			}
			fact, err := ReadFlagFact(ctx, s, testBucket, testProject, testProjectNumber)
			if err != nil {
				t.Fatalf("ReadFlagFact: %v", err)
			}
			if fact.Ours != tc.ours {
				t.Errorf("Ours = %v, want %v (reason %q)", fact.Ours, tc.ours, fact.Reason)
			}
			if tc.ours && fact.Budget != tc.budget {
				t.Errorf("Budget = %+v, want %+v", fact.Budget, tc.budget)
			}
			if !tc.ours && !strings.Contains(fact.Reason, tc.want) {
				t.Errorf("the reason %q does not say %q", fact.Reason, tc.want)
			}
		})
	}
	// And the same proof the writers make: a bucket that is not this project's
	// own is not believed, whatever it holds.
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	f.Put(testBucket, MarkerObject, []byte(markerBuildsJSON))
	if _, err := ReadFlagFact(ctx, s, testBucket, testProject, testProjectNumber+1); err == nil {
		t.Error("an object in a bucket belonging to another project number was read as this project's fact")
	}
}

// The flag's other half, and the reason it is not "create only": a project
// Fugaro created WITHOUT --managed records the version-1 creation fact and no
// amount (init passes no budget to WriteMarker), and the apply-time budget
// read refuses that marker — this release's own gate refusal names this
// command as the way such a project gets an amount
// (internal/managed/budget.go). So the flag REPLACES exactly that object,
// and exactly that one: the version-1 fact of this project. Anything else
// that is there is refused rather than replaced.
func TestWriteFlagReplacesTheCreationFactThatRecordsNoAmount(t *testing.T) {
	ctx := context.Background()
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	f.Put(testBucket, MarkerObject, []byte(markerJSON))
	replaced, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"})
	if err != nil {
		t.Fatalf("flagging a version-1 project: %v", err)
	}
	if !replaced {
		t.Error("the flag replaced a version-1 fact and did not say so")
	}
	b, ok := readMarker(t, s, testBucket)
	if !ok {
		t.Fatalf("no %s in gs://%s after the flag", MarkerObject, testBucket)
	}
	if string(b) != markerNoBuildsJSON {
		t.Errorf("after the flag gs://%s/%s = %s, want %s", testBucket, MarkerObject, b, markerNoBuildsJSON)
	}
}

// What the flag does NOT replace, one row each: the objects a marker may be
// and are not this project's version-1 fact. None of them is touched, and
// each is refused with ErrAlreadyMarked — the object is there, and the write
// that refused to overwrite it is the answer.
func TestWriteFlagReplacesNothingButTheCreationFactOfItsOwnProject(t *testing.T) {
	ctx := context.Background()
	for name, existing := range map[string]string{
		"a marker that already records an amount":             markerBudgetJSON,
		"a marker that already records an amount and a bound": markerBuildsJSON,
		"a version-1 marker about another project":            `{"version":1,"gcp_project":"another-proj"}`,
		"a version this build does not know":                  `{"version":4,"gcp_project":"proj-1234"}`,
		"an object that is not JSON at all":                   "not json",
		"two JSON values":                                     `{"version":1,"gcp_project":"proj-1234"}{"version":1,"gcp_project":"proj-1234"}`,
		"a key this build does not write":                     `{"version":1,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"}}`,
		"a version-1 marker whose project is not spelled":     `{"version":1,"gcp_project":"PROJ-1234"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			f.Put(testBucket, MarkerObject, []byte(existing))
			replaced, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"})
			if err == nil || !errors.Is(err, ErrAlreadyMarked) {
				t.Fatalf("flagging over %s: %v, want ErrAlreadyMarked", existing, err)
			}
			if replaced {
				t.Error("the refused call reported a replacement")
			}
			if b, _ := readMarker(t, s, testBucket); string(b) != existing {
				t.Errorf("a refused flag changed the object: %q → %q", existing, b)
			}
		})
	}
}

// The write and the read of the same object, together: what the flag writes
// is read back through the path the apply uses — IsManaged for "this project
// is managed", ReadBudget for the amount that opens the gate (Task 4.4) and
// ReadImageBuilds for the bound a refresh counts against (M5) — for a project
// with no marker at all and for one whose version-1 fact the flag replaced.
// The two tests above assert the bytes; this one asserts that the bytes are a
// fact this build believes, which is what the command is for.
func TestWriteFlagWritesSomethingTheManagedReadBelieves(t *testing.T) {
	ctx := context.Background()
	for name, existing := range map[string]string{
		"no marker at all":            "",
		"the version-1 creation fact": markerJSON,
	} {
		t.Run(name, func(t *testing.T) {
			s, f, c, _ := managedWorld(t)
			if existing != "" {
				f.Put(testBucket, MarkerObject, []byte(existing))
			}
			if _, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"}); err != nil {
				t.Fatal(err)
			}
			ok, reason, err := IsManaged(ctx, s, c, testFugaroProject, testProject)
			if err != nil || !ok || reason != "" {
				t.Fatalf("IsManaged after the flag = %v, %q, %v; want true, \"\", nil", ok, reason, err)
			}
			budget, ok, reason, err := ReadBudget(ctx, s, c, testFugaroProject, testProject)
			if err != nil || !ok || reason != "" {
				t.Fatalf("ReadBudget after the flag = %+v, %v, %q, %v; want 7 USD, true, \"\", nil", budget, ok, reason, err)
			}
			if budget.Amount != 7 || budget.Currency != "USD" {
				t.Errorf("ReadBudget after the flag = %+v, want the amount the flag recorded (7 USD)", budget)
			}
			// The version the flag writes, and no count in it: the flag is one
			// of the two writers of the object, so what it leaves is the shape
			// this build writes (D1543).
			got, ok := readMarker(t, s, testBucket)
			if !ok {
				t.Fatal("the flag wrote no creation fact")
			}
			if string(got) != markerNoBuildsJSON {
				t.Errorf("the object the flag wrote = %s, want %s", got, markerNoBuildsJSON)
			}
		})
	}
}

// TestWriteFlagRefusesABudgetThatIsNotOne: the amount is required (D64, no
// silent default, and Task 4.4's read refuses a marker that records none),
// and the pair is the marker's own rule — the same Check the write of a
// managed creation applies and the read believes. A refused pair writes
// nothing at all.
func TestWriteFlagRefusesABudgetThatIsNotOne(t *testing.T) {
	ctx := context.Background()
	for name, b := range map[string]Budget{
		"no amount":                 {Currency: "USD"},
		"a zero amount":             {Currency: "USD"},
		"a negative amount":         {Amount: -1, Currency: "USD"},
		"no currency":               {Amount: 7},
		"one above the ceiling":     {Amount: MaxBudgetAmount + 1, Currency: "USD"},
		"a lower-case currency":     {Amount: 7, Currency: "usd"},
		"a four-letter currency":    {Amount: 7, Currency: "USDX"},
		"a currency with a newline": {Amount: 7, Currency: "US\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			if _, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, b); err == nil {
				t.Fatal("want a refusal: the amount and the currency are a pair, above 0 and in range")
			}
			// Before the read below makes a request of its own: a flag with
			// a budget that is not one is refused before the cloud is
			// touched at all — it does not even read the bucket it would
			// have written into.
			if reqs := f.Requests(); len(reqs) != 0 {
				t.Errorf("a flag with a budget that is not one touched the API: %v", reqs)
			}
			if names := objects(t, s, testBucket); len(names) != 0 {
				t.Errorf("a refused flag wrote %v", names)
			}
		})
	}
}

// TestWriteFlagNeedsTheProjectsOwnRunsBucket is WriteMarker's proof, on the
// flag's own writer: the object may only be written into a bucket that is
// the project's own, by number and by the installation's label. A bucket
// name is global, so a mark written into a stranger's bucket would read as a
// fact about this project (internal/infra/project.go's rule, and the read's).
func TestWriteFlagNeedsTheProjectsOwnRunsBucket(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		bucket string
		number uint64
		labels map[string]string
	}{
		"no bucket number":                  {testBucket, 0, testManaged},
		"another project's":                 {testBucket, 999, testManaged},
		"an unlabelled bucket":              {testBucket, testProjectNumber, nil},
		"a bucket labelled by someone else": {testBucket, testProjectNumber, map[string]string{gcp.LabelManaged: "managed-by-someone"}},
		"no bucket named":                   {"", testProjectNumber, testManaged},
		"a bucket that is not there":        {"fugaro-runs-elsewhere", testProjectNumber, testManaged},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, tc.labels)
			if _, err := WriteFlag(ctx, s, tc.bucket, testProject, tc.number, Budget{Amount: 7, Currency: "USD"}); err == nil {
				t.Fatal("want a refusal")
			}
			if _, ok := readMarker(t, s, testBucket); ok {
				t.Error("a refused call wrote the object")
			}
		})
	}
	// The labelled bucket with the right number is the one case that works,
	// so the table above is not passing for the wrong reason.
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	if _, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"}); err != nil {
		t.Fatalf("the project's own runs bucket was refused: %v", err)
	}
	// A call with no storage client is a refusal rather than a panic.
	if _, err := WriteFlag(ctx, nil, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"}); err == nil {
		t.Error("the flag was written with no storage client")
	}
	// A call naming no project has nothing to write a fact about.
	if _, err := WriteFlag(ctx, s, testBucket, "", testProjectNumber, Budget{Amount: 7, Currency: "USD"}); err == nil {
		t.Error("the flag was written with no project named")
	}
}

// --- ConvergeMarker: D1543's migration half (T10) ---
//
// The step `fugaro update` runs over an installation's creation fact
// (internal/cli/update_marker_version.go): a fact of the version that carried
// the image build count is rewritten as the version this build writes, in
// place, with the amount carried over — and the HARD RULE is that the upgrade
// is that one command, so this rewrite belongs to the update rather than to a
// second command the owner is asked to run. The tests below pin both halves of
// it: the object the step is for, and every state it must NOT touch. The two
// failures a migration may never make are among the latter — rewriting an
// object the caller did not understand, and rewriting an object this build's
// own managed read refuses whole, which would turn a refused marker into an
// accepted one and open the gate that read keeps closed.

// convergeWorld is the world these tests read and write the fact in: the
// project's own runs bucket, and the object at the fact's key where seed is not
// empty.
func convergeWorld(t *testing.T, seed string) (*storage.Service, *gcpfake.GCS) {
	t.Helper()
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	if seed != "" {
		f.Put(testBucket, MarkerObject, []byte(seed))
	}
	return s, f
}

// TestConvergeMarkerRewritesTheBuildsVersionInPlace: the object the step is
// for — a version-3 fact — becomes the version this build writes, reported as
// written, and the amount the project chose is carried over rather than
// re-decided, defaulted or dropped here (the count is the one field that does
// not survive, which is the whole of D1543). A second call meets the version
// the first one wrote and is a no-op, which is what makes the step safe to
// reach on every update an installation ever runs.
func TestConvergeMarkerRewritesTheBuildsVersionInPlace(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct{ seed, want string }{
		"the amount and count the flag wrote": {markerBuildsJSON, markerNoBuildsJSON},
		"another amount, another count": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":1000,"currency":"JPY"},"max_image_builds":250}`,
			want: `{"version":4,"gcp_project":"proj-1234","budget":{"amount":1000,"currency":"JPY"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := convergeWorld(t, tc.seed)
			wrote, err := ConvergeMarker(ctx, s, testBucket, testProject, testProjectNumber)
			if err != nil {
				t.Fatal(err)
			}
			if !wrote {
				t.Error("the step reported that it wrote nothing, and this is the object it is for")
			}
			if b, ok := readMarker(t, s, testBucket); !ok || string(b) != tc.want {
				t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, tc.want)
			}
			wrote, err = ConvergeMarker(ctx, s, testBucket, testProject, testProjectNumber)
			if err != nil || wrote {
				t.Errorf("the call over the converged fact = (%v, %v), want (false, nil)", wrote, err)
			}
			if b, _ := readMarker(t, s, testBucket); string(b) != tc.want {
				t.Errorf("the second call changed the object to %q", b)
			}
		})
	}
}

// TestConvergeMarkerLeavesTheStatesItHasNothingToDoAbout: the states that are
// answered wrote == false with nothing written and nothing refused. A rewrite
// of any of them would be a write with no content — and for the version-1 fact,
// which records no amount, there is nothing a version-4 write could carry, so
// `fugaro managed flag` is what replaces that one, when its owner runs it.
func TestConvergeMarkerLeavesTheStatesItHasNothingToDoAbout(t *testing.T) {
	ctx := context.Background()
	for name, seed := range map[string]string{
		"nothing there": "",
		"the creation fact that records no amount":         markerJSON,
		"the version that records the amount and no count": markerBudgetJSON,
		"the version this build writes":                    markerNoBuildsJSON,
		// A version this build does not know is left where it is, and that is
		// the safe end of "a fact of any version but 3": the managed read
		// refuses such an object whole (readFactObject), so its installation
		// is not managed and keeps every confirmation it ever gave, and a
		// rewrite conditioned on an object the caller did not fully
		// understand is exactly the write this package must not make.
		"a version this build does not know": `{"version":5,"gcp_project":"proj-1234"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := convergeWorld(t, seed)
			wrote, err := ConvergeMarker(ctx, s, testBucket, testProject, testProjectNumber)
			if err != nil {
				t.Fatalf("a state this step has no content for was refused: %v", err)
			}
			if wrote {
				t.Error("the step wrote over an object it had nothing to write about")
			}
			b, ok := readMarker(t, s, testBucket)
			switch {
			case seed == "" && ok:
				t.Errorf("the step wrote an object where there was none: %q", b)
			case seed != "" && (!ok || string(b) != seed):
				t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, seed)
			}
		})
	}
}

// TestConvergeMarkerRefusesWhatItMayNotRewrite: every state the step refuses
// rather than rewrite, each leaving the object byte for byte where it was. The
// three version-3 rows are the ones that matter most — an object whose own
// figures this build refuses is one the managed read refuses whole, so
// converging it as a valid version-4 fact would open a gate the read keeps
// closed on that installation — and the amount and the count are two separate
// refusals, so a rule dropped for one of them leaves the other's row red.
//
// The refusal is asserted to be ErrRefused and not merely an error: a row whose
// refusal were deleted would reach the write, and the write's own error (or a
// converged object) is not this package's refusal.
func TestConvergeMarkerRefusesWhatItMayNotRewrite(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		seed       string
		unreadable bool
		want       string
	}{
		"an object the caller may not read": {
			seed:       markerBuildsJSON,
			unreadable: true,
			want:       "cannot be read",
		},
		"an object that is not a marker": {
			seed: "this is not the marker",
			want: "not a marker for",
		},
		"an object carrying a key this build does not write": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":1,"image_builds":2}`,
			want: "not a marker for",
		},
		"a fact about another project": {
			seed: `{"version":3,"gcp_project":"proj-9999","budget":{"amount":7,"currency":"USD"},"max_image_builds":1}`,
			want: "names project proj-9999, not proj-1234",
		},
		"a version-3 fact that records no amount": {
			seed: `{"version":3,"gcp_project":"proj-1234","max_image_builds":1}`,
			want: "records no budget amount",
		},
		"a version-3 fact whose amount this build refuses": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":0,"currency":"USD"},"max_image_builds":1}`,
			want: "records no budget amount a managed creation could have chosen",
		},
		// The absent key decodes to the same zero a written one would, and both
		// are refused: a version-3 fact records a count, and one that records
		// none is not the object this build wrote.
		"a version-3 fact that records no count": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"}}`,
			want: "records no image build bound this build accepts",
		},
		"a version-3 fact whose count this build refuses": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":1001}`,
			want: "records no image build bound this build accepts",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := convergeWorld(t, tc.seed)
			if tc.unreadable {
				f.FailObjectGetsAfter(testBucket, MarkerObject, 0)
			}
			wrote, err := ConvergeMarker(ctx, s, testBucket, testProject, testProjectNumber)
			if err == nil {
				t.Fatal("the step rewrote an object it may not rewrite")
			}
			if !errors.Is(err, ErrRefused) {
				t.Errorf("the refusal is not this package's own (ErrRefused): %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
			if wrote {
				t.Error("a refused call reported a write")
			}
			// The knob above refuses every later read of that object as well,
			// so it is turned off before what is there is read back.
			f.FailObjectGetsAfter(testBucket, MarkerObject, -1)
			if b, ok := readMarker(t, s, testBucket); !ok || string(b) != tc.seed {
				t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, tc.seed)
			}
		})
	}
}

// convergeRacer is a storage transport that writes another fact to the same key
// just before the caller's own write of it goes out: the writer that got there
// first — the owner's own flag, or another update — made deterministic instead
// of raced. Every other call is delegated to the real transport, so the read
// the caller conditions on is the fake's own answer.
type convergeRacer struct {
	rt    http.RoundTripper
	f     *gcpfake.GCS
	other []byte
	done  bool
}

func (r *convergeRacer) RoundTrip(req *http.Request) (*http.Response, error) {
	if !r.done && req.Method == http.MethodPost && strings.HasPrefix(req.URL.Path, "/upload/") {
		r.done = true
		r.f.Put(testBucket, MarkerObject, r.other)
	}
	return r.rt.RoundTrip(req)
}

// TestConvergeMarkerIsConditionedOnTheGenerationItRead: the write is
// conditioned on the generation the step read (insertMarker), so a writer that
// got there first is never clobbered. What that writer left is what is there
// afterwards — the step does not converge on top of it — and the call answers
// ErrAlreadyMarked rather than a success over an object it never read.
func TestConvergeMarkerIsConditionedOnTheGenerationItRead(t *testing.T) {
	ctx := context.Background()
	_, f := convergeWorld(t, markerBuildsJSON)
	other := []byte(`{"version":4,"gcp_project":"proj-1234","budget":{"amount":9,"currency":"EUR"}}`)
	racer := &convergeRacer{rt: http.DefaultTransport, f: f, other: other}
	s, err := storage.NewService(ctx, option.WithoutAuthentication(),
		option.WithEndpoint(f.URL+"/storage/v1/"), option.WithHTTPClient(&http.Client{Transport: racer}))
	if err != nil {
		t.Fatal(err)
	}
	wrote, err := ConvergeMarker(ctx, s, testBucket, testProject, testProjectNumber)
	if !racer.done {
		t.Fatal("the race never happened: no write of the fact went out")
	}
	if err == nil || !errors.Is(err, ErrAlreadyMarked) {
		t.Fatalf("the step over a fact another writer replaced = %v, want ErrAlreadyMarked", err)
	}
	if wrote {
		t.Error("the call reported a write the precondition refused")
	}
	if b, ok := readMarker(t, s, testBucket); !ok || string(b) != string(other) {
		t.Errorf("gs://%s/%s = %q (present %v), want the other writer's fact %q", testBucket, MarkerObject, b, ok, other)
	}
}

// --- RewriteBudget: changing an amount a project already records (D2215) ---
//
// The one write that edits a figure rather than adding one. It is needed
// because the amount became writable with a default (D2212): a creating run
// that chose nothing records 100 USD, and without a rewrite that number would
// be the project's for good, since WriteFlag is the only other writer and it
// adds a budget to a fact that records none. The tests below pin the two
// things that keep it from being an editor anyone can reach: it writes only
// this project's own marker of a version that records an amount, and it is
// reached only when the owner states one — the callers' rule, not this
// package's (R9; T3 and T4 are the two call sites).

// markerWrites is the writes of the fact the fake has served: the upload an
// insert sends, and any delete of any key. A test uses it where the object's
// bytes cannot answer — a write of the same bytes leaves the object looking
// exactly as it did — so "wrote nothing" is asserted rather than inferred.
func markerWrites(f *gcpfake.GCS) []gcpfake.Request {
	var writes []gcpfake.Request
	for _, r := range f.Requests() {
		if r.Method == http.MethodDelete || (r.Method == http.MethodPost && strings.HasPrefix(r.Path, "/upload/")) {
			writes = append(writes, r)
		}
	}
	return writes
}

// TestDefaultBudgetPassesCheck pins the defaults themselves: the figures
// D2212 and D2211 chose, and the fact that they are a pair a managed
// creation could record. The marker's own rule judges them (Budget.Check)
// because a default outside the range would be refused by the very write
// that records it, and a version-4 fact recording them is what the write of
// a defaulted creation produces.
func TestDefaultBudgetPassesCheck(t *testing.T) {
	if DefaultBudgetAmount != 100 {
		t.Errorf("DefaultBudgetAmount = %d, want 100 (D2212)", DefaultBudgetAmount)
	}
	if DefaultBudgetCurrency != "USD" {
		t.Errorf("DefaultBudgetCurrency = %q, want USD (D2211)", DefaultBudgetCurrency)
	}
	d := Budget{Amount: DefaultBudgetAmount, Currency: DefaultBudgetCurrency}
	if err := d.Check(); err != nil {
		t.Errorf("the default budget %+v is not one a managed creation records: %v", d, err)
	}
	b, err := (Marker{Version: MarkerVersionNoBuilds, GCPProject: testProject, Budget: &d}).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"version":%d,"gcp_project":"%s","budget":{"amount":%d,"currency":%q}}`,
		MarkerVersionNoBuilds, testProject, DefaultBudgetAmount, DefaultBudgetCurrency)
	if string(b) != want {
		t.Errorf("the fact a defaulted creation records = %q, want %q", b, want)
	}
}

// TestRewriteBudgetReplacesAmount is the write half: the figures the owner
// states replace the ones the marker records, the figures replaced are what
// the call answers with (so the caller can print both), and neither of the
// two is carried over silently from what is there — the currency is the
// owner's, not a default taken over a recorded one (R6).
func TestRewriteBudgetReplacesAmount(t *testing.T) {
	ctx := context.Background()
	s, _ := convergeWorld(t, markerNoBuildsJSON)
	old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if old != (Budget{Amount: 7, Currency: "USD"}) {
		t.Errorf("RewriteBudget answered the replaced figures as %+v, want the recorded 7 USD", old)
	}
	want := `{"version":4,"gcp_project":"proj-1234","budget":{"amount":400,"currency":"USD"}}`
	if b, ok := readMarker(t, s, testBucket); !ok || string(b) != want {
		t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, want)
	}
	// The second call replaces the currency alone and answers what the first
	// one wrote, which is what makes a sequence of rewrites readable to a
	// caller that prints what it replaced.
	old, err = RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	if old != (Budget{Amount: 400, Currency: "USD"}) {
		t.Errorf("the second call answered %+v, want the 400 USD the first one wrote", old)
	}
	if b, _ := readMarker(t, s, testBucket); string(b) != `{"version":4,"gcp_project":"proj-1234","budget":{"amount":400,"currency":"EUR"}}` {
		t.Errorf("the second call left %q", b)
	}
}

// TestRewriteBudgetFromVersion2And3: the versions installations carry are the
// ones this meets (F15) — 2, 3, and the 4 this build writes — and every one of
// them becomes the version this build writes a budget in, recording the
// figures the owner stated. The count a version-3 object carried does not
// survive the rewrite, exactly as it does not survive ConvergeMarker (D1543):
// what a marker records is the amount and the currency, and nothing else.
func TestRewriteBudgetFromVersion2And3(t *testing.T) {
	ctx := context.Background()
	for name, seed := range map[string]string{
		"the version the flag wrote":                     markerBudgetJSON,
		"the version that carried the image build bound": markerBuildsJSON,
		"the version this build writes":                  markerNoBuildsJSON,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := convergeWorld(t, seed)
			old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: DefaultBudgetAmount, Currency: DefaultBudgetCurrency})
			if err != nil {
				t.Fatal(err)
			}
			if old != (Budget{Amount: 7, Currency: "USD"}) {
				t.Errorf("RewriteBudget answered %+v, want the recorded 7 USD", old)
			}
			want := fmt.Sprintf(`{"version":4,"gcp_project":"proj-1234","budget":{"amount":%d,"currency":%q}}`, DefaultBudgetAmount, DefaultBudgetCurrency)
			if b, ok := readMarker(t, s, testBucket); !ok || string(b) != want {
				t.Fatalf("gs://%s/%s = %q (present %v), want %q", testBucket, MarkerObject, b, ok, want)
			}
		})
	}
}

// TestRewriteBudgetEqualIsNoWrite: figures the marker already records are not
// written at all — not written identically, not written and then compared, but
// no write of the object. It is asserted on the API rather than on the bytes
// for that reason, because a write of the same bytes leaves the object looking
// exactly as it did, and it is what makes the rewrite safe to reach on every
// update that was given a --budget.
func TestRewriteBudgetEqualIsNoWrite(t *testing.T) {
	ctx := context.Background()
	s, f := convergeWorld(t, markerNoBuildsJSON)
	old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 7, Currency: "USD"})
	if err != nil {
		t.Fatalf("the call over the figures the marker already records was refused: %v", err)
	}
	if old != (Budget{Amount: 7, Currency: "USD"}) {
		t.Errorf("RewriteBudget answered %+v, want the recorded 7 USD", old)
	}
	if writes := markerWrites(f); len(writes) != 0 {
		t.Errorf("the call over equal figures wrote the fact: %v", writes)
	}
	if b, ok := readMarker(t, s, testBucket); !ok || string(b) != markerNoBuildsJSON {
		t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, markerNoBuildsJSON)
	}
	// And the same call with another amount does write, so the assertion above
	// is not the write path being unreachable in this world.
	if _, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 8, Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	if writes := markerWrites(f); len(writes) != 1 {
		t.Errorf("the call over another amount made %d writes of the fact, want 1", len(writes))
	}
}

// TestRewriteBudgetRefusesVersion1: the version-1 creation fact records no
// amount, and the write that replaces it is WriteFlag's — a rewrite here would
// carry a figure the object never had, and it would do it without the owner's
// own command, which is what gates that write. The refusal names the command
// that does the job.
func TestRewriteBudgetRefusesVersion1(t *testing.T) {
	ctx := context.Background()
	s, f := convergeWorld(t, markerJSON)
	old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: DefaultBudgetAmount, Currency: DefaultBudgetCurrency})
	if err == nil {
		t.Fatal("the version-1 creation fact was rewritten")
	}
	if !errors.Is(err, ErrRefused) {
		t.Errorf("the refusal is not this package's own (ErrRefused): %v", err)
	}
	for _, want := range []string{"the version-1 creation fact", "records no amount", "fugaro managed flag"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if old != (Budget{}) {
		t.Errorf("a refused call answered %+v, want no figures", old)
	}
	if writes := markerWrites(f); len(writes) != 0 {
		t.Errorf("a refused call wrote the fact: %v", writes)
	}
	if b, ok := readMarker(t, s, testBucket); !ok || string(b) != markerJSON {
		t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, markerJSON)
	}
}

// TestRewriteBudgetRefusesAnotherProject is the subject of every row here: an
// object that is not this project's own marker recording an amount. None of
// them is written over and each leaves the object byte for byte, because a
// rewrite conditioned on an object the caller did not understand is the write
// this package refuses — including the two OBJECT-level states the managed
// read refuses whole (an amount outside the shape, and a version-3 count
// outside its rule), where rewriting the object as one that read accepts would
// open the gate on this project rather than carry a figure.
func TestRewriteBudgetRefusesAnotherProject(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		seed       string
		unreadable bool
		want       string
	}{
		"a fact about another project": {
			seed: `{"version":4,"gcp_project":"proj-9999","budget":{"amount":7,"currency":"USD"}}`,
			want: "names project proj-9999, not proj-1234",
		},
		"a version this build does not know": {
			seed: `{"version":5,"gcp_project":"proj-1234"}`,
			want: "is a version 5 marker",
		},
		"an object that is not a marker": {
			seed: "this is not the marker",
			want: "not a marker for",
		},
		"an object carrying a key this build does not write": {
			seed: `{"version":4,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"image_builds":2}`,
			want: "not a marker for",
		},
		"a fact that records no amount": {
			seed: `{"version":4,"gcp_project":"proj-1234"}`,
			want: "records no budget amount",
		},
		"a fact whose amount this build refuses": {
			seed: `{"version":4,"gcp_project":"proj-1234","budget":{"amount":0,"currency":"USD"}}`,
			want: "the amount it records is one this build refuses",
		},
		"a version-3 fact whose bound this build refuses": {
			seed: `{"version":3,"gcp_project":"proj-1234","budget":{"amount":7,"currency":"USD"},"max_image_builds":0}`,
			want: "image build bound this build refuses",
		},
		"an object the caller may not read": {
			seed:       markerNoBuildsJSON,
			unreadable: true,
			want:       "cannot be read",
		},
		"nothing there": {want: "it is not there"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := convergeWorld(t, tc.seed)
			if tc.unreadable {
				f.FailObjectGetsAfter(testBucket, MarkerObject, 0)
			}
			old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "USD"})
			if err == nil {
				t.Fatal("the call rewrote an object that is not this project's own recorded amount")
			}
			if !errors.Is(err, ErrRefused) {
				t.Errorf("the refusal is not this package's own (ErrRefused): %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
			if old != (Budget{}) {
				t.Errorf("a refused call answered %+v, want no figures", old)
			}
			if writes := markerWrites(f); len(writes) != 0 {
				t.Errorf("a refused call wrote the fact: %v", writes)
			}
			// The knob above refuses every later read of that object too, so it
			// is turned off before what is there is read back.
			f.FailObjectGetsAfter(testBucket, MarkerObject, -1)
			b, ok := readMarker(t, s, testBucket)
			switch {
			case tc.seed == "" && ok:
				t.Errorf("a refused call wrote an object where there was none: %q", b)
			case tc.seed != "" && (!ok || string(b) != tc.seed):
				t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, tc.seed)
			}
		})
	}
}

// TestRewriteBudgetRefusesABudgetThatIsNotOne: the figures the caller states
// are judged by the marker's own rule before anything is read or written, so a
// pair that is not one is refused without touching the API at all — not even
// the bucket read every write here otherwise makes first.
func TestRewriteBudgetRefusesABudgetThatIsNotOne(t *testing.T) {
	ctx := context.Background()
	for name, b := range map[string]Budget{
		"no amount":              {Currency: "USD"},
		"a zero amount":          {Currency: "USD"},
		"a negative amount":      {Amount: -1, Currency: "USD"},
		"no currency":            {Amount: 7},
		"one above the ceiling":  {Amount: MaxBudgetAmount + 1, Currency: "USD"},
		"a lower-case currency":  {Amount: 7, Currency: "usd"},
		"a four-letter currency": {Amount: 7, Currency: "USDX"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := convergeWorld(t, markerNoBuildsJSON)
			old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, b)
			if err == nil {
				t.Fatal("want a refusal: the amount and the currency are a pair, above 0 and in range")
			}
			if !errors.Is(err, ErrRefused) {
				t.Errorf("the refusal is not this package's own (ErrRefused): %v", err)
			}
			if old != (Budget{}) {
				t.Errorf("a refused call answered %+v, want no figures", old)
			}
			if reqs := f.Requests(); len(reqs) != 0 {
				t.Errorf("a call with a budget that is not one touched the API: %v", reqs)
			}
			if got, ok := readMarker(t, s, testBucket); !ok || string(got) != markerNoBuildsJSON {
				t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, got, ok, markerNoBuildsJSON)
			}
		})
	}
}

// TestRewriteBudgetNeedsTheProjectsOwnRunsBucket is the proof every writer of
// this object makes before it writes: the project's own runs bucket, by its
// number and by the installation's label, exactly as WriteFlag proves it. A
// bucket name is global, so without that proof the object of a stranger's
// bucket would be rewritten as this project's.
func TestRewriteBudgetNeedsTheProjectsOwnRunsBucket(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		bucket string
		number uint64
		labels map[string]string
	}{
		"no bucket number":                  {testBucket, 0, testManaged},
		"another project's":                 {testBucket, 999, testManaged},
		"an unlabelled bucket":              {testBucket, testProjectNumber, nil},
		"a bucket labelled by someone else": {testBucket, testProjectNumber, map[string]string{gcp.LabelManaged: "managed-by-someone"}},
		"no bucket named":                   {"", testProjectNumber, testManaged},
		"a bucket that is not there":        {"fugaro-runs-elsewhere", testProjectNumber, testManaged},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, tc.labels)
			f.Put(testBucket, MarkerObject, []byte(markerNoBuildsJSON))
			if _, err := RewriteBudget(ctx, s, tc.bucket, testProject, tc.number, Budget{Amount: 400, Currency: "USD"}); err == nil {
				t.Fatal("want a refusal")
			}
			if writes := markerWrites(f); len(writes) != 0 {
				t.Errorf("a refused call wrote the object: %v", writes)
			}
			if b, ok := readMarker(t, s, testBucket); !ok || string(b) != markerNoBuildsJSON {
				t.Errorf("gs://%s/%s = %q (present %v), want it left exactly as %q", testBucket, MarkerObject, b, ok, markerNoBuildsJSON)
			}
		})
	}
	// The project's own runs bucket is the one case that works, so the table
	// above is not passing for the wrong reason — and no storage client, or no
	// project named, is a refusal rather than a panic or a write somewhere.
	s, f := newStorage(t)
	f.AddBucket(testBucket, testProjectNumber, testManaged)
	f.Put(testBucket, MarkerObject, []byte(markerNoBuildsJSON))
	if _, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "USD"}); err != nil {
		t.Fatalf("the project's own runs bucket was refused: %v", err)
	}
	if _, err := RewriteBudget(ctx, nil, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "USD"}); err == nil {
		t.Error("the rewrite was made with no storage client")
	}
	if _, err := RewriteBudget(ctx, s, testBucket, "", testProjectNumber, Budget{Amount: 400, Currency: "USD"}); err == nil {
		t.Error("the rewrite was made with no project named")
	}
}

// TestRewriteBudgetLosesTheRace: the write is conditioned on the generation
// this call read (insertMarker), so a writer that got there first — the owner
// flagging the project while an update runs, or two of the owner's own runs —
// is never clobbered. What that writer left is what is there afterwards, and
// the call answers ErrAlreadyMarked rather than a replaced amount.
func TestRewriteBudgetLosesTheRace(t *testing.T) {
	ctx := context.Background()
	_, f := convergeWorld(t, markerNoBuildsJSON)
	other := []byte(`{"version":4,"gcp_project":"proj-1234","budget":{"amount":9,"currency":"EUR"}}`)
	racer := &convergeRacer{rt: http.DefaultTransport, f: f, other: other}
	s, err := storage.NewService(ctx, option.WithoutAuthentication(),
		option.WithEndpoint(f.URL+"/storage/v1/"), option.WithHTTPClient(&http.Client{Transport: racer}))
	if err != nil {
		t.Fatal(err)
	}
	old, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 400, Currency: "USD"})
	if !racer.done {
		t.Fatal("the race never happened: no write of the fact went out")
	}
	if err == nil || !errors.Is(err, ErrAlreadyMarked) {
		t.Fatalf("the rewrite over a fact another writer replaced = %v, want ErrAlreadyMarked", err)
	}
	if old != (Budget{Amount: 7, Currency: "USD"}) {
		t.Errorf("the call answered %+v, want the figures it read", old)
	}
	if b, ok := readMarker(t, s, testBucket); !ok || string(b) != string(other) {
		t.Errorf("gs://%s/%s = %q (present %v), want the other writer's fact %q", testBucket, MarkerObject, b, ok, other)
	}
}

// TestRewriteBudgetWritesVersion4 pins the object the rewrite writes: the
// shape this build has written a budget in since the count went (A3), and not
// a shape of its own — a version, a project and a two-field budget, nothing
// else, and no count left over from a version-3 object — and it pins that the
// object is one the read the managed gate makes believes, which is the whole
// point of writing a shape rather than a figure.
func TestRewriteBudgetWritesVersion4(t *testing.T) {
	ctx := context.Background()
	s, _ := convergeWorld(t, markerBuildsJSON)
	if _, err := RewriteBudget(ctx, s, testBucket, testProject, testProjectNumber, Budget{Amount: 250, Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	b, ok := readMarker(t, s, testBucket)
	if !ok {
		t.Fatalf("gs://%s/%s is not there", testBucket, MarkerObject)
	}
	want := `{"version":4,"gcp_project":"proj-1234","budget":{"amount":250,"currency":"EUR"}}`
	if string(b) != want {
		t.Fatalf("gs://%s/%s = %q, want %q", testBucket, MarkerObject, b, want)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Errorf("the fact holds %d fields (%v), want version, gcp_project and budget", len(fields), slices.Sorted(maps.Keys(fields)))
	}
	var version int
	if err := json.Unmarshal(fields["version"], &version); err != nil || version != MarkerVersionNoBuilds {
		t.Errorf("the fact is version %d (err %v), want %d", version, err, MarkerVersionNoBuilds)
	}
	var budgetFields map[string]json.RawMessage
	if err := json.Unmarshal(fields["budget"], &budgetFields); err != nil {
		t.Fatal(err)
	}
	if len(budgetFields) != 2 {
		t.Errorf("the budget holds %d fields (%v), want amount and currency", len(budgetFields), slices.Sorted(maps.Keys(budgetFields)))
	}
	fact, err := ReadFlagFact(ctx, s, testBucket, testProject, testProjectNumber)
	if err != nil {
		t.Fatal(err)
	}
	if !fact.Ours || fact.Budget != (Budget{Amount: 250, Currency: "EUR"}) {
		t.Errorf("the read answers %+v, want this project's fact recording 250 EUR", fact)
	}
}
