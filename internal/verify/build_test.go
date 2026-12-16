package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const noBuild = "this repository does not configure commands.build"

func (f fixture) build(t *testing.T, cmd string) {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Build = cmd
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

// TestVerifyBuildRefusesEmpty: an empty build through sh -c would record a
// bogus pass, so it is refused, writes no record and runs nothing.
func TestVerifyBuildRefusesEmpty(t *testing.T) {
	for _, cmd := range []string{"", "  \n "} {
		f := setup(t)
		f.build(t, cmd)
		_, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindBuild, Stdout: io.Discard, Stderr: io.Discard})
		if err == nil || err.Error() != noBuild {
			t.Fatalf("build %q err = %v", cmd, err)
		}
		if ents, _ := os.ReadDir(filepath.Join(f.stateDir, recordsDir)); len(ents) != 0 {
			t.Fatalf("a record was written: %v", ents)
		}
	}
}

func TestValidateRefusesEmptyBuild(t *testing.T) {
	f := setup(t)
	f.build(t, " ")
	if err := Validate(Options{StateDir: f.stateDir, Kind: KindBuild}); err == nil || err.Error() != noBuild {
		t.Fatalf("err = %v", err)
	}
	if err := Validate(Options{StateDir: f.stateDir, Kind: KindTest}); err != nil {
		t.Fatalf("test refused: %v", err)
	}
}

func TestVerifyBuildRunsWhenSet(t *testing.T) {
	f := setup(t)
	if err := Validate(Options{StateDir: f.stateDir, Kind: KindBuild}); err != nil {
		t.Fatal(err)
	}
	if rec := run(t, f, KindBuild, false); !rec.Passed {
		t.Fatalf("record = %+v", rec)
	}
}
