package service

import (
	"testing"
)

// TestRenderIsTheStableTextTheUpdateCompares pins the property `fugaro update`
// leans on to tell an installed unit from a stale one: Render is a pure function
// of its inputs, so rendering the same release for the same binary twice yields
// byte-identical text. The update step compares the file on disk with exactly
// this text and rewrites it only when the two differ (internal/cli's unitStepRead
// and unitStepFileAction), so text that varied between two calls would make every
// update a spurious re-render and a daemon restart.
//
// The other half is the opposite direction: a different binary path — a moved
// Homebrew installation, a unit written by another release — must render
// different text, or the update could never see that install as one to re-point.
func TestRenderIsTheStableTextTheUpdateCompares(t *testing.T) {
	for _, tc := range []struct {
		name, goos, binary, moved string
		env                       map[string]string
	}{
		{"darwin", "darwin", darwinBinary, "/opt/homebrew/opt/fugaro/bin/other", map[string]string{"HOME": darwinHome}},
		{"linux", "linux", linuxBinary, "/home/linuxbrew/.linuxbrew/opt/fugaro/bin/other", map[string]string{"XDG_CONFIG_HOME": systemdConfig}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, err := Render(mapGetenv(tc.env), tc.goos, tc.binary)
			if err != nil {
				t.Fatal(err)
			}
			second, err := Render(mapGetenv(tc.env), tc.goos, tc.binary)
			if err != nil {
				t.Fatal(err)
			}
			if first.Text != second.Text || first.Path != second.Path {
				t.Errorf("two renders of one release differ, so the update would rewrite a current unit:\n--- first\n%s\n--- second\n%s", first.Text, second.Text)
			}
			moved, err := Render(mapGetenv(tc.env), tc.goos, tc.moved)
			if err != nil {
				t.Fatal(err)
			}
			if moved.Text == first.Text {
				t.Errorf("a unit rendered for %s reads as the one for %s, so the update could never see the moved install:\n%s", tc.moved, tc.binary, moved.Text)
			}
		})
	}
}
