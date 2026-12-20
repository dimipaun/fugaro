package cli

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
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

// projectVersions lists the project document's generations with their
// metadata. A seam for tests.
var projectVersions = func(ctx context.Context, b *blobx.Bucket) ([]blobx.Generation, error) {
	return b.ListVersions(ctx, infra.ProjectConfigObject)
}

// guardMovedKeys puts back into theirs each moved key the base held and theirs
// lacks, with ours' value, when the first generation after the base that lacks
// it was written before moveRelease: that writer dropped it as personal, it did
// not delete it (R12). A deletion written at or after moveRelease stands. When
// the generations cannot be listed, every such key is kept.
func guardMovedKeys(ctx context.Context, b *blobx.Bucket, baseGen int64, base, ours, theirs []byte, warn func(string)) []byte {
	baseKeys, theirKeys, ourNodes := projectKeyNodes(base), projectKeyNodes(theirs), projectKeyNodes(ours)
	var lacking []string
	for k := range movedKeys {
		if baseKeys[k] != nil && theirKeys[k] == nil && ourNodes[k] != nil {
			lacking = append(lacking, k)
		}
	}
	if len(lacking) == 0 {
		return theirs
	}
	slices.Sort(lacking)
	vs, err := projectVersions(ctx, b)
	if err != nil {
		warn(fmt.Sprintf("kept %s: the project config's versions could not be listed: %s", strings.Join(lacking, ", "), safetext.FieldErr(err)))
	}
	slices.SortFunc(vs, func(a, c blobx.Generation) int { return cmp.Compare(a.Generation, c.Generation) })
	out := theirs
	for _, k := range lacking {
		writer, judged := "", err != nil
		for _, v := range vs {
			if v.Generation <= baseGen || judged {
				continue
			}
			data, rerr := b.ReadGeneration(ctx, infra.ProjectConfigObject, v.Generation)
			if rerr != nil {
				writer, judged = "", true
				break
			}
			if projectKeyNodes(data)[k] == nil {
				writer, judged = v.Metadata["fugaro-version"], true
			}
		}
		if err == nil && !writtenBeforeMove(writer) {
			continue
		}
		next, serr := setTopLevelKey(out, k, ourNodes[k], projectKeyTexts(ours)[k])
		if serr != nil {
			continue
		}
		out = next
		if err == nil {
			who := "an unknown Fugaro"
			if writer != "" {
				who = "Fugaro " + pluginwire.Printable(writer)
			}
			warn(fmt.Sprintf("kept %s: %s published without it, as a key of each machine", k, who))
		}
	}
	return out
}
