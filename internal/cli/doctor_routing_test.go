package cli

//fugaro:labels doctor

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// doctorRoutingRepo is the project's own repository, in the local config's
// spelling: the table's admit lists name a repository that way, and the bundle
// entry a source is served by is derived from the provider recorded beside it
// (task.Slug).
const doctorRoutingRepo = "repos:\n  acme/app: { provider: github, github_app_id: \"12345\", workflows: [app] }\n"

// doctorRoutingServes is a table that governs this project's repositories: its
// one source admits acme/app, which is what puts the table in force for their
// runs at all (routingTableGoverns). Every other table here is read beside it,
// because a table that serves nobody is a project on the bridge and reports
// nothing.
const doctorRoutingServes = `model_routing:
  - match: claude-*
    chain:
      - kind: anthropic
        admit: [acme/app]
`

// doctorRoutingEmptyChain is the table RT3 refuses whatever model it answers:
// one entry names no source at all, beside the one that serves the project.
const doctorRoutingEmptyChain = doctorRoutingRepo + `model_routing:
  - match: claude-haiku-4-5
    chain: []
  - match: claude-*
    chain:
      - kind: anthropic
        admit: [acme/app]
`

// doctorRoutingLoneToken is a project whose one subscription token is in no
// pool: no entry of the table can be served by it, and its quota is spent by
// nothing (X2, reported in release 1).
const doctorRoutingLoneToken = doctorRoutingRepo + `credentials:
  - name: claude-work
    type: claude-oauth
` + doctorRoutingServes

// doctorRoutingCredentialed is this project with one pool, holding its one
// subscription token: the state a lone token is reported against.
const doctorRoutingCredentialed = doctorRoutingRepo + `credentials:
  - name: claude-work
    type: claude-oauth
pools:
  - name: team
    strategy: failover
    members: [claude-work]
`

// doctorRoutingSources is a table that goes out on the two credentials the
// bundle check reads: the project's Anthropic key and a provider's key, each
// admitted to this one repository.
const doctorRoutingSources = doctorRoutingRepo + `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["deepseek/*"]
model_routing:
  - match: claude-*
    chain:
      - kind: anthropic
        admit: [acme/app]
      - kind: provider
        provider: openrouter
        admit: [acme/app]
`

// doctorRoutingPausing is a table that can pause: it goes out on a pool, and a
// pool is the kind that runs out at a reset rather than at a balance.
const doctorRoutingPausing = doctorRoutingCredentialed + `model_routing:
  - match: claude-*
    chain:
      - kind: pool
        pool: team
`

// doctorRoutingRig is doctor's rig for a project's own routing table: the
// ordinary installation with this project's one repository and the blocks the
// sub-test is about.
func doctorRoutingRig(t *testing.T, lines string) *doctorRig {
	t.Helper()
	r := newDoctorRig(t)
	addLocalLines(t, r, lines)
	return r
}

// doctorRoutingOrchestratorRig is the same rig on an installation that records
// both halves a resident orchestrator needs — the credentials service and the
// Firebase budget backend — which is the state where the orchestrator's own
// block is something `fugaro update` can change rather than a fact about the
// installation.
func doctorRoutingOrchestratorRig(t *testing.T, lines string) *doctorRig {
	t.Helper()
	b := testutil.NewBudget(t)
	b.DB.Set("fugaro/project", "aurora")
	b.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	b.DB.SetRules(gen)
	return doctorRoutingRig(t, "credentials_service: { url: https://fugaro-credentials-abc-uc.a.run.app }\n"+
		"budget: { mode: enforce, per_run_usd: 5, firebase_project: proj-1234, firebase_api_key: "+
		testutil.BudgetAPIKey+", rtdb_url: "+b.URL()+", token_signer: "+testutil.BudgetSigner+" }\n"+lines)
}

// doctorRoutingOutput runs doctor over the rig's installation and answers the
// parsed document beside the bytes it read, so a failure can print the run.
func doctorRoutingOutput(t *testing.T, args ...string) (doctorOutput, string) {
	t.Helper()
	out, _, _ := execute(t, append([]string{"doctor", "--json", "--dir", t.TempDir()}, args...)...)
	var o doctorOutput
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("doctor --json is not JSON: %v\n%s", err, out)
	}
	return o, out
}

// doctorRoutingEntry is the bundle key one repository's credential is held
// under, read from the rule that names it rather than spelled here.
func doctorRoutingEntry(t *testing.T, slug, credential string) string {
	t.Helper()
	key, err := credsvc.RepoCredentialKey(slug, credential)
	if err != nil {
		t.Fatalf("credsvc.RepoCredentialKey(%s, %s): %v", slug, credential, err)
	}
	return key
}

// TestDoctorRouting is RT7's own reading of the project's routing table: one
// sub-test per report, plus the one report it no longer makes (the repository's
// auth setting).
func TestDoctorRouting(t *testing.T) {
	// The red step: a table with an entry that reaches nothing. It fails doctor
	// and not --strict alone, because a launch of this project is refused on it
	// (R22).
	t.Run("table_problem", func(t *testing.T) {
		doctorRoutingRig(t, doctorRoutingEmptyChain)
		o, out := doctorRoutingOutput(t)
		cs := checksByID(o, doctorRoutingTableID)
		if len(cs) != 1 {
			t.Fatalf("routing-table emitted %d check(s), want the entry that names no source:\n%s", len(cs), out)
		}
		c := cs[0]
		if c.OK || c.Severity != "" {
			t.Errorf("routing-table = %+v, want a failure and not a warning: a launch is refused on it", c)
		}
		if !strings.Contains(c.Problem, "names no source at all") {
			t.Errorf("the line does not say what is wrong with the entry: %q", c.Problem)
		}
		if !strings.Contains(c.Fix, "routing set") {
			t.Errorf("the fix does not name the command that writes the entry: %q", c.Fix)
		}
		if !checksFail(cs, false) {
			t.Error("an entry that reaches nothing does not fail doctor")
		}
	})

	// X2's report: a subscription token in no pool is a warning (D5126).
	t.Run("subscription_token_in_no_pool", func(t *testing.T) {
		doctorRoutingRig(t, doctorRoutingLoneToken)
		o, out := doctorRoutingOutput(t)
		cs := checksByID(o, doctorRoutingLoneSubscriptionID)
		if len(cs) != 1 {
			t.Fatalf("routing-lone-subscription emitted %d check(s), want one:\n%s", len(cs), out)
		}
		c := cs[0]
		if c.OK || c.Severity != "warning" {
			t.Errorf("routing-lone-subscription = %+v, want a warning (D5126)", c)
		}
		if !strings.Contains(c.Problem, "claude-work") || !strings.Contains(c.Problem, "in no pool") {
			t.Errorf("the line does not name the token and the state: %q", c.Problem)
		}
		if !strings.Contains(c.Fix, "accounts pool add --shared") {
			t.Errorf("the fix does not name the command that puts it in one: %q", c.Fix)
		}
		if checksFail(cs, false) {
			t.Error("a token in no pool fails doctor, and it is a warning")
		}
	})

	t.Run("route_to_an_empty_pool", func(t *testing.T) {
		doctorRoutingRig(t, doctorRoutingRepo+"crafts:\n  coder:\n    model: claude-sonnet-5-5\npools:\n  - name: team\nmodel_routing:\n  - match: claude-*\n    chain:\n      - {kind: pool, pool: team}\n")
		o, out := doctorRoutingOutput(t)
		cs := checksByID(o, doctorRoutingTableID)
		if len(cs) != 1 || cs[0].Severity != "warning" || !strings.Contains(cs[0].Problem, "is empty") || !strings.Contains(cs[0].Fix, "accounts pool add") {
			t.Fatalf("routing-table = %+v, want one warning naming the empty pool:\n%s", cs, out)
		}
	})

	// The bundle's half: whether this installation holds the secret each source
	// of the table is served by. The document is the service's every credential,
	// so it is read only where a person asks for it: every sub-test that wants
	// an answer passes the flag the read is behind.
	t.Run("source_missing_from_the_bundle", func(t *testing.T) {
		t.Run("without the flag the bundle is not read", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			id := bundleFixtureFor(t, r.sm, "aurora", []byte(config.BitbucketSecret+": "+credsValue(t, "token")+"\n"))

			o, out := doctorRoutingOutput(t)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || cs[0].Severity != "info" {
				t.Fatalf("routing-bundle-source = %+v, want one unread line:\n%s", cs, out)
			}
			// The unread marker's own class: the line is a read that did not
			// answer, so it is counted as the audit line it is rather than
			// dropped as a silent pass.
			if cs[0].Class != doctorClassAudit {
				t.Errorf("the unread line is filed as %q, and a read that did not answer is an audit line: %+v", cs[0].Class, cs[0])
			}
			if !strings.Contains(cs[0].Fix, checkBitbucketTokenFlag) {
				t.Errorf("the line does not name the flag that reads the bundle: %q", cs[0].Fix)
			}
			if checksFail(cs, true) {
				t.Errorf("a bundle nobody asked to read fails doctor under --strict: %+v", cs)
			}
			for _, got := range r.sm.Accessed() {
				if got == id {
					t.Error("the bundle's value was read without --check-bitbucket-token")
				}
			}
		})

		t.Run("the bundle holds neither", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			// A bundle that holds a credential of the project and neither of
			// the two the table goes out on: the state an owner cannot see from
			// either side alone.
			bundleFixtureFor(t, r.sm, "aurora", []byte(config.BitbucketSecret+": "+credsValue(t, "token")+"\n"))

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 2 {
				t.Fatalf("routing-bundle-source emitted %d check(s), want one per source of the chain:\n%s", len(cs), out)
			}
			problems, fixes := "", ""
			for _, c := range cs {
				if c.OK || c.Severity != "warning" {
					t.Errorf("routing-bundle-source = %+v, want a warning", c)
				}
				problems += c.Problem + "\n"
				fixes += c.Fix + "\n"
			}
			for _, want := range []string{"the project's Anthropic key", "the openrouter key", "acme/app"} {
				if !strings.Contains(problems, want) {
					t.Errorf("the lines do not name %s:\n%s", want, problems)
				}
			}
			for _, want := range []string{
				// An update copies a repository's OWN Anthropic key and no
				// other (copyRepositoryKeys), so the line has to name storing
				// one before it: with only the project's key stored, the copy
				// writes nothing and the warning would survive the update.
				"secrets set anthropic-api-key --repo acme/app",
				"then " + selfCommand() + " update copies it into the bundle",
				// The name `secrets set` takes is the provider's own secret's
				// name, never the provider entry's: the command resolves the key
				// through the former (config.ProviderBySecret), so a line naming
				// `openrouter` would hand the owner a refused command.
				"secrets set openrouter-api-key --repo acme/app",
			} {
				if !strings.Contains(fixes, want) {
					t.Errorf("the fixes do not carry %q:\n%s", want, fixes)
				}
			}
			if checksFail(cs, false) {
				t.Error("a source the bundle does not hold fails doctor, and a run falls through to the chain's next source")
			}
		})

		t.Run("the bundle holds both", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			slug := mustSlug("github", "acme/app")
			doc := config.BitbucketSecret + ": " + credsValue(t, "token") + "\n" +
				copyEntryDoc(doctorRoutingEntry(t, slug, config.AnthropicKeyAccount), credsValue(t, "own"), anthropicAPIURL, providerAuthXAPIKey, credsvc.ProviderKeySource{}) +
				copyEntryDoc(doctorRoutingEntry(t, slug, "openrouter"), credsValue(t, "provider"), "https://openrouter.ai/api", providerAuthBearer, credsvc.ProviderKeySource{})
			bundleFixtureFor(t, r.sm, "aurora", []byte(doc))

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || !cs[0].OK || cs[0].Severity != "info" {
				t.Fatalf("routing-bundle-source = %+v, want one measurement:\n%s", cs, out)
			}
			if !strings.Contains(cs[0].Problem, "holds every one of them") {
				t.Errorf("the measurement does not say the bundle holds them: %q", cs[0].Problem)
			}
		})

		// The read stands behind credsOwnerOnly, as every other reader of the
		// bundle does: a run's own process is answered that the bundle was not
		// read rather than answered, and the document is left unopened. A
		// coding agent's session never gets this far (`--check-bitbucket-token`
		// is refused at the flag, refuseBitbucketTokenReadInAgent), so the
		// process that meets the guard is a run's — and every other sub-test
		// here runs with no marker at all, so without this one the refusal
		// could be deleted from doctorRoutingBundleChecks and the whole suite
		// would still pass.
		t.Run("the refusal stands in front of the read", func(t *testing.T) {
			for _, marker := range []string{"FUGARO_RUN", "CLOUD_RUN_JOB"} {
				t.Run(marker, func(t *testing.T) {
					r := doctorRoutingRig(t, doctorRoutingSources)
					id := bundleFixtureFor(t, r.sm, "aurora", []byte(config.BitbucketSecret+": "+credsValue(t, "token")+"\n"))
					t.Setenv(marker, "aurora/run-1")

					o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
					cs := checksByID(o, doctorRoutingBundleID)
					if len(cs) != 1 || cs[0].Severity != "info" {
						t.Fatalf("routing-bundle-source = %+v, want one unread line with %s set:\n%s", cs, marker, out)
					}
					// An unread line is a read that answers nothing: not ok,
					// info so that it fails no run, and an audit line rather
					// than a measurement.
					if cs[0].OK || cs[0].Class != doctorClassAudit {
						t.Errorf("routing-bundle-source = %+v, want a not-ok audit line: whether the bundle holds the table's credentials is not answered with %s set", cs[0], marker)
					}
					for _, want := range []string{"was not read", "rerun doctor at your own terminal"} {
						if !strings.Contains(cs[0].Problem+cs[0].Fix, want) {
							t.Errorf("the line does not carry %q, so a reader cannot tell a bundle that was refused from one that was read:\n%s", want, out)
						}
					}
					if checksFail(cs, true) {
						t.Errorf("a bundle nobody was allowed to read fails doctor under --strict: %+v", cs)
					}
					for _, got := range r.sm.Accessed() {
						if got == id {
							t.Errorf("the bundle's document was opened with %s set: the refusal is asked before the store is opened, and the bundle holds every model credential the service issues", marker)
						}
					}
				})
			}
		})
	})

	// The bundle's own state, before any entry of it is asked about: the
	// container's absence, the container with nothing in it, and a version
	// Secret Manager will not serve. The fix is the command that runs in the
	// state its own line reports, and the three are not the same command: a
	// `creds set` is refused on a container that is not there (credsSet's own
	// answer names the apply that creates it) and on a version that is DISABLED
	// (credsDisabledRefusal), so a line naming it there hands the owner a
	// command the state it just read refuses.
	t.Run("bundle_state", func(t *testing.T) {
		t.Run("the container is not there", func(t *testing.T) {
			doctorRoutingRig(t, doctorRoutingSources)

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
				t.Fatalf("routing-bundle-source = %+v, want one warning:\n%s", cs, out)
			}
			if !strings.Contains(cs[0].Problem, "has no bundle container") {
				t.Errorf("the line does not name the state it read: %q", cs[0].Problem)
			}
			if update, set := strings.Index(cs[0].Fix, selfCommand()+" update"), strings.Index(cs[0].Fix, selfCommand()+" creds set"); update < 0 || set < 0 || update > set {
				t.Errorf("the fix = %q, want the apply that creates the container first: a `creds set` of this state is refused", cs[0].Fix)
			}
		})

		// A read the caller may not make is not the container's absence: a
		// non-admin's doctor meets this one, and the absent-container finding
		// its fix names (`fugaro update`, an apply) would be false for them --
		// and a warning, so --strict would refuse an installation whose only
		// fault is that this identity may not read the bundle.
		t.Run("the container's read is refused", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			bundleFixtureFor(t, r.sm, "aurora", []byte(config.BitbucketSecret+": "+credsValue(t, "token")+"\n"))
			r.sm.FailGetWith = http.StatusForbidden

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "info" || cs[0].Class != doctorClassAudit {
				t.Fatalf("routing-bundle-source = %+v, want one unread audit line:\n%s", cs, out)
			}
			if strings.Contains(cs[0].Problem, "has no bundle container") {
				t.Errorf("a refused read is reported as an absent container: %q", cs[0].Problem)
			}
			if !strings.Contains(cs[0].Problem, "could not be checked") {
				t.Errorf("the line does not say the question was not answered: %q", cs[0].Problem)
			}
			if checksFail(cs, true) {
				t.Errorf("a bundle this identity may not read fails doctor under --strict: %+v", cs)
			}
		})

		t.Run("the container holds no version", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			bundleFixtureFor(t, r.sm, "aurora", nil)

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
				t.Fatalf("routing-bundle-source = %+v, want one warning:\n%s", cs, out)
			}
			if !strings.Contains(cs[0].Problem, "holds no version") {
				t.Errorf("the line does not name the state it read: %q", cs[0].Problem)
			}
			// A container with no version is the first write's starting point
			// (errNoBundleVersion), so `creds set` is the whole fix and no
			// update belongs in the line.
			if !strings.Contains(cs[0].Fix, selfCommand()+" creds set NAME") || strings.Contains(cs[0].Fix, "update") {
				t.Errorf("the fix = %q, want the first `creds set` alone", cs[0].Fix)
			}
		})

		t.Run("the newest version is DISABLED", func(t *testing.T) {
			r := doctorRoutingRig(t, doctorRoutingSources)
			id := bundleFixtureFor(t, r.sm, "aurora", []byte(config.BitbucketSecret+": "+credsValue(t, "token")+"\n"))
			r.sm.DisableVersions(id)

			o, out := doctorRoutingOutput(t, checkBitbucketTokenFlag)
			cs := checksByID(o, doctorRoutingBundleID)
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
				t.Fatalf("routing-bundle-source = %+v, want one warning:\n%s", cs, out)
			}
			if !strings.Contains(cs[0].Problem, "DISABLED") {
				t.Errorf("the line does not name the state it read: %q", cs[0].Problem)
			}
			// A DISABLED version is one `creds set` refuses too, so the enable
			// comes first and the write second.
			if enable, set := strings.Index(cs[0].Fix, "gcloud secrets versions enable"), strings.Index(cs[0].Fix, selfCommand()+" creds set"); enable < 0 || set < 0 || enable > set {
				t.Errorf("the fix = %q, want the enable first: a `creds set` of a disabled bundle is refused", cs[0].Fix)
			}
		})
	})

	// The pause: a table that goes out on a pool where nothing would resume a
	// run that paused on it (D3186).
	t.Run("pause_with_no_orchestrator", func(t *testing.T) {
		t.Run("the installation records none", func(t *testing.T) {
			doctorRoutingOrchestratorRig(t, doctorRoutingPausing)
			o, out := doctorRoutingOutput(t)
			cs := checksByID(o, doctorRoutingPauseID)
			if len(cs) != 1 {
				t.Fatalf("routing-pause-orchestrator emitted %d check(s), want one:\n%s", len(cs), out)
			}
			c := cs[0]
			if c.OK || c.Severity != "warning" {
				t.Errorf("routing-pause-orchestrator = %+v, want a warning: an update gives the installation one", c)
			}
			if !strings.Contains(c.Problem, "resident orchestrator") {
				t.Errorf("the line does not name what is missing: %q", c.Problem)
			}
			if !strings.Contains(c.Fix, "fugaro update") {
				t.Errorf("the fix does not name the command that writes it: %q", c.Fix)
			}
			if checksFail(cs, false) {
				t.Error("a missing orchestrator fails doctor, and the run's own halt is what the state costs")
			}
		})

		t.Run("the installation records it", func(t *testing.T) {
			doctorRoutingOrchestratorRig(t, doctorRoutingPausing)
			holdOrchestratorWorkdir(t, "proj-1234", true)
			o, out := doctorRoutingOutput(t)
			if cs := checksByID(o, doctorRoutingPauseID); len(cs) != 0 {
				t.Errorf("routing-pause-orchestrator = %+v, want none: the installation's own record holds the block:\n%s", cs, out)
			}
		})

		// An installation that cannot carry one at all is the same fact with no
		// command behind it: information, and never a warning an update would
		// only repeat.
		t.Run("the installation cannot carry one", func(t *testing.T) {
			doctorRoutingRig(t, doctorRoutingPausing)
			o, out := doctorRoutingOutput(t)
			cs := checksByID(o, doctorRoutingPauseID)
			if len(cs) != 1 || cs[0].Severity != "info" {
				t.Fatalf("routing-pause-orchestrator = %+v, want one informational line:\n%s", cs, out)
			}
			if !strings.Contains(cs[0].Problem, "credentials service or Firebase budget backend recorded") {
				t.Errorf("the line does not name what the installation lacks: %q", cs[0].Problem)
			}
			if !strings.HasPrefix(cs[0].Fix, "no action") {
				t.Errorf("the fix sends the reader to a command that changes nothing: %q", cs[0].Fix)
			}
			if checksFail(cs, true) {
				t.Errorf("the line fails doctor under --strict: %+v", cs)
			}
		})
	})

	// What doctor no longer reports: a repository's auth setting. The check that
	// read it is gone, and neither the run nor the registries the views read
	// carry it.
	t.Run("no auth mode", func(t *testing.T) {
		// The rig that used to report it: a proxied repository of an opted-in
		// installation, run the way its own tests ran it.
		r := newBrokeringRig(t)
		o, _ := r.doctor(t)
		if len(o.Checks) == 0 {
			t.Fatal("doctor emitted no check at all, so the absence below proves nothing")
		}
		for _, c := range o.Checks {
			if c.ID == "model-key-in-agent" {
				t.Errorf("doctor still reports the repository's auth mode: %+v", c)
			}
		}
		if doctorShownSecurityIDs["model-key-in-agent"] {
			t.Error("the sweep still holds the auth mode's check as an item it prints")
		}
	})
}

// TestDoctorAnEngineModelsRouting: an engine's model is judged by the rule the
// publish judges it by (D4131's EngineRoutingProblems reads routing.Resolve
// alone), so a model no entry answers fails doctor — the publish would refuse
// it — while an entry that answers a model its source does not claim is a
// warning: it is a table a run falls through, and the publish writes it as it
// stands.
func TestDoctorAnEngineModelsRouting(t *testing.T) {
	t.Run("no entry fails", func(t *testing.T) {
		doctorRoutingRig(t, doctorRoutingRepo+`engines:
  fast:
    crafts:
      coder: {model: gemini/gemini-3-pro}
model_routing:
  - match: claude-*
    chain:
      - kind: anthropic
        admit: [acme/app]
`)
		o, out := doctorRoutingOutput(t)
		cs := checksByID(o, doctorRoutingTableID)
		if len(cs) != 1 || cs[0].Severity != "" || !strings.Contains(cs[0].Problem, "gemini/gemini-3-pro") {
			t.Fatalf("routing-table = %+v, want one failure naming the engine's model:\n%s", cs, out)
		}
		if !checksFail(cs, false) {
			t.Error("a model no entry answers does not fail doctor, and the publish refuses it")
		}
	})

	t.Run("an entry its source does not claim warns", func(t *testing.T) {
		doctorRoutingRig(t, doctorRoutingRepo+`engines:
  fast:
    crafts:
      coder: {model: deepseek/deepseek-v4-flash}
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["vendor/*"]
model_routing:
  - match: deepseek/deepseek-v4-flash
    chain:
      - kind: provider
        provider: openrouter
        admit: [acme/app]
  - match: claude-*
    chain:
      - kind: anthropic
        admit: [acme/app]
`)
		o, out := doctorRoutingOutput(t)
		cs := checksByID(o, doctorRoutingTableID)
		if len(cs) != 1 || cs[0].Severity != "warning" || !strings.Contains(cs[0].Problem, "deepseek/deepseek-v4-flash") {
			t.Fatalf("routing-table = %+v, want one warning naming the engine's model:\n%s", cs, out)
		}
		if checksFail(cs, false) {
			t.Error("the warning fails doctor, and the publish accepts the entry")
		}
	})
}
