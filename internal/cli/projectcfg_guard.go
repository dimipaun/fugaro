package cli

import (
	"context"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
)

// moveRelease is the release that ships one project file (docs/one-project-file):
// a document an older release wrote never carries the keys it made shared,
// because that release's publish dropped them as personal (F3, D4486, R12).
const moveRelease = "0.45.0"

// movedKeys are the keys moveRelease made shared that were personal before it.
var movedKeys = map[string]bool{
	"locations": true, "intake": true, "secret_expires": true,
	"secret_rotation_days": true, "issues": true, "escalation": true,
}

// writtenBeforeMove is whether a document's fugaro-version is older than
// moveRelease, missing, or not a release (a dev build): such a writer's
// document lacks a moved key without meaning to delete it (R12, R17).
func writtenBeforeMove(version string) bool {
	if !releaseRE.MatchString(version) {
		return true
	}
	m, w := strings.Split(version, "."), strings.Split(moveRelease, ".")
	for i := range 3 {
		a, _ := strconv.Atoi(m[i])
		b, _ := strconv.Atoi(w[i])
		if a != b {
			return a < b
		}
	}
	return false
}

// projectGenWriter is the fugaro-version a generation of the project document
// carries, "" when the listing does not name it. A seam for tests.
var projectGenWriter = func(ctx context.Context, b *blobx.Bucket, gen int64) (string, error) {
	vs, err := b.ListVersions(ctx, infra.ProjectConfigObject)
	if err != nil {
		return "", err
	}
	for _, v := range vs {
		if v.Generation == gen {
			return v.Metadata["fugaro-version"], nil
		}
	}
	return "", nil
}
