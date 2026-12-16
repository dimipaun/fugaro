package projectpolicy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// decodeProfiles is a policy node carrying the profiles block under test, with
// the minimum the decoder otherwise needs.
func decodeProfiles(t *testing.T, profiles string) (*Policy, error) {
	t.Helper()
	raw := `{"version":` + itoa(Version) + `,"budget":{"mode":"enforce"},"allow_repos":["github/acme/app"],"profiles":` + profiles + `}`
	p, found, err := Decode([]byte(raw))
	if err != nil {
		return nil, err
	}
	if !found {
		t.Fatal("Decode found no policy")
	}
	return p, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestProfileForRefusesANamedProfileThatIsNotDefined: the fail-closed half of
// step 1. A policy that does not define the profile a workflow selected must
// refuse the run, never fall back to another profile — the mutation is a
// ProfileFor that returns the default (or a zero Profile) instead of an error.
func TestProfileForRefusesANamedProfileThatIsNotDefined(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`)
	if err != nil {
		t.Fatal(err)
	}
	pr, err := p.ProfileFor("standard")
	if err != nil {
		t.Fatalf("ProfileFor(standard) = %v", err)
	}
	if pr.Provider != "github" || pr.CPU != 2 {
		t.Errorf("ProfileFor(standard) = %+v, want the github profile", pr)
	}
	// "" is the default, and the policy defines it.
	if _, err := p.ProfileFor(""); err != nil {
		t.Errorf("ProfileFor(\"\") = %v, want the default profile (%s)", err, DefaultProfileName)
	}
	if _, err := p.ProfileFor("big"); err == nil {
		t.Fatal("ProfileFor(big) succeeded for a profile the policy does not define")
	} else if !strings.Contains(err.Error(), "big") || !strings.Contains(err.Error(), DefaultProfileName) {
		t.Errorf("the refusal names neither the missing profile nor the defined ones: %v", err)
	}
	// A policy with no profiles at all defines nothing, not even the default.
	empty := &Policy{}
	if _, err := empty.ProfileFor(""); err == nil {
		t.Fatal("ProfileFor on a policy with no profiles succeeded")
	}
}

// TestProfileAllowReposFallsBackToTheProjectList: design §4.1/step 3 — an empty
// profile allow_repos means the project's list applies, never everything. The
// mutation is a fallback to ["*"] (or to "admit anything when the list is
// empty"), which would admit every repository to a profile whose owner wrote
// nothing.
func TestProfileAllowReposFallsBackToTheProjectList(t *testing.T) {
	p, err := decodeProfiles(t, `{
		"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"},
		"backends":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]},
		"quiet":{"provider":"github","cpu":1,"memory":"1Gi","timeout_class":"1h"}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowRepos = []string{"github/acme/app"}

	// A profile's own list is not read (D4190): the project's answers.
	own, err := p.ProfileAllowRepos("backends")
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 || own[0] != "github/acme/app" {
		t.Errorf("ProfileAllowRepos(backends) = %v, want the project's allow_repos", own)
	}
	// A profile without one falls back to the project's — and the project's is
	// exactly one repository, so anything wider is a loosening.
	fallback, err := p.ProfileAllowRepos("quiet")
	if err != nil {
		t.Fatal(err)
	}
	if len(fallback) != 1 || fallback[0] != "github/acme/app" {
		t.Errorf("ProfileAllowRepos(quiet) = %v, want the project's allow_repos", fallback)
	}
	if AdmitRepo(fallback, "github/other/app") {
		t.Error("the fallback admits a repository the project's list does not")
	}
	// A default profile's written list is not a gate (UO2, D3421): it records
	// the enrolment of the project it was published with, and the project's
	// own allow_repos is the list of record, so a repository enrolled after
	// the node was published is admitted all the same.
	p.Profiles["standard"] = Profile{Provider: "github", CPU: 2, Memory: "4Gi"}
	p.AllowRepos = []string{"github/acme/app"}
	if ok, err := p.Admits("standard", "github/acme/app"); err != nil || !ok {
		t.Errorf("Admits(standard, github/acme/app) = %v, %v; want true from the project's list", ok, err)
	}
	if list, err := p.ProfileAllowRepos("standard"); err != nil || len(list) != 1 || list[0] != "github/acme/app" {
		t.Errorf("ProfileAllowRepos(standard) = %v, %v; want the project's allow_repos", list, err)
	}
	// An empty project list admits nothing: the fallback is not "everything".
	p.AllowRepos = nil
	none, err := p.ProfileAllowRepos("quiet")
	if err != nil {
		t.Fatal(err)
	}
	if AdmitRepo(none, "github/acme/app") {
		t.Error("an empty project allow_repos admitted a repository through the fallback")
	}
	// An undefined profile is a refusal here too, not an empty admission list.
	if _, err := p.ProfileAllowRepos("nope"); err == nil {
		t.Error("ProfileAllowRepos of an undefined profile succeeded")
	}
}

// TestProfileRefusesAnInvalidResourceForm: step 4 — a policy cannot name a job
// the Cloud Run API will refuse. The forms are internal/backend/gcp's own
// (limits.go), so this test is also the drift guard between the two.
func TestProfileRefusesAnInvalidResourceForm(t *testing.T) {
	base := func(cpu int, memory, timeout string) string {
		fields := `"provider":"github","cpu":` + itoa(cpu) + `,"memory":"` + memory + `","timeout_class":"` + timeout + `"`
		return `{"standard":{` + fields + `}}`
	}
	if _, err := decodeProfiles(t, base(2, "4Gi", "6h")); err != nil {
		t.Fatalf("a valid profile was refused: %v", err)
	}
	for _, tc := range []struct{ what, doc string }{
		{"cpu 3 is not a Cloud Run job choice", base(3, "4Gi", "6h")},
		{"cpu 0", base(0, "4Gi", "6h")},
		{"memory over 32Gi", base(8, "64Gi", "6h")},
		{"memory below 512Mi", base(1, "128Mi", "6h")},
		{"9Gi needs 4 CPUs", base(1, "9Gi", "6h")},
		{"a memory string that is not a quantity", base(2, "lots", "6h")},
	} {
		if _, err := decodeProfiles(t, tc.doc); err == nil {
			t.Errorf("%s was accepted", tc.what)
		}
	}
}

// TestDecodeRefusesProfilesWithoutTheDefault: step 1 — a published policy that
// carries a profiles block must define the profile every workflow defaults to.
// The mutation is accepting the block, which would leave those workflows
// selecting a profile nobody defined.
func TestDecodeRefusesProfilesWithoutTheDefault(t *testing.T) {
	if _, err := decodeProfiles(t, `{"big":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`); err == nil {
		t.Fatalf("a profiles block without %s was accepted", DefaultProfileName)
	} else if !strings.Contains(err.Error(), DefaultProfileName) {
		t.Errorf("the refusal does not name %s: %v", DefaultProfileName, err)
	}
	if _, err := decodeProfiles(t, `{}`); err == nil {
		t.Fatal("an empty profiles block was accepted")
	}
	// No profiles block at all is a phase-1 node: it sets no profile, and the
	// key it leaves out keeps what the job carries (the policy's own contract).
	p, _, err := Decode([]byte(`{"version":` + itoa(Version) + `,"budget":{"mode":"enforce"}}`))
	if err != nil {
		t.Fatalf("a policy without profiles was refused: %v", err)
	}
	if len(p.Profiles) != 0 {
		t.Errorf("profiles = %v, want none", p.Profiles)
	}
}

// TestDecodeRefusesAnUnknownProvider: a provider a profile names must be
// a kind Fugaro has a git path for (P3 made naming one optional).
func TestDecodeRefusesAnUnknownProvider(t *testing.T) {
	for _, doc := range []string{
		`{"standard":{"provider":"gitlab","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`,
		`{"standard":{"provider":"GITHUB","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`,
	} {
		if _, err := decodeProfiles(t, doc); err == nil {
			t.Errorf("%s was accepted without a provider kind", doc)
		}
	}
}

// TestDecodeRefusesAMisspeltKeyInsideAProfile: the block is decoded with
// DisallowUnknownFields, and this test is the one that fails if that is
// dropped (the mutation). It matters more here than at the top level: a
// misspelt allow_repo would leave the profile with no list of its own and fall
// back to the project's wider one, silently, on a node an administrator can
// write by hand.
func TestDecodeRefusesAMisspeltKeyInsideAProfile(t *testing.T) {
	for _, doc := range []string{
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repo":["github/other/*"]}}`,
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout":"6h"}}`,
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secret":["a"]}}`,
	} {
		if _, err := decodeProfiles(t, doc); err == nil {
			t.Errorf("a misspelt key was accepted: %s", doc)
		}
	}
	// The documented spellings all decode.
	good := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["deploy-key"],"allow_repos":["github/acme/*"]}}`
	p, err := decodeProfiles(t, good)
	if err != nil {
		t.Fatalf("a fully spelled profile was refused: %v", err)
	}
	if pr := p.Profiles["standard"]; pr.CPU != 2 || pr.Memory != "4Gi" {
		t.Errorf("the profile decoded as %+v", pr)
	}
}

// TestDecodeRefusesAProfileNameThatIsNotAProfileName: an administrator writing
// a node by hand can spell a name no selection could ever use, and a profile
// nothing can select is worse than a refusal — it looks defined. The mutation
// is dropping ValidProfileName from validProfiles.
func TestDecodeRefusesAProfileNameThatIsNotAProfileName(t *testing.T) {
	bad := func(name string) string {
		return `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"},` +
			`"` + name + `":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`
	}
	for _, name := range []string{"Bad", "with_underscore", "-leading", "trailing-", "a name"} {
		if _, err := decodeProfiles(t, bad(name)); err == nil {
			t.Errorf("the profile name %q was accepted", name)
		}
	}
	if _, err := decodeProfiles(t, bad("standard-bitbucket")); err != nil {
		t.Errorf("a valid profile name was refused: %v", err)
	}
}

// TestDecodeRefusesAProfileNameWrittenTwice: profiles are keyed by their exact
// spelling and looked up by it (ProfileFor, and every reader of a selection
// through it), so encoding/json keeping the last of a repeated key would drop
// the first profile whole and leave which profile a run lands on — and every
// gate that profile carries, its allow_repos and its secrets among them —
// depending on the order the document's keys were written in. The providers
// block already holds this rule (validProviders, checkNoDuplicateNames); this
// is the same rule for the block beside it.
//
// The mutation is dropping the checkNoDuplicateNames call from
// decodeProfileBlock: the first document below decodes to the second profile.
func TestDecodeRefusesAProfileNameWrittenTwice(t *testing.T) {
	const one = `{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/app"]}`
	const second = `{"provider":"bitbucket","cpu":2,"memory":"4Gi","timeout_class":"6h"}`
	doc := `{"standard":` + one + `,"standard":` + second + `}`
	_, err := decodeProfiles(t, doc)
	if err == nil {
		t.Fatal("a profile name written twice was accepted")
	}
	for _, want := range []string{"profiles", `"standard"`, "twice"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// A second name is not a duplicate: the same two profiles under two names
	// decode, so this rule claims only the repeat.
	two := `{"standard":` + one + `,"big":` + second + `}`
	p, err := decodeProfiles(t, two)
	if err != nil {
		t.Fatalf("two distinct profile names were refused: %v", err)
	}
	if len(p.Profiles) != 2 {
		t.Errorf("profiles = %v, want both", p.ProfileNames())
	}
}

// TestDecodeRefusesAProfileMemberWrittenTwice: a profile whose member is
// written twice folds onto one field, and encoding/json keeps the last value it
// reads — so a second "provider" picks the provider axis of the job the launch
// selects, and a second "secrets" is the list the job mounts. Both are decided
// by the order the operator happened to write the keys in, which is exactly the
// silence TestDecodeRefusesAProfileNameWrittenTwice and the top-level and
// providers-block checks refuse beside this one; checkWrittenProfileFields
// applies the same rule to a profile's own members, and its missing call is the
// mutation (before it, every document below decodes to a working profile).
func TestDecodeRefusesAProfileMemberWrittenTwice(t *testing.T) {
	const full = `"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"`
	for _, tc := range []struct{ what, doc string }{
		// The provider axis of the job's name, and the profile the run holds the
		// repository to: written twice, the second one wins.
		{"provider", `{"standard":{` + full + `,"provider":"bitbucket"}}`},
		// The secrets the shared job mounts: written twice, the job mounts the
		// second list and the first operator's list is silently dropped.
		{"secrets", `{"standard":{` + full + `,"secrets":["deploy-key"],"secrets":["db-password"]}}`},
		// The admission list of a secret-bearing profile: written twice, the
		// list that admits fewer repositories is not the one that applies.
		{"allow_repos", `{"standard":{` + full + `,"allow_repos":["github/acme/app"],"allow_repos":["github/acme/*"]}}`},
		{"cpu", `{"standard":{` + full + `,"cpu":4}}`},
	} {
		_, err := decodeProfiles(t, tc.doc)
		if err == nil {
			t.Errorf("a profile with %s written twice was accepted", tc.what)
			continue
		}
		for _, want := range []string{"profiles.standard", "twice"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal for %s does not say %q: %v", tc.what, want, err)
			}
		}
	}
	// A profile that writes each of its members once still decodes, so the rule
	// claims the repeat and not the block (and not a member's presence beside
	// another).
	if _, err := decodeProfiles(t, `{"standard":{`+full+`,"secrets":["deploy-key"],"allow_repos":["github/acme/app"]}}`); err != nil {
		t.Errorf("a profile with each member once was refused: %v", err)
	}
}

// TestDecodeRefusesACaseVariantProfileMember: encoding/json matches a member
// to its field case-insensitively, so "Allow_Repos": [] decoded into AllowRepos
// while the written-document check — which looks the name up as written, in
// fields["allow_repos"] — never saw it, and the profile fell back to the
// project's allow_repos instead of being refused. The guard is the one #402
// added for provider entries (carrierMembers/spelledMember), applied to the
// profile's members; the mutation is dropping it from checkWrittenProfileFields,
// which lets the first two documents through.
func TestDecodeRefusesACaseVariantProfileMember(t *testing.T) {
	for _, tc := range []struct{ what, doc string }{
		{"a provider spelled Provider", `{"standard":{"Provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}`},
		{"cpu spelled CPU", `{"standard":{"provider":"github","CPU":2,"memory":"4Gi"}}`},
	} {
		p, err := decodeProfiles(t, tc.doc)
		if err == nil {
			t.Errorf("%s was accepted: %+v", tc.what, p.Profiles["standard"])
			continue
		}
		if !strings.Contains(err.Error(), "spelled as fugaro.yaml spells them") {
			t.Errorf("the refusal for %s does not say the spelling is wrong: %v", tc.what, err)
		}
	}
	// The refusal names the member the document should have written, so an
	// operator reads the fix rather than the mistake.
	_, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"Memory":"4Gi"}}`)
	if err == nil || !strings.Contains(err.Error(), "write memory") {
		t.Errorf("the refusal does not name the documented spelling: %v", err)
	}
	// And the documented spellings still decode, so the guard is not a blanket
	// refusal of the block.
	if _, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["deploy-key"],"allow_repos":["github/acme/*"]}}`); err != nil {
		t.Errorf("a correctly spelled profile was refused: %v", err)
	}
}

// TestDecodeRefusesARepeatedProfileMember: encoding/json keeps the last member
// it reads, so a profile's member written twice is decided by the second write
// with nothing left in the decoded value to refuse — the same silence
// checkNoDuplicateNames closes for the document's top level, for
// providers.<name>, for accounts.<name>, for model_prices and, one entry down,
// for a provider's and a price's own members (checkMemberNames).
//
// The profile entry is the carrier that was left out: checkWrittenProfileFields
// reads the entry's members off a map, which has already folded a repeat away, so
// `"cpu": 2, "cpu": 32` was read as 32 and `"allow_repos": ["github/acme/*"]`
// followed by `"allow_repos": ["github/*/*"]` admitted every repository, both
// silently.
//
// Mutation (run, restored): drop the objectMemberNames/checkNoDuplicateNames pair
// from checkWrittenProfileFields — every document below is accepted again.
func TestDecodeRefusesARepeatedProfileMember(t *testing.T) {
	for _, tc := range []struct{ what, doc string }{
		{"cpu twice", `{"standard":{"provider":"github","cpu":2,"cpu":4,"memory":"4Gi","timeout_class":"6h"}}`},
		{"allow_repos twice, the second wider", `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"],"allow_repos":["github/*/*"]}}`},
		{"memory twice", `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","memory":"8Gi","timeout_class":"6h"}}`},
	} {
		p, err := decodeProfiles(t, tc.doc)
		if err == nil {
			t.Errorf("%s was accepted, read as %+v: a repeated member is decided by the last write with nothing left in the decoded value to refuse", tc.what, p.Profiles["standard"])
			continue
		}
		for _, want := range []string{"profiles.standard", "twice"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal for %s does not say %q: %v", tc.what, want, err)
			}
		}
	}
	// The rule claims the repeat, not the spelling: each member once still
	// decodes, so a profile is not refused for saying what it means.
	if _, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]}}`); err != nil {
		t.Errorf("a profile with each member written once was refused: %v", err)
	}
}

// TestProfileAdmitsAlsoRequiresTheProjectList: both gates, and the project's is
// not optional. §4.3: "there is never a state in which a shared job serves a
// repository that has not been allowed" — so a profile whose own list is wider
// than the project's enrolls nothing extra. The mutation is an Admits that
// reads the profile's list alone (Admission), which the design's own words
// about a secret staying away from some repositories make look sufficient.
func TestProfileAdmitsAlsoRequiresTheProjectList(t *testing.T) {
	p, err := decodeProfiles(t, `{
		"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"},
		"wide":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/*/*"]},
		"narrow":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowRepos = []string{"github/acme/app"}
	for _, tc := range []struct {
		profile, repo string
		want          bool
	}{
		{"standard", "github/acme/app", true},   // the project's list, unchanged
		{"standard", "github/other/app", false}, // and only it
		{"wide", "github/acme/app", true},       // the profile's list is wider, the project's gate holds
		{"wide", "github/other/app", false},     // which is the point
		{"narrow", "github/acme/app", true},
		{"narrow", "github/acme/other", false}, // the profile narrows the project's list
	} {
		ok, err := p.Admits(tc.profile, tc.repo)
		if err != nil {
			t.Fatalf("Admits(%s, %s) = %v", tc.profile, tc.repo, err)
		}
		if ok != tc.want {
			t.Errorf("Admits(%s, %s) = %v, want %v", tc.profile, tc.repo, ok, tc.want)
		}
	}
	// An undefined profile is an error (the fail-closed halt), never a plain
	// "not admitted": the two have different messages and different fixes.
	if _, err := p.Admits("nope", "github/acme/app"); err == nil {
		t.Error("Admits of an undefined profile returned a verdict")
	}
}

// TestProfileAdmitsOnlyItsOwnProvider: one job serves one provider — the
// provider is part of its slug and the git credential it holds — so a profile
// never admits a repository of another provider, however the two lists are
// spelled. The wildcard is the case that matters: `*` and `*/acme/*` admit
// every provider's repositories by design, and a project's allow_repos may
// enroll repositories of both providers, so without the provider gate a github
// job would clone a bitbucket repository. The mutation is dropping the
// providerOf check from Admits.
func TestProfileAdmitsOnlyItsOwnProvider(t *testing.T) {
	p, err := decodeProfiles(t, `{
		"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["*"]},
		"bb":{"provider":"bitbucket","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["*"]}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	// Both providers' repositories are enrolled in the project, which is what
	// the provider gate has to hold against: the project's list is the widest
	// gate, and it is not the one that decides this.
	p.AllowRepos = []string{"github/acme/app", "bitbucket/acme/app"}
	for _, tc := range []struct {
		profile, repo string
		want          bool
	}{
		{"standard", "github/acme/app", true},
		{"standard", "bitbucket/acme/app", false},
		{"bb", "bitbucket/acme/app", true},
		{"bb", "github/acme/app", false},
	} {
		ok, err := p.Admits(tc.profile, tc.repo)
		if err != nil {
			t.Fatalf("Admits(%s, %s) = %v", tc.profile, tc.repo, err)
		}
		if ok != tc.want {
			t.Errorf("Admits(%s, %s) = %v, want %v", tc.profile, tc.repo, ok, tc.want)
		}
	}
	// A profile that names its own list is held to the provider all the same:
	// the gate is not the wildcard's, it is the profile's.
	p, err = decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowRepos = []string{"bitbucket/acme/app"}
	if ok, err := p.Admits("standard", "bitbucket/acme/app"); err != nil || ok {
		t.Errorf("Admits on a bitbucket repository = %v, %v; want false", ok, err)
	}
	// A repository that is not canonical names no provider, so it matches no
	// profile: fail closed rather than read the whole string as one.
	if ok, err := p.Admits("standard", "acme/app"); err != nil || ok {
		t.Errorf("Admits on a non-canonical repository = %v, %v; want false", ok, err)
	}
}

// TestDecodeProfileErrorsCarryTheirPrefixOnce: a refusal inside the profiles
// block names its place once ("projectpolicy: profiles.standard..."), not
// behind a second "projectpolicy: profiles:" the caller used to add.
func TestDecodeProfileErrorsCarryTheirPrefixOnce(t *testing.T) {
	for _, doc := range []string{
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","Provider":"github"}}`,
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","bogus":1}}`,
		`{"standard":5}`,
		`[]`,
	} {
		_, err := decodeProfiles(t, doc)
		if err == nil {
			t.Errorf("%s was accepted", doc)
			continue
		}
		if n := strings.Count(err.Error(), "projectpolicy:"); n != 1 {
			t.Errorf("%s: the error carries the prefix %d times: %v", doc, n, err)
		}
		if !strings.HasPrefix(err.Error(), "projectpolicy: profiles") {
			t.Errorf("%s: the error does not name the profiles block: %v", doc, err)
		}
	}
}

// TestAdmitsIntersectsABitbucketTokenProfile: admission is the project's
// allow_repos and the provider; the profile's own list, written exactly for the
// token's block, is not a gate (D4190).
func TestAdmitsIntersectsABitbucketTokenProfile(t *testing.T) {
	p, err := decodeBitbucketNode(t,
		`"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/repo-a","bitbucket/workspace-a/repo-b"],"proxy":true}`,
		`"profiles":{"standard":{"provider":"bitbucket","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["bitbucket-token"],"allow_repos":["bitbucket/workspace-a/repo-a"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	// The project's enrollment is the wider list, exactly as `repos add` would
	// leave it.
	p.AllowRepos = []string{"bitbucket/workspace-a/repo-a", "bitbucket/workspace-a/repo-b", "bitbucket/workspace-a/repo-c"}
	for _, tc := range []struct {
		repo string
		want bool
	}{
		{"bitbucket/workspace-a/repo-a", true},
		{"bitbucket/workspace-a/repo-b", true}, // not on the profile's list, which no longer gates
		{"bitbucket/workspace-a/repo-c", true},
		{"bitbucket/workspace-a/repo-d", false}, // not on the project's list
		{"github/workspace-a/repo-a", false},    // another provider's, so another job's
	} {
		ok, err := p.Admits("standard", tc.repo)
		if err != nil {
			t.Fatalf("Admits(standard, %s) = %v", tc.repo, err)
		}
		if ok != tc.want {
			t.Errorf("Admits(standard, %s) = %v, want %v", tc.repo, ok, tc.want)
		}
	}
}

// TestProfileIsCPUAndMemory: P1 (F8) — a profile is cpu and memory, and the
// retired keys (timeout_class, secrets, allow_repos, claude_accounts and, at
// the job switch, provider) are not gates on reading one. Release N+1 removes
// them from the policy with no version bump precisely because a release N
// reader — a runner still in flight, an installation that has not updated —
// must read the node that removal leaves behind; a reader that refuses a
// profile for a key the profile no longer has stops every run of it. The
// mutation is validTimeoutClass refusing a profile that names no class, which
// is what this test's first decode is.
func TestProfileIsCPUAndMemory(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi"}}`)
	if err != nil {
		t.Fatalf("a profile naming no timeout_class was refused: %v", err)
	}
	pr, err := p.ProfileFor("")
	if err != nil {
		t.Fatalf("ProfileFor(\"\") = %v", err)
	}
	// The two fields a profile is are the two a reader reads.
	if pr.CPU != 2 || pr.Memory != "4Gi" {
		t.Errorf("the profile reads cpu %d and memory %q, want 2 and 4Gi", pr.CPU, pr.Memory)
	}
	// Not a gate either: a profile that names none of the retired keys admits
	// the repositories the project enrolls, exactly as one that names them.
	ok, err := p.Admits("", "github/acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Error("a profile naming no retired key admits nothing, want the project's enrollment")
	}
	// And the two fields it is a profile of are still the two Cloud Run is
	// asked about: a shape the API would refuse is refused here.
	if _, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":3,"memory":"4Gi"}}`); err == nil {
		t.Error("a profile with cpu 3, which is not a Cloud Run job choice, was accepted")
	}
}

// oldReaderAccepts holds one written profile to the keys a release N−1 reader
// requires, in the release N−1 rules' own terms: providerRequired and
// validTimeoutClass as they read before P1 relaxed them, and the node's own
// refusal of a list written with nothing in it (a release N−1 reader refuses
// `allow_repos: []` as an ambiguous statement, so a written list must have
// something in it — the other two lists' absence is their default).
func oldReaderAccepts(t *testing.T, raw []byte, wantProvider string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("the written profile %s: %v", raw, err)
	}
	for _, key := range []string{"provider", "timeout_class"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("the written profile has no %s, and a release N−1 reader refuses a policy whose profile names none: %s", key, raw)
		}
	}
	var named struct {
		Provider     string `json:"provider"`
		TimeoutClass string `json:"timeout_class"`
	}
	if err := json.Unmarshal(raw, &named); err != nil {
		t.Fatal(err)
	}
	if named.Provider != wantProvider {
		t.Errorf("the written profile serves %q, want %q: the provider is written at the value the profile names", named.Provider, wantProvider)
	}
	d, err := config.ParseDuration(named.TimeoutClass)
	if err != nil || d <= 0 {
		t.Errorf("the written timeout_class %q is not a positive duration a release N−1 reader reads: %v", named.TimeoutClass, err)
	}
	for _, key := range []string{"secrets", "allow_repos", "claude_accounts"} {
		v, ok := fields[key]
		if !ok {
			continue // absent is the default, and the state release N writes
		}
		var list []string
		if err := json.Unmarshal(v, &list); err != nil || len(list) == 0 {
			t.Errorf("the written profile's %s is %s, and a release N−1 reader reads an empty list as a written one: %s", key, v, raw)
		}
	}
}

func TestProfileWithNoProviderIsValid(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]}}`)
	if err != nil {
		t.Fatalf("a profile naming no provider was refused: %v", err)
	}
	if _, err := p.ProfileFor(DefaultProfileName); err != nil {
		t.Fatal(err)
	}
}

// TestProfileWithNoProviderServesNoForge: the empty provider is never read as
// "any forge", so a profile without one admits nothing until P4 decides what
// admission reads.
func TestProfileWithNoProviderServesNoForge(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"cpu":2,"memory":"4Gi"}}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"github/acme/app", "bitbucket/acme/app"} {
		if ok, err := p.Admits(DefaultProfileName, repo); err != nil || ok {
			t.Errorf("Admits(%s) = %v, %v; a profile with no provider serves no forge", repo, ok, err)
		}
		if msg, err := p.AdmissionRefusal(DefaultProfileName, repo); err != nil || msg == "" {
			t.Errorf("AdmissionRefusal(%s) = %q, %v; want a worded refusal", repo, msg, err)
		}
	}
}

// TestReleaseNReaderValidatesProfileAfterP3: a policy this release writes keeps
// `provider` on every profile, so a release N reader in flight, which requires
// a provider from config.Providers on each, still validates it.
func TestReleaseNReaderValidatesProfileAfterP3(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi"},"standard-bitbucket":{"provider":"bitbucket","cpu":2,"memory":"4Gi"}}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Profiles map[string]struct {
			Provider string `json:"provider"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Profiles) != 2 {
		t.Fatalf("the written policy has %d profiles, want 2: %s", len(doc.Profiles), raw)
	}
	for name, pr := range doc.Profiles {
		if !slices.Contains(config.Providers, pr.Provider) {
			t.Errorf("profile %s is written with provider %q: a release N reader refuses a profile without one of %v", name, pr.Provider, config.Providers)
		}
	}
}

// TestPerProviderProfilesSurviveAReadAndWrite: a node from the release behind
// with standard-github and standard-bitbucket keeps both, each with its
// provider, through the read and write an update makes, and a workflow may
// still name either.
func TestPerProviderProfilesSurviveAReadAndWrite(t *testing.T) {
	p, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":2,"memory":"4Gi"},"standard-github":{"provider":"github","cpu":2,"memory":"4Gi"},"standard-bitbucket":{"provider":"bitbucket","cpu":2,"memory":"4Gi"}}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	again, found, err := Decode(raw)
	if err != nil || !found {
		t.Fatalf("the written node does not read back: %v", err)
	}
	for name, want := range map[string]string{"standard": "github", "standard-github": "github", "standard-bitbucket": "bitbucket"} {
		pr, err := again.ProfileFor(name)
		if err != nil || pr.Provider != want {
			t.Errorf("profile %s after the round trip: %+v, %v; want provider %s", name, pr, err, want)
		}
	}
}
