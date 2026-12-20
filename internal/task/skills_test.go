package task

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/skillset"
)

// TestWriteReadonlyOmitted: a task with neither new field marshals with no
// key for either, so it is byte-identical to the previous release's.
func TestWriteReadonlyOmitted(t *testing.T) {
	plain := &Spec{Version: 1, RunID: "20261219-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	b, err := plain.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"skills", "write_readonly"} {
		if strings.Contains(string(b), key) {
			t.Errorf("a task without %s carries the key:\n%s", key, b)
		}
	}
	plain.WriteReadonly = true
	plain.Skills = &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64), Files: []skillset.File{
		{Plugin: "project", Path: "SKILL.md", SHA256: strings.Repeat("b", 64), Size: 1, Mode: "0644"}}}
	b, err = plain.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(b)
	if err != nil || !got.WriteReadonly || got.Skills == nil || len(got.Skills.Files) != 1 {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
}

func TestSkillsPinValidatedInTask(t *testing.T) {
	s := &Spec{Version: 1, RunID: "20261219-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x",
		Skills: &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64), Files: []skillset.File{
			{Plugin: "..", Path: "SKILL.md", SHA256: strings.Repeat("b", 64), Size: 1, Mode: "0644"}}}}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "plugin") {
		t.Fatalf("Validate = %v, want the plugin refused", err)
	}
}
