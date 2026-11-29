package localcfg

import (
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

type sharedStub struct {
	calls     int
	name, gcp string
	err       error
	note      string
}

func (s *sharedStub) hook(name, gcp string) (*Config, string, error) {
	s.calls++
	s.name, s.gcp = name, gcp
	if s.err != nil {
		return nil, "", s.err
	}
	return &Config{Name: name, GCPProject: gcp}, s.note, nil
}

func sharedEnv(t *testing.T, projects ...string) func(string) string {
	t.Helper()
	xdg := t.TempDir()
	for _, p := range projects {
		writeFile(t, filepath.Join(xdg, "fugaro", "projects", p+".yaml"), projectYAML(p, gcpOf[p]))
	}
	return func(k string) string { return map[string]string{"XDG_CONFIG_HOME": xdg}[k] }
}

func TestSelectFallsBackToTheSharedConfig(t *testing.T) {
	t.Run("checkout with gcp_project", func(t *testing.T) {
		st := &sharedStub{note: "using the cached shared config, 3 days old"}
		sel, c, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, Shared: st.hook, GCPProject: "aurora-gcp-1", Getenv: sharedEnv(t)})
		if err != nil || c == nil || c.Name != "aurora" {
			t.Fatalf("%+v %+v %v", sel, c, err)
		}
		if sel.From != "shared config" || sel.Path != "" || sel.Name != "aurora" {
			t.Fatalf("selection = %+v", sel)
		}
		if st.calls != 1 || st.name != "aurora" || st.gcp != "aurora-gcp-1" {
			t.Fatalf("hook = %+v", st)
		}
		if len(sel.Notes) != 1 || !strings.Contains(sel.Notes[0], "3 days old") {
			t.Fatalf("notes = %v", sel.Notes)
		}
	})
	t.Run("checkout without gcp_project", func(t *testing.T) {
		st := &sharedStub{}
		_, c, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora"}, Shared: st.hook, Getenv: sharedEnv(t)})
		if err == nil || c != nil {
			t.Fatalf("err = %v", err)
		}
		for _, want := range []string{"there is no project config for aurora", "add `gcp_project: <id>` next to `project:` in fugaro.yaml", "run fugaro project repos add <owner/name> in the checkout", "fugaro setup --config-only --gcp-project <id>"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal lacks %q: %v", want, err)
			}
		}
		if st.calls != 0 {
			t.Fatalf("hook called %d times", st.calls)
		}
	})
	t.Run("--project with --gcp-project", func(t *testing.T) {
		st := &sharedStub{}
		sel, c, err := Select(SelectInput{Project: "aurora", GCPProject: "aurora-gcp-1", Shared: st.hook, Getenv: sharedEnv(t)})
		if err != nil || c == nil || sel.From != "shared config" || sel.Path != "" || st.calls != 1 {
			t.Fatalf("%+v %v %v calls=%d", sel, c, err, st.calls)
		}
	})
	t.Run("FUGARO_PROJECT with --gcp-project", func(t *testing.T) {
		st := &sharedStub{}
		sel, c, err := Select(SelectInput{EnvProject: "aurora", GCPProject: "aurora-gcp-1", Shared: st.hook, Getenv: sharedEnv(t)})
		if err != nil || c == nil || sel.From != "shared config" || st.calls != 1 {
			t.Fatalf("%+v %v %v calls=%d", sel, c, err, st.calls)
		}
	})
	t.Run("--project without any gcp project keeps the old refusal", func(t *testing.T) {
		st := &sharedStub{}
		_, _, err := Select(SelectInput{Project: "aurora", Shared: st.hook, Getenv: sharedEnv(t)})
		if err == nil || !strings.Contains(err.Error(), "has no project config") || st.calls != 0 {
			t.Fatalf("err = %v calls=%d", err, st.calls)
		}
	})
	t.Run("a fetch failure is the refusal", func(t *testing.T) {
		st := &sharedStub{err: errors.New("no access to gs://x")}
		_, _, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, GCPProject: "aurora-gcp-1", Shared: st.hook, Getenv: sharedEnv(t)})
		if err == nil || !strings.Contains(err.Error(), "no access to gs://x") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a local config wins and the hook is never called", func(t *testing.T) {
		st := &sharedStub{}
		sel, c, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, GCPProject: "aurora-gcp-1", Shared: st.hook, Getenv: sharedEnv(t, "aurora")})
		if err != nil || c == nil || sel.From != "checkout" || sel.Path == "" || st.calls != 0 {
			t.Fatalf("%+v %v %v calls=%d", sel, c, err, st.calls)
		}
	})
	t.Run("FUGARO_CONFIG of the project wins over the hook", func(t *testing.T) {
		st := &sharedStub{}
		env := sharedEnv(t)
		f := filepath.Join(t.TempDir(), "x.yaml")
		writeFile(t, f, projectYAML("aurora", "aurora-gcp-1"))
		sel, c, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, GCPProject: "aurora-gcp-1", EnvConfig: f, Shared: st.hook, Getenv: env})
		if err != nil || c == nil || sel.Path != f || st.calls != 0 {
			t.Fatalf("%+v %v %v calls=%d", sel, c, err, st.calls)
		}
	})
	t.Run("no hook is today's behavior", func(t *testing.T) {
		_, _, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, GCPProject: "aurora-gcp-1", Getenv: sharedEnv(t)})
		if err == nil || !strings.Contains(err.Error(), "fugaro setup --config-only --gcp-project <id>") || strings.Contains(err.Error(), "add `gcp_project:") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("creating never fetches", func(t *testing.T) {
		st := &sharedStub{}
		sel, c, err := Select(SelectInput{Checkout: &Checkout{Project: "aurora", GCPProject: "aurora-gcp-1"}, GCPProject: "aurora-gcp-1", Creating: true, Shared: st.hook, Getenv: sharedEnv(t)})
		if err != nil || c != nil || st.calls != 0 || sel.From != "checkout" {
			t.Fatalf("%+v %v %v calls=%d", sel, c, err, st.calls)
		}
	})
}

func TestSharedDiff(t *testing.T) {
	local := &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5", MaxParallel: 5, User: "me@example.com",
		Repos: map[string]Repo{"a/b": {Provider: "github", BaseBranch: "main"}}}
	same := local.Shared()
	if d := SharedDiff(same, local); len(d) != 0 {
		t.Fatalf("same = %v", d)
	}
	other := local.Shared()
	other.MaxParallel = 9
	other.Region = "europe-west1"
	if d := SharedDiff(other, local); strings.Join(d, ",") != "max_parallel,region" {
		t.Fatalf("diff = %v", d)
	}
}

// The published repos, base_images and prices are a union across machines,
// while a local config holds only its own: an entry only the published
// object has is not a difference; one present in both that differs is, and
// so is a local entry the published object lacks.
func TestSharedDiffIgnoresPublishedOnlyEntries(t *testing.T) {
	local := &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5",
		Repos:      map[string]Repo{"a/b": {Provider: "github", BaseBranch: "main"}},
		BaseImages: map[string]string{"web": "x@sha256:1"}}
	pub := local.Shared()
	pub.Repos, pub.BaseImages = maps.Clone(pub.Repos), maps.Clone(pub.BaseImages) // Shared() aliases the maps
	pub.Repos["other/svc"] = Repo{Provider: "github"}
	pub.BaseImages["py"] = "y@sha256:2"
	if d := SharedDiff(pub, local); len(d) != 0 {
		t.Fatalf("published-only entries counted: %v", d)
	}
	pub.Repos["a/b"] = Repo{Provider: "bitbucket", BaseBranch: "dev"}
	if d := SharedDiff(pub, local); strings.Join(d, ",") != "repos" {
		t.Fatalf("a changed entry = %v", d)
	}
	local.BaseImages["extra"] = "z@sha256:3"
	if d := SharedDiff(pub, local); strings.Join(d, ",") != "base_images,repos" {
		t.Fatalf("a local-only entry = %v", d)
	}
}

// TestSharedDiffIgnoresARecordItWouldPublishBack: the credentials service's
// record is carried by MergeShared (mergeRepoRecords), so a published record
// over a local entry that has none is no difference either — publishing again
// writes it back unchanged. Without this every machine is told its config
// differs on `repos` for every repository a teammate applied, with a fix
// ("fugaro update publishes your local config's installation-wide fields") that
// changes nothing, which is the nag the mailbox rule below exists to avoid.
//
// A record the local entry DOES carry is compared whole, because publishing it
// is a real change: that is the switch-off travelling.
func TestSharedDiffIgnoresARecordItWouldPublishBack(t *testing.T) {
	local := &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5",
		Repos: map[string]Repo{"a/b": {Provider: "github"}}}
	pub := local.Shared()
	pub.Repos = maps.Clone(pub.Repos) // Shared() aliases the map
	entry := pub.Repos["a/b"]
	entry.CredentialsServiceReady = RecordSwitch(true)
	pub.Repos["a/b"] = entry
	if d := SharedDiff(pub, local); len(d) != 0 {
		t.Fatalf("a record this machine never wrote counted as a difference: %v", d)
	}
	// The other direction: this machine's own record against a published file
	// that has none (or the other value) is a difference publishing would make.
	off := &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5",
		Repos: map[string]Repo{"a/b": {Provider: "github", CredentialsServiceReady: RecordSwitch(false)}}}
	if d := SharedDiff(pub, off); strings.Join(d, ",") != "repos" {
		t.Fatalf("a local record the published file does not carry = %v", d)
	}
	if !pub.Repos["a/b"].CredentialsServiceOn() {
		t.Error("SharedDiff cleared the published entry's record")
	}
}

// TestSharedDiffIgnoresAnotherMachinesPairing: mailbox.keychain_item is a union
// too, one level down (MergeShared unions its entries), so the pairing the
// machine on the next desk recorded is no difference — while a local entry the
// published object lacks is one. Without this the published file, which is a
// union by construction, is reported as a difference on every machine and
// publishing again cannot clear it: `fugaro doctor` would nag about a file
// that is right.
func TestSharedDiffIgnoresAnotherMachinesPairing(t *testing.T) {
	local := &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5",
		Mailbox: &Mailbox{KeychainItem: map[string]string{pairUIDA: "aurora-BBBBBBBBBBBBBBBBBBBBBB"}}}
	pub := local.Shared()
	pub.Mailbox = &Mailbox{KeychainItem: maps.Clone(pub.Mailbox.KeychainItem)} // Shared() aliases the map
	pub.Mailbox.KeychainItem[pairUIDB] = "aurora-CCCCCCCCCCCCCCCCCCCCCC"
	if d := SharedDiff(pub, local); len(d) != 0 {
		t.Fatalf("another machine's pairing counted as a difference: %v", d)
	}
	pub.Mailbox.KeychainItem[pairUIDA] = "aurora-DDDDDDDDDDDDDDDDDDDDDD"
	if d := SharedDiff(pub, local); strings.Join(d, ",") != "mailbox" {
		t.Fatalf("a changed entry = %v", d)
	}
	delete(pub.Mailbox.KeychainItem, pairUIDA)
	if d := SharedDiff(pub, local); strings.Join(d, ",") != "mailbox" {
		t.Fatalf("an entry the published object lacks = %v", d)
	}
	// A local config that has paired nothing is not a difference against a
	// published file that has: that is the paragraph above, from the other side.
	if d := SharedDiff(pub, &Config{Version: 1, Name: "aurora", GCPProject: "g1", Region: "us-east5"}); len(d) != 0 {
		t.Fatalf("a machine with no mailbox block = %v", d)
	}
}
