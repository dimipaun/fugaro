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
