package runner

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	dearModel     = "vendor/dear"
	cheapModel    = "vendor/cheap"
	unlistedModel = "vendor/unlisted"
	earlierRunID  = "20260926-221530-abcd"
)

var listedModels = config.NewModelList(dearModel, cheapModel)

// priceServer publishes one endpoint per model at a flat price per token, and
// 404 for a model it has none for. It counts the requests.
func priceServer(t *testing.T, prices map[string]string) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("the price read carried a credential")
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/endpoints")
		p, ok := prices[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"data":{"endpoints":[{"tag":"one","pricing":{"prompt":%q,"completion":%q}}]}}`, p, p)
	}))
	t.Cleanup(s.Close)
	return s.URL, &n
}

func priceRoute(base string, models ...string) config.ModelProvider {
	anyEndpoint := false
	return config.ModelProvider{Kind: config.ModelProviderKind, BaseURL: base, RequireZDR: &anyEndpoint, Models: models}
}

// listRun is a run whose node's crafts are c, with vendor/* served at base.
func listRun(t *testing.T, c config.Crafts, base string) (*run, *bytes.Buffer) {
	t.Helper()
	r := craftRun(t, craftAgent(config.Crafts{}))
	r.projPolicy = policyRead{done: true, found: true, policy: &projectpolicy.Policy{Crafts: &c}}
	r.d.Providers = map[string]config.ModelProvider{"openrouter": priceRoute(base, "vendor/*")}
	var log bytes.Buffer
	r.d.Log = slog.New(slog.NewTextHandler(&log, nil))
	return r, &log
}

func coderList() config.Crafts {
	return config.Crafts{Coder: config.Craft{Model: dearModel, Models: listedModels}}
}

var twoPrices = map[string]string{dearModel: "0.000002", cheapModel: "0.000001"}

// follow makes r continue a run whose stored record is rec.
func follow(t *testing.T, r *run, rec runstore.Record) {
	t.Helper()
	bucket := memblob.OpenBucket(nil)
	t.Cleanup(func() { bucket.Close() })
	r.d.Store = runstore.Open(bucket, "acme-app", "20260927-101010-ef01")
	rec.Version, rec.RunID = 1, earlierRunID
	if err := r.d.Store.Sibling(earlierRunID).WriteRecord(t.Context(), &rec); err != nil {
		t.Fatal(err)
	}
	r.spec.PreviousRun = earlierRunID
}

func wantChoice(t *testing.T, r *run, craft, model, reason string) {
	t.Helper()
	if c := r.rec.ModelChoices[craft]; c.Model != model || c.Reason != reason {
		t.Errorf("the record's %s = %+v, want %s because %s", craft, c, model, reason)
	}
}

func TestRunPicksTheCheapestListedModel(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	r, log := listRun(t, coderList(), base)
	bootstrap(t, r)

	for _, stage := range []string{"plan", "implement", "fix", stageMergeJudge} {
		if got := r.stageModel(stage); got != cheapModel {
			t.Errorf("%s runs %q, want %q", stage, got, cheapModel)
		}
	}
	if pins := r.cfg.Agent.PinnedModels(); !slices.Contains(pins, cheapModel) || slices.Contains(pins, dearModel) {
		t.Errorf("PinnedModels() = %v, want %s alone of the list", pins, cheapModel)
	}
	wantChoice(t, r, config.CraftCoder, cheapModel, runstore.ChoiceCheapest)
	cands := r.rec.ModelChoices[config.CraftCoder].Candidates
	if len(cands) != 2 || cands[0].Model != dearModel || cands[1].Model != cheapModel ||
		cands[0].USD == nil || cands[1].USD == nil || *cands[0].USD <= *cands[1].USD {
		t.Errorf("candidates = %+v, want both in the list's order with their estimates", cands)
	}
	if _, ok := r.rec.ModelChoices[config.CraftSeniorReview]; ok {
		t.Error("a craft with no list has a recorded choice")
	}
	if n := strings.Count(log.String(), "chose a model from the list"); n != 1 {
		t.Errorf("%d log lines for one list, want 1:\n%s", n, log)
	}
}

func TestEqualPricesTakeTheEarlierListedModel(t *testing.T) {
	base, _ := priceServer(t, map[string]string{dearModel: "0.000001", cheapModel: "0.000001"})
	r, _ := listRun(t, coderList(), base)
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoiceCheapest)
}

// Each provider's own fee and price list count for its own models.
func TestListedModelsOnTwoProviders(t *testing.T) {
	baseA, _ := priceServer(t, map[string]string{dearModel: "0.00000100"})
	baseB, _ := priceServer(t, map[string]string{cheapModel: "0.00000098"})
	r, _ := listRun(t, coderList(), baseA)
	b := priceRoute(baseB, cheapModel)
	b.RouteFeePct = 5
	r.d.Providers = map[string]config.ModelProvider{"one": priceRoute(baseA, dearModel), "two": b}
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoiceCheapest)
}

// The engine overwrites a level's own model from its lineup, not from the
// resolved crafts, so the choice has to reach both.
func TestEngineLevelsRunTheChosenModel(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	own := &config.LevelSetting{Model: unlistedModel}
	for _, tc := range []struct {
		craft  string
		levels config.ReviewLevels
		level  policy.Level
		stages []string
	}{
		{config.CraftCoder, config.ReviewLevels{L1: own}, policy.LevelL1, []string{"implement", "review_first", stageMergeJudge}},
		{config.CraftSeniorReview, config.ReviewLevels{L2: own}, policy.LevelL2, []string{"review"}},
	} {
		t.Run(tc.craft, func(t *testing.T) {
			r, _ := listRun(t, config.Crafts{}, base)
			r.cfg.Agent.FirstLineReview = config.FirstLineOn
			r.cfg.Agent.Levels = tc.levels
			r.projPolicy = engineNode(config.Engines{"V8": {Crafts: map[string]config.Craft{
				tc.craft: {Model: dearModel, Models: listedModels},
			}}}, &config.LayerEngine{Default: "V8"})
			bootstrap(t, r)
			if got := r.levelModel(tc.level); got != cheapModel {
				t.Errorf("the level names %q, want %q", got, cheapModel)
			}
			for _, stage := range tc.stages {
				if got := r.stageModel(stage); got != cheapModel {
					t.Errorf("%s runs %q, want %q", stage, got, cheapModel)
				}
			}
		})
	}
}

func TestFollowUpKeepsTheEarlierModel(t *testing.T) {
	base, n := priceServer(t, twoPrices)
	r, _ := listRun(t, coderList(), base)
	follow(t, r, runstore.Record{
		ModelChoices: map[string]runstore.ModelChoice{config.CraftCoder: {
			Model: dearModel, Reason: runstore.ChoicePricesUnread, Candidates: []runstore.ModelCandidate{}}},
		// The recorded choice decides, not what a stage was swapped to.
		Stages: []runstore.StageTiming{{Name: "implement", Model: cheapModel}},
	})
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoiceKept)
	if got := r.stageModel("implement"); got != dearModel {
		t.Errorf("implement runs %q, want the earlier run's %q", got, dearModel)
	}
	if n.Load() != 0 {
		t.Errorf("%d price reads for a kept model, want none", n.Load())
	}
	for _, c := range r.rec.ModelChoices[config.CraftCoder].Candidates {
		if c.USD != nil {
			t.Errorf("candidate %s has a price nobody read", c.Model)
		}
	}
}

func TestFollowUpChoosesAgainWhenTheModelLeftTheList(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	for name, rec := range map[string]runstore.Record{
		"its choice": {ModelChoices: map[string]runstore.ModelChoice{config.CraftCoder: {
			Model: unlistedModel, Reason: runstore.ChoiceKept, Candidates: []runstore.ModelCandidate{}}}},
		"its stage":        {Stages: []runstore.StageTiming{{Name: "implement", Model: unlistedModel}}},
		"names no model":   {Stages: []runstore.StageTiming{{Name: "implement"}, {Name: "review", Model: dearModel}}},
		"an empty record":  {},
		"an empty choice":  {ModelChoices: map[string]runstore.ModelChoice{config.CraftCoder: {}}},
		"an unknown craft": {ModelChoices: map[string]runstore.ModelChoice{"other": {Model: dearModel}}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := listRun(t, coderList(), base)
			follow(t, r, rec)
			bootstrap(t, r)
			wantChoice(t, r, config.CraftCoder, cheapModel, runstore.ChoiceCheapest)
			if pins := r.cfg.Agent.PinnedModels(); slices.Contains(pins, unlistedModel) {
				t.Errorf("the earlier record put %s among the pins %v", unlistedModel, pins)
			}
		})
	}
	t.Run("no readable record", func(t *testing.T) {
		r, log := listRun(t, coderList(), base)
		follow(t, r, runstore.Record{})
		r.spec.PreviousRun = "20260101-000000-0000"
		bootstrap(t, r)
		wantChoice(t, r, config.CraftCoder, cheapModel, runstore.ChoiceCheapest)
		if !strings.Contains(log.String(), "choosing models again") {
			t.Errorf("the log does not say why the model was chosen again:\n%s", log)
		}
	})
}

func TestFollowUpReadsTheStageModelOfAnOlderRecord(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	r, _ := listRun(t, coderList(), base)
	follow(t, r, runstore.Record{Stages: []runstore.StageTiming{
		{Name: "implement", Model: cheapModel},
		{Name: "fix", Model: dearModel},
		{Name: "review", Model: cheapModel},
		{Name: "finalize"},
	}})
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoiceKept)
}

func TestResumeKeepsTheModel(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	r, _ := listRun(t, coderList(), base)
	follow(t, r, runstore.Record{ModelChoices: map[string]runstore.ModelChoice{config.CraftCoder: {
		Model: dearModel, Reason: runstore.ChoiceCheapest, Candidates: []runstore.ModelCandidate{}}}})
	r.spec.Resumes, r.spec.PreviousRun = r.spec.PreviousRun, ""
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoiceKept)
}

func TestUnreadPricesUseTheFirstModel(t *testing.T) {
	base, n := priceServer(t, map[string]string{cheapModel: "0.000001"})
	check := func(t *testing.T, r *run, log *bytes.Buffer, cause string) {
		t.Helper()
		bootstrap(t, r)
		wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoicePricesUnread)
		if got := r.stageModel("implement"); got != dearModel {
			t.Errorf("implement runs %q, want the first model %q", got, dearModel)
		}
		for _, c := range r.rec.ModelChoices[config.CraftCoder].Candidates {
			if c.USD != nil {
				t.Errorf("candidate %s has a price", c.Model)
			}
		}
		if strings.Count(log.String(), "prices could not be read") != 1 || !strings.Contains(log.String(), cause) {
			t.Errorf("want one line naming %q:\n%s", cause, log)
		}
	}
	t.Run("one model has no price", func(t *testing.T) {
		r, log := listRun(t, coderList(), base)
		check(t, r, log, "HTTP 404")
	})
	n.Store(0)
	t.Run("no provider", func(t *testing.T) {
		r, log := listRun(t, coderList(), base)
		r.d.Providers = nil
		check(t, r, log, "no OpenRouter provider serves "+dearModel)
	})
	t.Run("a vendor's own endpoint", func(t *testing.T) {
		r, log := listRun(t, coderList(), "https://api.vendor.example")
		check(t, r, log, "no OpenRouter provider serves "+dearModel)
	})
	if n.Load() != 0 {
		t.Errorf("%d price reads with no provider to read from, want none", n.Load())
	}
}

func TestSlowPricesStopAtTheLimit(t *testing.T) {
	if priceReadLimit != 5*time.Second {
		t.Errorf("priceReadLimit = %v, want 5s", priceReadLimit)
	}
	old := priceReadLimit
	priceReadLimit = 50 * time.Millisecond
	t.Cleanup(func() { priceReadLimit = old })
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		n.Add(1)
		<-r.Context().Done()
	}))
	defer s.Close()
	// Two lists share the one limit.
	c := coderList()
	c.SeniorReview = config.Craft{Model: cheapModel, Models: config.NewModelList(cheapModel, dearModel)}
	r, log := listRun(t, c, s.URL)
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoicePricesUnread)
	wantChoice(t, r, config.CraftSeniorReview, cheapModel, runstore.ChoicePricesUnread)
	if n.Load() > 2 {
		t.Errorf("%d reads, want the second list to start none after the limit", n.Load())
	}
	if !strings.Contains(log.String(), context.DeadlineExceeded.Error()) {
		t.Errorf("the log does not name the timeout:\n%s", log)
	}
}

func TestNoListMakesNoRequest(t *testing.T) {
	base, n := priceServer(t, twoPrices)
	r, log := listRun(t, config.Crafts{Coder: config.Craft{Model: dearModel}}, base)
	// With no list the earlier run's record is not read either: there is no
	// store here to read it from.
	r.spec.PreviousRun = earlierRunID
	crafts := r.stageCrafts(t.Context())
	log.Reset()
	r.chooseModels(t.Context())
	if n.Load() != 0 || log.Len() != 0 || r.rec.ModelChoices != nil {
		t.Errorf("%d requests, choices %v, log %q: want none", n.Load(), r.rec.ModelChoices, log)
	}
	if got := crafts[config.CraftCoder].Model; got != dearModel {
		t.Errorf("the coder's model became %q", got)
	}
}

func TestCraftsSharingAListShareTheChoice(t *testing.T) {
	base, n := priceServer(t, twoPrices)
	c := coderList()
	c.SeniorReview = c.Coder
	r, _ := listRun(t, c, base)
	bootstrap(t, r)
	for _, name := range config.CraftNames {
		wantChoice(t, r, name, cheapModel, runstore.ChoiceCheapest)
		if !reflect.DeepEqual(r.rec.ModelChoices[name], r.rec.ModelChoices[config.CraftCoder]) {
			t.Errorf("%s's choice differs from the coder's", name)
		}
	}
	if n.Load() != 2 {
		t.Errorf("%d price reads, want one per listed model", n.Load())
	}

	// The earlier run ran a different model for each: the first craft in
	// CraftNames order that ran a listed one decides for all.
	for _, tc := range []struct{ coder, want string }{{cheapModel, cheapModel}, {unlistedModel, dearModel}} {
		r, _ := listRun(t, c, base)
		follow(t, r, runstore.Record{Stages: []runstore.StageTiming{
			{Name: "implement", Model: tc.coder}, {Name: "review", Model: dearModel}}})
		bootstrap(t, r)
		for _, name := range config.CraftNames {
			wantChoice(t, r, name, tc.want, runstore.ChoiceKept)
		}
	}
}

// The price list of an unset require_zdr is the zero-retention endpoints.
func TestListedModelsArePricedWithZeroRetention(t *testing.T) {
	flat := func(tag, p string) string {
		return fmt.Sprintf(`{"data":{"endpoints":[{"tag":%q,"pricing":{"prompt":%q,"completion":%q}}]}}`, tag, p, p)
	}
	bodies := map[string]string{
		"/v1/models/" + dearModel + "/endpoints":  flat("keeps-none", "0.000002"),
		"/v1/models/" + cheapModel + "/endpoints": flat("keeps", "0.000001"),
		"/v1/endpoints/zdr":                       `{"data":[{"model_id":"` + dearModel + `","tag":"keeps-none"}]}`,
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, bodies[r.URL.Path]) }))
	defer s.Close()
	r, log := listRun(t, coderList(), s.URL)
	p := priceRoute(s.URL, "vendor/*")
	p.RequireZDR = nil
	r.d.Providers = map[string]config.ModelProvider{"openrouter": p}
	bootstrap(t, r)
	wantChoice(t, r, config.CraftCoder, dearModel, runstore.ChoicePricesUnread)
	if !strings.Contains(log.String(), "no priced endpoint with zero retention") {
		t.Errorf("the log does not name the cause:\n%s", log)
	}
}

const otherModel = "vendor/other"

// The first-line review picks first and the senior review from what is left.
func TestSeniorReviewSkipsTheFirstLineModel(t *testing.T) {
	list := func(ids ...string) config.Craft {
		return config.Craft{Model: ids[0], Models: config.NewModelList(ids...)}
	}
	prices := map[string]string{dearModel: "0.000003", otherModel: "0.000002", cheapModel: "0.000001", routedModel: "0.000001"}
	kept := func(coder, senior string) *runstore.Record {
		return &runstore.Record{Stages: []runstore.StageTiming{{Name: "implement", Model: coder}, {Name: "review", Model: senior}}}
	}
	for name, tc := range map[string]struct {
		crafts  config.Crafts
		l1      string
		off     bool
		unread  bool
		earlier *runstore.Record
		vision  string // the vision model of a run whose task names an image
		routed  bool   // routing.claude sends claude-sonnet-5-5 to OpenRouter
		noSkip  bool   // the senior review's first choice stands
		first   string // what level 1 runs
		senior  string
		reason  string
	}{
		"the same list": {crafts: config.Crafts{Coder: list(dearModel, cheapModel, otherModel), SeniorReview: list(dearModel, cheapModel, otherModel)},
			first: cheapModel, senior: otherModel, reason: runstore.ChoiceCheapest},
		"overlapping lists": {crafts: config.Crafts{Coder: list(otherModel, cheapModel), SeniorReview: list(dearModel, cheapModel)},
			first: cheapModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"the review craft's own list": {crafts: config.Crafts{Coder: list(dearModel, otherModel), Review: list(otherModel, cheapModel), SeniorReview: list(cheapModel, dearModel)},
			first: cheapModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"the level's own model": {crafts: config.Crafts{Coder: list(dearModel, otherModel), SeniorReview: list(cheapModel, dearModel)}, l1: cheapModel,
			first: cheapModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"a fixed coder": {crafts: config.Crafts{Coder: config.Craft{Model: cheapModel}, SeniorReview: list(cheapModel, dearModel)},
			first: cheapModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"prices unread": {crafts: config.Crafts{Coder: list(dearModel, cheapModel), SeniorReview: list(dearModel, otherModel)}, unread: true,
			first: dearModel, senior: otherModel, reason: runstore.ChoicePricesUnread},
		"a kept model collides": {crafts: config.Crafts{Coder: list(dearModel, cheapModel), SeniorReview: list(otherModel, dearModel, cheapModel)}, earlier: kept(dearModel, dearModel),
			first: dearModel, senior: cheapModel, reason: runstore.ChoiceCheapest},
		"the same list, each keeps its own": {crafts: config.Crafts{Coder: list(dearModel, cheapModel, otherModel), SeniorReview: list(dearModel, cheapModel, otherModel)}, earlier: kept(cheapModel, dearModel),
			first: cheapModel, senior: dearModel, reason: runstore.ChoiceKept},
		"the review craft's fixed model": {crafts: config.Crafts{Coder: config.Craft{Model: cheapModel}, Review: config.Craft{Model: otherModel}, SeniorReview: list(cheapModel, otherModel, dearModel)}, noSkip: true,
			first: otherModel, senior: cheapModel, reason: runstore.ChoiceCheapest},
		"the review craft's fixed model, two listed": {crafts: config.Crafts{Coder: config.Craft{Model: cheapModel}, Review: config.Craft{Model: otherModel}, SeniorReview: list(cheapModel, otherModel)}, noSkip: true,
			first: otherModel, senior: cheapModel, reason: runstore.ChoiceCheapest},
		"level 1 moves off the senior's model to read an image": {crafts: config.Crafts{Coder: config.Craft{Model: cheapModel}, SeniorReview: list(cheapModel, otherModel)}, vision: otherModel, noSkip: true,
			first: otherModel, senior: cheapModel, reason: runstore.ChoiceCheapest},
		"level 1 moves onto the senior's model to read an image": {crafts: config.Crafts{Coder: config.Craft{Model: cheapModel}, SeniorReview: list(dearModel, otherModel)}, vision: otherModel,
			first: otherModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"level 1 is routed onto the senior's model": {crafts: config.Crafts{Coder: config.Craft{Model: "claude-sonnet-5-5"}, SeniorReview: list(dearModel, routedModel)}, routed: true,
			first: routedModel, senior: dearModel, reason: runstore.ChoiceCheapest},
		"level 1 off": {crafts: config.Crafts{Coder: list(dearModel, cheapModel), SeniorReview: list(dearModel, cheapModel)}, off: true,
			first: "", senior: cheapModel, reason: runstore.ChoiceCheapest},
	} {
		for _, engine := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, engine %v", name, engine), func(t *testing.T) {
				if engine && tc.l1 != "" {
					t.Skip("an engine overwrites the level's own model")
				}
				p := prices
				if tc.unread {
					p = nil
				}
				base, _ := priceServer(t, p)
				r, log := listRun(t, tc.crafts, base)
				if engine {
					in := map[string]config.Craft{config.CraftCoder: tc.crafts.Coder, config.CraftSeniorReview: tc.crafts.SeniorReview}
					if tc.crafts.Review.Model != "" {
						in[config.CraftReview] = tc.crafts.Review
					}
					r.projPolicy = engineNode(config.Engines{"V8": {Crafts: in}}, &config.LayerEngine{Default: "V8"})
				}
				r.cfg.Agent.FirstLineReview = config.FirstLineOn
				if tc.off {
					r.cfg.Agent.FirstLineReview = config.FirstLineAuto
				}
				if tc.l1 != "" {
					r.cfg.Agent.Levels.L1 = &config.LevelSetting{Model: tc.l1}
				}
				if tc.earlier != nil {
					follow(t, r, *tc.earlier)
				}
				if tc.vision != "" {
					r.cfg.Agent.Models.Vision, r.spec.Task = tc.vision, "match design/banner.png"
				}
				if tc.routed {
					p := priceRoute(base, routedModel)
					p.AllowDataTo = []string{"*"}
					r.d.Providers["claude"] = p
					r.projPolicy.policy.Routing = &config.Routing{Claude: &config.RoutingClaude{Via: config.RouteOpenRouter, Models: []string{"claude-sonnet-5-5"}}}
				}
				bootstrap(t, r)
				if r.levels.L1.On == tc.off || r.levels.L1.Model != tc.first {
					t.Errorf("level 1 = %+v, want %q", r.levels.L1, tc.first)
				}
				if got := r.stageModel("review"); got != tc.senior {
					t.Errorf("the senior review runs %q, want %q", got, tc.senior)
				}
				wantChoice(t, r, config.CraftSeniorReview, tc.senior, tc.reason)
				// The security review follows the senior review.
				wantChoice(t, r, config.CraftSecurityReview, tc.senior, tc.reason)
				if c := r.rec.ModelChoices[config.CraftSeniorReview]; len(c.Candidates) != len(tc.crafts.SeniorReview.Models.IDs()) {
					t.Errorf("candidates = %+v, want the whole list", c.Candidates)
				}
				if want := !tc.off && !tc.noSkip; strings.Contains(log.String(), "left_to_first_line_review="+tc.first) != want {
					t.Errorf("the log names a skipped model: want %v\n%s", want, log)
				}
			})
		}
	}
}

func TestSeniorReviewWithNothingLeftIsRefused(t *testing.T) {
	base, _ := priceServer(t, twoPrices)
	for name, senior := range map[string]config.Craft{
		"a fixed model": {Model: cheapModel},
		"a list of one": {Model: cheapModel, Models: config.NewModelList(cheapModel)},
	} {
		t.Run(name, func(t *testing.T) {
			c := coderList()
			c.SeniorReview = senior
			r, _ := listRun(t, c, base)
			r.cfg.Agent.FirstLineReview = config.FirstLineOn
			err := r.resolvePolicy(t.Context(), r.cfg)
			if err == nil || !strings.Contains(err.Error(), "may not run the same model as level 1") {
				t.Errorf("err = %v, want the level guard's refusal", err)
			}
		})
	}
}

// With no list the level guard alone decides, on the models the levels run: a
// review craft of its own keeps level 1 apart from a senior review on the
// coder's model, and does not where it is the senior review's.
func TestFixedModelsMeetTheLevelGuardAsTheyRun(t *testing.T) {
	fixed := func(m string) config.Craft { return config.Craft{Model: m} }
	for name, tc := range map[string]struct {
		review, senior string
		refused        bool
	}{
		"the senior review on the coder's":    {review: otherModel, senior: cheapModel},
		"the senior review on level 1's":      {review: otherModel, senior: otherModel, refused: true},
		"all on the coder's":                  {senior: cheapModel, refused: true},
		"the senior review on one of its own": {review: otherModel, senior: dearModel},
	} {
		for _, engine := range []bool{false, true} {
			c := config.Crafts{Coder: fixed(cheapModel), Review: fixed(tc.review), SeniorReview: fixed(tc.senior)}
			r, _ := listRun(t, c, "http://127.0.0.1:0")
			if engine {
				in := map[string]config.Craft{config.CraftCoder: c.Coder, config.CraftSeniorReview: c.SeniorReview}
				if tc.review != "" {
					in[config.CraftReview] = c.Review
				}
				r.projPolicy = engineNode(config.Engines{"V8": {Crafts: in}}, &config.LayerEngine{Default: "V8"})
			}
			r.cfg.Agent.FirstLineReview = config.FirstLineOn
			err := r.resolvePolicy(t.Context(), r.cfg)
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "may not run the same model as level 1") {
					t.Errorf("%s, engine %v: err = %v, want the level guard's refusal", name, engine, err)
				}
				continue
			}
			if err != nil || r.levels.L1.Model != tc.review || r.levels.L2.Model != tc.senior {
				t.Errorf("%s, engine %v: levels %+v, err %v; want %s and %s", name, engine, r.levels, err, tc.review, tc.senior)
			}
		}
	}
}
