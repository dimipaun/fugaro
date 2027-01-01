package cli

//fugaro:labels doctor

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

const doctorAccountsLines = "credentials_service: { url: https://fugaro-credentials-abc-uc.a.run.app }\n" +
	"claude_accounts:\n  alice: { allow_data_to: [acme/app] }\n  bob: { allow_data_to: [acme/app] }\n"

func TestDoctorAccountInBundleAbsentFails(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines+doctorRoutingRepo+doctorRoutingServes)
	bundleFixtureFor(t, r.sm, "aurora", []byte(config.ClaudeOAuthTokenPrefix+"alice: "+credsValue(t, "a")+"\n"+
		config.ClaudeOAuthToken+": "+credsValue(t, "d")+"\n"))
	// bob's token sits in its own container, so the fix copies from it.
	r.sm.Seed(gcp.ProjectSecretID("aurora", config.ClaudeOAuthTokenPrefix+"bob"),
		map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: "aurora"}, []byte(credsValue(t, "b")))

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorAccountInBundleID)
	if len(cs) != 1 || cs[0].OK || cs[0].Severity == "info" {
		t.Fatalf("account-in-bundle = %+v, want one failing check for bob:\n%s", cs, out)
	}
	c := cs[0]
	if !strings.Contains(c.Problem, "bob") || strings.Contains(c.Problem, "alice") {
		t.Errorf("problem does not name only bob: %q", c.Problem)
	}
	if !strings.Contains(c.Fix, "gcloud secrets versions access latest --secret "+gcp.ProjectSecretID("aurora", config.ClaudeOAuthTokenPrefix+"bob")) ||
		!strings.Contains(c.Fix, "| "+selfCommand()+" creds set "+config.ClaudeOAuthTokenPrefix+"bob") {
		t.Errorf("fix lacks the creds set line: %q", c.Fix)
	}
	if !checksFail(cs, false) {
		t.Error("an account absent from the bundle does not fail doctor")
	}
}

func TestDoctorAccountInBundleAbsentWarnsWhenNoRepoIsServed(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	bundleFixtureFor(t, r.sm, "aurora", []byte(config.ClaudeOAuthToken+": "+credsValue(t, "d")+"\n"))

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorAccountInBundleID)
	if len(cs) != 2 || cs[0].OK || cs[0].Severity != "warning" || cs[1].Severity != "warning" {
		t.Fatalf("account-in-bundle = %+v, want two warnings:\n%s", cs, out)
	}
	if !strings.Contains(cs[0].Problem, "its token is not in the credentials bundle") || cs[0].Fix == "" {
		t.Errorf("warning lost the problem or the fix: %+v", cs[0])
	}
	if checksFail(cs, false) {
		t.Error("a warning fails plain doctor")
	}
	if !checksFail(cs, true) {
		t.Error("a warning does not fail --strict")
	}
}

// With no named account declared, runs need the default token.
func TestDoctorAccountInBundleNamesAMissingDefault(t *testing.T) {
	r := doctorRoutingRig(t, strings.SplitAfter(doctorAccountsLines, "\n")[0])
	bundleFixtureFor(t, r.sm, "aurora", []byte("bitbucket-token: "+credsValue(t, "k")+"\n"))

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorAccountInBundleID)
	if len(cs) != 1 || cs[0].OK || !strings.Contains(cs[0].Fix, "creds set "+config.ClaudeOAuthToken) {
		t.Fatalf("account-in-bundle = %+v, want one finding for the default token:\n%s", cs, out)
	}
}

func TestDoctorAccountInBundlePresentPasses(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	bundleFixtureFor(t, r.sm, "aurora", []byte(config.ClaudeOAuthTokenPrefix+"alice: "+credsValue(t, "a")+"\n"+
		config.ClaudeOAuthTokenPrefix+"bob: "+credsValue(t, "b")+"\n"+config.ClaudeOAuthToken+": "+credsValue(t, "d")+"\n"))

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorAccountInBundleID)
	if len(cs) != 1 || !cs[0].OK {
		t.Fatalf("account-in-bundle = %+v, want one passing check:\n%s", cs, out)
	}
}

// A missing default token is no finding once named accounts are declared: update
// asks for none either.
func TestDoctorAccountInBundleWithoutTheDefaultToken(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	bundleFixtureFor(t, r.sm, "aurora", []byte(config.ClaudeOAuthTokenPrefix+"alice: "+credsValue(t, "a")+"\n"+
		config.ClaudeOAuthTokenPrefix+"bob: "+credsValue(t, "b")+"\n"))

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorAccountInBundleID); len(cs) != 1 || !cs[0].OK {
		t.Fatalf("account-in-bundle = %+v, want one passing check:\n%s", cs, out)
	}
}

func TestDoctorAccountInBundleUnread(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	id := bundleFixtureFor(t, r.sm, "aurora", nil)
	t.Setenv("CLAUDECODE", "1")

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorAccountInBundleID)
	if len(cs) != 1 || cs[0].OK || cs[0].Severity != "info" {
		t.Fatalf("account-in-bundle = %+v, want one unknown (info) check:\n%s", cs, out)
	}
	if !strings.Contains(cs[0].Fix, selfCommand()+" doctor") {
		t.Errorf("unknown check does not name the person's own doctor: %q", cs[0].Fix)
	}
	if checksFail(cs, true) {
		t.Error("an unread bundle fails doctor; unknown is not absent")
	}
	// Other checks list the bundle's versions; only a value read is the leak.
	if slices.Contains(r.sm.Accessed(), id) {
		t.Error("the bundle's value was read in a coding agent's session")
	}
}

// No route reaches the unsuffixed account, so its token is not asked for (#7363).
func TestDoctorAccountInBundleAsksForNoDefaultUnderARoutingTable(t *testing.T) {
	r := doctorRoutingRig(t, "credentials_service: { url: https://fugaro-credentials-abc-uc.a.run.app }\n"+doctorRoutingRepo+
		"model_routing:\n  - {match: \"claude-*\", chain: [{kind: launcher-pool}]}\n")
	bundleFixtureFor(t, r.sm, "aurora", []byte(config.AnthropicSecret+": "+credsValue(t, "k")+"\n"))

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorAccountInBundleID); len(cs) != 0 {
		t.Fatalf("account-in-bundle = %+v, want no check:\n%s", cs, out)
	}
}
