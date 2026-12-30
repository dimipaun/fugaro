package cli

//fugaro:labels followup

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/task"
)

// TestResumeNoPRRetryReadsNoPullRequest: a --retry of a resume with no pull
// request has no chain on a pull request to re-read; asking for pull request 0
// would scan the repository's runs instead. A nil environment fails the test
// if anything is read.
func TestResumeNoPRRetryReadsNoPullRequest(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20260927-110000-a001", Repo: "acme/app", Ref: "main",
		Branch: "fugaro/20260927-080000-a000", PreviousRun: "20260927-080000-a000", Resumes: "20260927-080000-a000"}
	if err := recheckFollowUp(context.Background(), nil, "acme-app", spec, io.Discard); err != nil {
		t.Fatalf("recheckFollowUp = %v; want nil for a resume with no pull request", err)
	}
}

// TestAResumeKeepsTheMark: a resume launches with the paused run's own mark, and
// with none where that run had none.
func TestAResumeKeepsTheMark(t *testing.T) {
	const paused = "20261206-000100-abcd"
	for _, c := range []struct {
		name, launch string
		want         bool
	}{
		{"marked", `{"version":1,"run_id":"` + paused + `","person_instructed":true}`, true},
		{"not marked", `{"version":1,"run_id":"` + paused + `"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newResumeRig(t)
			pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
			ctx := context.Background()
			b, err := blob.OpenBucket(ctx, r.f.bucket)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if err := b.WriteAll(ctx, "runs/"+appSlug+"/"+paused+"/launch.json", []byte(c.launch), nil); err != nil {
				t.Fatal(err)
			}
			out, errOut, err := execute(t, "resume", "--json", paused)
			if err != nil {
				t.Fatalf("%v\n%s", err, errOut)
			}
			var doc struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if got := launchRecordOf(t, r.f, doc.RunID).PersonInstructed; got != c.want {
				t.Errorf("person_instructed = %v, want %v", got, c.want)
			}
		})
	}
}
