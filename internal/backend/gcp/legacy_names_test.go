package gcp

// legacy_names_test.go pins the two things legacy_names.go promises: that each
// Legacy* copy returns today exactly what the name function it replaces
// returns, and that it goes on returning that same string once J5d-b2 deletes
// the four from names.go.
//
// The equality half, TestLegacyNamesMatchTheDerivation, dies with the four it
// compares against — it calls them, so it cannot compile once they are gone,
// and whoever deletes them deletes it. While both copies live it is the check
// that the hand-copied derivation cannot drift: a drifted copy stops naming the
// job a run is already on, which is a run internal/runner cannot place
// (projectjob.go matches the job's name against the published policy's mapping)
// and an account internal/credsvc cannot admit, and that breaks the hard rule
// that `fugaro update` is safe while runs are in flight.
//
// The golden half, TestLegacyNamesAreGolden, is the half that outlives the
// four: a table of literal strings that no derivation in this repository
// computes any more once names.go's four are gone. It is what a later reader
// has instead of the four's own golden tests (names_test.go's TestNames,
// TestProjectJobNameIsStableAndDistinct and TestNamesOfRealSlugs go with them),
// and it is the only thing between a careless edit to the copy and an old job
// that can no longer be found.

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// legacyRepoArgs are the (slug, workflow) inputs a per-repository job's names
// are built from, and legacyProjectArgs the (profile, provider, account)
// triples a per-account job's names are built from. Both carry the shapes that
// move a name: a plain one, one long enough to be truncated to the GCP limit, a
// second axis with hyphens, and one whose readable part could be mistaken for
// the prefix itself — plus, on the project axis, the empty account and the
// review twin (config.ReviewVariantSuffix) an installation really deploys.
// job and sa are the golden strings, written out rather than computed.
var legacyRepoArgs = []struct {
	what, slug, workflow string
	job, sa              string
}{
	{"a plain repository job", "acme-app-dc4d4e59e884fc44", "web", "fugaro-acme-app-web-82fa12b5ebe0", "fugaro-acme-app-web-82fa12b5"},
	{"a hyphenated workflow", "acme-app-dc4d4e59e884fc44", "senior-review", "fugaro-acme-app-senior-review-77d2ca4b04a5", "fugaro-acme-app-senio-77d2ca4b"},
	{"a long slug and a long workflow", strings.Repeat("q", 80) + "-0123456789abcdef", strings.Repeat("w", 40), "fugaro-qqqqqqqqqqqqqqqqqqqqqqqqqqqqq-b819edcb0327", "fugaro-qqqqqqqqqqqqqq-b819edcb"},
	{"a slug confusable with the prefix", "p-standard-0123456789abcdef", "web", "fugaro-p-standard-web-aa0dba5d4f46", "fugaro-p-standard-web-aa0dba5d"},
}

var legacyProjectArgs = []struct {
	what, profile, provider, account string
	job, sa                          string
}{
	{"the default account", "standard", "github", "default", "fugaro-p-standard-github-default-26323ca60895", "fugaro-p-standard-git-26323ca6"},
	{"no account at all", "heavy", "github", "", "fugaro-p-heavy-github-04522f006502", "fugaro-p-heavy-github-04522f00"},
	{"the review twin", "standard", "github", "default" + config.ReviewVariantSuffix, "fugaro-p-standard-github-default-rev-04644ca962ed", "fugaro-p-standard-git-04644ca9"},
	{"a long profile", strings.Repeat("p", 40), "bitbucket", "default", "fugaro-p-ppppppppppppppppppppppppppp-7e16d36f1ac2", "fugaro-p-pppppppppppp-7e16d36f"},
	{"a profile confusable with the prefix", "p-standard", "bitbucket", "default", "fugaro-p-p-standard-bitbucket-defaul-af0f664a0dcc", "fugaro-p-p-standard-b-af0f664a"},
}

func TestLegacyNamesAreGolden(t *testing.T) {
	for _, a := range legacyRepoArgs {
		if got := LegacyJobName(a.slug, a.workflow); got != a.job {
			t.Errorf("LegacyJobName(%q, %q) = %q, want %q (%s)", a.slug, a.workflow, got, a.job, a.what)
		}
		if got := LegacyServiceAccountID(a.slug, a.workflow); got != a.sa {
			t.Errorf("LegacyServiceAccountID(%q, %q) = %q, want %q (%s)", a.slug, a.workflow, got, a.sa, a.what)
		}
	}
	for _, a := range legacyProjectArgs {
		if got := LegacyProjectJobName(a.profile, a.provider, a.account); got != a.job {
			t.Errorf("LegacyProjectJobName(%q, %q, %q) = %q, want %q (%s)", a.profile, a.provider, a.account, got, a.job, a.what)
		}
		if got := LegacyProjectServiceAccountID(a.profile, a.provider, a.account); got != a.sa {
			t.Errorf("LegacyProjectServiceAccountID(%q, %q, %q) = %q, want %q (%s)", a.profile, a.provider, a.account, got, a.sa, a.what)
		}
	}
}

// TestLegacyNamesMatchTheDerivation is the copy's own check that it is still a
// copy: the four it calls are names.go's, and J5d-b2 deletes both them and this
// test. TestLegacyNamesAreGolden above is what stays behind.
func TestLegacyNamesMatchTheDerivation(t *testing.T) {
	for _, a := range legacyRepoArgs {
		if got, want := LegacyJobName(a.slug, a.workflow), JobName(a.slug, a.workflow); got != want {
			t.Errorf("LegacyJobName(%q, %q) = %q, but JobName returns %q (%s)", a.slug, a.workflow, got, want, a.what)
		}
		if got, want := LegacyServiceAccountID(a.slug, a.workflow), ServiceAccountID(a.slug, a.workflow); got != want {
			t.Errorf("LegacyServiceAccountID(%q, %q) = %q, but ServiceAccountID returns %q (%s)", a.slug, a.workflow, got, want, a.what)
		}
	}
	for _, a := range legacyProjectArgs {
		if got, want := LegacyProjectJobName(a.profile, a.provider, a.account), ProjectJobName(a.profile, a.provider, a.account); got != want {
			t.Errorf("LegacyProjectJobName(%q, %q, %q) = %q, but ProjectJobName returns %q (%s)", a.profile, a.provider, a.account, got, want, a.what)
		}
		if got, want := LegacyProjectServiceAccountID(a.profile, a.provider, a.account), ProjectServiceAccountID(a.profile, a.provider, a.account); got != want {
			t.Errorf("LegacyProjectServiceAccountID(%q, %q, %q) = %q, but ProjectServiceAccountID returns %q (%s)", a.profile, a.provider, a.account, got, want, a.what)
		}
	}
}
