package localcfg

import (
	"strings"
	"testing"
)

const testUUID = "{11111111-2222-3333-4444-555555555555}"

func excludeConfig(t *testing.T, block string) (*Config, error) {
	t.Helper()
	return Parse([]byte(mobileAllowConfig(block)))
}

func mustExclude(t *testing.T, block string) *Config {
	t.Helper()
	c, err := excludeConfig(t, block)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return c
}

func TestExcludedMatchesAPattern(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - github/acme/old-*\n  - bitbucket/archive/*\n")
	if e, ok := c.Excluded("github/acme/old-app", "", ""); !ok || e != "github/acme/old-*" {
		t.Errorf("old-app: got %q, %v", e, ok)
	}
	if e, ok := c.Excluded("bitbucket/archive/x", "ARC", testUUID); !ok || e != "bitbucket/archive/*" {
		t.Errorf("archive/x: got %q, %v", e, ok)
	}
	if _, ok := c.Excluded("github/acme/app", "", ""); ok {
		t.Error("github/acme/app is excluded, want kept")
	}
}

func TestExcludedMatchesARenamedProjectByUUID(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - bitbucket/acme/@OLD/*\nexclude_project_uuids:\n  bitbucket/acme/@OLD/*: \""+testUUID+"\"\n")
	if e, ok := c.Excluded("bitbucket/acme/r", "RENAMED", testUUID); !ok || e != "bitbucket/acme/@OLD/*" {
		t.Errorf("renamed project: got %q, %v", e, ok)
	}
}

func TestExcludedIgnoresAReusedKeyOnceAUUIDIsRecorded(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - bitbucket/acme/@OLD/*\nexclude_project_uuids:\n  bitbucket/acme/@OLD/*: \""+testUUID+"\"\n")
	if _, ok := c.Excluded("bitbucket/acme/r", "OLD", "{99999999-2222-3333-4444-555555555555}"); ok {
		t.Error("a project that reuses the key is excluded, want kept")
	}
	byKey := mustExclude(t, "exclude_repos:\n  - bitbucket/acme/@OLD/*\n")
	if _, ok := byKey.Excluded("bitbucket/acme/r", "OLD", "{99999999-2222-3333-4444-555555555555}"); !ok {
		t.Error("with no recorded UUID the key matches, want excluded")
	}
	if _, ok := byKey.Excluded("bitbucket/other/r", "OLD", ""); ok {
		t.Error("another workspace's project is excluded")
	}
}

func TestExcludeIgnoresAStaleUUIDRow(t *testing.T) {
	c, err := excludeConfig(t, "exclude_repos:\n  - bitbucket/acme/@OLD/*\nexclude_project_uuids:\n  bitbucket/acme/@GONE/*: \""+testUUID+"\"\n  bitbucket/acme/@OLD/*: not-a-uuid\n  github/acme/x: \""+testUUID+"\"\n")
	if err != nil {
		t.Fatalf("a stale or malformed row refused the file: %v", err)
	}
	if len(c.ExcludeProjectUUIDs) != 0 {
		t.Errorf("rows kept: %v", c.ExcludeProjectUUIDs)
	}
	if _, ok := c.Excluded("bitbucket/acme/r", "OLD", testUUID); !ok {
		t.Error("with the malformed row dropped the entry matches by key")
	}
}

func TestExcludeProjectFormRefusesAWildcardWorkspace(t *testing.T) {
	for _, e := range []string{"bitbucket/*/@OLD/*", "bitbucket/ac*/@OLD/*", "bitbucket/acme/@O*/*", "bitbucket/acme/@/*", "bitbucket/acme/@OLD"} {
		if _, err := excludeConfig(t, "exclude_repos:\n  - "+e+"\n"); err == nil {
			t.Errorf("%s accepted", e)
		}
	}
}

func TestExcludeProjectFormIsBitbucketOnly(t *testing.T) {
	_, err := excludeConfig(t, "exclude_repos:\n  - github/acme/@OLD/*\n")
	if err == nil || !strings.Contains(err.Error(), "Bitbucket") {
		t.Errorf("github project form: %v", err)
	}
	for _, e := range []string{"acme/old", "*", "*/acme/*", "githubb/acme/x", "github/acme"} {
		if _, err := excludeConfig(t, "exclude_repos:\n  - "+e+"\n"); err == nil {
			t.Errorf("%s accepted, want refused as not provider-qualified", e)
		}
	}
}

func TestUnresolvedExclusionsNamesAnUnknownKey(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - bitbucket/acme/@TYPO/*\n  - bitbucket/acme/@OK/*\n")
	got := c.UnresolvedExclusions(map[string][]string{"acme": {"OK", "OTHER"}})
	if len(got) != 1 || got[0] != "bitbucket/acme/@TYPO/*" {
		t.Errorf("got %v", got)
	}
}

func TestUnresolvedExclusionsJudgesOnlyListedWorkspaces(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - bitbucket/elsewhere/@X/*\n  - bitbucket/acme/@REC/*\nexclude_project_uuids:\n  bitbucket/acme/@REC/*: \""+testUUID+"\"\n")
	if got := c.UnresolvedExclusions(map[string][]string{"acme": {"A"}}); len(got) != 0 {
		t.Errorf("got %v, want none: elsewhere is not listed and REC has a recorded UUID", got)
	}
}

// A workspace is matched exactly against the lowercase listing, so an entry
// spelled in another case would exclude nothing: it is refused instead.
func TestExcludeRefusesAMixedCaseWorkspace(t *testing.T) {
	for _, e := range []string{"bitbucket/WS/@ARCHIVE/*", "bitbucket/Acme/@ARCHIVE/*", "bitbucket/WS/*", "github/Acme/old-*"} {
		_, err := excludeConfig(t, "exclude_repos:\n  - "+e+"\n")
		if err == nil {
			t.Errorf("%s: accepted, want refused", e)
			continue
		}
		if strings.Contains(e, "/@") && !strings.Contains(err.Error(), strings.ToLower(strings.Split(e, "/")[1])) {
			t.Errorf("%s: %v, want the lowercase workspace named", e, err)
		}
	}
}

// A UUID row edited by hand in upper case still names the same project.
func TestExcludedMatchesARecordedUUIDInAnyCase(t *testing.T) {
	c := mustExclude(t, "exclude_repos:\n  - bitbucket/acme/@OLD/*\nexclude_project_uuids:\n  bitbucket/acme/@OLD/*: \"{ABCDEF00-2222-3333-4444-555555555555}\"\n")
	if e, ok := c.Excluded("bitbucket/acme/r", "OLD", "{abcdef00-2222-3333-4444-555555555555}"); !ok || e != "bitbucket/acme/@OLD/*" {
		t.Errorf("uppercase recorded UUID: got %q, %v", e, ok)
	}
}
