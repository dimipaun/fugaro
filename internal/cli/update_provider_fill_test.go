package cli

//fugaro:labels sharedcfg

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// bareMachine is a machine with the project config alone: no repo settings file
// and no cached copy, while the published settings state acme/app's provider, which
// no config entry then repeats. The published names are old where old is set.
func bareMachine(t *testing.T, old bool) *rename052Rig {
	t.Helper()
	p := new052Rig(t)
	repos := testProjectLayer
	if old {
		repos = toOldRepos.Replace(repos)
	}
	p.put(t, config.ReposKey, repos)
	for _, slug := range p.slugs(t) {
		p.put(t, config.ReposCopyKey(slug), repos)
	}
	strip := func(s string) string {
		s = strings.Replace(s, "        provider: github\n", "", 1)
		if !old {
			s = strings.Replace(s, "\nprofiles:", "\njob_shapes:", 1)
		}
		return s
	}
	data, _, err := p.b.ReadMaxStrict(t.Context(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	pg := p.put(t, infra.ProjectConfigObject, strip(string(data)))
	if err := os.Remove(localLayerPath(t)); err != nil {
		t.Fatal(err)
	}
	setConfigJoined(t, installationConfigPath(), func(s string) string {
		s = regexp.MustCompile(`(?m)^project_config_generation:.*\n`).ReplaceAllString(layerGenerationLine.ReplaceAllString(strip(s), ""), "")
		return s + "project_config_generation: \"" + itoa64(pg) + "\"\n"
	})
	if err := localcfg.DropReposCache(os.Getenv, initProjectName); err != nil {
		t.Fatal(err)
	}
	if text := string(readJoined(t, installationConfigPath())); strings.Contains(text, "provider: github") {
		t.Fatalf("the config still states the provider:\n%s", text)
	}
	return p
}

// TestUpdateReadsTheProviderFromThePublishedSettings: one update converges a
// machine whose only word on a repository's host is in the bucket.
func TestUpdateReadsTheProviderFromThePublishedSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		old, outside bool
	}{
		"in the checkout":            {},
		"in the checkout, old names": {old: true},
		"outside it":                 {outside: true},
		"outside it, old names":      {old: true, outside: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := bareMachine(t, tc.old)
			if tc.outside {
				t.Chdir(t.TempDir())
			}
			updateOnce(t)
			settingsGenerations(t, p.b, p.slugs(t))
			if lc, err := localcfg.Load(installationConfigPath()); err != nil || lc.Repos["acme/app"].Provider != "github" {
				t.Errorf("acme/app is not on github after the update (%v)", err)
			}
			if text := string(readJoined(t, installationConfigPath())); strings.Contains(text, "provider: github") {
				t.Errorf("the update wrote the provider the settings state:\n%s", text)
			}
		})
	}
	t.Run("an agent's session", func(t *testing.T) {
		bareMachine(t, false)
		t.Setenv("CLAUDECODE", "1")
		out, errOut, _ := executeStdin(t, "", "update")
		if all := out + errOut + updateLogs(t); strings.Contains(all, "not one of project") {
			t.Errorf("the enrolled repository was refused:\n%s", all)
		}
	})
	t.Run("an origin on another host", func(t *testing.T) {
		p := bareMachine(t, false)
		if out, err := gitCmd(t.Context(), p.root, "remote", "set-url", "origin", "https://bitbucket.org/acme/app.git").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		currentRelease(t)
		fakeTerminal(t)
		isolateGateCredentials(t)
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(out+errOut, "acme/app is not one of project") {
			t.Errorf("the other host's repository was accepted: %v\n%s%s", err, out, errOut)
		}
	})
}

func updateOnce(t *testing.T) {
	t.Helper()
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("one update was not enough: %v\n%s%s", err, out, errOut)
	}
}
