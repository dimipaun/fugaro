package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// TestAgentMayBuild is AG5d: builds are an agent's too (D3425). A billable
// build asks no session for an answer -- `image build` leases each submission
// against the caps (T4, D1543), and the catalog check job is bounded by its own
// decision rather than by this guard (refuseJobSubmission) -- so `image build`
// and the project's `image check --job --catalog` admit a coding agent's
// session, and each subtest asserts the build was submitted rather than that
// nothing refused: "no refusal" is not the acceptance, the submission is.
//
// The repository's own check job is gone (D3817), so the submission it used to
// make has no session to admit; what a `--job` without `--catalog` answers now
// is image.go's exit-0 notice, tested with the rest of that door.
//
// `image build` has no refusal left for a session -- §A's reasons no longer
// name one, and the "cloud changes" refusal went with the prompt (T4) -- so
// what its subtest holds is that the build really lands in a session, not that
// something was removed.
//
// What a build READS is a separate question, and not this lift's: an entry
// whose Dockerfile is copied with the person's own credential keeps its
// refusal in a session (SECURITY.md; catalog_provider_test.go's "a coding
// agent's session reads nothing"), and a repository the installation's
// credentials service serves is read keylessly instead. No build here needs
// that read: this entry is an inline definition, copied with no repository
// read at all, and the catalog check job rebuilds from a definition the runs
// bucket already holds.
func TestAgentMayBuild(t *testing.T) {
	t.Run("a catalog entry's build", func(t *testing.T) {
		noAgentSession(t)
		fb, _, _ := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
		t.Setenv("CLAUDECODE", "1")

		_, errOut, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
		if err != nil {
			t.Fatalf("an agent's session may build a catalog entry: %v\n%s", err, errOut)
		}
		if got := buildPosts(fb); got != 1 {
			t.Fatalf("builds submitted = %d, want the entry's one", got)
		}
		if !strings.Contains(errOut, "submits a Cloud Build for") {
			t.Errorf("the build printed no line of its own:\n%s", errOut)
		}
	})

	t.Run("the project's catalog check job", func(t *testing.T) {
		noAgentSession(t)
		f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools", "runtime", "prebuilt")))
		f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)
		f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch-1)
		t.Setenv("CLAUDECODE", "1")

		lines, err := runCatalogCheck(t)
		if err != nil {
			t.Fatalf("an agent's session may run the catalog check job: %v", err)
		}
		if got := buildPosts(f.fb); got != 1 {
			t.Fatalf("builds submitted = %d, want the one rebuild the catalog decided", got)
		}
		if l := lineFor(t, lines, "runtime"); l.Decision != imagecheck.Rebuild {
			t.Fatalf("runtime line = %+v", l)
		}
	})
}
