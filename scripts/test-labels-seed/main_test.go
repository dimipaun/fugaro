package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/testlabels"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSeedLabels(t *testing.T) {
	root := t.TempDir()
	const body = "package app\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"
	write(t, root, "app/doctor.go", "package app\n")
	write(t, root, "app/doctor_checks_test.go", body)
	write(t, root, "app/doctor_test.go", "package app\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n")
	write(t, root, "app/docs_x_test.go", body)
	write(t, root, "docs/test-labels/map.json", `{"version":1,"packages":[],"labels":{}}`)

	if err := seed(root, "app"); err != nil {
		t.Fatal(err)
	}
	if err := seed(root, "app"); err != nil {
		t.Fatal(err)
	}

	for file, want := range map[string]string{
		"doctor_checks_test.go": "doctor",
		"doctor_test.go":        "doctor",
		"docs_x_test.go":        "unplaced",
	} {
		got, err := testlabels.ParseFile(filepath.Join(root, "app", file))
		if err != nil || !slices.Equal(got, []string{want}) {
			t.Fatalf("%s: labels %v, %v; want %s", file, got, err, want)
		}
	}
	m, err := testlabels.LoadMap(filepath.Join(root, "docs/test-labels/map.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Packages, []string{"app"}) || !slices.Equal(m.Labels["doctor"], []string{"app/doctor*.go"}) || len(m.Labels) != 1 {
		t.Fatalf("map = %+v", m)
	}
	findings, err := testlabels.Check(root, m)
	if err != nil || len(findings) != 0 {
		t.Fatalf("check: %v, %v", findings, err)
	}
}
