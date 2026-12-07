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
	cfg, _, ps := Resolve(file, nil)
	if len(ps) > 0 {
		t.Fatalf("the fixture's file is refused: %v", ps)
	}
	if cfg.Agent.Auth == "oauth" {
		t.Fatalf("Resolve kept the retired auth, so this read is not the migration's only source")
	}
	if got := RetiredAuthOf(file); got != "oauth" {
		t.Errorf("RetiredAuthOf on the same file = %q, want the raw oauth", got)
	}
}
