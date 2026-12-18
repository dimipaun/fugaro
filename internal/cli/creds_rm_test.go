package cli

//fugaro:labels creds

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// rmFixture is an installation with one Bitbucket repository, acme/fugaro,
// covered by the typed repository token ci and by the legacy entry, each with
// a node in the credential state.
func rmFixture(t *testing.T) *bitbucketFixture {
	t.Helper()
	f := newBitbucketFixture(t, "", nil)
	rmEditConfig(t, f, func(lc *localcfg.Config) {
		lc.Repos["acme/fugaro"] = localcfg.Repo{Provider: "bitbucket", BaseBranch: "main"}
		lc.BitbucketTokens = []config.BitbucketToken{{Name: "ci", Type: config.BitbucketTokenTypeRepo, Coverage: []string{"acme/fugaro"}}}
	})
	f.seed(t, []byte(config.BitbucketSecret+": "+credsValue(t, "legacy")+"\n"+
		config.BitbucketTokenKey("ci")+": "+credsValue(t, "typed")+"\n"))
	f.db.Set(creds.PathTokenStatus(config.BitbucketTokenKey("ci")), map[string]any{"identity": "uuid-ci"})
	f.db.Set(creds.PathTokenStatus(config.BitbucketSecret), map[string]any{"identity": "uuid-legacy"})
	return f
}

func rmEditConfig(t *testing.T, f *bitbucketFixture, edit func(*localcfg.Config)) {
	t.Helper()
	old := []byte(f.configBytes(t))
	lc, err := localcfg.Parse(old)
	if err != nil {
		t.Fatal(err)
	}
	if lc.Repos == nil {
		lc.Repos = map[string]localcfg.Repo{}
	}
	edit(lc)
	if err := userSave(io.Discard, f.path, old, lc); err != nil {
		t.Fatal(err)
	}
}

func rmPublish(f *bitbucketFixture, allow ...string) {
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":         projectpolicy.Version,
		"bitbucket_token": map[string]any{"allow_repos": allow},
	})
}

func rmBundle(t *testing.T, f *bitbucketFixture) *credsvc.Bundle {
	t.Helper()
	b, err := credsvc.ParseBundle([]byte(f.value(t)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rmHolds(b *credsvc.Bundle, key string) bool {
	for _, e := range bitbucketBundleTokens(b) {
		if e.Key == key {
			return true
		}
	}
	return false
}

func rmNoValue(t *testing.T, s string) {
	t.Helper()
	assertNoValue(t, s, credsValue(t, "legacy"), credsValue(t, "typed"))
}

func TestCredsRmRemovesOneEntryInOneVerifiedWrite(t *testing.T) {
	f := rmFixture(t)
	out, errOut, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err != nil {
		t.Fatalf("creds rm: %v (stderr %q)", err, errOut)
	}
	if n := f.writes(); n != 1 {
		t.Fatalf("%d versions written, want one", n)
	}
	b := rmBundle(t, f)
	if rmHolds(b, config.BitbucketSecret) || !rmHolds(b, config.BitbucketTokenKey("ci")) {
		t.Errorf("the bundle holds %v, want the typed token alone", b.Names())
	}
	if len(f.Disabled()) != 1 {
		t.Errorf("the replaced version was not disabled: %v", f.Disabled())
	}
	if !strings.Contains(out, "removed "+config.BitbucketSecret) || !strings.Contains(out, "update") {
		t.Errorf("the output names neither the removal nor the update: %q", out)
	}
	rmNoValue(t, out+errOut)
}

func TestCredsRmRemovesTheEntryFirst(t *testing.T) {
	f := rmFixture(t)
	f.Secrets.FailAddVersion = "refused"
	if _, _, err := execute(t, "creds", "rm", config.BitbucketTokenKey("ci")); err == nil {
		t.Fatal("a failed bundle write was not reported")
	}
	if f.writes() != 1 {
		t.Fatalf("%d bundle writes tried, want the one that failed", f.writes())
	}
	if len(f.records(t)) != 1 {
		t.Errorf("the record went before the bundle entry: %v", f.records(t))
	}
	if f.status(t, config.BitbucketTokenKey("ci")) == nil {
		t.Error("the state node went before the bundle entry")
	}
}

func TestCredsRmRemovesTheRecordAndTheStateNode(t *testing.T) {
	f := rmFixture(t)
	if _, errOut, err := execute(t, "creds", "rm", config.BitbucketTokenKey("ci")); err != nil {
		t.Fatalf("creds rm: %v (stderr %q)", err, errOut)
	}
	if rmHolds(rmBundle(t, f), config.BitbucketTokenKey("ci")) {
		t.Error("the bundle still holds the entry")
	}
	if recs := f.records(t); len(recs) != 0 {
		t.Errorf("the record is still in the config: %v", recs)
	}
	if st := f.status(t, config.BitbucketTokenKey("ci")); st != nil {
		t.Errorf("the state node is still there: %v", st)
	}
	if f.status(t, config.BitbucketSecret) == nil {
		t.Error("another token's state node went too")
	}
}

func TestCredsRmRefusesLeavingAnAdmittedRepositoryUncovered(t *testing.T) {
	for _, tc := range []struct{ name, published, want string }{
		{"config repository", "", "acme/fugaro"},
		{"published name", "bitbucket/acme/other", "acme/other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := rmFixture(t)
			name := config.BitbucketTokenKey("ci")
			if tc.published != "" {
				rmPublish(f, tc.published)
				// The typed token covers acme/fugaro, so only the published
				// name is left to the legacy entry being removed.
				name = config.BitbucketSecret
			} else {
				// No legacy entry: ci is the config repository's only token.
				f.seed(t, []byte(config.BitbucketTokenKey("ci")+": "+credsValue(t, "typed")+"\n"))
			}
			_, _, err := execute(t, "creds", "rm", name)
			if err == nil || !strings.Contains(err.Error(), "nothing was removed") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("creds rm = %v, want a refusal naming %s", err, tc.want)
			}
			rmShort(t, err)
			if f.writes() != 0 || len(f.records(t)) != 1 || f.status(t, name) == nil {
				t.Error("a refused removal changed something")
			}
		})
	}
}

func TestCredsRmNamesAWildcardAdmission(t *testing.T) {
	f := rmFixture(t)
	rmPublish(f, "bitbucket/acme/*")
	_, errOut, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err != nil {
		t.Fatalf("creds rm: %v", err)
	}
	if !strings.Contains(errOut, "bitbucket/acme/*") || !strings.Contains(errOut, "cannot be listed") {
		t.Errorf("the wildcard admission is not named: %q", errOut)
	}
}

func TestCredsRmWarnsWhenOnlyABrokenTokenCovers(t *testing.T) {
	f := rmFixture(t)
	f.db.Set(creds.PathTokenStatus(config.BitbucketTokenKey("ci")), map[string]any{"state": "broken"})
	_, errOut, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err != nil {
		t.Fatalf("a broken typed token still covers, so the removal goes ahead: %v", err)
	}
	if !strings.Contains(errOut, "broken") || !strings.Contains(errOut, "acme/fugaro") {
		t.Errorf("no warning that the fallback goes: %q", errOut)
	}
	if f.writes() != 1 {
		t.Errorf("%d versions written, want one", f.writes())
	}
}

func TestCredsRmDisablesTheCopyAndRemoves(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/fugaro")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, id string }{
		{config.BitbucketSecret, gcp.ProjectSecretID("aurora", config.BitbucketSecret)},
		{config.BitbucketTokenKey("ci"), gcp.SecretID(slug, config.BitbucketSecret)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := rmFixture(t)
			f.Seed(tc.id, map[string]string{"fugaro": "managed"}, []byte(credsValue(t, "legacy")))
			out, _, err := execute(t, "creds", "rm", tc.name)
			if err != nil {
				t.Fatalf("creds rm = %v", err)
			}
			if !strings.Contains(out, "disabled 1 version of "+tc.id) {
				t.Errorf("no line saying the copy was disabled: %q", out)
			}
			if d := strings.Join(f.Disabled(), " "); strings.Count(d, "/secrets/"+tc.id+"/") != 1 {
				t.Errorf("disabled = %v, want one version of %s", d, tc.id)
			}
			if rmHolds(rmBundle(t, f), tc.name) {
				t.Errorf("%s is still in the bundle", tc.name)
			}
			for _, a := range f.Accessed() {
				if strings.Contains(a, tc.id) {
					t.Errorf("the copy's value was read: %s", a)
				}
			}
			rmNoValue(t, out)
		})
	}
}

func TestCredsRmStopsWhenTheDisableFails(t *testing.T) {
	f := rmFixture(t)
	id := gcp.ProjectSecretID("aurora", config.BitbucketSecret)
	f.Seed(id, map[string]string{"fugaro": "managed"}, []byte(credsValue(t, "legacy")))
	f.FailDisableWith = http.StatusForbidden
	_, _, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err == nil || !strings.Contains(err.Error(), "nothing was removed") || !strings.Contains(err.Error(), id) {
		t.Fatalf("creds rm = %v, want a refusal naming %s", err, id)
	}
	rmShort(t, err)
	if f.writes() != 0 || f.status(t, config.BitbucketSecret) == nil {
		t.Error("a failed disable removed something")
	}
}

func TestUpdateCopiesNothingFromADisabledCopy(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	for _, id := range []string{gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), h.repoContainer(t)} {
		h.sm.Seed(id, nil, []byte(credsValue(t, "left")))
		h.sm.DisableVersions(id)
	}
	h.sm.AllowAccess()
	if detail := h.copyNow(t); strings.Contains(detail, "git value") {
		t.Errorf("the copy took a value from a disabled copy: %q", detail)
	}
	if h.adds() != 0 {
		t.Errorf("%d versions written from a disabled copy", h.adds())
	}
}

func TestCredsRmRefusesANameOutsideTheBitbucketFamily(t *testing.T) {
	f := rmFixture(t)
	for _, name := range []string{config.ClaudeOAuthToken, config.AnthropicSecret, "pasted-value-here"} {
		_, _, err := execute(t, "creds", "rm", name)
		if err == nil || !strings.Contains(err.Error(), "accounts rm") || strings.Contains(err.Error(), name) {
			t.Errorf("creds rm %s = %v, want a refusal naming accounts rm and not echoing the name", name, err)
		}
		if err != nil {
			rmShort(t, err)
		}
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("%d requests made for a refused name", n)
	}
}

func TestCredsRmRefusesInAnAgentSession(t *testing.T) {
	f := rmFixture(t)
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("creds rm in an agent session = %v, want a refusal", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("%d requests made from an agent session", n)
	}
}

// rmShort holds a refusal's first line, spelled with the real command name,
// to the 140 characters a person reads.
func rmShort(t *testing.T, err error) {
	t.Helper()
	line, _, _ := strings.Cut(err.Error(), "\n")
	if line = strings.ReplaceAll(line, selfCommand(), "fugaro"); len(line) > 140 {
		t.Errorf("the refusal is %d characters, want at most 140: %s", len(line), line)
	}
}

func TestCredsRmRefusesEmptyingTheBundle(t *testing.T) {
	f := newBitbucketFixture(t, "", nil)
	rmEditConfig(t, f, func(lc *localcfg.Config) {
		lc.BitbucketTokens = []config.BitbucketToken{{Name: "ci", Type: config.BitbucketTokenTypeRepo, Coverage: []string{"acme/fugaro"}}}
	})
	f.seed(t, []byte(config.BitbucketTokenKey("ci")+": "+credsValue(t, "typed")+"\n"))
	_, _, err := execute(t, "creds", "rm", config.BitbucketTokenKey("ci"))
	if err == nil || !strings.Contains(err.Error(), "last credential") {
		t.Fatalf("creds rm = %v, want a refusal to empty the bundle", err)
	}
	rmShort(t, err)
	if f.writes() != 0 || len(f.records(t)) != 1 {
		t.Error("a refused removal changed something")
	}
}

func TestCredsRmRefusesAnUnreadablePublishedPolicy(t *testing.T) {
	f := rmFixture(t)
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	f.db.Set(projectpolicy.PathShared(), map[string]any{"version": "not-a-number"})
	_, _, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("creds rm = %v, want a refusal", err)
	}
	if f.writes() != 0 {
		t.Errorf("%d versions written over an unreadable policy", f.writes())
	}
}

func TestCredsRmRecordOnlyDisablesTheCopy(t *testing.T) {
	f := rmFixture(t)
	f.seed(t, []byte(config.BitbucketSecret+": "+credsValue(t, "legacy")+"\n"))
	slug, err := task.Slug("bitbucket", "acme/fugaro")
	if err != nil {
		t.Fatal(err)
	}
	id := gcp.SecretID(slug, config.BitbucketSecret)
	f.Seed(id, map[string]string{"fugaro": "managed"}, []byte(credsValue(t, "typed")))
	if _, _, err = execute(t, "creds", "rm", config.BitbucketTokenKey("ci")); err != nil {
		t.Fatalf("creds rm = %v", err)
	}
	if len(f.records(t)) != 0 || f.status(t, config.BitbucketTokenKey("ci")) != nil {
		t.Error("the record or the node was left")
	}
	if d := strings.Join(f.Disabled(), " "); !strings.Contains(d, "/secrets/"+id+"/") {
		t.Errorf("disabled = %v, want the copy", d)
	}
}

func TestCredsRmRefusingTheLastCredentialDisablesNothing(t *testing.T) {
	f := newBitbucketFixture(t, "", nil)
	f.seed(t, []byte(config.BitbucketSecret+": "+credsValue(t, "legacy")+"\n"))
	f.Seed(gcp.ProjectSecretID("aurora", config.BitbucketSecret), map[string]string{"fugaro": "managed"}, []byte(credsValue(t, "legacy")))
	_, _, err := execute(t, "creds", "rm", config.BitbucketSecret)
	if err == nil || !strings.Contains(err.Error(), "last credential") {
		t.Fatalf("creds rm = %v, want a refusal to empty the bundle", err)
	}
	if d := f.Disabled(); len(d) != 0 {
		t.Errorf("a refused removal disabled %v", d)
	}
}
