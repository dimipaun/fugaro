package imagecheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// BuildVersion is the build-record schema version this package writes.
const BuildVersion = 1

// Build is the last image build fugaro submitted for one workflow, written to
// the runs bucket before the build is waited for. The record step's image.json
// is written by the build itself and so exists only for a build that got that
// far; this one is the operator's own note of what it submitted, which is what
// makes a build that failed at its credential step — or one whose wait was
// lost — findable from fugaro (docs/design/v1.md, fugaro image status).
//
// It is a different writer from image.json's and says different things: the
// build ID and where it runs, not what the image was built from. Status is
// written only once the wait saw the build end, so an empty one means "still
// running, or nobody watched it" and never "it succeeded".
type Build struct {
	Version  int    `json:"version"`
	Repo     string `json:"repo"`
	Workflow string `json:"workflow"`
	BuildID  string `json:"build_id"`
	Region   string `json:"region"`
	Project  string `json:"project"`
	LogURL   string `json:"log_url,omitempty"`
	// SubmittedAt is when this fugaro handed the build to Cloud Build.
	SubmittedAt time.Time `json:"submitted_at"`
	// FugaroVersion is the CLI that submitted it, "" when unknown.
	FugaroVersion string `json:"fugaro_version,omitempty"`
	// BaseRef is the base image the build was given, as it was given it.
	BaseRef string `json:"base_ref,omitempty"`
	// Status is the Cloud Build status the wait ended on, "" while none did.
	Status string `json:"status,omitempty"`
	// FailedStep is the step Cloud Build marked FAILURE, "" when the build
	// ended other than FAILURE or the read named none.
	FailedStep string     `json:"failed_step,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// BuildKey is the build record's object in the runs bucket. It is written by
// the operator's own fugaro, not by the build: the build account writes
// image.json beside it.
func BuildKey(slug, workflow string) string {
	return "builds/" + slug + "/" + workflow + "/build.json"
}

// ParseBuild decodes a build record. Unknown fields are ignored, so a record a
// newer fugaro wrote still reads.
func ParseBuild(data []byte) (*Build, error) {
	var b Build
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("the build record: %w", err)
	}
	if b.Version < 1 {
		return nil, errors.New("the build record has no version")
	}
	return &b, nil
}

// Failed reports whether the build is known to have ended other than SUCCESS.
// A build whose end nobody saw is not a failure: it may still be running, and
// a status that is not a terminal one is exactly that (gcp.TerminalStatus).
func (b *Build) Failed() bool {
	return b != nil && b.Status != "SUCCESS" && gcp.TerminalStatus(b.Status)
}

// LogCommand is the gcloud command that reads the build's log, or "" when the
// record names no build or no region to read it in.
func (b *Build) LogCommand() string {
	if b == nil || b.BuildID == "" || b.Region == "" {
		return ""
	}
	cmd := "gcloud builds log " + b.BuildID + " --region " + b.Region
	if b.Project != "" {
		cmd += " --project " + b.Project
	}
	return cmd
}
