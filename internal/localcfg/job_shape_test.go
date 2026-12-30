package localcfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// profileConfig is the sample config with one job_shapes entry, whose fields are
// given by the caller so a test writes only the allow_repos spelling in
// question. The block is the operator's copy of the policy's job shapes
// (config.JobShape, published by `fugaro project policy publish`).
func profileConfig(fields string) string {
	return sample + "job_shapes:\n  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h" + fields + " }\n"
}

// TestParseRefusesAnUnknownOrMisspeltProfileKey: the job shape entry is decoded
// through config.JobShape's UnmarshalYAML, which sees the mapping node (it
// has to, to tell a written blank list from an absent key) and therefore has to
// repeat the known-fields check the decoder would otherwise apply. The mutation
// is dropping jobProfileKeys from UnmarshalYAML: a misspelt timeout_class then
// parses, publishes a job with no timeout and runs it with Cloud Run's own
// default. The case-variant spelling is refused by yaml.v3 itself, whose known
// fields are compared exactly — the JSON side of the same rule is
// projectpolicy's (it decodes with encoding/json, which matches
// case-insensitively).
func TestParseRefusesAnUnknownOrMisspeltProfileKey(t *testing.T) {
	for _, fields := range []string{", timeout: 6h", ", Allow_Repos: [\"github/acme/app\"]", ", allow_repo: [\"github/acme/app\"]"} {
		if _, err := Parse([]byte(profileConfig(fields))); err == nil {
			t.Errorf("a profile with %q parsed", fields)
		}
	}
	// The documented spelling of every member parses, so the check is not a
	// blanket refusal of the block.
	if _, err := Parse([]byte(profileConfig(`, secrets: [deploy-key], allow_repos: ["github/acme/*"]`))); err != nil {
		t.Fatalf("a fully spelled profile was refused: %v", err)
	}
}

// TestLocalConfigWithRetiredProfileKeysLoads: an installation's file still
// carries the four keys a job shape no longer has until `fugaro update` takes them
// out, and that update has to read the file first. The mutation is dropping
// config.RetiredJobShapeKeys from the accepted keys: every such file is then
// refused, update included.
func TestLocalConfigWithRetiredProfileKeysLoads(t *testing.T) {
	c, err := Parse([]byte(profileConfig(`, secrets: [deploy-key], allow_repos: [], claude_accounts: [team-a]`)))
	if err != nil {
		t.Fatalf("a profile with the retired keys was refused: %v", err)
	}
	if pr := c.JobShapes["standard"]; pr.CPU != 2 || pr.Memory != "4Gi" {
		t.Errorf("profile = %+v", pr)
	}
}

const oldJobShapesDoc = sample + "profiles:\n  standard: { cpu: 2, memory: 4Gi }\n"

// TestOldProjectConfigProfilesSaysRunUpdate: a project config that still says
// profiles is refused by name by every loader, never set aside as a key this
// release does not know.
func TestOldProjectConfigProfilesSaysRunUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "belong.yaml")
	if err := os.WriteFile(path, []byte(oldJobShapesDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, loaded := Load(path)
	_, joined := ParseJoined([]byte(oldJobShapesDoc))
	_, parsed := Parse([]byte(oldJobShapesDoc + "job_shapes: { standard: { cpu: 2, memory: 4Gi } }\n"))
	for name, err := range map[string]error{"Load": loaded, "ParseJoined": joined, "Parse with both keys": parsed} {
		if !errors.Is(err, ErrOldJobShapes) || !strings.HasSuffix(err.Error(), "profiles is now job_shapes: run fugaro update") {
			t.Errorf("%s = %v", name, err)
		}
	}
}

// TestWriteConfigFileNeverCarriesProfiles: a write over a file that still says
// profiles does not carry the old key along as an unknown one.
func TestWriteConfigFileNeverCarriesProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "belong.yaml")
	if err := os.WriteFile(path, []byte(oldJobShapesDoc+"from_a_newer_release: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFile(path, []byte(sample+"job_shapes:\n  standard: { cpu: 2, memory: 4Gi }\n")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "profiles") || !strings.Contains(string(got), "from_a_newer_release") {
		t.Errorf("the write left:\n%s", got)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("the written file does not load: %v", err)
	}
}
