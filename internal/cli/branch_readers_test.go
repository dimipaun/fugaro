package cli

//fugaro:labels followups

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const slugTail = "--fix-login"

func TestDiagnoseUsesTheTasksRunBranch(t *testing.T) {
	diagnoseHostStub(t, followUpPR(12, "fugaro/"+diagnoseMsgRun+slugTail, gitprov.PROpen))
	f := newCloudFixture(t)
	exec := seedRun(t, f, diagnoseMsgRun, "", "dana@example.com", true)
	rec := prRecord(diagnoseMsgRun, exec, 99, 1.5)
	rec.Messages = &runmsg.Record{Accepting: true, Format: runmsg.Format}
	writeRecord(t, f, diagnoseMsgRun, rec)

	ctx := context.Background()
	b, err := blobx.Open(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec := firstRunSpec(diagnoseMsgRun)
	spec.RunBranch = "fugaro/" + diagnoseMsgRun + slugTail
	if err := runstore.Open(b.Bucket, appSlug, diagnoseMsgRun).WriteTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(runmsg.Message{Version: runmsg.Format, Seq: 3, Text: "the flaky test is known", SentAt: diagnoseMsgSent})
	if _, err := b.Create(ctx, runmsg.Path(appSlug, diagnoseMsgRun, 3), raw, "application/json"); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := execute(t, "diagnose", diagnoseMsgRun)
	if err != nil {
		t.Fatalf("diagnose: %v (%s)", err, errOut)
	}
	if !strings.Contains(out, "--pr 12 --repo acme/app") {
		t.Errorf("the line does not carry the pull request of the task's run branch:\n%s", out)
	}
}

func TestFollowupsFindsASluggedBranchsPR(t *testing.T) {
	f := newCloudFixture(t)
	launchable(t, f)
	id := wallRunIDAt(0, "090000", "aaaa")
	spec := firstRunSpec(id)
	spec.RunBranch = "fugaro/" + id + slugTail
	seedSpec(t, f, spec, false)
	rec := parentRecord(id)
	rec.Deferred = allDeferred(t)
	writeRecord(t, f, id, rec)
	followUpsStub(t, followUpPR(7, spec.RunBranch, gitprov.PRMerged))

	out, _, err := execute(t, "followups", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc := followUpsDoc(t, id); doc.Branch != spec.RunBranch {
		t.Errorf("branch = %q, want %q", doc.Branch, spec.RunBranch)
	}
}

func TestFollowupsIgnoresARecordedBranchTheTaskDoesNotName(t *testing.T) {
	spec := firstRunSpec("20261206-000100-abcd")
	spec.RunBranch = "fugaro/20261206-000100-abcd" + slugTail
	got, err := followUpsBranch(appSlug, spec.RunID, spec)
	if err != nil || got != spec.RunBranch {
		t.Fatalf("branch = %q, %v; want the task's run branch", got, err)
	}
	if got, err := followUpsBranch(appSlug, spec.RunID, firstRunSpec(spec.RunID)); err != nil || got != "fugaro/"+spec.RunID {
		t.Fatalf("branch = %q, %v; want the bare branch for a task with none", got, err)
	}
}

func TestResumeOfASluggedRunContinuesItsBranch(t *testing.T) {
	ts := &task.Spec{Version: 1, RunBranch: "fugaro/20261206-000100-abcd" + slugTail}
	next := resumeTask(ts, &runstore.Record{}, "20261206-000100-abcd", "20261206-000200-abcd")
	if next.Branch != ts.RunBranch || next.RunBranch != "" {
		t.Errorf("branch %q, run_branch %q; want the run branch as the branch and run_branch cleared", next.Branch, next.RunBranch)
	}
}

func TestResumeIgnoresARecordedBranchTheTaskDoesNotName(t *testing.T) {
	rec := &runstore.Record{Branch: "fugaro/other-run"}
	next := resumeTask(&task.Spec{Version: 1}, rec, "20261206-000100-abcd", "20261206-000200-abcd")
	if next.Branch != "fugaro/20261206-000100-abcd" {
		t.Errorf("branch = %q, want the paused run's bare branch, not the record's", next.Branch)
	}
}
