package cli

import (
	"strings"
	"testing"
)

// oauthCheckoutYAML is a checkout whose runs hold a Claude OAuth credential,
// so the token the plan mounts is the one the account axis names.
const oauthCheckoutYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\n" +
	"agent: { auth: oauth }\n" +
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// assertNoDefaultTokenDemand is the covered case's whole assertion: nothing in
// what the run prints or carries into the result (--json reads the same list)
// asks for the unsuffixed default account's token, or for a repository copy of
// the named account's.
func assertNoDefaultTokenDemand(t *testing.T, out string, missing []string) {
	t.Helper()
	for _, m := range append(append([]string{}, missing...), strings.Split(out, "\n")...) {
		if defaultTokenStep(m) {
			t.Errorf("the run still asks for the default account's token: %q", m)
		}
		if strings.Contains(m, "accounts add belong") {
			t.Errorf("the run asks for a copy of the account the project already serves: %q", m)
		}
	}
}

// defaultTokenStep is whether one line asks for the unsuffixed default
// account's token: the mint, or a store whose name is exactly
// claude-oauth-token — never claude-oauth-token-<name>, which is a named
// account's own secret and a different step.
func defaultTokenStep(s string) bool {
	if strings.Contains(s, "setup-token") {
		return true
	}
	if strings.Contains(s, "secrets set claude-oauth-token ") {
		return true
	}
	return strings.HasSuffix(strings.TrimSpace(s), "secrets set claude-oauth-token")
}
