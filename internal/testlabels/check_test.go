package testlabels

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeFile lays one file into a fixture tree, making the directories first.
func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// directive builds a Go test file whose only content is a package clause and a
// //fugaro:labels line, gofmt's own shape for one (a blank line after package).
func directive(pkg, rest string) string {
	return "package " + pkg + "\n\n" + Directive + " " + rest + "\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"
}

func TestParseFileLabels(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a_test.go", directive("a", "doctor,budget"))
	got, err := ParseFile(filepath.Join(dir, "a_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"budget", "doctor"}; !slices.Equal(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
}

func TestParseFileAcceptsCoreAndHyphen(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a_test.go", directive("a", "core,my-area2"))
	got, err := ParseFile(filepath.Join(dir, "a_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"core", "my-area2"}; !slices.Equal(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
}

func TestParseFileWithNoDirectiveCarriesNone(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n")
	got, err := ParseFile(filepath.Join(dir, "b_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("labels = %v, want none", got)
	}
}

func TestParseFileRefusesDirectiveAbovePackage(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "c_test.go", Directive+" doctor\npackage c\n")
	if _, err := ParseFile(filepath.Join(dir, "c_test.go")); err == nil {
		t.Fatal("a directive above the package clause was accepted")
	}
}

func TestParseFileRefusesDirectiveAfterFirstDeclaration(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "d_test.go", "package d\n\nimport \"testing\"\n\n"+Directive+" doctor\n\nfunc TestD(t *testing.T) {}\n")
	if _, err := ParseFile(filepath.Join(dir, "d_test.go")); err == nil {
		t.Fatal("a directive below the first declaration was accepted")
	}
}

func TestParseFileRefusesTrailingDirective(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "e_test.go", "package e //"+strings.TrimPrefix(Directive, "//")+" doctor\n\nimport \"testing\"\n\nfunc TestE(t *testing.T) {}\n")
	if _, err := ParseFile(filepath.Join(dir, "e_test.go")); err == nil {
		t.Fatal("a directive sharing the package clause's line was accepted")
	}
}

func TestParseFileRefusesAnInvalidLabel(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "f_test.go", directive("f", "Doctor"))
	if _, err := ParseFile(filepath.Join(dir, "f_test.go")); err == nil {
		t.Fatal("an uppercase label was accepted")
	}
}

func TestLoadMapReadsAPackageAndItsLabels(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "map.json", `{"version":1,"packages":["app"],"labels":{"doctor":["app/doctor.go"]}}`)
	m, err := LoadMap(filepath.Join(dir, "map.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != MapVersion {
		t.Fatalf("version = %d, want %d", m.Version, MapVersion)
	}
	if !slices.Equal(m.Packages, []string{"app"}) {
		t.Fatalf("packages = %v, want [app]", m.Packages)
	}
	if !slices.Equal(m.Labels["doctor"], []string{"app/doctor.go"}) {
		t.Fatalf("doctor globs = %v, want [app/doctor.go]", m.Labels["doctor"])
	}
}

func TestLoadMapRefusesAnUnknownVersion(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "map.json", `{"version":2,"packages":[],"labels":{}}`)
	if _, err := LoadMap(filepath.Join(dir, "map.json")); err == nil {
		t.Fatal("a map version this build does not know was accepted")
	}
}

func TestLoadMapRefusesAnInvalidLabel(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "map.json", `{"version":1,"packages":[],"labels":{"Doctor":["app/doctor.go"]}}`)
	if _, err := LoadMap(filepath.Join(dir, "map.json")); err == nil {
		t.Fatal("an invalid label name was accepted")
	}
}

func TestLoadMapRefusesCoreAsAMapLabel(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "map.json", `{"version":1,"packages":[],"labels":{"core":["app/doctor.go"]}}`)
	if _, err := LoadMap(filepath.Join(dir, "map.json")); err == nil {
		t.Fatal("a map entry for the always-run label was accepted")
	}
}

func TestLoadMapRefusesAnUnknownField(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "map.json", `{"version":1,"packages":[],"labels":{},"extra":1}`)
	if _, err := LoadMap(filepath.Join(dir, "map.json")); err == nil {
		t.Fatal("a map carrying a field this build does not know was accepted")
	}
}

// The committed map is a fact about this repository: it must load, so a change
// that bends its shape fails here rather than at a run's verify step.
func TestLoadMapReadsTheCommittedMap(t *testing.T) {
	m, err := LoadMap("../../docs/test-labels/map.json")
	if err != nil {
		t.Fatalf("the committed map does not load: %v", err)
	}
	if m.Version != MapVersion {
		t.Fatalf("committed version = %d, want %d", m.Version, MapVersion)
	}
}

// validTree is a fixture the check passes: one opted-in package whose one test
// file carries the label the map names for the source beside it.
func validTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "app/doctor.go", "package app\n")
	writeFile(t, dir, "app/doctor_a_test.go", directive("app", "doctor"))
	return dir
}

func validMap() Map {
	return Map{Version: MapVersion, Packages: []string{"app"}, Labels: map[string][]string{"doctor": {"app/doctor*.go"}}}
}

func check(t *testing.T, root string, m Map) []string {
	t.Helper()
	got, err := Check(root, m)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTestLabelsCheckPassesAValidTree(t *testing.T) {
	if got := check(t, validTree(t), validMap()); len(got) != 0 {
		t.Fatalf("findings = %v, want none", got)
	}
}

func TestTestLabelsCheckRefusesAGlobThatMatchesNoFile(t *testing.T) {
	m := validMap()
	m.Labels["doctor"] = []string{"app/missing*.go"}
	got := check(t, validTree(t), m)
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "matches no file") }) {
		t.Fatalf("findings = %v, want one for the glob matching no file", got)
	}
}

func TestTestLabelsCheckRefusesALabelNoTestFileCarries(t *testing.T) {
	m := validMap()
	m.Labels["budget"] = []string{"app/doctor*.go"}
	got := check(t, validTree(t), m)
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "no test file carries it") }) {
		t.Fatalf("findings = %v, want one for the label no file carries", got)
	}
}

func TestTestLabelsCheckRefusesALabelTheMapDoesNotName(t *testing.T) {
	dir := validTree(t)
	writeFile(t, dir, "app/stray_test.go", directive("app", "stray"))
	got := check(t, dir, validMap())
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "stray") && strings.Contains(s, "not in the map") }) {
		t.Fatalf("findings = %v, want one for the label the map does not name", got)
	}
}

func TestTestLabelsCheckRefusesAnUnlabelledOptedInFile(t *testing.T) {
	dir := validTree(t)
	writeFile(t, dir, "app/extra_test.go", "package app\n\nimport \"testing\"\n\nfunc TestExtra(t *testing.T) {}\n")
	got := check(t, dir, validMap())
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "extra_test.go") && strings.Contains(s, "directive") }) {
		t.Fatalf("findings = %v, want one for the unlabelled file of an opted-in package", got)
	}
}

func TestTestLabelsCheckAcceptsCoreWithoutAMapEntry(t *testing.T) {
	dir := validTree(t)
	writeFile(t, dir, "app/core_test.go", directive("app", "core"))
	if got := check(t, dir, validMap()); len(got) != 0 {
		t.Fatalf("findings = %v, want none for a core file", got)
	}
}

func TestTestLabelsCheckRefusesADirectiveAboveThePackageClause(t *testing.T) {
	dir := validTree(t)
	writeFile(t, dir, "app/bad_test.go", Directive+" doctor\npackage app\n")
	got := check(t, dir, validMap())
	if len(got) == 0 {
		t.Fatal("a directive above the package clause was accepted by the check")
	}
}
