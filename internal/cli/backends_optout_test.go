package cli

//fugaro:labels backends

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// backends_optout_test.go is task BR20 of docs/batch-run-identity's plan:
// `fugaro backends opt-out` withdraws the installation's Cloud Batch opt-in
// fact and publishes it (R16, D3111). The command is an operator's and asks
// nothing; it is refused while a Batch run of the installation is in flight —
// a queued job is one — read the way the retiring update reads runs, so no
// Batch API call is made (R16, U9); merely selecting cloud-run on a machine
// does not withdraw the fact; and a launch after the withdrawal is refused with
// opting in AGAIN as the fix.
//
// The rig is the update door's own (updateRig), because the in-flight fence is
// the retiring update's count (batchRunsInFlight, init_compute.go): the
// registry the update's note reads is the installation's budget database, which
// a managed installation has, and buildBudgetForRig gives the rig one. The
// publication is a file:// bucket (sharedRuns) so that the published object is
// the thing the test reads back.

// optOutOperator is who the rig's config says the caller is (initConfig's
// user:test@example.com, which localcfg.Me answers with) written as the member
// the operator lists hold. opt-out is an operator's command, so the list has to
// place this identity (R16) — the same member, in the spelling the installation
// lists use.
const optOutOperator = "user:test@example.com"

// optOutRig is the installation the cases below write on: an installation
// provisioned for Batch and opted in, a published bucket of its own, and the
// registry a managed installation has. operator is whether the caller is placed
// on the installation's operators list — the fence the non-operator case takes
// back out.
func optOutRig(t *testing.T, operator bool) (*initRig, string) {
	t.Helper()
	r := updateRig(t)
	computeReadyWith(t, r, computeOwnPin)
	r.appendConfig(t, "batch:\n  image: "+computeOwnPin+"\n  opt_in: "+localcfg.BatchOptInOn+"\n")
	if operator {
		// version 1 spells the operators list `launchers` (ConfigVersion's fold
		// moves the word: v1's `operators` is this release's admins), so the
		// list the command reads is written in its v1 spelling here.
		r.appendConfig(t, "terraform: { launchers: [\""+optOutOperator+"\"] }\n")
	}
	dir := sharedRuns(t)
	r.appendConfig(t, "bucket_url: file://"+dir+"\n")
	r.save(t)
	if operator {
		accessRunAs(t, optOutOperator)
	}
	publishableBudget(t, r)
	// The record bucket the in-flight count reads: the shared object lives in
	// this rig's own directory, so the bucket the count lists is a mem:// one
	// unless a case replaces it with the launch records it wants counted (the
	// update door's rigs).
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "mem://") }
	t.Cleanup(func() { openRecordBucket = prev })
	return r, dir
}

// publishableBudget gives the rig the registry a managed installation has AND a
// budget block a shared publish accepts. The fake's own URL is http, which
// ParseShared refuses from a published config — every machine reads it, so a
// local emulator URL in it is a teammate's command pointed at nothing — so the
// block names the database the way an installation does and a transport carries
// every request to the fake the rig seeded (init_firebase_test.go's carryToFake,
// the same shape the foreign-database rig uses).
func publishableBudget(t *testing.T, r *initRig) {
	t.Helper()
	db := buildBudgetForRig(t, r)
	local := budgetBlock(db)
	// The four facts ParseShared holds a published budget block to: this
	// project's database, this project, and the signer the Firebase module
	// creates, all spelled as the reader checks them (infra.CheckFirebaseOutputsFor).
	published := `budget: { mode: observe, per_run_usd: 50, firebase_project: proj-1234, rtdb_url: "https://proj-1234-default-rtdb.firebaseio.com", token_signer: fugaro-token-signer@proj-1234.iam.gserviceaccount.com }` + "\n"
	data := readFileString(t, r.cfg)
	if !strings.Contains(data, local) {
		t.Fatalf("the rig's budget block is not the one this rewrites:\n%s", data)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(data, local, published, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := url.Parse(db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
}

// optOut runs the command the way an operator does, aimed at the rig's own
// config file. It returns the transcript, stderr and the error.
func optOut(t *testing.T, r *initRig) (string, string, error) {
	t.Helper()
	return executeStdin(t, "", "backends", "opt-out", "--config", r.cfg)
}

// TestAnOperatorOptsOut is BR20's red step and its whole point: an operator's
// explicit command writes the fact's third state into this machine's own config
// and publishes it, so the whole installation reads the withdrawal (R16,
// D3111). Selecting cloud-run does NOT (the case below), and no launch opts the
// installation out: this command is the only writer of a withdrawal.
func TestAnOperatorOptsOut(t *testing.T) {
	r, dir := optOutRig(t, true)
	if got := localOptIn(t, r.cfg); got != localcfg.BatchOptInOn {
		t.Fatalf("the rig is not an installation that opted in: batch.opt_in = %q", got)
	}
	spy := &readerSpy{Reader: strings.NewReader("")}
	out, _, err := executeStdinReader(t, spy, "backends", "opt-out", "--config", r.cfg)
	if err != nil {
		t.Fatalf("an operator's opt-out was refused: %v\n%s", err, out)
	}
	if got := localOptIn(t, r.cfg); got != localcfg.BatchOptInWithdrawn {
		t.Errorf("the opt-out left this machine's block with the fact %q, want %q:\n%s", got, localcfg.BatchOptInWithdrawn, readFileString(t, r.cfg))
	}
	if got := publishedOptIn(t, dir); got != localcfg.BatchOptInWithdrawn {
		t.Errorf("the published block carries the opt-in fact %q, want %q: the withdrawal is the installation's and every machine reads it off the runs bucket (R16, R15)", got, localcfg.BatchOptInWithdrawn)
	}
	if spy.read {
		t.Error("the opt-out read stdin: it asks nothing (the no-prompt policy)")
	}
	if !strings.Contains(out, "opted out") || !strings.Contains(out, "fugaro update") {
		t.Errorf("the opt-out does not say what it leaves: the withdrawal, and the update a machine with a local config follows at (R16, O19):\n%s", out)
	}
}

// TestSelectingCloudRunDoesNotOptOut: the red step's other half. `fugaro
// backends use cloud-run` is one machine choosing where its own launches go; it
// withdraws nothing (R16). The fact is the installation's, written by an
// operator's selection and by the opt-out command alone, and a teammate's
// direction back must not move every other machine of the installation.
func TestSelectingCloudRunDoesNotOptOut(t *testing.T) {
	r, dir := optOutRig(t, true)
	// The installation SELECTS Cloud Batch — the direction back has to be a real
	// change — and the published copy carries the opt-in, so a withdrawal would
	// be visible in both places.
	r.appendConfig(t, "backend: cloud-batch\n")
	r.save(t)
	seedShippedOptIn(t, r)
	out, _, err := executeStdin(t, "", "backends", "use", "cloud-run", "--config", r.cfg)
	if err != nil {
		t.Fatalf("selecting cloud-run was refused: %v\n%s", err, out)
	}
	if got := localOptIn(t, r.cfg); got != localcfg.BatchOptInOn {
		t.Errorf("selecting cloud-run changed this machine's own opt-in fact to %q: one machine's direction back is not the installation opting out (R16)", got)
	}
	if got := publishedOptIn(t, dir); got != localcfg.BatchOptInOn {
		t.Errorf("selecting cloud-run published the opt-in fact %q: the published copy is the installation's, and a selection that is not an operator's opt-out must not move it (R16, R15)", got)
	}
}

// TestOptOutIsRefusedWhileABatchJobIsLive: R16's in-flight fence. The withdrawal
// calls down the next update, which applies the compute root with the grants
// off, and those grants are what a live run claims with and is served by — so
// the command is refused, with the count, and writes nothing. The count is the
// retiring update's own read, narrowed to the runs launched on this backend, so
// no Batch API call is made (R16, U9).
func TestOptOutIsRefusedWhileABatchJobIsLive(t *testing.T) {
	r, dir := optOutRig(t, true)
	queueBatchRun(t, r)
	before := readFileString(t, r.cfg)
	_, _, err := optOut(t, r)
	if err == nil {
		t.Fatal("an opt-out was admitted with a Batch run of the installation in flight: the next update would take away the grants that run claims with (R16)")
	}
	for _, want := range []string{"refusing to opt out", "1 run", "in flight", "nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused opt-out wrote the file:\n%s", after)
	}
	if _, err := os.Stat(sharedObjectPath(dir)); err == nil {
		t.Errorf("the refused opt-out published the shared config:\n%s", readFileString(t, sharedObjectPath(dir)))
	}
}

// TestOptOutCountsAQueuedBatchRun: a queued job is a run in flight too (U9). Its
// VM does not exist yet, so the registry the update's note reads holds no entry
// of it — the launcher's launch record is written when the job is created and is
// all there is — and a command that counted only the registry would withdraw the
// fact under a job that then starts and cannot be served.
func TestOptOutCountsAQueuedBatchRun(t *testing.T) {
	r, _ := optOutRig(t, true)
	launchedBatchRun(t, r, "")
	_, _, err := optOut(t, r)
	if err == nil {
		t.Fatal("an opt-out was admitted under a queued Batch job: the run's launch record names the backend and is what the count exists to read (U9)")
	}
	for _, want := range []string{"refusing to opt out", "1 run", "in flight"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not count the queued run (%q): %v", want, err)
		}
	}
	if got := localOptIn(t, r.cfg); got != localcfg.BatchOptInOn {
		t.Errorf("the refused opt-out changed the fact to %q", got)
	}
}

// TestOptOutIsRefusedWhenTheRunsCannotBeRead: the count the fence rests on can
// itself fail to be read — a transient error, a rules change, a token that will
// not mint — and that is not an empty count. The removal the opt-out calls down
// is IAM and cannot be undone, so "could not look" is never "nothing is in
// flight": the command refuses and writes nothing, the way the retiring update
// leaves the grants for a later update. The registry is the read denied here,
// and the Batch run the count would have named is in the bucket as well, so what
// stands is a run whose launch record is there.
func TestOptOutIsRefusedWhenTheRunsCannotBeRead(t *testing.T) {
	r, dir := optOutRig(t, true)
	launchedBatchRun(t, r, "")
	buildBudgetForRig(t, r).DenyRead("agents")
	before := readFileString(t, r.cfg)
	_, _, err := optOut(t, r)
	if err == nil {
		t.Fatal("an opt-out was admitted on a count that could not be read: the update that follows removes grants a Batch run claims with, so a count nobody can read must refuse like the update (R16)")
	}
	for _, want := range []string{"refusing to opt out", "could not be read", "the registry", "nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused opt-out wrote the file:\n%s", after)
	}
	if _, err := os.Stat(sharedObjectPath(dir)); err == nil {
		t.Errorf("the refused opt-out published the shared config:\n%s", readFileString(t, sharedObjectPath(dir)))
	}
}

// TestANonOperatorCannotOptOut: opting the installation out is an operator's
// answer, like opting it in (R16, R2). An identity the lists do not place is
// refused, nothing is written and nothing is published. The refusal comes before
// the in-flight read, so it names the operator rather than the installation's
// runs.
func TestANonOperatorCannotOptOut(t *testing.T) {
	r, dir := optOutRig(t, false)
	before := readFileString(t, r.cfg)
	_, _, err := optOut(t, r)
	if err == nil {
		t.Fatal("a person who is not an operator withdrew the installation's opt-in: the fact is the installation's and an operator's to write (R16)")
	}
	for _, want := range []string{"refusing to opt out", "operator", "operators list"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused opt-out wrote the file:\n%s", after)
	}
	if _, err := os.Stat(sharedObjectPath(dir)); err == nil {
		t.Errorf("the refused opt-out published the shared config:\n%s", readFileString(t, sharedObjectPath(dir)))
	}
}

// TestALaunchAfterOptOutNamesOptingIn: after the withdrawal, a launch on Batch
// is refused before anything is created — the fact is read from the machine's
// own block, and its fix is opting in AGAIN, which is the same selection a
// second time (R16, D3111). The withdrawn state is named apart from an absent
// one, because a machine that opted in once and took it back is not one that
// never chose.
func TestALaunchAfterOptOutNamesOptingIn(t *testing.T) {
	r, _ := optOutRig(t, true)
	if out, _, err := optOut(t, r); err != nil {
		t.Fatalf("the opt-out: %v\n%s", err, out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, r.cfg)))
	if err != nil {
		t.Fatalf("%s does not read back: %v", r.cfg, err)
	}
	if !lc.Batch.OptInWithdrawn() {
		t.Fatalf("the rig's config does not carry the withdrawal: batch.opt_in = %q", lc.Batch.OptIn)
	}
	err = batchOptInLaunchRefusal(lc, &task.Spec{Repo: "acme/app"})
	if err == nil {
		t.Fatal("a Batch launch was admitted on an installation whose opt-in was withdrawn: the fact refuses it before anything is created (R3, R17)")
	}
	for _, want := range []string{"withdrawn", "opt this installation in again", "backends use cloud-batch", "nothing was created"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the launch refusal does not say %q: %v", want, err)
		}
	}
}

// seedShippedOptIn publishes the rig's own block with the opt-in fact, so a
// later write that would drop or change it is visible in the published copy as
// well as in the file. It is publishSharedOptIn, the writer the two opt-in
// commands use (R15), and not a hand-built object.
func seedShippedOptIn(t *testing.T, r *initRig) {
	t.Helper()
	lc, err := localcfg.Parse([]byte(readFileString(t, r.cfg)))
	if err != nil {
		t.Fatalf("%s does not read back: %v", r.cfg, err)
	}
	if _, _, err := publishSharedOptIn(context.Background(), lc, localcfg.BatchOptInOn, func(string) {}); err != nil {
		t.Fatalf("seeding the published opt-in: %v", err)
	}
}
