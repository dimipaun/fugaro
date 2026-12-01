package credsvc

// BR3's tests: the link from a claiming VM to its Batch job (R1, R4, O1, O8,
// D3101, D3102 as amended). What they hold is that the link's answer comes from
// the platform's own reads and from the attestation's SIGNED claims: the VM of
// the job the record names is accepted, and a launcher's label, a plain VM, a
// finished job, a job outside the launch's bound and a job whose id is not the
// registered one are each refused.
//
// The fixture is the real thing and not a double: VMJobLink over the two
// readers this file's package also tests (BatchJobs and ComputeInstances),
// against internal/gcpfake's Batch and Compute fakes, with an attestation
// signed by the test's own key. A test that passes here therefore says the
// reads, the parsing and the decision agree — the fakes are the platform's
// shape and not the link's, and a link that answered from a guess would ask the
// fakes nothing (readPaths).
//
// The attestations are tokens of no real VM: the key is the test's own, the
// claims are the fixture's, and nothing here is a credential of anything.

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"slices"
	"testing"
	"time"

	batch "google.golang.org/api/batch/v1"
	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// The launch every scenario of this file is about: the job the record names (its
// id, its full resource name and the id the platform gave it), and the VM the
// launcher's job runs on. The project and the region are the ones BR2's tests
// state for the installation (attestedProject, attestedRegion, attestedZone).
const (
	linkJobID   = "fb-20261120-041919-8271"
	linkJobName = identitywire.JobName("projects/" + attestedProject + "/locations/" + attestedRegion + "/jobs/" + linkJobID)
	linkJobUID  = "job-8271"

	linkVMName = "fb-20261120-041919-8271-0"
	linkVMID   = "8271"
	linkVMZone = attestedZone

	// linkOtherJobUID is the id a job created AGAIN under the same name would
	// carry: another execution, another uid (D3108, Check 830's u8-name).
	linkOtherJobUID = "job-9911"
)

// linkFixture is one installation's platform: the Batch and Compute fakes the
// link reads, the client the fixture creates the job through, and the two
// stamps every test stands on — the service's clock and the record's own write
// time.
type linkFixture struct {
	t   *testing.T
	now time.Time // the link's clock
	at  time.Time // the record's write time, which the bound is measured from

	bf *gcpfake.Batch
	cf *gcpfake.Compute
	bs *batch.Service
	cs *compute.Service

	link *VMJobLink
}

// newLinkFixture starts the fakes and the link, and creates the job and the VM
// every test starts from: one live job created a second after the record's
// write, carrying linkJobUID, with the VM the record's run is on carrying
// Batch's own mark of it.
func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	now := testNow()
	f := &linkFixture{t: t, now: now, at: now.Add(-time.Minute)}
	f.bf = gcpfake.NewBatch(t)
	f.bf.Project, f.bf.Region = attestedProject, attestedRegion
	f.cf = gcpfake.NewCompute(t)
	f.cf.Project, f.cf.Zones = attestedProject, []string{attestedZone}
	ctx := context.Background()
	var err error
	if f.bs, err = batch.NewService(ctx, option.WithEndpoint(f.bf.URL+"/"), option.WithoutAuthentication()); err != nil {
		t.Fatalf("connecting to the Batch fake: %v", err)
	}
	if f.cs, err = compute.NewService(ctx, option.WithEndpoint(f.cf.URL+"/compute/v1/"), option.WithoutAuthentication()); err != nil {
		t.Fatalf("connecting to the Compute fake: %v", err)
	}
	f.link = &VMJobLink{
		Project:   attestedProject,
		Region:    attestedRegion,
		Keys:      staticKeys{testJobKid: &testKey().PublicKey},
		Jobs:      BatchJobs{Service: f.bs},
		Instances: ComputeInstances{Service: f.cs},
		Now:       func() time.Time { return f.now },
	}
	f.createJob()
	return f
}

// createJob creates the record's job through the Batch API the reader talks to,
// as a launcher does, and writes on it the three facts the link reads: the uid
// the platform gave it, the state it is in, and when it was created. The fake
// stamps a create with the wall clock, and the bound is measured from the
// record's own time, so the create time is set explicitly.
func (f *linkFixture) createJob() {
	f.t.Helper()
	parent := "projects/" + attestedProject + "/locations/" + attestedRegion
	if _, err := f.bs.Projects.Locations.Jobs.Create(parent, &batch.Job{}).JobId(linkJobID).Do(); err != nil {
		f.t.Fatalf("creating the job: %v", err)
	}
	f.bf.SetUID(linkJobID, linkJobUID)
	f.bf.SetState(linkJobID, "RUNNING")
	f.bf.SetCreated(linkJobID, f.at.Add(time.Second))
}

// addVM makes the VM named exist in zone with labels, and gives it the numeric
// id the token's claims name it by.
func (f *linkFixture) addVM(zone, name, id string, labels map[string]string) {
	f.t.Helper()
	f.cf.AddInstance(zone, name, labels)
	f.cf.SetInstanceID(zone, name, id)
}

// jobVMLabels is what Batch writes on the VM of the fixture's job: its own mark
// of the job (batchJobUIDLabel), which is the one field of the instance that
// ties the VM to the job.
func jobVMLabels() map[string]string {
	return map[string]string{batchJobUIDLabel: linkJobUID, "fugaro": "managed"}
}

// claimsFor is the claim set of a VM identity token naming the VM given: the
// four claims inside google.compute_engine (U2), the issuer and window every
// Google ID token carries, and nothing else. It is built separately from the
// token so a test can vary one claim and sign it.
func (f *linkFixture) claimsFor(id, name, project, zone string) map[string]any {
	return map[string]any{
		"iss": googleIssuer,
		"aud": "https://fugaro.example.invalid/identity",
		"sub": "1234567890",
		"iat": f.now.Add(-time.Minute).Unix(),
		"exp": f.now.Add(time.Hour).Unix(),
		"google.compute_engine": map[string]any{
			"instance_id":   id,
			"instance_name": name,
			"project_id":    project,
			"zone":          "projects/1234567890/zones/" + zone,
		},
	}
}

// claims is the claim set of the VM the fixture put the job on.
func (f *linkFixture) claims() map[string]any {
	return f.claimsFor(linkVMID, linkVMName, attestedProject, linkVMZone)
}

// tokenFor is a VM identity token whose SIGNED claims name the VM given, as the
// metadata server's does, signed by the test's own key under the kid the
// fixture's key set holds.
func (f *linkFixture) tokenFor(id, name, project, zone string) identitywire.Attestation {
	return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, f.claimsFor(id, name, project, zone)))
}

// token is the token of the VM the fixture put the job on.
func (f *linkFixture) token() identitywire.Attestation {
	return f.tokenFor(linkVMID, linkVMName, attestedProject, linkVMZone)
}

// ask asks the link the claim's own question: is the VM that presented att a VM
// of the job the record names, carrying the id the registration wrote, created
// within the bound of the record's own write.
func (f *linkFixture) ask(att identitywire.Attestation) (bool, error) {
	return f.link.VMsJob(context.Background(), att, linkJobName, linkJobUID, f.at)
}

// readPaths is every call the two fakes answered, in the order they were made
// (Request.Seq orders them across the two servers): what the link actually read,
// which is half of what these tests hold.
func (f *linkFixture) readPaths() []string {
	all := append(f.bf.Requests(), f.cf.Requests()...)
	slices.SortFunc(all, func(a, b gcpfake.Request) int { return cmp.Compare(a.Seq, b.Seq) })
	out := make([]string, 0, len(all))
	for _, r := range all {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

// TestTheLinkAcceptsTheJobsOwnVM is the acceptance's own case: the VM the job
// runs on presents its identity token, and the link accepts it — and it accepts
// it on the platform's own two reads and not on a guess, which is what the
// recorded paths hold (the job, and then the instance the claims name).
func TestTheLinkAcceptsTheJobsOwnVM(t *testing.T) {
	f := newLinkFixture(t)
	f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())

	ok, err := f.ask(f.token())
	if err != nil {
		t.Fatalf("VMsJob: %v", err)
	}
	if !ok {
		t.Fatal("the link refused the VM of the job the record names, want accepted")
	}
	want := []string{
		"POST /v1/projects/" + attestedProject + "/locations/" + attestedRegion + "/jobs",
		"GET /v1/projects/" + attestedProject + "/locations/" + attestedRegion + "/jobs/" + linkJobID,
		"GET /compute/v1/projects/" + attestedProject + "/zones/" + linkVMZone + "/instances/" + linkVMName,
	}
	if got := f.readPaths(); !slices.Equal(got, want) {
		t.Errorf("the link's reads were %q, want %q", got, want)
	}
}

// TestALabelIsNotALink is the red step: a VM carrying only a launcher-set label
// that claims the job is refused. The launcher's own VM carries the job's
// identity in the fields a launcher writes — the labels Check 830's u1-forge
// filled a second job with, and which u1-handmade showed a hand-made VM can
// carry — and presents its own token; the job's real VM is another instance,
// which the token does not name. The link reads the instance the TOKEN names,
// so a field a launcher wrote on another instance decides nothing (the
// contract's own sentence), and a link that read a label and nothing else would
// accept this.
func TestALabelIsNotALink(t *testing.T) {
	f := newLinkFixture(t)
	// The job's own VM: the instance the claims would have to name to be
	// accepted, and the one this claim does not.
	f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
	// The launcher's VM, which is the one the token names: every launcher-set
	// label naming the job, and none of Batch's own.
	f.addVM(linkVMZone, "a-vm-the-launcher-made", "5150", map[string]string{
		"batch-job-id": linkJobID,
		"job_uid":      linkJobUID,
		"fugaro-job":   string(linkJobName),
		"fugaro":       "managed",
	})

	ok, err := f.ask(f.tokenFor("5150", "a-vm-the-launcher-made", attestedProject, linkVMZone))
	if err != nil {
		t.Fatalf("VMsJob: %v", err)
	}
	if ok {
		t.Fatal("the link accepted a VM whose only claim to the job is a launcher-set label, want refused")
	}
}

// TestAPlainVMIsRefused is O8's avenue: a plain Compute Engine VM that is no
// Batch job's. It carries no mark of any job, and it is refused even though its
// token is a real one of a real instance of this installation — and the same is
// the answer for a token naming an instance the platform does not have at all.
func TestAPlainVMIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		// labels are what the claiming VM carries; the instance exists unless
		// absent.
		labels  map[string]string
		absent  bool
		wantWhy string
	}{
		{
			name:    "a VM carrying no Batch mark at all",
			labels:  map[string]string{"fugaro": "managed"},
			wantWhy: "no job's mark",
		},
		{
			name:    "a VM carrying another job's mark",
			labels:  map[string]string{batchJobUIDLabel: linkOtherJobUID},
			wantWhy: "another job's uid",
		},
		{
			name:    "an instance the platform does not have",
			absent:  true,
			wantWhy: "not found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			if !tc.absent {
				f.addVM(linkVMZone, linkVMName, linkVMID, tc.labels)
			}
			ok, err := f.ask(f.token())
			if err != nil {
				t.Fatalf("VMsJob: %v", err)
			}
			if ok {
				t.Fatalf("the link accepted a VM that is no Batch job's (%s), want refused", tc.wantWhy)
			}
		})
	}
}

// TestAFinishedJobIsRefused: a job that has ended serves no claim, whatever its
// VM carries — every state internal/backend/batch's own mapping calls terminal,
// and a job whose state the platform answers as none.
func TestAFinishedJobIsRefused(t *testing.T) {
	for _, state := range []string{"SUCCEEDED", "FAILED", "CANCELLED", "CANCELLATION_IN_PROGRESS", "DELETION_IN_PROGRESS"} {
		t.Run(state, func(t *testing.T) {
			f := newLinkFixture(t)
			f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
			f.bf.SetState(linkJobID, state)

			ok, err := f.ask(f.token())
			if err != nil {
				t.Fatalf("VMsJob: %v", err)
			}
			if ok {
				t.Fatalf("the link accepted a VM of a job in state %s, want refused", state)
			}
			// The instance is not read for a job that has already answered
			// "no": the job's own read is the cheaper one and comes first, and
			// a refusal must not cost a read of a VM that decides nothing.
			for _, p := range f.readPaths() {
				if p == "GET /compute/v1/projects/"+attestedProject+"/zones/"+linkVMZone+"/instances/"+linkVMName {
					t.Errorf("the link read the VM for a finished job, want the job's own read to decide it")
				}
			}
		})
	}
}

// TestARecreatedJobIsNotTheRecordedOne is D3108: a job created again under the
// same name is another job with another id, and the id the launcher registered
// is what the claim is held to. A job the platform answers no id for is refused
// too, and its case carries no label at all so the tie agrees — what refuses it
// is that the record's own id is never empty.
//
// Each case carries the labels the job's own uid would put on its VM, so the tie
// between the instance and the job AGREES and the registered id is the only
// thing left to refuse it: a case whose labels named the recorded id would be
// refused by the tie instead, and would pass whether or not the id was checked.
func TestARecreatedJobIsNotTheRecordedOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		uid    string
		labels map[string]string
	}{
		{"a job carrying another id", linkOtherJobUID, map[string]string{batchJobUIDLabel: linkOtherJobUID}},
		{"a job the platform answers no id for", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			f.addVM(linkVMZone, linkVMName, linkVMID, tc.labels)
			f.bf.SetUID(linkJobID, tc.uid)

			ok, err := f.ask(f.token())
			if err != nil {
				t.Fatalf("VMsJob: %v", err)
			}
			if ok {
				t.Fatalf("the link accepted a job whose id is %q against the recorded %q, want refused", tc.uid, linkJobUID)
			}
		})
	}
}

// TestAJobCreatedOutsideTheBoundIsRefused is the bound C1 states and this task
// owns the arithmetic of — the window [recordedAt − ClaimClockTolerance,
// recordedAt + ClaimBound + ClaimClockTolerance]. The two edges are what the
// tolerance is for: this service's clock wrote the record and the platform's
// stamped the job, and a job created well outside the window is no job this
// record's ticket was for.
func TestAJobCreatedOutsideTheBoundIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		created time.Time
		want    bool
	}{
		{"a second after the record", testNow().Add(-time.Minute + time.Second), true},
		{"inside the tolerance before the record", testNow().Add(-time.Minute - time.Minute), true},
		{"at the far edge of the bound", testNow().Add(-time.Minute + identitywire.ClaimBound + identitywire.ClaimClockTolerance), true},
		{"past the bound", testNow().Add(-time.Minute + identitywire.ClaimBound + 2*identitywire.ClaimClockTolerance + time.Second), false},
		{"well before the record", testNow().Add(-time.Minute - 2*identitywire.ClaimClockTolerance - time.Second), false},
		{"hours before the record", testNow().Add(-4 * time.Hour), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
			f.bf.SetCreated(linkJobID, tc.created)

			ok, err := f.ask(f.token())
			if err != nil {
				t.Fatalf("VMsJob: %v", err)
			}
			if ok != tc.want {
				t.Fatalf("VMsJob = %v for a job created %s the record, want %v", ok, tc.created.Sub(f.at), tc.want)
			}
		})
	}
}

// TestAnAttestationThatIsNoVMsIsRefused is the claims half of the link (U2,
// D3101): what says which VM is claiming is the token's SIGNED claims, so a
// token that is not Google's, is not signed by the key it names, has expired,
// carries no instance claims, or names another installation's VM is refused —
// and every one of those is a decision about the caller and NOT a failure of
// the service, so the answer is false with no error.
func TestAnAttestationThatIsNoVMsIsRefused(t *testing.T) {
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	for _, tc := range []struct {
		name string
		att  func(*linkFixture) identitywire.Attestation
	}{
		{"an attestation that is not a token", func(*linkFixture) identitywire.Attestation {
			return identitywire.Attestation("not-a-token")
		}},
		{"a token signed by another key", func(f *linkFixture) identitywire.Attestation {
			return identitywire.Attestation(signJWT(f.t, otherKey, testJobKid, f.claims()))
		}},
		{"a token naming a key id Google does not publish", func(f *linkFixture) identitywire.Attestation {
			return identitywire.Attestation(signJWT(f.t, testKey(), "no-such-kid", f.claims()))
		}},
		{"a token not signed with RS256", func(f *linkFixture) identitywire.Attestation {
			return identitywire.Attestation(signJWTAlg(f.t, testKey(), testJobKid, "none", f.claims()))
		}},
		{"an expired token", func(f *linkFixture) identitywire.Attestation {
			c := f.claims()
			c["exp"] = f.now.Add(-time.Minute).Unix()
			return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, c))
		}},
		{"a token issued in the future", func(f *linkFixture) identitywire.Attestation {
			c := f.claims()
			c["iat"] = f.now.Add(time.Hour).Unix()
			return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, c))
		}},
		{"a token whose issuer is not Google", func(f *linkFixture) identitywire.Attestation {
			c := f.claims()
			c["iss"] = "https://accounts.example.invalid"
			return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, c))
		}},
		{"a token carrying no instance claims", func(f *linkFixture) identitywire.Attestation {
			c := f.claims()
			delete(c, "google.compute_engine")
			return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, c))
		}},
		{"a token whose claims name no instance name", func(f *linkFixture) identitywire.Attestation {
			c := f.claims()
			ce := c["google.compute_engine"].(map[string]any)
			ce["instance_name"] = ""
			return identitywire.Attestation(signJWT(f.t, testKey(), testJobKid, c))
		}},
		{"a token of another installation's project", func(f *linkFixture) identitywire.Attestation {
			return f.tokenFor(linkVMID, linkVMName, "another-project", linkVMZone)
		}},
		{"a token of a VM in another region", func(f *linkFixture) identitywire.Attestation {
			return f.tokenFor(linkVMID, linkVMName, attestedProject, "us-central1-a")
		}},
		{"a token naming another VM of this job's zone", func(f *linkFixture) identitywire.Attestation {
			return f.tokenFor("9999", "another-vm", attestedProject, linkVMZone)
		}},
		{"a token whose instance id is not the platform's", func(f *linkFixture) identitywire.Attestation {
			// The instance exists under the name the claims use and carries the
			// job's own mark; only its id disagrees with the signed claim, which
			// is the cross-check and nothing else.
			return f.tokenFor("9999", linkVMName, attestedProject, linkVMZone)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
			ok, err := f.ask(tc.att(f))
			if err != nil {
				t.Fatalf("VMsJob answered an error for %s, want false and no error: %v", tc.name, err)
			}
			if ok {
				t.Fatalf("the link accepted %s, want refused", tc.name)
			}
		})
	}
}

// TestAReadThatFailedIsNotAnAnswer is C1's other arm: a read that failed is the
// service's own failure and never a decision about the caller, so it is an error
// and not a false — a run refused for the wrong reason is a run nobody can
// debug. A key set that could not be read is the same kind of failure: the
// token was not judged at all, so no answer about the caller may be given.
func TestAReadThatFailedIsNotAnAnswer(t *testing.T) {
	t.Run("the key set could not be read", func(t *testing.T) {
		f := newLinkFixture(t)
		f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
		f.link.Keys = errKeys{err: errors.New("the key endpoint is unreachable")}

		if ok, err := f.ask(f.token()); err == nil {
			t.Fatalf("VMsJob = %v, nil for a key set that could not be read, want an error", ok)
		}
	})
	t.Run("the job could not be read", func(t *testing.T) {
		f := newLinkFixture(t)
		f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
		f.bf.Refuse(403, "PERMISSION_DENIED", "forbidden", "the caller is not allowed to read this job")

		if ok, err := f.ask(f.token()); err == nil {
			t.Fatalf("VMsJob = %v, nil for a job read that failed, want an error", ok)
		}
	})
	t.Run("the VM could not be read", func(t *testing.T) {
		f := newLinkFixture(t)
		f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
		f.cf.Refuse(503, "UNAVAILABLE", "unavailable", "the instance could not be read")

		if ok, err := f.ask(f.token()); err == nil {
			t.Fatalf("VMsJob = %v, nil for a VM read that failed, want an error", ok)
		}
	})
	t.Run("a job the platform does not have is no error", func(t *testing.T) {
		f := newLinkFixture(t)
		f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
		f.bf.RefusePath("/jobs/"+linkJobID, 404, "NOT_FOUND", "notFound", "job not found")

		ok, err := f.ask(f.token())
		if err != nil {
			t.Fatalf("VMsJob answered an error for a job the platform does not have, want false: %v", err)
		}
		if ok {
			t.Fatal("the link accepted a claim on a job the platform does not have")
		}
	})
	t.Run("a link that is not wired is an error", func(t *testing.T) {
		f := newLinkFixture(t)
		f.addVM(linkVMZone, linkVMName, linkVMID, jobVMLabels())
		f.link.Jobs = nil

		if ok, err := f.ask(f.token()); err == nil {
			t.Fatalf("VMsJob = %v, nil for a link with no job reader, want an error", ok)
		}
	})
}
