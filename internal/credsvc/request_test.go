package credsvc

// The request check (C1.11 follow-up): a call the gateway would refuse is
// refused here, before a credential is read.
//
// The service serves a run's calls with a credential the run does not hold, and
// an agent inside the job holds the job's own ID token, so it can call the
// service directly — past the in-runner gateway, past its pins and past the
// binding ledger. C1.11 forwarded any body it was handed; this file is the
// other half: the rules are the gateway's own (internal/gateway's exported
// check, which the gateway's request path applies too) and they are applied
// before the bundle is loaded, so a refused request never reaches a credential.
//
// Everything here is hermetic (Convention 9) and nothing in it is, or looks
// like, a credential (Convention 2).

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// testPolicyDocAllowed is testPolicyDoc with the project's own model
// allow-list written out: `budget.allowed_models`, the one model rule this
// service can hold a call to (a stage's own pins are the repository's config
// and never reach it).
func testPolicyDocAllowed(models ...string) string {
	list := make([]string, 0, len(models))
	for _, m := range models {
		list = append(list, `"`+m+`"`)
	}
	return `{
		"version": 16,
		"budget": {"mode": "enforce", "per_run_usd": 5, "allowed_models": [` + strings.Join(list, ", ") + `]},
		"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"],
		"accounts": {
			"default": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]},
			"` + testAccount + `": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]}
		},
		"credentials": {"fallback": "auto"}
	}`
}

// allowedPolicy is the fixture's installation with the project's allow-list
// published, and nothing else changed.
func allowedPolicy(t *testing.T, models ...string) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowed(models...))
	})
}

// wantPin is the pin the service must apply: the models the project's policy
// allows, named in the refusal as the list the service holds the call to. It is
// written out here rather than read from the service, because a test that asked
// the service for its own pin would accept whatever the service decided.
func wantPin(models ...string) gateway.RequestPin {
	return gateway.RequestPin{Models: models, Where: "the project's model allow-list"}
}

// TestServiceRefusesARequestTheGatewayWouldRefuse: the service answers the
// gateway's own refusal — the same sentence, produced by the same function —
// for a model the project does not allow, a server tool, a shape the budget
// cannot bound, and a max_tokens no model of that size can produce.
//
// The sentence is not spelled out here: the test asks the exported check for
// the refusal of the same body, so a service that kept its own copy of the
// rules would answer something this test does not accept. (That the *rules*
// are the gateway's is the gateway's own tests' business; what is asserted
// here is that this service applies them, with the project's allow-list, and
// refuses before it reads anything.)
//
// Mutation (run, restore): drop the RequestRefusal call from ServeHTTP's
// Messages path, and every subtest is red — the call is forwarded instead.
func TestServiceRefusesARequestTheGatewayWouldRefuse(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "a model the project does not allow",
			body: `{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "a server tool",
			body: `{"model":"` + testModel + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}],` +
				`"tools":[{"type":"web_search_20260209","name":"web_search"}]}`,
		},
		{
			name: "a shape the budget cannot bound",
			body: `{"model":"` + testModel + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}],` +
				`"mcp_servers":[{"type":"url","url":"https://mcp.example.invalid","name":"mcp"}]}`,
		},
		{
			name: "a max_tokens above the model's maximum",
			body: `{"model":"` + testModel + `","max_tokens":100000000,"messages":[{"role":"user","content":"hi"}]}`,
		},
	}
	s := allowedPolicy(t, testModel)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := gateway.RequestRefusal([]byte(tc.body), "", wantPin(testModel), pricing.Embedded(), nil)
			if err != nil {
				t.Fatalf("the gateway cannot read the test's own body: %v", err)
			}
			if want == "" {
				t.Fatal("the gateway accepts the test's own body: this case tests nothing")
			}
			before := s.up.Count()
			resp, body := s.call(t, tc.body)
			if resp.StatusCode != StatusRequestRefused {
				t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
			}
			e := refusal(t, resp.StatusCode, body)
			if e.Error != ErrorRequestRefused {
				t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
			}
			if !strings.Contains(e.Message, want) {
				t.Errorf("the refusal is %q, want the gateway's own sentence %q in it", e.Message, want)
			}
			if !strings.Contains(e.Message, "before any credential is read") {
				t.Errorf("the refusal is %q, and it must say that it was refused before any credential was read", e.Message)
			}
			if n := s.up.Count(); n != before {
				t.Errorf("the upstream saw %d requests, want the %d it had: a refused call is not forwarded", n, before)
			}
			if n := s.src.readCount(); n != 0 {
				t.Errorf("the bundle was read %d times, want 0: a refused request must not touch a credential", n)
			}
		})
	}
}

// TestServiceNamesTheProjectsListInTheRefusal: the pin the service applies is
// the project's allow-list, and the refusal says so. The sentence is asserted
// here rather than only compared with the exported check's, because the check
// takes the pin as an argument: this is the one place that says which list the
// service passes it.
func TestServiceNamesTheProjectsListInTheRefusal(t *testing.T) {
	s := allowedPolicy(t, testModel)
	resp, body := s.call(t, `{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	e := refusal(t, resp.StatusCode, body)
	const want = "model claude-opus-5-5 is not pinned for the project's model allow-list"
	if !strings.Contains(e.Message, want) {
		t.Errorf("the refusal is %q, want %q in it", e.Message, want)
	}
}

// TestServiceForwardsARequestTheGatewayAccepts: the check is a refusal and not
// a wall — a call naming a model the project allows is forwarded, exactly as
// it was before the check existed.
func TestServiceForwardsARequestTheGatewayAccepts(t *testing.T) {
	s := allowedPolicy(t, testModel)
	resp, body := s.call(t, callBody("allowed"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is answered %d, want 200: %s", resp.StatusCode, body)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want 1", n)
	}
	if n := s.src.readCount(); n != 1 {
		t.Errorf("the bundle was read %d times, want 1: a forwarded call reads the credential it needs", n)
	}
}

// TestServiceAppliesTheCheckOnlyToMessages: the count_tokens body is not a
// Messages body — it carries no max_tokens, and the gateway does not hold it
// to these rules either (its own forwardFree) — so a check applied to it would
// refuse calls the gateway forwards. This is the regression guard for where
// the check is called.
//
// Both projects are exercised: one that publishes an allow-list and one that
// publishes none.
func TestServiceAppliesTheCheckOnlyToMessages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(*svc, *Config)
	}{
		{name: "a project that publishes an allow-list", build: func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowed(testModel))
		}},
		{name: "a project that publishes none", build: func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, testPolicyDocNoAllowList())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvcWith(t, tc.build)
			resp, body := s.callPath(t, CountTokensPath,
				`{"model":"`+testModel+`","messages":[{"role":"user","content":"hi"}]}`)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the token count is answered %d, want 200: %s", resp.StatusCode, body)
			}
			if n := s.up.Count(); n != 1 {
				t.Errorf("the upstream saw %d requests, want 1", n)
			}
		})
	}
}

// unreadBundleSource is a bundle source a refused call must never reach. It
// counts its reads and answers an error, so a service that loaded the bundle
// before the request check would answer the bundle's refusal (a 503) instead of
// the request's — and the count this test asserts is zero would not be.
type unreadBundleSource struct{ reads int32 }

func (s *unreadBundleSource) Latest(context.Context) ([]byte, error) {
	atomic.AddInt32(&s.reads, 1)
	return nil, errors.New("the bundle must not be read for a request the gateway refuses")
}

// TestServiceRefusesBeforeTheBundleLoads: the refusal is answered before the
// one bundle that holds every credential is read, so a refused request cannot
// touch a credential at all.
//
// The loader fails the test if it is called — it counts, and the count is
// asserted — and its error names the violation, so a service that read it would
// answer a 503 about a bundle instead of the 400 about the request.
func TestServiceRefusesBeforeTheBundleLoads(t *testing.T) {
	src := &unreadBundleSource{}
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowed(testModel))
		cfg.Bundles = &BundleLoader{Source: src, Now: func() time.Time { return s.fixture.now }}
	})
	resp, body := s.call(t, `{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	if n := atomic.LoadInt32(&src.reads); n != 0 {
		t.Errorf("the bundle was read %d times for a refused request, want 0: the refusal must come first", n)
	}
}

// TestServiceRefusesAMalformedBody: a body the gateway cannot read at all is
// the gateway's own 400 (its parse error), refused here as the same kind of
// refusal rather than forwarded — and, like the others, before the bundle.
func TestServiceRefusesAMalformedBody(t *testing.T) {
	src := &unreadBundleSource{}
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowed(testModel))
		cfg.Bundles = &BundleLoader{Source: src, Now: func() time.Time { return s.fixture.now }}
	})
	resp, body := s.call(t, `{"model":"`+testModel+`","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if !strings.Contains(e.Message, "max_tokens is missing or not a number") {
		t.Errorf("the refusal is %q, want the gateway's own reading of the body in it", e.Message)
	}
	if n := atomic.LoadInt32(&src.reads); n != 0 {
		t.Errorf("the bundle was read %d times for a malformed request, want 0", n)
	}
}

// TestImageRefusalNamesNoSlotForTheCredentialsService (V4, D2009): this
// service has no stage and no repository configuration — the models it holds a
// call to are the project's published allow-list (requestPin) — so it has no
// agent.models.vision to offer the call's owner, and the sentence it answers
// names the one lever that owner does have, the project's own model_prices.
// The pin the service passes reaches the same check the gateway's own path
// does (RequestRefusal), and the image rule tells the two callers apart by that
// pin alone.
//
// Mutation (answer the stage's sentence for every caller): this test is red —
// the refusal offers a key this caller cannot set.
func TestImageRefusalNamesNoSlotForTheCredentialsService(t *testing.T) {
	const customModel = "claude-custom-1"
	rate := 3.0
	s := allowedPolicy(t, testModel, customModel)
	s.policy.shared.Prices = projectpolicy.Prices{customModel: {InputPerM: &rate, OutputPerM: &rate}}
	body := `{"model":"` + customModel + `","max_tokens":16,"messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGk="}}]}]}`
	resp, answer := s.call(t, body)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, answer)
	}
	e := refusal(t, resp.StatusCode, answer)
	if !strings.Contains(e.Message, "is priced without an image rate") {
		t.Errorf("the refusal %q is not the image rule's", e.Message)
	}
	if !strings.Contains(e.Message, "model_prices' image_tokens") {
		t.Errorf("the refusal %q does not name the price lever this caller's owner has", e.Message)
	}
	if strings.Contains(e.Message, "agent.models.vision") {
		t.Errorf("the refusal %q offers a key this caller cannot set: this service has no repository's configuration", e.Message)
	}
}

// TestServiceForwardsAProjectWithNoAllowList: a project that publishes no
// budget.allowed_models applies no model rule and the call is forwarded (the
// owner's ruling of 2026-12-17, reversing 2026-10-22's fail-closed refusal); a
// project that does publish one still has a model it does not name refused.
//
// Mutation (run, restore): put back a refusal for an absent list on the
// Messages path and the first subtest is red; pin to an empty list whatever the
// policy says and the second is red.
func TestServiceForwardsAProjectWithNoAllowList(t *testing.T) {
	t.Run("no allow-list at all", func(t *testing.T) {
		s, auditLog := auditSvc(t, func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, testPolicyDocNoAllowList())
		})
		resp, body := s.call(t, `{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call is answered %d, want 200: %s", resp.StatusCode, body)
		}
		assertServedAuditLine(t, auditLog, "default", TierA,
			fixtureValues(t)...)
		if n := s.up.Count(); n != 1 {
			t.Errorf("the upstream saw %d requests, want 1", n)
		}
	})
	t.Run("an allow-list that does not name the model", func(t *testing.T) {
		s := allowedPolicy(t, testModel)
		resp, body := s.call(t, `{"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		if resp.StatusCode != StatusRequestRefused {
			t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
		}
		e := refusal(t, resp.StatusCode, body)
		if e.Error != ErrorRequestRefused {
			t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
		}
		if !strings.Contains(e.Message, "model claude-opus-5-5 is not pinned for the project's model allow-list") {
			t.Errorf("the refusal is %q, want the gateway's own pin sentence in it", e.Message)
		}
		if n := s.up.Count(); n != 0 {
			t.Errorf("the upstream saw %d requests, want 0", n)
		}
	})
}

// TestServiceWithoutAnAllowListStillChecksTheRequest: no allow-list drops only
// the model rule; a body the gateway cannot bound (no max_tokens) is still
// refused before any credential is read.
func TestServiceWithoutAnAllowListStillChecksTheRequest(t *testing.T) {
	src := &unreadBundleSource{}
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, testPolicyDocNoAllowList())
		cfg.Bundles = &BundleLoader{Source: src, Now: func() time.Time { return s.fixture.now }}
	})
	resp, body := s.call(t, `{"model":"`+testModel+`","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	if e := refusal(t, resp.StatusCode, body); e.Error != ErrorRequestRefused {
		t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d requests, want 0", n)
	}
	if n := atomic.LoadInt32(&src.reads); n != 0 {
		t.Errorf("the bundle was read %d times, want 0", n)
	}
}
