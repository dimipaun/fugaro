package cli

//fugaro:labels init

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// init_intake_config_test.go is T2 of docs/intake-standalone: writeConfig is
// where `fugaro update` records the standalone intake's own address
// (docs/intake-standalone, D3770). The key is never published, and this record
// is what `fugaro secrets` reads to find the intake (T3), so the three states
// matter: the outputs carry an address, they carry none, and they carry one the
// loader refuses (R8).

// intakeURL is the shape R8 admits: the https origin Cloud Run serves the
// intake on, its host carrying the service's own name.
const intakeURL = "https://fugaro-intake-123456789012.us-central1.run.app"

// writeIntakeConfig runs writeConfig over a fresh local config and returns the
// file it wrote, parsed. A refusal returns its error and an empty path, and the
// caller asserts no file was left behind.
func writeIntakeConfig(t *testing.T, lc *localcfg.Config, outs infra.InstallationOutputs) (*localcfg.Config, string, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fugaro.yaml")
	r := &initRun{o: &initOptions{planOnly: true}, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if err := r.writeConfig(t.Context(), lc, infra.InstallationSpec{StateBucket: "fugaro-state-proj-1234"}, outs, path, nil, true); err != nil {
		return nil, path, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the local config was not written: %v", err)
	}
	got, err := localcfg.Parse(b)
	if err != nil {
		t.Fatalf("the local config writeConfig wrote does not load: %v\n%s", err, b)
	}
	return got, path, nil
}

// TestWriteConfigRecordsTheIntakeURL is the acceptance's first half: the
// installation's `intake` output is where the key comes from, and a value the
// config already holds follows the output (the run that deploys the intake on a
// second machine, or the record of one whose address moved).
func TestWriteConfigRecordsTheIntakeURL(t *testing.T) {
	lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := writeIntakeConfig(t, lc, infra.InstallationOutputs{Intake: &infra.IntakeService{URL: intakeURL}})
	if err != nil {
		t.Fatalf("writeConfig: %v", err)
	}
	if got.Intake == nil || got.Intake.URL != intakeURL {
		t.Fatalf("the local config records intake.url %q, want %q: the run that deploys the intake is the only thing that knows its address", recordedIntakeURL(got), intakeURL)
	}

	// A config that already holds another address follows the output: this is
	// the record of the installation's own intake, never the owner's edit.
	stale, err := newProjectConfig("aurora", "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	stale.Intake = &localcfg.IntakeService{URL: "https://fugaro-intake-999999999999.us-east5.run.app"}
	got, _, err = writeIntakeConfig(t, stale, infra.InstallationOutputs{Intake: &infra.IntakeService{URL: intakeURL}})
	if err != nil {
		t.Fatalf("writeConfig: %v", err)
	}
	if got.Intake == nil || got.Intake.URL != intakeURL {
		t.Fatalf("the local config records intake.url %q, want the output's %q", recordedIntakeURL(got), intakeURL)
	}
}

// recordedIntakeURL is the address a parsed config records, or "" when it
// records none, so a failure message names a value and not a pointer.
func recordedIntakeURL(c *localcfg.Config) string {
	if c.Intake == nil {
		return ""
	}
	return c.Intake.URL
}

// TestWriteConfigDropsAGoneIntakeURL is the acceptance's second half: an
// installation whose outputs carry no intake has none recorded. A key left
// behind would send a person's token to an address nothing answers.
func TestWriteConfigDropsAGoneIntakeURL(t *testing.T) {
	lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	lc.Intake = &localcfg.IntakeService{URL: intakeURL}
	got, _, err := writeIntakeConfig(t, lc, infra.InstallationOutputs{})
	if err != nil {
		t.Fatalf("writeConfig: %v", err)
	}
	if got.Intake != nil {
		t.Fatalf("the local config still records intake.url %q: an installation with no intake in its outputs has none", got.Intake.URL)
	}
}

// TestWriteConfigRefusesABadIntakeOutput holds R8: an address the loader would
// refuse is refused at the write, so a bad output fails the run instead of
// leaving a config every later command refuses to load.
func TestWriteConfigRefusesABadIntakeOutput(t *testing.T) {
	for _, bad := range []string{
		"http://fugaro-intake-123456789012.us-central1.run.app", // not https
		"https://example.com/",                 // not the intake's own host
		"https://fugaro-intake-x.run.app/path", // a path is not an origin
	} {
		t.Run(bad, func(t *testing.T) {
			lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
			if err != nil {
				t.Fatal(err)
			}
			_, path, err := writeIntakeConfig(t, lc, infra.InstallationOutputs{Intake: &infra.IntakeService{URL: bad}})
			if err == nil {
				t.Fatalf("writeConfig accepted the intake output %q: the loader refuses it (R8)", bad)
			}
			if !strings.Contains(err.Error(), "intake.url") {
				t.Errorf("the refusal does not name the key: %v", err)
			}
			if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
				t.Errorf("the local config was written despite the refusal: %v", statErr)
			}
		})
	}
}
