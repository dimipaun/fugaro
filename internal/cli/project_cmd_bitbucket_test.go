package cli

//fugaro:labels project

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// bitbucketTokenConfig is the operator's decision to hold one workspace or
// project access token for the whole project, and the one profile that mounts
// it — the shape the owner's ruling of 2026-11-14 refuses at the publish, since
// the job such a profile is deployed for holds no credential of the provider it
// serves (D2302, projectpolicy.CheckSharedJobProfile). No publish of this
// release writes it (TestPublishRefusesAProfileThatMountsTheBitbucketToken);
// what reads it is the migration, which is handed a node published before the
// ruling and this machine's config together
// (TestUpdateMigrationDerivesTheBitbucketBlockFromLocalConfig), and the
// decoder, which is deliberately not given the ruling's rule
// (TestPolicyShowReadsABitbucketProfileInsideTheBlock).
const bitbucketTokenConfig = "project_secrets:\n" +
	"  bitbucket-token: { allow_data_to: [workspace-a/repo-a] }\n" +
	"profiles:\n" +
	"  standard: { provider: bitbucket, cpu: 1, memory: 2Gi, timeout_class: 6h, allow_repos: [bitbucket/workspace-a/repo-a], secrets: [bitbucket-token] }\n"

// bitbucketTokenWithoutAProfile is the same operator decision with no profile
// mounting the token. The block is derived anyway (T2.1 as amended by
// docs/secrets-brokering's D493): a proxied per-repository job holds no
// credential at all and reads this block as its whole admission, so it is not
// a statement about a mount.
const bitbucketTokenWithoutAProfile = "project_secrets:\n" +
	"  bitbucket-token: { allow_data_to: [workspace-a/repo-a, workspace-a/api-*] }\n"

// bitbucketProfileWithoutTheMount is the same operator decision with the mount
// the publish now refuses left off the profile: the Bitbucket profile a shared
// project job is deployed for, holding no credential of its own (D2302). The
// block is derived from it exactly as it is from a config that names no profile
// at all, so the derivation is read through a config an operator can still
// publish.
const bitbucketProfileWithoutTheMount = "project_secrets:\n" +
	"  bitbucket-token: { allow_data_to: [workspace-a/repo-a] }\n" +
	"profiles:\n" +
	"  standard: { provider: bitbucket, cpu: 1, memory: 2Gi, timeout_class: 6h, allow_repos: [bitbucket/workspace-a/repo-a] }\n"

// TestPolicyPublishWritesTheBitbucketTokenBlock: the published node carries the
// block the token's reach is read from, and it carries none at all when the
// config derives none — the two states that mean "this token reaches no
// repository" (D493).
func TestPolicyPublishWritesTheBitbucketTokenBlock(t *testing.T) {
	f := newProjectFixture(t, bitbucketProfileWithoutTheMount)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publishing a Bitbucket profile that mounts nothing: %v", err)
	}
	bt := publishedPolicy(t, f).BitbucketToken
	if bt == nil {
		t.Fatal("the published node carries no bitbucket_token block, so the token's reach is stated nowhere in it")
	}
	if want := []string{"bitbucket/workspace-a/repo-a"}; !slices.Equal(bt.AllowRepos, want) {
		t.Errorf("bitbucket_token.allow_repos = %v, want %v", bt.AllowRepos, want)
	}
	if bt.Proxy {
		t.Error("bitbucket_token.proxy = true, and this config does not set the operator's switch")
	}

	// No profile mounts the token, and the block is derived all the same.
	f = newProjectFixture(t, bitbucketTokenWithoutAProfile)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	bt = publishedPolicy(t, f).BitbucketToken
	if bt == nil {
		t.Fatal("the published node carries no bitbucket_token block although project_secrets names repositories: a proxied run's admission is this block and no profile had to mount the token for it to exist (D493)")
	}
	if want := []string{"bitbucket/workspace-a/api-*", "bitbucket/workspace-a/repo-a"}; !slices.Equal(bt.AllowRepos, want) {
		t.Errorf("bitbucket_token.allow_repos = %v, want %v (provider-qualified, sorted)", bt.AllowRepos, want)
	}

	// Nothing in the config derives a block, so the node's document carries no
	// key at all: an empty list would read as a written block, which the node's
	// own decoder refuses.
	f = newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if bt := publishedPolicy(t, f).BitbucketToken; bt != nil {
		t.Errorf("bitbucket_token = %+v, want none: this config holds no project_secrets.bitbucket-token entry", bt)
	}
	if b := publishNodeBytes(t, f); strings.Contains(string(b), "bitbucket_token") {
		t.Errorf("the published node carries a bitbucket_token key:\n%s", b)
	}
}

// TestPolicyPublishWritesTheProxySwitch: proxy is the operator's
// per-installation switch (D493) and it lives in project_secrets, so the
// publish is the one place it reaches the node — and the diff says which way it
// is set, because it decides whether a job of this project holds the token at
// all.
func TestPolicyPublishWritesTheProxySwitch(t *testing.T) {
	f := newProjectFixture(t, "project_secrets:\n"+
		"  bitbucket-token: { allow_data_to: [workspace-a/repo-a], proxy: true }\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	bt := publishedPolicy(t, f).BitbucketToken
	if bt == nil {
		t.Fatal("the published node carries no bitbucket_token block")
	}
	if !bt.Proxy {
		t.Error("bitbucket_token.proxy = false, want the operator's switch: the node is where the runner and the credentials service read it")
	}
	if !strings.Contains(out, "bitbucket_token.proxy: on") {
		t.Errorf("the publish diff does not say the token is forwarded:\n%s", out)
	}
}

// TestPolicyPublishWritesTheBitbucketAPIRoots: the owner's allow-listed API
// roots (D474) are the operator's local key, published into the node the run
// reads them from — and a config that lists none publishes no key.
func TestPolicyPublishWritesTheBitbucketAPIRoots(t *testing.T) {
	f := newProjectFixture(t, "bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://api.bitbucket.example/2.0"}; !slices.Equal(publishedPolicy(t, f).BitbucketAPIRoots, want) {
		t.Errorf("bitbucket_api_roots = %v, want %v", publishedPolicy(t, f).BitbucketAPIRoots, want)
	}

	f = newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if got := publishedPolicy(t, f).BitbucketAPIRoots; len(got) != 0 {
		t.Errorf("bitbucket_api_roots = %v, want none", got)
	}
	if b := publishNodeBytes(t, f); strings.Contains(string(b), "bitbucket_api_roots") {
		t.Errorf("the published node carries a bitbucket_api_roots key:\n%s", b)
	}
}

// TestPolicyShowRefusesABitbucketProfileAdmittingAnUnlistedRepository: a
// profile that mounts the token admits only what the block admits
// (projectpolicy.validBitbucketProfileRepos). That rule's door is the reader
// now, not the publish: a publish cannot reach this node's state at all, since
// the owner's ruling of 2026-11-14 refuses a mounting profile one step earlier
// (TestPublishRefusesAProfileThatMountsTheBitbucketToken) — and that is exactly
// why the reader must still hold it, because the node below is what every
// installation that published before the ruling carries. It is refused with the
// file to fix and the two steps to take.
func TestPolicyShowRefusesABitbucketProfileAdmittingAnUnlistedRepository(t *testing.T) {
	f := newProjectFixture(t, "")
	put(t, f, &projectpolicy.Policy{
		Version:        projectpolicy.Version,
		Budget:         projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5},
		AllowRepos:     []string{"bitbucket/workspace-a/repo-b"},
		BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/workspace-a/repo-a"}},
		Profiles: map[string]projectpolicy.Profile{projectpolicy.DefaultProfileName: {JobProfile: config.JobProfile{
			Provider:     "bitbucket",
			CPU:          1,
			Memory:       "2Gi",
			TimeoutClass: "6h",
			AllowRepos:   []string{"bitbucket/workspace-a/repo-b"},
			Secrets:      []string{config.BitbucketSecret},
		}}},
	})
	_, _, err := execute(t, "project", "policy", "show")
	if err == nil {
		t.Fatal("a node whose profile admits a repository the token's block does not was read as a policy")
	}
	for _, want := range []string{"bitbucket/workspace-a/repo-b", "project_secrets.bitbucket-token.allow_data_to", "local config", "publish again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

// TestPolicyShowReadsABitbucketProfileInsideTheBlock: the other side of the
// same rule. One allow_data_to entry may serve a whole workspace (D464), so a
// profile admitting repositories the entry's pattern matches is read, and the
// block keeps the pattern rather than the expansion.
//
// The node is put directly because no publish of this release writes one: the
// decoder does not ask the ruling's rule, and that is the point of reading this
// one here — a node published before the ruling stays readable rather than
// turning into a refusal every `fugaro update` has to meet (the deployer, not
// the reader, is where such a node is stopped). The same node is refused when a
// publish reaches its config, which is what the operator's fix goes through.
func TestPolicyShowReadsABitbucketProfileInsideTheBlock(t *testing.T) {
	f := newProjectFixture(t, "")
	put(t, f, &projectpolicy.Policy{
		Version:        projectpolicy.Version,
		Budget:         projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5},
		AllowRepos:     []string{"bitbucket/workspace-a/repo-a", "bitbucket/workspace-a/repo-b"},
		BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/workspace-a/*"}},
		Profiles: map[string]projectpolicy.Profile{projectpolicy.DefaultProfileName: {JobProfile: config.JobProfile{
			Provider:     "bitbucket",
			CPU:          1,
			Memory:       "2Gi",
			TimeoutClass: "6h",
			AllowRepos:   []string{"bitbucket/workspace-a/repo-a", "bitbucket/workspace-a/repo-b"},
			Secrets:      []string{config.BitbucketSecret},
		}}},
	})
	out, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatalf("reading a node whose profile stays inside the token's block: %v", err)
	}
	if !strings.Contains(out, "bitbucket_token.allow_repos: bitbucket/workspace-a/*") {
		t.Errorf("policy show does not print the workspace pattern the operator allow-listed:\n%s", out)
	}
}

// TestPolicyPublishNeverDropsTheBitbucketBlockSilently: the block and the API
// roots are derived from THIS machine's config, so a node another operator's
// config published carries values this publish cannot re-derive. They are
// replaced rather than kept — the config is the one anchor — but never in
// silence: the publish already prints what it changes, so a removal is a "-"
// line and a different list a "~" line, the way allow_repos is printed.
func TestPolicyPublishNeverDropsTheBitbucketBlockSilently(t *testing.T) {
	otherOperatorNode := func(proxy bool) *projectpolicy.Policy {
		return &projectpolicy.Policy{
			Version:           projectpolicy.Version,
			Budget:            projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5},
			AllowRepos:        []string{"bitbucket/acme/other", "github/acme/app"},
			BitbucketToken:    &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/workspace-a/repo-a"}, Proxy: proxy},
			BitbucketAPIRoots: []string{"https://api.bitbucket.example/2.0"},
		}
	}

	// Nothing in this machine's config derives either, so both go.
	f := newProjectFixture(t, "")
	put(t, f, otherOperatorNode(false))
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- bitbucket_token.allow_repos: bitbucket/workspace-a/repo-a",
		"- bitbucket_api_roots: https://api.bitbucket.example/2.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the publish dropped a value without a line (%q):\n%s", want, out)
		}
	}
	p := publishedPolicy(t, f)
	if p.BitbucketToken != nil || len(p.BitbucketAPIRoots) != 0 {
		t.Errorf("bitbucket_token = %+v, bitbucket_api_roots = %v, want none: this config derives none", p.BitbucketToken, p.BitbucketAPIRoots)
	}

	// And a config that derives a different list says so, rather than letting
	// the reader believe the node still carries what it carried.
	f = newProjectFixture(t, "project_secrets:\n  bitbucket-token: { allow_data_to: [workspace-a/repo-b] }\n")
	put(t, f, otherOperatorNode(false))
	out, _, err = execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	const want = "~ bitbucket_token.allow_repos: bitbucket/workspace-a/repo-a → bitbucket/workspace-a/repo-b"
	if !strings.Contains(out, want) {
		t.Errorf("the publish replaced the block without a line:\nwant %q in\n%s", want, out)
	}
	if got := publishedPolicy(t, f).BitbucketToken; got == nil || !slices.Equal(got.AllowRepos, []string{"bitbucket/workspace-a/repo-b"}) {
		t.Errorf("bitbucket_token = %+v, want this config's own list", got)
	}

	// The switch is a value of the block like the list is, and it is the one
	// that can flip on its own: the node was published forwarded, this machine
	// does not set it, and the list is the same. The diff line is the only
	// place the operator is told the token stopped being forwarded — so a
	// proxyText that returned one sentence for both readings, or a block that
	// stopped carrying the member, would have to fail here.
	f = newProjectFixture(t, "project_secrets:\n  bitbucket-token: { allow_data_to: [workspace-a/repo-a] }\n")
	put(t, f, otherOperatorNode(true))
	out, _, err = execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	const flipped = "~ bitbucket_token.proxy: on (the credentials service forwards this token) → off (the jobs that mount this token hold it)"
	if !strings.Contains(out, flipped) {
		t.Errorf("the publish turned the forwarder off without a line:\nwant %q in\n%s", flipped, out)
	}
	if got := publishedPolicy(t, f).BitbucketToken; got == nil || got.Proxy {
		t.Errorf("bitbucket_token = %+v, want this config's switch: off", got)
	}
}

// TestPolicyShowPrintsTheBitbucketBlock: `policy show` is the command an
// operator audits the published node with, and these two blocks decide where
// the project's one long-lived forge credential may go — the reach the runner
// admits a run against (D473) and the switch that decides whether the job holds
// the token at all (D493). They are printed from the diff's own lines, so the
// audit and the publish cannot disagree; a project with no token prints
// neither, under the credentials rule (an absent block is not a printed
// "none").
func TestPolicyShowPrintsTheBitbucketBlock(t *testing.T) {
	newProjectFixture(t, "project_secrets:\n"+
		"  bitbucket-token: { allow_data_to: [workspace-a/repo-a], proxy: true }\n"+
		"bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  bitbucket_token.allow_repos: bitbucket/workspace-a/repo-a",
		"  bitbucket_token.proxy: on (the credentials service forwards this token)",
		"  bitbucket_api_roots: https://api.bitbucket.example/2.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("policy show does not print %q:\n%s", want, out)
		}
	}

	newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"bitbucket_token", "bitbucket_api_roots"} {
		if strings.Contains(out, key) {
			t.Errorf("policy show prints %s for a policy that carries none:\n%s", key, out)
		}
	}
}

// TestPolicyPublishRefusesABitbucketAPIRootTheNodeWouldRefuse: the local key is
// copied into the node and held to the node's own rule there — one rule, in
// projectpolicy, applied by the decode the publish runs before it writes
// anything (D474). So a root the node refuses is a publish that changed
// nothing, and the operator reads which entry it was.
func TestPolicyPublishRefusesABitbucketAPIRootTheNodeWouldRefuse(t *testing.T) {
	f := newProjectFixture(t, "bitbucket_api_roots: [http://api.bitbucket.example/2.0]\n")
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatal("publishing an http API root was allowed: the runner sends the Bitbucket token to this root")
	}
	for _, want := range []string{"bitbucket_api_roots[0]", "http://api.bitbucket.example/2.0", "https"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if f.db.Value(projectpolicy.PathShared()) != nil {
		t.Error("a node was written anyway")
	}
}

// publishNodeBytes is the published node as the document it is, for the
// assertions that are about a key's presence rather than a decoded value.
func publishNodeBytes(t *testing.T, f *projectFixture) []byte {
	t.Helper()
	b, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
