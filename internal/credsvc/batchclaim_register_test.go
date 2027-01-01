package credsvc

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

const (
	testJobName      = identitywire.JobName("projects/aurora-dev/locations/europe-west1/jobs/fb-20261020-090000-ab12")
	testJobID        = "job-8271"
	testOtherJobName = identitywire.JobName("projects/aurora-dev/locations/europe-west1/jobs/fb-20261020-090000-ffff")
	// testBatchSA is the one account every Batch run's VM runs as.
	testBatchSA = "fugaro-batch-job@aurora-dev.iam.gserviceaccount.com"
)

// The id is written once, and only on the record of the launch that created the
// job: its ticket's hash is what names that launch.
func TestTheJobIdIsWrittenOnceOnItsOwnLaunchsRecord(t *testing.T) {
	_, _, store := ticketStore(t)
	marks, ctx := marksOf(t, store), context.Background()
	rec := identitywire.Record{Caller: testLauncherAccount, ExpectedAccount: testBatchSA, Job: testJobName, TicketHash: "hash-2"}
	if err := store.Put(ctx, "a-slug", "a-run", rec); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, run, hash string
		job             identitywire.JobName
		want            error
	}{
		{"no record", "another-run", "hash-2", testJobName, identitywire.ErrNoRecord},
		{"an earlier ticket", "a-run", "hash-1", testJobName, ErrJobNotThisRuns},
		{"another job", "a-run", "hash-2", testOtherJobName, ErrJobNotThisRuns},
		{"the launch's own", "a-run", "hash-2", testJobName, nil},
		{"a second time", "a-run", "hash-2", testJobName, ErrJobAlreadyRegistered},
	} {
		if err := marks.RegisterJob(ctx, "a-slug", tc.run, tc.job, testJobID, tc.hash); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if got, _, err := store.Get(ctx, "a-slug", "a-run"); err != nil || got.JobID != testJobID {
		t.Errorf("the record carries the id %q (%v), want %q", got.JobID, err, testJobID)
	}
}

// A Batch job is the launch route's alone to create, so no ticket is issued for
// one, opted in or not, and the registration is a path of this service no more.
func TestTheTicketRouteIssuesNoneForABatchJob(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := newTickets(t, func(_ *svc, cfg *Config) { cfg.Identity.BatchEnabled = on })
		ask := f.goodAsk()
		ask.Job = testJobName
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		f.nothingWritten(t)
	}
	s := newSvc(t)
	if resp, body := s.postRaw(t, http.MethodPost, identitywire.JobPath); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the registration is answered %d %s, want the unknown-path 404", resp.StatusCode, body)
	}
}

// The claim's half of the two-account rule, crossed both ways whatever account
// the record expects.
func TestEachPlatformsAccountClaimsOnlyItsOwnRuns(t *testing.T) {
	expects := func(account string) func(*identitywire.Record) {
		return func(rec *identitywire.Record) { rec.ExpectedAccount = account }
	}
	f, link := newAttestedClaimFixture(t)
	ticket, _ := f.batch(t, attestedJob, attestedJobID, expects(testJobSA))
	link.runningJob(testAttestation, attestedJob, attestedJobID, f.now)
	resp, body := f.claimCall(t, attestedClaimBody(t, ticket, testAttestation, testNonce), f.jobBearer(testJobSA))
	wantAttestationRefusal(t, f, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity)

	f, _ = newAttestedClaimFixture(t)
	ticket, _ = f.issued(t, expects(testBatchSA))
	resp, body = f.claimCall(t, identityClaimBody(t, ticket, testNonce))
	wantAttestationRefusal(t, f, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity)
}
