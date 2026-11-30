package credsvc

// chain_vertex_test.go is GV4's pin on the walk's own path to the project's
// Vertex: a table whose entry names a Vertex source is served BY IT, end to end
// through ServeHTTP — the table is read, the entry resolved, the source judged
// against the repository's admission, the call built for the publisher the map
// names and the agent answered the chain's own three members.
//
// CS4 landed serveVertex with no caller a request could reach it by
// (vertex_test.go's header): the walk's loop had no arm for a source that is
// served out of no credential of the bundle, so a Vertex source was planned and
// then dropped by its own empty member list, and no call of any chain was
// answered by Vertex. What makes the wiring a fact is that these tests ask the
// SERVICE and not the function: ServeHTTP is the caller, and the URL Vertex is
// sent, the answer the agent reads, the credential the call is made on and the
// three answer members are all read off the answer of a request.
//
// What is deliberately NOT here is the chain's own algebra — the order, the
// fallback, the marks, the "already sent" set. chain_test.go owns it, and a
// Vertex source takes its place in a chain exactly as a key does: the walk
// names it by the built-in credential's own name (config.CredentialVertex),
// which is the name serveVertex writes its marks under.

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/routing"
)

// chainVertexTable is the entry GV4's acceptance names: a mapped Gemini model —
// the catalog GV3 put beside the Claude rows — routed to the project's Vertex,
// admitted to this fixture's repository (D3182).
func chainVertexTable() routing.Table {
	return routing.Table{{Match: "google/gemini-*", Chain: []routing.Source{
		{Kind: routing.KindVertex, Admit: []string{testRepo}},
	}}}
}

// chainVertexFixture is chainFixture wired for Vertex: the chain's own bundle
// and policy, CS4's recorder in front of the service's transport, and — behind
// both — the tables as they ship, because a Gemini call's whole routing is the
// map's answer and a stubbed one would answer it for the code.
func chainVertexFixture(t *testing.T, table routing.Table, script ...anthropicfake.Reply) (*svc, *vertexWatch, string) {
	t.Helper()
	s, watch, token := vertexGeminiFixture(t, script...)
	installTable(t, table)
	s.src.docs = [][]byte{chainBundleDoc(t)}
	s.policy.shared = decodeTestPolicy(t, vertexPolicyDoc(t))
	s.policy.admissions[s.slug] = decodeTestChild(t, chainAdmits())
	return s, watch, token
}

// vertexBudgetDoc is the fixture's budget with the Gemini model on the
// project's allow-list. budget.allowed_models is the one model rule this
// service holds every call to before a chain is read at all (request.go), so a
// fixture that left the Gemini ID out would test that refusal instead of the
// walk — and the allow-list is what a project routing a vendor's model really
// publishes, since the rule is written per model and Vertex's is not Claude's.
var vertexBudgetDoc = `{"mode": "enforce", "per_run_usd": 5, "allowed_models": ["` +
	testModel + `", "` + geminiAnswerModel + `"]}`

// vertexPolicyDoc is chainPolicyDoc with that budget in the fixture's place.
// The document is the fixture's own string, so the swap is the budget and
// nothing else — and it is checked rather than assumed, because a fixture that
// stopped holding the document would otherwise quietly test the opposite
// (a call refused for a model nobody pinned).
func vertexPolicyDoc(t *testing.T) string {
	t.Helper()
	doc := chainPolicyDoc(t)
	out := strings.Replace(doc, testBudgetDoc, vertexBudgetDoc, 1)
	if out == doc {
		t.Fatal("the chain fixture's policy no longer carries testBudgetDoc, so this helper replaced nothing")
	}
	return out
}

// vertexSourceJSON is the answer's own source member for a Vertex source, as
// the wire carries it (routing.SourceName): the kind, and the empty name, since
// a Vertex source names no pool and no provider.
const vertexSourceJSON = `{"kind":"vertex","name":""}`

// TestTheChainServesVertex: a call of a mapped Gemini model, routed to the
// project's Vertex by the published table, is served by it through the whole
// request path — and served on the SERVICE's own identity, with the answer the
// agent's harness reads and the two members the gateway prices the call by.
//
// The whole-answer subtest is also where the fix for the loop is pinned: a
// Vertex source carries no credential of the bundle, so the walk hands the
// SOURCE to serveVertex rather than resolving an entry for it, and the members
// the walk itself owes — the source, the fallback flag and the canonical model
// — are written from the chain's own record of what served.
//
// Mutation (run, restore): plan the source with no member the walk can name it
// by, or resolve a bundle entry for it, and the call is served by nothing; skip
// the model rewrite's Vertex arm and serveVertex is handed Vertex's own spelling
// instead of the canonical id and refuses the call.
func TestTheChainServesVertex(t *testing.T) {
	prefix := "/v1/projects/" + testVertexProject + "/locations/" + testVertexRegion +
		"/publishers/google/models/gemini-3-flash"
	stage := func(r *http.Request) { r.Header.Set(HeaderStage, "coder") }

	t.Run("a whole answer", func(t *testing.T) {
		s, watch, service := chainVertexFixture(t, chainVertexTable(), geminiWhole(t, "tool_call"))
		resp, body := s.call(t, string(geminiPair(t, "tools", "anthropic")), stage)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call is %d, want 200: %s", resp.StatusCode, body)
		}
		if got, want := watch.sawURL(t, 0), "https://"+testVertexRegion+"-aiplatform.googleapis.com"+prefix+":generateContent"; got != want {
			t.Errorf("the chain sent the call to %q, want %q: the source the table names is Vertex, and which publisher and "+
				"which spelling it is sent under is the checked-in map's answer", got, want)
		}
		if n := s.up.Count(); n != 1 {
			t.Fatalf("Vertex saw %d requests, want 1", n)
		}
		if got := s.up.Seen()[0].Header.Get("Authorization"); got != "Bearer "+service {
			t.Errorf("Vertex's Authorization = %q, want the service's own credential: a Vertex source is served on the "+
				"service's identity and out of no credential of the run's", got)
		}
		if got := resp.Header.Get(HeaderSource); got != vertexSourceJSON {
			t.Errorf("the answer names the source %q, want %q: the answer's member is what the gateway reads to know which "+
				"source served", got, vertexSourceJSON)
		}
		if got := resp.Header.Get(HeaderFallback); got != FallbackNo {
			t.Errorf("the answer says fallback=%q, want %q: the chain's first and only source served", got, FallbackNo)
		}
		if got := resp.Header.Get(HeaderModel); got != geminiAnswerModel {
			t.Errorf("the answer names the model %q, want %q: the canonical id is what the gateway prices the call by",
				got, geminiAnswerModel)
		}
		if got := resp.Header.Get(HeaderTier); got != TierB {
			t.Errorf("%s = %q, want %q: a Gemini model on the project's Vertex is real money, as a Claude one is",
				HeaderTier, got, TierB)
		}
		// Vertex's own answer is translated back into what the agent reads,
		// tool call and all: the pair is GV2's, and what this subtest adds is
		// that the translation happens on the CHAIN's path and not only when
		// serveVertex is driven on its own.
		want := geminiDoc(t, geminiAnswerSide(t, "tool_call", "anthropic.json"))
		if got := geminiDoc(t, body); !reflect.DeepEqual(got, want) {
			t.Errorf("the agent is answered:\ngot  %s\nwant %s", indent(t, got), indent(t, want))
		}
	})

	t.Run("a streamed answer", func(t *testing.T) {
		s, watch, _ := chainVertexFixture(t, chainVertexTable(), geminiStreamed(t, "stream_tool_call"))
		// The sampling pair is the one that carries `"stream": true`, which is
		// the caller's own member and the whole of how this method is chosen.
		resp, body := s.call(t, string(geminiPair(t, "sampling", "anthropic")), stage)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the streamed call is %d, want 200: %s", resp.StatusCode, body)
		}
		if got, want := watch.sawURL(t, 0), "https://"+testVertexRegion+"-aiplatform.googleapis.com"+prefix+":streamGenerateContent"; got != want {
			t.Errorf("the streamed call went to %q, want %q", got, want)
		}
		if got := resp.Header.Get(HeaderSource); got != vertexSourceJSON {
			t.Errorf("the streamed answer names the source %q, want %q: a streamed call is served by the chain like any "+
				"other, and the members are written before the first event", got, vertexSourceJSON)
		}
		want := geminiEvents(t, geminiAnswerSide(t, "stream_tool_call", "anthropic.sse"))
		if got := geminiEvents(t, body); !reflect.DeepEqual(got, want) {
			t.Errorf("the agent is answered the event stream:\ngot  %v\nwant %v", got, want)
		}
	})

	t.Run("a source this repository is not admitted to serves nothing", func(t *testing.T) {
		// The admission is the source's own (D3182) and it is read on this path
		// as it is on a key's: a table that routes a Gemini model to a Vertex
		// source that does not admit this repository is a chain with nothing in
		// it for this call, and the run is refused rather than served the
		// project's Vertex because the entry happened to name it.
		table := routing.Table{{Match: "google/gemini-*", Chain: []routing.Source{
			{Kind: routing.KindVertex, Admit: []string{testOtherRepo}},
		}}}
		s, _, _ := chainVertexFixture(t, table, geminiWhole(t, "tool_call"))
		resp, body := s.call(t, string(geminiPair(t, "tools", "anthropic")), stage)
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("the call is served 200 by a source that admits another repository: %s", body)
		}
		if n := s.up.Count(); n != 0 {
			t.Errorf("Vertex saw %d requests, want none: no source of this chain may serve this repository", n)
		}
		if got := resp.Header.Get(HeaderSource); got != "" {
			t.Errorf("the refusal carries %s = %q, want no source member: nothing served this call", HeaderSource, got)
		}
	})

	t.Run("the refusal names the source among the credentials it tried", func(t *testing.T) {
		table := routing.Table{{Match: "google/gemini-*", Chain: []routing.Source{
			{Kind: routing.KindVertex, Admit: []string{testOtherRepo}},
		}}}
		s, _, _ := chainVertexFixture(t, table, geminiWhole(t, "tool_call"))
		resp, body := s.call(t, string(geminiPair(t, "tools", "anthropic")), stage)
		e := refusal(t, resp.StatusCode, body)
		var named bool
		for _, tr := range e.Tried {
			if tr.Name == "vertex" && tr.Reason == ReasonNotAdmitted {
				named = true
			}
		}
		if !named {
			t.Errorf("the refusal's tried list is %+v, want the Vertex source named as not admitted: it is one of the "+
				"four reasons the run's halt message states (D3182)", e.Tried)
		}
	})
}
