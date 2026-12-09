package config

import "testing"

// TestRetiredAuthOfReadsTheRawKey: RetiredAuthOf answers the retired
// `agent.auth` a document writes, from the bytes alone — the value Resolve no
// longer carries, because it drops the key (F25, D3761). The last case is the
// point of the function: a resolved config answers the default, so the migration
// has to read the file.
func TestRetiredAuthOfReadsTheRawKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want string
	}{
		{"oauth", "version: 1\nagent: { auth: oauth }\n", "oauth"},
		{"api-key", "version: 1\nagent: { auth: api-key }\n", "api-key"},
		{"cascade", "version: 1\nagent: { auth: cascade }\n", "cascade"},
		{"vertex", "version: 1\nagent: { auth: vertex }\n", "vertex"},
		{"no agent block", "version: 1\ngit: { provider: github }\n", ""},
		{"an agent block with no auth", "version: 1\nagent: { model: claude-haiku-4-5 }\n", ""},
		{"unreadable bytes", "agent: [", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RetiredAuthOf([]byte(tc.data)); got != tc.want {
				t.Errorf("RetiredAuthOf(%q) = %q, want %q", tc.data, got, tc.want)
			}
		})
	}

	// The key is exactly what a resolved config does not carry: Resolve drops it,
	// so the raw read is the migration's only source of the old value.
	file := []byte("version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"agent: { auth: oauth }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	_, _, ps := Resolve(file, nil)
	if len(ps) > 0 {
		t.Fatalf("the fixture's file is refused: %v", ps)
	}
	if got := RetiredAuthOf(file); got != "oauth" {
		t.Errorf("RetiredAuthOf on the same file = %q, want the raw oauth", got)
	}
}

// TestRetiredAuthIsDroppedOnEveryRef: the field is gone (RA20), so a document
// that still writes the retired `agent.auth` is dropped before every strict
// decode rather than refused as an unknown key (F12). A branch file that writes
// it is dropped and named on every reader — resolve, AgentOf, RepoOf,
// SecurityOf — and a default-branch file is refused with the fix; the key is
// still one row of the retired-key table (D3761).
func TestRetiredAuthIsDroppedOnEveryRef(t *testing.T) {
	file := []byte("version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"agent: { auth: api-key }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")

	// A non-default ref drops the key and names it.
	if _, res, ps := Resolve(file, nil); len(ps) > 0 {
		t.Fatalf("Resolve refused a file that writes the retired key: %v", ps)
	} else if !namedInNotes(res.Retired, "agent.auth") {
		t.Errorf("Resolve dropped the key without naming it: %+v", res.Retired)
	}
	// The migration's own reader drops it too, or the files it migrates are the
	// ones it cannot read.
	if _, _, ps := ResolveKeepingRetired(file, nil); len(ps) > 0 {
		t.Fatalf("ResolveKeepingRetired refused a file that writes the retired key: %v", ps)
	}
	// The default branch still refuses it, with the fix.
	if _, _, ps := ResolveDefaultBranch(file, nil); !RefusesRetiredKeys(ps) {
		t.Fatalf("ResolveDefaultBranch did not refuse the retired key: %v", ps)
	}
	// Every reader that strict-decodes a file's own bytes reads it.
	if _, ok := AgentOf(file); !ok {
		t.Errorf("AgentOf refused a file that writes the retired key")
	}
	if _, ok := RepoOf(file); !ok {
		t.Errorf("RepoOf refused a file that writes the retired key")
	}
	if _, ok := SecurityOf(file); !ok {
		t.Errorf("SecurityOf refused a file that writes the retired key")
	}
	// PolicyOf is the last strict decode of a file's own bytes, and the runner
	// reads the default branch's file there (runner.policyCeiling): its agent:
	// block is strict, so the key goes before that decode too, or a repository
	// the migration has not reached fails its own bootstrap.
	if _, err := PolicyOf(file); err != nil {
		t.Errorf("PolicyOf refused a file that writes the retired key: %v", err)
	}
	// A misspelt key beside it is still an unknown field: the drop takes the
	// retired key and nothing else.
	if _, err := PolicyOf([]byte("version: 1\nagent: { auth: api-key, max_run_tokenz: 5 }\n")); err == nil {
		t.Errorf("PolicyOf accepted a misspelt agent key beside the retired one")
	}
	// What the drop removes is the scalar the key always held: a list at it is
	// no value any release read, and it is refused as the unknown field the key
	// now is — which is what stops a write of one from landing and reporting
	// success (`settings set agent.auth --add`, D3766's row).
	listFile := []byte("version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"agent: { auth: [api-key] }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	if _, _, ps := Resolve(listFile, nil); len(ps) == 0 {
		t.Errorf("Resolve dropped a list written at the retired key")
	}
	if _, err := PolicyOf(listFile); err == nil {
		t.Errorf("PolicyOf dropped a list written at the retired key")
	}
	// A duplicate key beside the retired one is still refused: the drop takes the
	// one pair and leaves the rest of the document as written, so the duplicate
	// the strict decode refuses without the key is refused with it too. A tree
	// (map[string]any) would keep the last and hide it — on exactly the refs a
	// hostile branch controls, since the default branch refuses the key anyway.
	dupFile := []byte("version: 1\nproject: aurora\nproject: other\ngit: { provider: github }\n" +
		"agent: { auth: vertex }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	if _, _, ps := Resolve(dupFile, nil); len(ps) == 0 {
		t.Errorf("Resolve accepted a duplicate key beside the retired agent.auth")
	}
	if _, ok := AgentOf(dupFile); ok {
		t.Errorf("AgentOf accepted a duplicate key beside the retired agent.auth")
	}
	// A key YAML reads as other than a string is still refused on the bytes as
	// written: the drop judges the file's own key problems before it takes the
	// pair, so a reader with no tree of its own — RepoOf — refuses a key a
	// map[string]any decode would silently take.
	badKeyFile := []byte("version: 1\nproject: aurora\nworkflows:\n  1: { commands: { build: sh build.sh, test: sh test.sh } }\n" +
		"agent: { auth: vertex }\n")
	if _, ok := RepoOf(badKeyFile); ok {
		t.Errorf("RepoOf accepted a non-string key beside the retired agent.auth")
	}
	// The key is still retired: the table names it.
	if _, ok := scopeRow("agent.auth"); !ok {
		t.Errorf("agent.auth left the retired-key table (D3761)")
	}
}
