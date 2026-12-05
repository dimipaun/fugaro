package cli

// Every image build fugaro submits is written to the runs bucket before it is
// waited for (imagecheck.Build), so a build that fails where its own record
// step never runs — the credential step, or a wait this process lost — is
// still findable: `fugaro image status` reads the record back and prints the
// failing step and the gcloud command that reads the log. The record step's
// image.json cannot do that job: a build that failed before it has none.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// submittedBuild is the record of a build fugaro has just submitted, before
// its wait: what the operator's own side knows of it. The status and the
// failing step are the wait's to fill in.
func submittedBuild(lc *localcfg.Config, repo, workflow, base string, res gcp.BuildResult) imagecheck.Build {
	return imagecheck.Build{
		Version: imagecheck.BuildVersion, Repo: repo, Workflow: workflow,
		BuildID: res.ID, Region: lc.BuildRegion(), Project: lc.GCPProject,
		LogURL: res.LogURL, SubmittedAt: time.Now().UTC(),
		FugaroVersion: Version, BaseRef: base,
	}
}

// endedBuild is rec with the wait's answer on it: the status the build ended
// on and the step it stopped at. It is written only for a build whose end was
// really seen — a lost wait leaves the record as the submission wrote it,
// since a build nobody watched is not one that succeeded.
func endedBuild(rec imagecheck.Build, res gcp.BuildResult) imagecheck.Build {
	at := time.Now().UTC()
	rec.Status, rec.FailedStep, rec.FinishedAt = res.Status, res.FailedStep, &at
	if res.LogURL != "" {
		rec.LogURL = res.LogURL
	}
	return rec
}

// recordBuild writes rec where fugaro image status reads it (recordReadURL),
// and returns a warning when it could not. The build is submitted and billing
// by then, so a bucket that refuses the write is not a reason to fail the
// command — it is a reason to say the build will not be findable from fugaro.
func recordBuild(ctx context.Context, lc *localcfg.Config, slug, workflow string, rec imagecheck.Build) error {
	b, err := openRecordBucket(ctx, recordReadURL(lc))
	if err != nil {
		return err
	}
	defer b.Close()
	return putBuildRecord(ctx, b, slug, workflow, rec)
}

func putBuildRecord(ctx context.Context, b *blobx.Bucket, slug, workflow string, rec imagecheck.Build) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return b.Put(ctx, imagecheck.BuildKey(slug, workflow), data, "application/json")
}

// buildRecordWarning is the warning a caller shows when a build could not be
// recorded, or "" when it was: the record is what makes the build findable, so
// a write that failed is said rather than swallowed, and the build's own log
// URL is where its progress is still readable.
func buildRecordWarning(err error, logURL string) string {
	if err == nil {
		return ""
	}
	where := ""
	if logURL != "" {
		where = "; its log is at " + logURL
	}
	return fmt.Sprintf("the build could not be recorded, so fugaro image status will not name it (%s)%s", oneLineCLI(err.Error()), where)
}

// warnBuildRecord prints buildRecordWarning to w, when there is one.
func warnBuildRecord(w io.Writer, err error, logURL string) {
	if msg := buildRecordWarning(err, logURL); msg != "" {
		fmt.Fprintf(w, "fugaro: warning: %s\n", msg)
	}
}
