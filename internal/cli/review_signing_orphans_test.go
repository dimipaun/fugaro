package cli

//fugaro:labels doctor,update,accounts

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// reviewSigningOrphanBundle holds alice's, bob's and the default token, and
// the review-signing keys given.
func reviewSigningOrphanBundle(t *testing.T, keys ...string) ([]byte, []string) {
	t.Helper()
	doc := config.ClaudeOAuthTokenPrefix + "alice: " + credsValue(t, "a") + "\n" +
		config.ClaudeOAuthTokenPrefix + "bob: " + credsValue(t, "b") + "\n" +
		config.ClaudeOAuthToken + ": " + credsValue(t, "d") + "\n"
	var values []string
	for i, k := range keys {
		v := reviewSigningKeyValue(t, k+string(rune('0'+i)))
		values = append(values, v)
		doc += k + ": " + v + "\n"
	}
	return []byte(doc), values
}

// reviewSigningBudgetRig is doctor's rig with a budget database, so the
// published policy is read; publish it with b.DB.Set.
func reviewSigningBudgetRig(t *testing.T) (*doctorRig, *testutil.Budget) {
	t.Helper()
	b := testutil.NewBudget(t)
	b.DB.Set("fugaro/project", "aurora")
	b.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	b.DB.SetRules(gen)
	return doctorRoutingRig(t, doctorAccountsLines+
		"budget: { mode: enforce, per_run_usd: 5, firebase_project: proj-1234, firebase_api_key: "+
		testutil.BudgetAPIKey+", rtdb_url: "+b.URL()+", token_signer: "+testutil.BudgetSigner+" }\n"), b
}

func TestReviewSigningOrphansAreNamed(t *testing.T) {
	r, _ := reviewSigningBudgetRig(t)
	doc, values := reviewSigningOrphanBundle(t,
		config.ReviewSigningKeySecret("bob"),
		config.ReviewSigningKeySecret("carol"), config.ReviewSigningKeyPreviousSecret("carol"))
	bundleFixtureFor(t, r.sm, "aurora", doc)

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorReviewSigningOrphanID)
	if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
		t.Fatalf("review-signing-orphan = %+v, want one warning for carol:\n%s", cs, out)
	}
	if !strings.Contains(cs[0].Problem, "carol") || strings.Contains(cs[0].Problem, "bob") {
		t.Errorf("problem does not name only carol: %q", cs[0].Problem)
	}
	if want := selfCommand() + " accounts rm carol"; cs[0].Fix != want {
		t.Errorf("fix = %q, want %q", cs[0].Fix, want)
	}
	for _, v := range values {
		if strings.Contains(out, v) {
			t.Errorf("doctor printed a review-signing key's value:\n%s", out)
		}
	}
	if line := strings.ReplaceAll(reviewSigningOrphanMessage(strings.Repeat("c", config.MaxClaudeAccountNameLen)), selfCommand(), "fugaro"); len(line) > 140 {
		t.Errorf("the update's line is %d characters: %s", len(line), line)
	}
}

func TestNoOrphanNoLine(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	doc, _ := reviewSigningOrphanBundle(t, config.ReviewSigningKeySecret("bob"), config.ReviewSigningKeySecret(config.DefaultClaudeAccount))
	bundleFixtureFor(t, r.sm, "aurora", doc)

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorReviewSigningOrphanID); len(cs) != 0 {
		t.Errorf("review-signing-orphan = %+v, want none: every key has its token\n%s", cs, out)
	}
	if got := reviewSigningOrphans(nil, "", map[string]bool{"bob": true}, nil); len(got) != 0 {
		t.Errorf("no key named orphans %v", got)
	}
}

func TestUpdateNamesOrphanReviewSigningKeys(t *testing.T) {
	keys := []string{
		config.ReviewSigningKeySecret("bob"),
		config.ReviewSigningKeySecret("carol"), config.ReviewSigningKeyPreviousSecret("carol"),
	}
	run := func(read bool) []string {
		r := &initRun{w: &bytes.Buffer{}, o: &initOptions{door: updateDoor.name},
			credsRead: read, credsRecord: read, credsNames: map[string]bool{"bob": true}, credsReviewSigning: keys}
		(&initEngine{r: r}).nameReviewSigningOrphans()
		return r.res.Warnings
	}
	got := run(true)
	if !slices.Equal(got, []string{reviewSigningOrphanMessage("carol")}) {
		t.Errorf("warnings = %q, want one line for carol", got)
	}
	if !strings.Contains(got[0], "accounts rm carol") {
		t.Errorf("the line does not name the command: %q", got[0])
	}
	if got := run(false); len(got) != 0 {
		t.Errorf("a run that read no bundle warned %q", got)
	}
}

// The default key is live without a default token: never an orphan.
func TestNoOrphanNoLineForTheDefaultKey(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	doc := config.ClaudeOAuthTokenPrefix + "team-b: " + credsValue(t, "b") + "\n" +
		config.ReviewSigningKeySecret(config.DefaultClaudeAccount) + ": " + reviewSigningKeyValue(t, "d") + "\n"
	bundleFixtureFor(t, r.sm, "aurora", []byte(doc))

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorReviewSigningOrphanID); len(cs) != 0 {
		t.Errorf("review-signing-orphan = %+v, want none: the default key signs every review\n%s", cs, out)
	}
	if got := reviewSigningOrphans(nil, "", map[string]bool{}, []string{config.ReviewSigningKeyPreviousSecret(config.DefaultClaudeAccount)}); len(got) != 0 {
		t.Errorf("the default's previous key named orphans %v", got)
	}
}

// A declared account whose token is missing is account-in-bundle's to name
// (creds set): accounts rm would remove the declaration too.
func TestNoOrphanLineForADeclaredAccount(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	doc := config.ClaudeOAuthTokenPrefix + "alice: " + credsValue(t, "a") + "\n" +
		config.ReviewSigningKeySecret("bob") + ": " + reviewSigningKeyValue(t, "b") + "\n"
	bundleFixtureFor(t, r.sm, "aurora", []byte(doc))

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorReviewSigningOrphanID); len(cs) != 0 {
		t.Errorf("review-signing-orphan = %+v, want none: bob is declared\n%s", cs, out)
	}
	if cs := checksByID(o, doctorAccountInBundleID); !slices.ContainsFunc(cs, func(c doctorCheck) bool { return strings.Contains(c.Problem, "bob") }) {
		t.Errorf("account-in-bundle does not name bob: %+v", cs)
	}

	keys := []string{config.ReviewSigningKeySecret("bob"), config.ReviewSigningKeySecret("carol")}
	for _, tc := range []struct {
		name      string
		lc        *localcfg.Config
		published string
	}{
		{"declared", &localcfg.Config{ClaudeAccounts: map[string]config.ClaudeAccount{"carol": {}}}, ""},
		{"local default", &localcfg.Config{DefaultClaudeAccount: "carol"}, ""},
		{"published default", nil, "carol"},
	} {
		rr := &initRun{w: &bytes.Buffer{}, o: &initOptions{door: updateDoor.name}, credsRead: true, credsRecord: true,
			credsNames: map[string]bool{"bob": true}, credsReviewSigning: keys}
		if tc.published != "" {
			rr.o.publishedPolicy = &projectpolicy.Policy{DefaultClaudeAccount: tc.published}
		}
		(&initEngine{r: rr, lc: tc.lc}).nameReviewSigningOrphans()
		if len(rr.res.Warnings) != 0 {
			t.Errorf("%s: update warned %q, want nothing", tc.name, rr.res.Warnings)
		}
	}
}

// A stale machine: the published default is carol, so her key is live.
func TestNoOrphanLineForThePublishedDefault(t *testing.T) {
	r, b := reviewSigningBudgetRig(t)
	node := addPolicyNode()
	node["default_claude_account"] = "carol"
	b.DB.Set(projectpolicy.PathShared(), node)
	doc, _ := reviewSigningOrphanBundle(t, config.ReviewSigningKeySecret("carol"))
	bundleFixtureFor(t, r.sm, "aurora", doc)

	o, out := doctorRoutingOutput(t)
	if cs := checksByID(o, doctorReviewSigningOrphanID); len(cs) != 0 {
		t.Errorf("review-signing-orphan = %+v, want none: the published default is carol\n%s", cs, out)
	}
}

// With the published policy unread, doctor names the keys but offers no rm.
func TestReviewSigningOrphanUnreadPolicyNoRmFix(t *testing.T) {
	r := doctorRoutingRig(t, doctorAccountsLines)
	doc, _ := reviewSigningOrphanBundle(t, config.ReviewSigningKeySecret("carol"))
	bundleFixtureFor(t, r.sm, "aurora", doc)

	o, out := doctorRoutingOutput(t)
	cs := checksByID(o, doctorReviewSigningOrphanID)
	if len(cs) != 1 || strings.Contains(cs[0].Fix, "accounts rm") || !strings.Contains(cs[0].Fix, "not read") {
		t.Errorf("review-signing-orphan = %+v, want one check with no rm fix\n%s", cs, out)
	}
}
