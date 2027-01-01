package localcfg

import (
	"path/filepath"
	"testing"
)

func TestTokenProjectTrusted(t *testing.T) {
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(k string) string { return env[k] }
	want := func(gcp string, ok bool) {
		t.Helper()
		if got, err := TokenProjectTrusted(getenv, gcp); err != nil || got != ok {
			t.Errorf("TokenProjectTrusted(%s) = %v, %v; want %v", gcp, got, err, ok)
		}
	}
	want("proj-first", true)
	want("proj-first", true)
	want("proj-other", false)
	want("proj-other", false)
	if err := TrustTokenProject(getenv, "proj-other"); err != nil {
		t.Fatal(err)
	}
	want("proj-other", true)
	if err := TrustTokenProject(getenv, "../escape"); err == nil {
		t.Error("a value that is not a GCP project ID was recorded")
	}

	// A machine with a local config has used a project: nothing else is first.
	env["XDG_CONFIG_HOME"] = t.TempDir()
	path, err := ProjectPath(getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "not a config this build reads")
	want("proj-other", false)

	// A config named by FUGARO_CONFIG makes its project known, and no other
	// project the first. A named file that is not there makes neither.
	env["XDG_CONFIG_HOME"] = t.TempDir()
	env["FUGARO_CONFIG"] = filepath.Join(t.TempDir(), "mine.yaml")
	want("proj-first", true)
	env["XDG_CONFIG_HOME"] = t.TempDir()
	writeFile(t, env["FUGARO_CONFIG"], "version: 2\nname: aurora\ngcp_project: proj-cfg\nregion: europe-west4\nruns_bucket: fugaro-runs-x\n")
	want("proj-other", false)
	want("proj-cfg", true)
	delete(env, "FUGARO_CONFIG")

	// A record that cannot be read refuses.
	env["XDG_CONFIG_HOME"] = t.TempDir()
	writeFile(t, filepath.Join(env["XDG_CONFIG_HOME"], "fugaro", CheckoutsDir, tokenTrustDir), "")
	if ok, err := TokenProjectTrusted(getenv, "proj-first"); ok || err == nil {
		t.Errorf("an unreadable record answered %v, %v", ok, err)
	}
}

// A config a sign-in link wrote is no word of the person's.
func TestALinkWrittenProjectIsNotTrusted(t *testing.T) {
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(k string) string { return env[k] }
	want := func(ok bool) {
		t.Helper()
		if got, err := TokenProjectTrusted(getenv, "proj-link"); err != nil || got != ok {
			t.Errorf("trusted = %v, %v; want %v", got, err, ok)
		}
	}
	if err := NoteLinkWritten(getenv, "proj-link"); err != nil {
		t.Fatal(err)
	}
	want(false)
	path, err := ProjectPath(getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "version: 2\nname: aurora\ngcp_project: proj-link\nregion: europe-west4\nruns_bucket: fugaro-runs-x\n")
	want(false)
	if err := TrustTokenProject(getenv, "proj-link"); err != nil {
		t.Fatal(err)
	}
	want(true)
	if linked, err := LinkWritten(getenv, "proj-link"); err != nil || !linked {
		t.Errorf("trust erased how the config got here: %v, %v", linked, err)
	}
}

// With nowhere to keep a config, no link has written one.
func TestNoConfigDirectoryIsNotLinked(t *testing.T) {
	if linked, err := LinkWritten(func(string) string { return "" }, "proj-1234"); err != nil || linked {
		t.Errorf("linked = %v, %v", linked, err)
	}
}
