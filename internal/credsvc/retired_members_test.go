package credsvc

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// retiredCascadePackages are the packages the sweep reads: the service, the
// selection it builds on, and the runner that waits on its answer.
var retiredCascadePackages = []string{
	"internal/creds",
	"internal/credsvc",
	"internal/runner",
}

// retiredCascadeMemberTokens are the identifiers a reader of the retired
// cascade members is spelled with: the policy's own fields
// (`projectpolicy.Credentials.Fallback`, `.WaitThreshold`), the two accessors
// that read them (`FallbackValue`, `WaitThresholdDuration`) and the constants
// they are compared against. Each names a member that no longer decides
// anything — `on_exhausted` is the decision (policy version 13) and the routing
// chain is what reaches the project's paid key — so a line carrying one of them
// in code is a reader that outlived its member.
var retiredCascadeMemberTokens = []string{
	"Credentials.Fallback", "FallbackValue", "FallbackAuto", "FallbackOAuthOnly",
	"WaitThreshold", "WaitThresholdDuration", "DefaultWaitThreshold",
}

// bareFallback is the member `Fallback` itself, forbidden in the two packages
// that hold no other `Fallback` of their own. It is matched on a word boundary
// rather than as a substring, because several live names merely contain it and
// none of them is this member: `ErrFallbackForbidden` is the refusal a call
// offering only the paid key still gets, and the chain's own `HeaderFallback`,
// `FallbackYes`, `FallbackNo` and `logRepoFileFallback` say which source served
// a call. A boundary match takes `Fallback` where it stands alone — `Fallback:`,
// `c.Fallback`, `pol.Credentials.Fallback` — and leaves those alone.
//
// internal/runner is not one of them, and the bare word cannot be: a run record
// and the chain's own entries carry a `Fallback` flag
// (`budget.AgentEntry.Fallback`, `chainFallback`) that the runner legitimately
// reads and writes. There the member is named by `Credentials.Fallback`, which
// is what a read of the policy's field is spelled with.
var bareFallback = regexp.MustCompile(`(^|[^A-Za-z0-9_])Fallback([^A-Za-z0-9_]|$)`)

// bareFallbackPackages are the two packages the bare `Fallback` is forbidden
// in.
var bareFallbackPackages = map[string]bool{
	"internal/creds":   true,
	"internal/credsvc": true,
}

// retiredMemberExemptions are the lines that carry a token and are not a reader
// of it. An entry is a line's own text rather than a whole file, so a reader
// added beside one is still caught, and the anchor is asserted present below so
// a list entry cannot rot into a permission for a line that is gone.
var retiredMemberExemptions = []struct {
	file, anchor, why string
}{
	{
		file:   "internal/credsvc/chain_wire.go",
		anchor: `HeaderFallback = "X-Fugaro-Fallback"`,
		why:    "the chain's own header value: `Fallback` in it is part of the wire name, not the policy's member",
	},
	{
		file:   "internal/credsvc/chain_wire_test.go",
		anchor: `HeaderFallback, "X-Fugaro-Fallback"`,
		why:    "the same header value, pinned by its own test",
	},
}

// TestNoRetiredCascadeMembersAreRead is the guard on T3a: the credentials
// service and the runner no longer read `credentials.fallback` or
// `credentials.wait_threshold`. Both keys are retired — the migration inside
// `fugaro update` empties them and folds `fallback: auto` into `model_routing`,
// `on_exhausted` is what decides a call whose credentials are exhausted, and
// the project's paid key is reached through the routing chain alone (R4) — so
// the readers went with them. The sweep exists because the fields and their
// accessors stay on `projectpolicy.Credentials` for the migration that reads an
// older node (`internal/cli/update_routing_migrate.go` and
// `internal/routing/migrate.go`), which is what makes a new reader compile:
// only this walk refuses it.
//
// Comments are cut before the match, so the prose that names the retired
// members to say they are retired — in state.go, select.go, cascade.go and
// errors.go — is not a match, and what is checked is this tree's code.
func TestNoRetiredCascadeMembersAreRead(t *testing.T) {
	const root = "../.."
	inScope := map[string]bool{}
	for _, p := range retiredCascadePackages {
		inScope[p] = true
	}
	seen := map[string]bool{}
	exempt := func(file, line string) bool {
		ok := false
		for _, e := range retiredMemberExemptions {
			if e.file == file && strings.Contains(line, e.anchor) {
				seen[e.file+" "+e.anchor] = true
				ok = true
			}
		}
		return ok
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor", "dist", "build":
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		rel := strings.TrimPrefix(filepath.ToSlash(path), root+"/")
		if rel == "internal/credsvc/retired_members_test.go" {
			// This file is where the tokens themselves are written down.
			return nil
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		if !inScope[dir] {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		toks := retiredCascadeMemberTokens
		if bareFallbackPackages[dir] {
			toks = append([]string{"Fallback"}, toks...)
		}
		for i, line := range strings.Split(string(data), "\n") {
			code := line
			if j := strings.Index(code, "//"); j >= 0 {
				code = code[:j]
			}
			hit := ""
			for _, tok := range toks {
				if !strings.Contains(code, tok) {
					continue
				}
				if tok == "Fallback" && !bareFallback.MatchString(code) {
					continue
				}
				hit = tok
				break
			}
			if hit == "" || exempt(rel, line) {
				continue
			}
			t.Errorf("%s:%d reads the retired cascade member %s: %s\n"+
				"`credentials.fallback` and `credentials.wait_threshold` decide nothing any more: "+
				"`on_exhausted` is the decision, and the project's paid key is reached through the routing chain (R4). "+
				"The migration reads an older node and lives in internal/cli/update_routing_migrate.go and internal/routing/migrate.go.",
				rel, i+1, hit, strings.TrimSpace(line))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range retiredMemberExemptions {
		if !seen[e.file+" "+e.anchor] {
			t.Errorf("retiredMemberExemptions allows %s to carry %q, and it does not (%s): "+
				"a permission for a line that is gone hides the next reader added to that file", e.file, e.anchor, e.why)
		}
	}
}
