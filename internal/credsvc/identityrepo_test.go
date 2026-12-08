package credsvc

import (
	"errors"
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
)

// These are T1's tests: what the repository claim is and how a route resolves a
// run's repository from it. The claim's form is checked where the issuer signs
// it (ValidateRepoClaim) and where a verifier reads it back; the resolution is
// the claim alone (T8, R1), and it is held to a scope whose table is the owner's
// own fence (R7, D3740).

// repoSlug is the slug a canonical name hashes to, built the way the launcher
// and the issuer build it rather than hard-coded, so the test fails if the
// derivation moves.
func repoSlug(t *testing.T, provider, repo string) string {
	t.Helper()
	slug, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatalf("task.Slug(%q, %q): %v", provider, repo, err)
	}
	return slug
}

// TestValidateRepoClaimAcceptsTheNameItsSlugHashes: a canonical
// "<provider>/<owner>/<name>" that hashes to the run's own slug is the claim
// the issuer may sign.
func TestValidateRepoClaimAcceptsTheNameItsSlugHashes(t *testing.T) {
	for _, tc := range []struct{ provider, repo, name string }{
		{"github", "acme/app", "github/acme/app"},
		{"github", "acme/group/app", "github/acme/group/app"},
		{"bitbucket", "acme/app", "bitbucket/acme/app"},
	} {
		slug := repoSlug(t, tc.provider, tc.repo)
		if err := ValidateRepoClaim(slug, tc.name); err != nil {
			t.Errorf("ValidateRepoClaim(%q, %q) = %v", slug, tc.name, err)
		}
	}
}

// TestValidateRepoClaimRefusesAMalformedName: the form is canonical, holds no
// wildcard, and the slug is the name's own hash. Every one of these is a name
// the issuer must not sign, so the test names each refusal rather than one.
func TestValidateRepoClaimRefusesAMalformedName(t *testing.T) {
	slug := repoSlug(t, "github", "acme/app")
	other := repoSlug(t, "github", "acme/other")
	for name, bad := range map[string]struct{ slug, name string }{
		"empty":                      {slug, ""},
		"no provider":                {slug, "acme/app"},
		"an upper-case provider":     {slug, "GitHub/acme/app"},
		"an upper-case owner":        {slug, "github/Acme/app"},
		"a trailing .git":            {slug, "github/acme/app.git"},
		"a wildcard in a segment":    {slug, "github/acme/*"},
		"a bare wildcard":            {slug, "*"},
		"a dotdot segment":           {slug, "github/acme/../app"},
		"a slug it does not hash to": {other, "github/acme/app"},
		"no slug at all":             {"", "github/acme/app"},
	} {
		if err := ValidateRepoClaim(bad.slug, bad.name); err == nil {
			t.Errorf("%s: ValidateRepoClaim(%q, %q) admitted it", name, bad.slug, bad.name)
		}
	}
}

// TestResolveRepoAnswersTheClaim: the claim answers, a table is never consulted
// for an installation, and an identity that carries none is refused rather than
// named from the slug's text (T8, R1). The table is passed here holding the
// claim's own repository, so a route that still fell back to it would answer the
// row that used to stand in for the claim.
func TestResolveRepoAnswersTheClaim(t *testing.T) {
	slug := repoSlug(t, "github", "acme/app")
	table := map[string]string{slug: "github/acme/app"}

	if got, err := ResolveRepo("github/acme/app", slug, table, false); err != nil || got != "github/acme/app" {
		t.Errorf("claim over the table = %q, %v", got, err)
	}
	if got, err := ResolveRepo("github/acme/app", slug, nil, false); err != nil || got != "github/acme/app" {
		t.Errorf("claim over an empty table = %q, %v (a glob-only repository has no row)", got, err)
	}
	if _, err := ResolveRepo("", slug, table, false); !errors.Is(err, ErrRepoUnresolved) {
		t.Errorf("no claim with the table holding the slug = %v, want ErrRepoUnresolved: the table is gone (T8)", err)
	}
	if _, err := ResolveRepo("", slug, map[string]string{}, false); !errors.Is(err, ErrRepoUnresolved) {
		t.Errorf("no claim and no row = %v, want ErrRepoUnresolved", err)
	}
}

// TestResolveRepoHoldsTheClaimToAFence: where the scope's table is the owner's
// own fence — a workspace member's — the claim may not widen it: a claim the
// fence does not hold, and a slug it does not hold, are both refused (R7).
func TestResolveRepoHoldsTheClaimToAFence(t *testing.T) {
	slug := repoSlug(t, "github", "acme/app")
	fenced := map[string]string{slug: "github/acme/app"}

	if got, err := ResolveRepo("github/acme/app", slug, fenced, true); err != nil || got != "github/acme/app" {
		t.Errorf("a claim the fence holds = %q, %v", got, err)
	}
	if _, err := ResolveRepo("", slug, fenced, true); !errors.Is(err, ErrRepoUnresolved) {
		t.Errorf("no claim with the fence holding the slug = %v, want ErrRepoUnresolved (T8)", err)
	}
	if _, err := ResolveRepo("github/acme/other", slug, fenced, true); !errors.Is(err, ErrRepoFence) {
		t.Errorf("a claim outside the fence = %v, want ErrRepoFence", err)
	}
	if _, err := ResolveRepo("github/acme/app", slug, map[string]string{}, true); !errors.Is(err, ErrRepoFence) {
		t.Errorf("a slug outside the fence = %v, want ErrRepoFence", err)
	}
	if _, err := ResolveRepo("", slug, map[string]string{}, true); !errors.Is(err, ErrRepoUnresolved) {
		t.Errorf("no claim and no fence row = %v, want ErrRepoUnresolved", err)
	}
}
