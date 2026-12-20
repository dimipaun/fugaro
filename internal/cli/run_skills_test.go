package cli

//fugaro:labels run,skills

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/skillset"
)

// publishSkills writes a manifest naming one file into the fixture's bucket
// and returns its bytes. The object itself is not needed: a launch pins the
// manifest and never reads the objects.
func publishSkills(t *testing.T, f *cloudFixture, body string) []byte {
	t.Helper()
	m := &skillset.Manifest{Version: 1, Files: []skillset.File{
		{Plugin: "project", Path: "skills/lint/SKILL.md", SHA256: strings.Repeat(body, 64)[:64], Size: 3, Mode: "0644"}}}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, skillset.ManifestKey, string(data))
	return data
}

func TestLaunchPinsSkills(t *testing.T) {
	f := newCloudFixture(t)
	data := publishSkills(t, f, "a")
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120000-abcd", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, "20261219-120000-abcd")
	m, _ := skillset.ParseManifest(data)
	want := skillset.PinOf(data, m)
	if spec.Skills == nil || spec.Skills.ManifestSHA256 != want.ManifestSHA256 || len(spec.Skills.Files) != 1 {
		t.Fatalf("task skills = %+v, want %+v", spec.Skills, want)
	}

	// A repeated --run-id after a new publish is the same run: it keeps the
	// pin its task holds rather than refusing as a different task.
	publishSkills(t, f, "b")
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120000-abcd", "Add a feature"); err != nil {
		t.Fatalf("a repeat after a republish: %v", err)
	}
	if got := readSpec(t, f, "20261219-120000-abcd").Skills.ManifestSHA256; got != want.ManifestSHA256 {
		t.Fatalf("the repeat changed the stored pin to %s", got)
	}
}

func TestLaunchNoManifestNoField(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120000-abcd", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, skillset.ManifestKey, `{"version":1,"files":[]}`)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120001-abcd", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"20261219-120000-abcd", "20261219-120001-abcd"} {
		if strings.Contains(taskJSON(t, f, id), `"skills"`) {
			t.Errorf("%s: a launch with no published skills wrote the field", id)
		}
	}
}

func TestLaunchManifestUnreadableRefuses(t *testing.T) {
	f := newCloudFixture(t)
	writeBucketFile(t, f, skillset.ManifestKey, `{"version":1,"files":[{"plugin":"..","path":"x","sha256":"`+strings.Repeat("a", 64)+`","size":1,"mode":"0644"}]}`)
	wantRefused(t, f, "skills manifest is invalid", "run", "--repo", "acme/app", "--run-id", "20261219-120000-abcd", "Add a feature")
}

func TestFollowUpTakesLatestSkills(t *testing.T) {
	f := newCloudFixture(t)
	root := firstRunSpec(rootID)
	root.Skills = &skillset.Pin{ManifestSHA256: strings.Repeat("c", 64), Files: []skillset.File{
		{Plugin: "project", Path: "SKILL.md", SHA256: strings.Repeat("c", 64), Size: 1, Mode: "0644"}}}
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)
	data := publishSkills(t, f, "d")

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	m, _ := skillset.ParseManifest(data)
	if got := readSpec(t, f, fuID).Skills; got == nil || got.ManifestSHA256 != skillset.PinOf(data, m).ManifestSHA256 {
		t.Fatalf("follow-up skills = %+v, want the latest set", got)
	}
}
