package gitprov

import (
	"errors"
	"time"
)

// ErrBadArtifact marks an artifact read that would fail the same way again, so
// its reader remembers the run rather than downloading it again.
var ErrBadArtifact = errors.New("unusable CI artifact")

// FullCIEvents are the events whose runs can be full CI (D5009). A fork reaches
// a repository's CI only by pull_request, which is not one.
var FullCIEvents = []string{"schedule", "workflow_dispatch", "push"}

// CIRun is one CI run.
type CIRun struct {
	ID  int64
	SHA string
	// HeadRepo is owner/name; a fork's differs from the repository's.
	HeadRepo string
	Event    string
	// Conclusion is the host's word for how the run ended: "success", "failure"...
	Conclusion string
	At         time.Time
}

// CIArtifact is one downloaded artifact. Its files carry no names: nothing
// writes a path an archive chose.
type CIArtifact struct {
	Name  string
	Files [][]byte
}
