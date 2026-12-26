package localcfg

//fugaro:labels config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A local config that points elsewhere than the checkout says is refused,
// unless --config named it.
func TestSelectRefusesAGCPProjectMismatch(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return home
		}
		return ""
	}
	path, err := ProjectPath(getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("version: 3\nname: aurora\ngcp_project: aurora-gcp-1\nregion: us-east5\nruns_bucket: fugaro-runs-aurora-gcp-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for gcp, refused := range map[string]bool{"aurora-gcp-1": false, "": false, "other-gcp-1": true} {
		co := &Checkout{Project: "aurora", GCPProject: gcp}
		_, _, err := Select(SelectInput{Checkout: co, Getenv: getenv})
		if got := err != nil && strings.Contains(err.Error(), "fix the wrong one"); got != refused || (!refused && err != nil) {
			t.Errorf("gcp_project %q: %v", gcp, err)
		}
		if refused {
			var me *MismatchError
			for name, in := range map[string]SelectInput{
				"FUGARO_CONFIG": {EnvConfig: path, Checkout: co, Getenv: getenv},
				"creating":      {Checkout: co, Getenv: getenv, Creating: true},
			} {
				if _, _, err := Select(in); !errors.As(err, &me) || me.Config == nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
		if _, _, err := Select(SelectInput{Config: path, Checkout: co, Getenv: getenv}); err != nil {
			t.Errorf("--config, gcp_project %q: %v", gcp, err)
		}
	}
}
