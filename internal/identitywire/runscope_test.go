package identitywire_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// runScopeFields answers the Go name of every field of the claim set, in the
// order the type declares them. The claim set carries no JSON tags: it is what
// the credentials service READS off a verified run identity, and the names it
// travels under are the ticket's fields and the identity's claims, which are
// those bodies' to pin (contract-run-scope.md's table spells the mapping).
func runScopeFields(t *testing.T) []string {
	t.Helper()
	typ := reflect.TypeOf(identitywire.RunScope{})
	out := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		out = append(out, typ.Field(i).Name)
	}
	return out
}

// TestRunScopeWireShape is C-RS's acceptance: the claim set a run's identity is
// read as, the one service account every profile job's runs claim from, and the
// storage answer's shape are typed, and they are what the plan's consumers
// (RS2a, RS2b, RS4, RS6, RS7) build against before RS1 and RS3 exist.
//
// Mutation (run, restore): add a field to RunScope, drop a claim from a scope
// Validate accepts, tag the storage answer's fields differently, or let
// StoragePrefixes answer release N's `cache/` root — each fails a row below.
func TestRunScopeWireShape(t *testing.T) {
	t.Run("the claim set is seven claims", func(t *testing.T) {
		want := []string{"Repo", "Forge", "Workflow", "ContextRepos", "ClaudeAccount", "Purpose", "Job"}
		if got := runScopeFields(t); !reflect.DeepEqual(got, want) {
			t.Errorf("the claim set is %v, want %v: a run's scope is its repository, its forge, its workflow, the context it may read, the Claude account its model access goes out on, whether it codes or reviews, and the profile job it lands on — and a claim added here is a deliberate edit to this list and never an accident", got, want)
		}
	})

	t.Run("a complete scope is valid and every claim is required", func(t *testing.T) {
		complete := func() identitywire.RunScope {
			return identitywire.RunScope{
				Repo:          "acme-sandbox",
				Forge:         identitywire.ForgeGitHub,
				Workflow:      "implement",
				ContextRepos:  []string{"acme/other"},
				ClaudeAccount: "team-a",
				Purpose:       identitywire.PurposeCode,
				Job:           "fugaro-p-standard-go",
			}
		}
		if err := complete().Validate(); err != nil {
			t.Fatalf("a scope naming every claim is refused: %v", err)
		}
		// A scope with no Claude account is a run that goes out on none: an
		// api-key or Vertex profile names no account, so the claim is empty on
		// every run of one and is never required.
		noAccount := complete()
		noAccount.ClaudeAccount = ""
		if err := noAccount.Validate(); err != nil {
			t.Errorf("a scope naming no Claude account is refused: %v", err)
		}
		for _, tc := range []struct {
			name string
			drop func(*identitywire.RunScope)
		}{
			{"no repository", func(s *identitywire.RunScope) { s.Repo = "" }},
			{"no forge", func(s *identitywire.RunScope) { s.Forge = "" }},
			{"a forge no installation has (gitlab)", func(s *identitywire.RunScope) { s.Forge = "gitlab" }},
			{"no workflow", func(s *identitywire.RunScope) { s.Workflow = "" }},
			{"no purpose", func(s *identitywire.RunScope) { s.Purpose = "" }},
			{"a purpose this contract does not have (deploy)", func(s *identitywire.RunScope) { s.Purpose = "deploy" }},
			{"no profile job", func(s *identitywire.RunScope) { s.Job = "" }},
			{"an empty context repository", func(s *identitywire.RunScope) { s.ContextRepos = []string{"acme/other", ""} }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc := complete()
				tc.drop(&sc)
				err := sc.Validate()
				if err == nil {
					t.Fatalf("a scope with %s is served: no identity is no token, and this is the check every reader of the scope makes", tc.name)
				}
				// The refusal names the field and never the value it read: the
				// scope is read off a caller's identity, and an error that
				// repeated a value is one that could reach a log line.
				for _, value := range []string{"gitlab", "deploy", "acme/other"} {
					if strings.Contains(err.Error(), value) {
						t.Errorf("the refusal %q repeats the value %q it read", err, value)
					}
				}
			})
		}
	})

	t.Run("a review is read-only and a coding run is not", func(t *testing.T) {
		if !identitywire.PurposeCode.Valid() || !identitywire.PurposeReview.Valid() {
			t.Errorf("the two purposes of the contract are not both Valid (code=%t, review=%t)", identitywire.PurposeCode.Valid(), identitywire.PurposeReview.Valid())
		}
		if identitywire.Purpose("deploy").Valid() {
			t.Errorf("Purpose.Valid admits %q: a run codes or reviews and there is no third purpose", "deploy")
		}
		if identitywire.PurposeCode.ReadOnly() {
			t.Errorf("a coding run is read-only: the write token is the whole reason a launch has a purpose")
		}
		if !identitywire.PurposeReview.ReadOnly() {
			t.Errorf("a review run is not read-only: the read-only set is chosen by the claim and by nothing else (F6)")
		}
	})

	t.Run("the profile-job account is derived from the installation's project", func(t *testing.T) {
		got := identitywire.ProfileJobAccount("acme-sandbox")
		want := identitywire.ProfileJobAccountID + "@acme-sandbox.iam.gserviceaccount.com"
		if got != want {
			t.Errorf("ProfileJobAccount(acme-sandbox) = %q, want %q", got, want)
		}
		if !strings.HasSuffix(got, ".iam.gserviceaccount.com") {
			t.Errorf("the profile-job account %q is not a service account address", got)
		}
		if other := identitywire.ProfileJobAccount("other-project"); other == got {
			t.Errorf("two installations answer the same profile-job account %q: the address is one installation's own", got)
		}
		// An empty project is a panic and not an address, as an empty segment
		// is at PathRecord: "@.iam.gserviceaccount.com" names no account, and
		// an installation's project is never empty.
		defer func() {
			if recover() == nil {
				t.Errorf("ProfileJobAccount(\"\") answers an address rather than panicking")
			}
		}()
		_ = identitywire.ProfileJobAccount("")
	})

	t.Run("the storage answer is a token, an expiry and the prefixes", func(t *testing.T) {
		want := []string{"token", "expires_at", "prefixes"}
		if got := fieldsOf(identitywire.StorageTokenAnswer{}); !reflect.DeepEqual(got, want) {
			t.Errorf("StorageTokenAnswer has the fields %v, want %v: a run is answered a token, when it expires, and the boundary it is cut down to (F18)", got, want)
		}
		answer := identitywire.StorageTokenAnswer{
			Token:     "ya29.example",
			ExpiresAt: time.Date(2026, 11, 29, 16, 0, 0, 0, time.UTC),
			Prefixes:  identitywire.StoragePrefixes("acme-sandbox"),
		}
		raw, err := json.Marshal(answer)
		if err != nil {
			t.Fatalf("the storage answer does not encode: %v", err)
		}
		var back identitywire.StorageTokenAnswer
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("the storage answer does not decode: %v", err)
		}
		if !reflect.DeepEqual(back, answer) {
			t.Errorf("the storage answer round-trips as %+v, want %+v", back, answer)
		}
		// The ask names nothing: the identity is the whole of it (no identity,
		// no token), so `{}` reads and a body naming a repository is refused by
		// name rather than served under a boundary the caller chose.
		if err := identitywire.DecodeStrict([]byte(`{}`), &identitywire.StorageTokenRequest{}); err != nil {
			t.Errorf("the storage ask, which names no field, does not read `{}`: %v", err)
		}
		for _, body := range []string{`{"repo":"acme-other"}`, `{"prefixes":["runs/acme-other/"]}`, `{"token":"t"}`} {
			if err := identitywire.DecodeStrict([]byte(body), &identitywire.StorageTokenRequest{}); err == nil {
				t.Errorf("the storage ask reads %s: a run's boundary is decided by its identity and never by a field it sends", body)
			}
		}
	})

	t.Run("the prefixes are the run's own and a cache root release N cannot write", func(t *testing.T) {
		got := identitywire.StoragePrefixes("acme-sandbox")
		want := []string{
			"runs/acme-sandbox/",
			"locks/acme-sandbox/",
			"tokens/acme-sandbox/",
			identitywire.StorageCacheRoot + "acme-sandbox/",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("StoragePrefixes(acme-sandbox) = %v, want %v", got, want)
		}
		// F20: release N's job accounts keep a grant on `cache/`, so a new run
		// that read or wrote there would trust a cache an old job can write.
		if strings.HasPrefix(identitywire.StorageCacheRoot, "cache/") {
			t.Errorf("the new cache root is %q, which release N's job accounts hold a grant on", identitywire.StorageCacheRoot)
		}
		if !strings.HasSuffix(identitywire.StorageCacheRoot, "/") {
			t.Errorf("the cache root %q does not end at a path segment", identitywire.StorageCacheRoot)
		}
		// Another repository's prefixes are never among these: the whole point
		// of the answer is the boundary, and a boundary that reached a sibling
		// would be the widening this contract exists to remove.
		for _, prefix := range got {
			if strings.Contains(prefix, "acme-other") {
				t.Errorf("the prefixes of acme-sandbox name %q", prefix)
			}
		}
	})
}

// TestStoragePrefixesUnchanged: the skill store is read-only for a run, so it
// is never one of the run's read-write roots, and no root reaches into it.
func TestStoragePrefixesUnchanged(t *testing.T) {
	if identitywire.SkillsReadPrefix != "fugaro/skills/" {
		t.Errorf("SkillsReadPrefix = %q", identitywire.SkillsReadPrefix)
	}
	for _, p := range identitywire.StoragePrefixes("acme-sandbox") {
		if strings.HasPrefix(identitywire.SkillsReadPrefix, p) || strings.HasPrefix(p, identitywire.SkillsReadPrefix) {
			t.Errorf("read-write root %q overlaps the read-only skill store", p)
		}
	}
	if n := len(identitywire.StoragePrefixes("acme-sandbox")); n != 4 {
		t.Errorf("StoragePrefixes has %d roots, want 4", n)
	}
}
