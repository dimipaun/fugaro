package runstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/driver"
	"gocloud.dev/blob/memblob"
	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/triage"
	"github.com/dimipaun/fugaro/internal/verify"
)

var ctx = context.Background()

const runID = "20260926-221530-abcd"

func newStore(t *testing.T) *Store {
	t.Helper()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	return Open(b, "acme-app", runID)
}

func TestTaskRoundTrip(t *testing.T) {
	s := newStore(t)
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Task: "do it"}
	if err := s.WriteTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadTask(ctx)
	if err != nil || got.Task != "do it" || got.Repo != "acme/app" {
		t.Fatalf("ReadTask = %+v, %v", got, err)
	}
}

func TestRecordRoundTripAndNotFound(t *testing.T) {
	s := newStore(t)
	if _, err := s.ReadRecord(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadRecord on an empty store err = %v, want ErrNotFound", err)
	}
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		Verify: []verify.Record{{N: 1, Kind: verify.KindTest, Passed: true}}, StartedAt: time.Now().UTC()}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || got.Status != StatusSucceeded || len(got.Verify) != 1 {
		t.Fatalf("ReadRecord = %+v, %v", got, err)
	}
}

func TestRecordRoundTripsOAuthAccount(t *testing.T) {
	s := newStore(t)
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), OAuthAccount: "acme-personal"}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || got.OAuthAccount != "acme-personal" {
		t.Fatalf("ReadRecord oauth_account = %+v, %v", got, err)
	}

	// Empty is omitted, like Workflow's own omitempty convention.
	data, err := json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "oauth_account") {
		t.Fatalf("empty OAuthAccount encoded: %s", data)
	}

	// A record written before this field existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.OAuthAccount != "" {
		t.Fatalf("old record = %+v, %v", got, err)
	}
}

// TestRecordRoundTripsNeedsGuidance is the field LV5.2 adds
// (docs/rigor-modes/levels-implementation-plan.md): a run whose agent asked a
// question it may not settle stops a draft with needs_guidance set, and the
// record it writes is the one every reader reads back — the field beside the
// outcome and not a second ending, additive, so an old record still parses and
// the format's version stays 1.
//
// Mutation: drop the field from Record, and the value is lost on the way
// through the store — the listing and the console have nothing to read.
func TestRecordRoundTripsNeedsGuidance(t *testing.T) {
	s := newStore(t)
	rec := &Record{Version: 1, RunID: runID, Status: StatusFailed, Stage: "writeback",
		Outcome: OutcomeDraft, Reason: "the agent's hand-back asks for guidance", NeedsGuidance: true,
		StartedAt: time.Now().UTC()}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || !got.NeedsGuidance || got.Outcome != OutcomeDraft {
		t.Fatalf("ReadRecord needs_guidance = %v (outcome %s), %v; want the flag beside the draft", got.NeedsGuidance, got.Outcome, err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"needs_guidance":true`) {
		t.Fatalf("the record a guidance run writes does not encode the flag: %s", data)
	}

	// Empty is omitted, like the flags beside it.
	data, err = json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "needs_guidance") {
		t.Fatalf("a run that asked nothing encoded the field: %s", data)
	}

	// A record written before this field existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.NeedsGuidance || got.Version != 1 {
		t.Fatalf("old record = %+v, %v; want no flag and version 1", got, err)
	}
}

// TestStageAccountsIsAdditive is D876's own compatibility claim (spec §11.5 of
// docs/accounts-add): the record gains a second, new field beside the scalar it
// already has, so a record written before it decodes unchanged, the format's
// version does not move, an empty map is omitted rather than written as an empty
// object, and oauth_account keeps the meaning it had — the account the run used
// last, never a stage's.
func TestStageAccountsIsAdditive(t *testing.T) {
	s := newStore(t)
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(),
		// The run used team-a last (the review stage's own override, and the
		// account the run ended on), while implement ran on the project
		// default: the two fields answer two different questions and both are
		// kept.
		OAuthAccount:  "team-a",
		StageAccounts: map[string]string{"implement": "team-b", "review": "team-a"},
	}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.StageAccounts, rec.StageAccounts) {
		t.Fatalf("ReadRecord stage_accounts = %+v, want %+v", got.StageAccounts, rec.StageAccounts)
	}
	if got.OAuthAccount != "team-a" {
		t.Errorf("oauth_account = %q, want the account the run used last (team-a): the per-stage answer is stage_accounts' and not this field's", got.OAuthAccount)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1: the field is additive", got.Version)
	}

	// Empty is omitted, like oauth_account's own convention: a run that
	// recorded no per-stage account writes the record it always wrote.
	data, err := json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "stage_accounts") {
		t.Fatalf("an empty StageAccounts encoded the field: %s", data)
	}

	// A record written before this field existed still parses, version and
	// all, and carries no map.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","oauth_account":"team-a","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("old record: %v", err)
	}
	if got.StageAccounts != nil {
		t.Errorf("old record stage_accounts = %+v, want none", got.StageAccounts)
	}
	if got.OAuthAccount != "team-a" || got.Version != 1 {
		t.Errorf("old record = %+v, want its own oauth_account and version 1", got)
	}
}

// TestRecordRoundTripsToleratedFindings: what a mode let through survives the
// round trip — the findings themselves, with the count, and not only the
// number reviews carries (docs/rigor-modes T3.4, D9, F19) — and a record
// written before the field existed still decodes, which is the compatibility
// claim the unchanged version rests on.
func TestRecordRoundTripsToleratedFindings(t *testing.T) {
	s := newStore(t)
	tolerated := NewTolerated([]ToleratedFinding{
		{Title: "the retry loop has no backoff", Mode: rigor.Startup, Likelihood: 1, Impact: 3, FixCost: 2, Class: rigor.Correctness},
		{Title: "a long comment restates the function", Mode: rigor.Startup, Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Cosmetic},
	})
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), Tolerated: tolerated}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Tolerated, tolerated) {
		t.Fatalf("ReadRecord tolerated = %+v, want %+v", got.Tolerated, tolerated)
	}
	// The label is the score's, and the entry is bounded: the word a reader
	// sees is the one the axes derive, whatever a caller put beside them.
	if got.Tolerated.Findings[0].Label != rigor.Nit || got.Tolerated.Findings[1].Label != rigor.Low {
		t.Errorf("labels = %q, %q, want nit and low", got.Tolerated.Findings[0].Label, got.Tolerated.Findings[1].Label)
	}
	if got.Tolerated.Total != 2 || len(got.Tolerated.Findings) != 2 {
		t.Errorf("tolerated = %+v, want 2 findings and a total of 2", got.Tolerated)
	}

	// Empty is omitted, so a run that tolerated nothing writes the record it
	// always wrote rather than an empty block.
	data, err := json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "tolerated") {
		t.Fatalf("a run that tolerated nothing encoded the field: %s", data)
	}

	// A record written before this field existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"reviews":[{"round":2,"verdict":"changes","findings":2}],"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.Tolerated != nil {
		t.Fatalf("old record = %+v, %v, want no tolerated block", got, err)
	}
	if len(got.Reviews) != 1 || got.Reviews[0].Findings != 2 {
		t.Fatalf("old record reviews = %+v, want the round it always carried", got.Reviews)
	}
}

// TestRecordRoundTripsChainRaises is the raise entry's own round trip
// (docs/run-limit-carry-over L9, D1061): a raise a launcher made on the chain
// this run began — who, when, why, and each dimension's figure before and
// after — survives as the root run's own block, the member is the wire name a
// reader outside this binary reads, the field is additive (the version does
// not move, an empty list is omitted, and a record written before it existed
// decodes unchanged), and the figures are the dimension's own unit on both
// sides of the write.
func TestRecordRoundTripsChainRaises(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	raises := []ChainRaise{{
		By: "someone@example.com", At: at, Reason: "the senior review round needs one more pass",
		Limits: []ChainRaiseLimit{
			{Dimension: USD, From: 4_000_000, To: 6_000_000},
			{Dimension: Time, From: 2700, To: 5400},
		},
	}}
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), ChainRaises: raises}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ChainRaises, raises) {
		t.Fatalf("ReadRecord chain_raises = %+v, want %+v", got.ChainRaises, raises)
	}
	// The units are the dimension's own, which is the unit the chain's reader
	// prints and the launch reply carries (L6, L7): micro-dollars for the
	// money, seconds for the wall time.
	if got.ChainRaises[0].Limits[0].From != 4_000_000 || got.ChainRaises[0].Limits[0].To != 6_000_000 {
		t.Errorf("the money figures = %+v, want micro-dollars", got.ChainRaises[0].Limits[0])
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1: the field is additive", got.Version)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"chain_raises"`) {
		t.Fatalf("a record with a raise does not encode the member a reader looks for: %s", data)
	}

	// Empty is omitted, so a chain nobody raised writes the record it always
	// wrote rather than an empty list.
	data, err = json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "chain_raises") {
		t.Fatalf("a record with no raise encoded the field: %s", data)
	}

	// A record written before this field existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.ChainRaises != nil {
		t.Fatalf("old record = %+v, %v, want no raise block", got, err)
	}
}

// TestPlanBlockRoundTrips: the plan the runner resolved survives the round trip
// — one entry per step of the loop after implement, its kind and the rounds
// resolved for it (docs/review-levels-ab-jobmax V1.3) — because it is the only
// place a reader outside the runner finds a review level's cap: the resolution
// reads the recipe's text, the configuration and the rigor mode, none of which
// the record keeps.
func TestPlanBlockRoundTrips(t *testing.T) {
	s := newStore(t)
	plan := &PlanRecord{Steps: []PlanStepRecord{
		{Kind: "first_line", Rounds: 3},
		{Kind: "review", Rounds: 2},
		{Kind: "adversarial", Rounds: 2},
	}}
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), Plan: plan}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Plan, plan) {
		t.Fatalf("ReadRecord plan = %+v, want %+v", got.Plan, plan)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1: the field is additive", got.Version)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"plan"`) {
		t.Fatalf("a run with a plan does not encode the block a reader looks for: %s", data)
	}

	// Absent rather than an empty block for a run that built none, so a reader
	// can tell a mode: review run from one whose plan is empty.
	data, err = json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "plan") {
		t.Fatalf("a record with no plan encoded the field: %s", data)
	}

	// A record written before this field existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.Plan != nil {
		t.Fatalf("old record = %+v, %v, want no plan block", got, err)
	}
}

// TestNewToleratedBoundsWhatItStores: the record is a small object every
// listing reads, so the block is bounded — the list at MaxTolerated, each
// title at MaxToleratedTitle — and Total says how many the mode really
// tolerated, so a capped list is never presented as the whole one. An entry
// the record cannot read is not stored at all.
func TestNewToleratedBoundsWhatItStores(t *testing.T) {
	var many []ToleratedFinding
	for i := 0; i < MaxTolerated+5; i++ {
		many = append(many, ToleratedFinding{Title: "a finding", Mode: rigor.Pro, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness})
	}
	tf := NewTolerated(many)
	if len(tf.Findings) != MaxTolerated || tf.Total != MaxTolerated+5 {
		t.Fatalf("NewTolerated = %d findings, total %d, want %d and %d", len(tf.Findings), tf.Total, MaxTolerated, MaxTolerated+5)
	}

	long := strings.Repeat("x", MaxToleratedTitle+50)
	tf = NewTolerated([]ToleratedFinding{{Title: long, Mode: rigor.Pro, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}})
	if got := len([]rune(tf.Findings[0].Title)); got != MaxToleratedTitle {
		t.Errorf("title length = %d, want %d", got, MaxToleratedTitle)
	}

	for _, tc := range []struct {
		name string
		f    ToleratedFinding
	}{
		{"no title", ToleratedFinding{Mode: rigor.Pro, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}},
		{"no mode", ToleratedFinding{Title: "t", Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}},
		{"a mode outside the vocabulary", ToleratedFinding{Title: "t", Mode: rigor.Rigor("paranoid"), Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}},
		{"an unscored finding", ToleratedFinding{Title: "t", Mode: rigor.Pro, Class: rigor.Correctness}},
		{"a class outside the vocabulary", ToleratedFinding{Title: "t", Mode: rigor.Pro, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Class("style")}},
	} {
		if tf := NewTolerated([]ToleratedFinding{tc.f}); tf != nil {
			t.Errorf("%s: NewTolerated = %+v, want nil", tc.name, tf)
		}
	}
	if tf := NewTolerated(nil); tf != nil {
		t.Errorf("NewTolerated(nil) = %+v, want nil", tf)
	}
}

// TestRecordRoundTripsAcceptedFindings: what a stop accepted survives the round
// trip with the two facts a tolerated entry does not carry — the round it was
// left by and the half of the stop rule that ended the run (the owner's ruling
// of 2026-11-08) — so a reader can tell a run merged at its time threshold from
// one whose review let the finding go. A record written before the field
// existed still decodes, which is what the unchanged version rests on.
func TestRecordRoundTripsAcceptedFindings(t *testing.T) {
	s := newStore(t)
	accepted := NewAccepted(rigor.Startup, 3, StopTimeThreshold, []ToleratedFinding{
		{Title: "the retry loop has no backoff", Mode: rigor.Startup, Likelihood: 3, Impact: 3, FixCost: 2, Class: rigor.Correctness},
	})
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), Accepted: accepted}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Accepted, accepted) {
		t.Fatalf("ReadRecord accepted = %+v, want %+v", got.Accepted, accepted)
	}
	if got.Accepted.At != StopTimeThreshold || got.Accepted.Round != 3 || got.Accepted.Total != 1 {
		t.Errorf("accepted = %+v, want round 3 at the time threshold", got.Accepted)
	}
	if got.Accepted.Findings[0].Label != rigor.Medium {
		t.Errorf("the accepted finding's label = %q, want the word its score reads", got.Accepted.Findings[0].Label)
	}
	data, err := json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "accepted") {
		t.Fatalf("a run that accepted nothing encoded the field: %s", data)
	}
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"draft","cost_usd":1,"tolerated":{"findings":[{"title":"t","mode":"pro","likelihood":1,"impact":1,"fix_cost":1,"class":"correctness","label":"nit"}],"total":1,"truncated":false},"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.Accepted != nil {
		t.Fatalf("old record = %+v, %v, want no accepted block", got, err)
	}
	if got.Tolerated == nil || got.Tolerated.Total != 1 {
		t.Fatalf("old record tolerated = %+v, want the block it carried", got.Tolerated)
	}
}

// TestNewAcceptedBoundsWhatItStores: the block is built from a stop's own
// answer and stores nothing a caller cannot have answered — a round the run
// numbered from 1, one of the two halves of the stop rule, and a finding
// Tolerated's own rules accept — so a record cannot claim an acceptance that
// never happened. Everything else is nil, the way a run that accepted nothing
// writes no block at all.
func TestNewAcceptedBoundsWhatItStores(t *testing.T) {
	entry := ToleratedFinding{Title: "t", Mode: rigor.Startup, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}
	ac := NewAccepted(rigor.Startup, 1, StopRoundsSpent, []ToleratedFinding{entry})
	if ac == nil || ac.At != StopRoundsSpent || ac.Mode != rigor.Startup || ac.Round != 1 || ac.Total != 1 || len(ac.Findings) != 1 {
		t.Fatalf("NewAccepted = %+v, want the round it was given", ac)
	}
	for _, tc := range []struct {
		name   string
		mode   rigor.Rigor
		round  int
		at     string
		findng []ToleratedFinding
	}{
		{"no findings", rigor.Startup, 1, StopRoundsSpent, nil},
		{"a round the run never had", rigor.Startup, 0, StopRoundsSpent, []ToleratedFinding{entry}},
		{"a half of the rule that does not exist", rigor.Startup, 1, "whenever", []ToleratedFinding{entry}},
		{"a finding NewTolerated refuses", rigor.Startup, 1, StopTimeThreshold, []ToleratedFinding{{Title: "", Mode: rigor.Startup, Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}}},
	} {
		if got := NewAccepted(tc.mode, tc.round, tc.at, tc.findng); got != nil {
			t.Errorf("%s: NewAccepted = %+v, want nil", tc.name, got)
		}
	}
}

// TestRecordWithoutTriageIsByteIdentical: a run that triaged nothing writes the
// record it always wrote. Neither block is written when it holds nothing, so
// the bytes of a record with no triage are the bytes of one whose two blocks
// are the nil NewTriage and NewDeferred answer an empty input — which is what
// keeps the format's version at 1 (F10, D1850) — and a record written before
// the fields existed still decodes, carrying neither.
func TestRecordWithoutTriageIsByteIdentical(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 9, 26, 22, 15, 30, 0, time.UTC)
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: at}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	empty := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: at, Triage: NewTriage(nil), Deferred: NewDeferred(nil)}
	emptyData, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, emptyData) {
		t.Fatalf("a run that triaged nothing wrote %s, want the record it always wrote %s", emptyData, data)
	}
	if strings.Contains(string(data), "triage") || strings.Contains(string(data), "deferred") {
		t.Fatalf("a run that triaged nothing encoded a block: %s", data)
	}

	// A record written before the fields existed still parses, without either.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Triage != nil || got.Deferred != nil {
		t.Fatalf("old record = %+v, want no triage and no deferred block", got)
	}
	if got.Version != 1 {
		t.Errorf("old record version = %d, want 1: both blocks are additive", got.Version)
	}
}

// TestTriageBlockRoundTrips: a round's placements and the deferrals that took
// effect survive the round trip — the round, the mode reached at it, the level
// whose findings they were, the account and the model that served the call, the
// failure fact a call that could not be read leaves, and one entry per finding
// with the source that placed it — so the judgment can be checked and tuned
// after the job and the pull request are gone (spec acceptance 3, D1850). The
// keys are the ones a follow-up task carries (T-TR4, T-TR10).
func TestTriageBlockRoundTrips(t *testing.T) {
	s := newStore(t)
	tr := NewTriage([]TriageRound{
		{
			Round: 1, Mode: rigor.Startup, Level: policy.LevelL2, Account: "team-a", Model: "claude-opus-5-5",
			Entries: []TriageEntry{
				{Index: 0, Key: "9f2a1c", Verdict: VerdictDefer, Reason: "doc drift, not the main path", Group: "docs", Source: TriageSourceAgent},
				{Index: 1, Key: "3b7e05", Verdict: VerdictBlock, Reason: "the build breaks on the new import", Source: TriageSourceAgent},
			},
		},
		{
			Round: 2, Mode: rigor.Pro, Level: policy.LevelL3, Failed: true,
			Entries: []TriageEntry{
				{Index: 0, Key: "3b7e05", Verdict: VerdictBlock, Reason: "the triage call failed, so this one blocks", Source: TriageSourceFailSafe},
			},
		},
	})
	deferred := NewDeferred([]DeferredFinding{
		{Key: "9f2a1c", Summary: "a long comment restates the function", Reason: "doc drift, not the main path", Group: "docs", Source: TriageSourceAgent},
		{Key: "5c1d20", Summary: "the retry loop has no backoff", Reason: "the mode's table tolerates this finding", Source: TriageSourceTable},
	})
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), Triage: tr, Deferred: deferred}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Triage, tr) {
		t.Fatalf("ReadRecord triage = %+v, want %+v", got.Triage, tr)
	}
	if !reflect.DeepEqual(got.Deferred, deferred) {
		t.Fatalf("ReadRecord deferred = %+v, want %+v", got.Deferred, deferred)
	}
	// The facts a reader routes on are the ones the round was given: the mode
	// reached at it and the level whose findings they were, the two the persona
	// and the level rules are read from (D1847, F14).
	second := got.Triage.Rounds[1]
	if !second.Failed || second.Mode != rigor.Pro || second.Level != policy.LevelL3 || second.Round != 2 {
		t.Errorf("round 2 = %+v, want the failed level 3 round at pro", second)
	}
	if got.Deferred.Total != 2 || len(got.Deferred.Findings) != 2 {
		t.Errorf("deferred = %+v, want 2 findings and a total of 2", got.Deferred)
	}
	if got.Deferred.Findings[1].Source != TriageSourceTable {
		t.Errorf("the tolerated finding's deferral source = %q, want the table's", got.Deferred.Findings[1].Source)
	}
}

// TestNewTriageBoundsWhatItStores: the block is the run's log of what a judge
// placed, and the record is a small object every listing reads, so it is
// bounded — the rounds at MaxTriageRounds, one round's entries at
// MaxTriageEntries with the round's Total saying how many it really read, the
// judge's reason and the group key at MaxTriageLine — and
// a round a reader cannot place is not stored at all: one the run never
// numbered, or one whose mode or level is outside its vocabulary. An entry the
// record cannot read is dropped from its round rather than stored — an index
// below 0 included, which the schema refuses and internal/triage's own reader
// does too, so a constructor that kept one would hand a reader a record its own
// published schema rejects — and a block holding nothing is nil, the way a run
// that triaged nothing writes none.
func TestNewTriageBoundsWhatItStores(t *testing.T) {
	entry := TriageEntry{Key: "9f2a1c", Verdict: VerdictDefer, Reason: "doc drift", Source: TriageSourceAgent}
	round := TriageRound{Round: 1, Mode: rigor.Startup, Level: policy.LevelL2, Entries: []TriageEntry{entry}}
	tr := NewTriage([]TriageRound{round})
	if tr == nil || len(tr.Rounds) != 1 || len(tr.Rounds[0].Entries) != 1 {
		t.Fatalf("NewTriage = %+v, want the round it was given", tr)
	}
	// Entries is always a list: a round with nothing to place carries [], never
	// null, which a reader would have to tell from an absent member.
	if tr := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Startup, Level: policy.LevelL1}}); tr == nil || tr.Rounds[0].Entries == nil {
		t.Errorf("NewTriage = %+v, want an empty entries list rather than null", tr)
	}

	long := strings.Repeat("x", MaxTriageLine+50)
	tr = NewTriage([]TriageRound{{Round: 1, Mode: rigor.Startup, Level: policy.LevelL1,
		Entries: []TriageEntry{{Key: "k", Verdict: VerdictBlock, Reason: long, Group: long, Source: TriageSourceTable}}}})
	if got := len([]rune(tr.Rounds[0].Entries[0].Reason)); got != MaxTriageLine {
		t.Errorf("reason length = %d, want %d", got, MaxTriageLine)
	}
	if got := len([]rune(tr.Rounds[0].Entries[0].Group)); got != MaxTriageLine {
		t.Errorf("group length = %d, want %d", got, MaxTriageLine)
	}

	var many []TriageRound
	for i := 0; i < MaxTriageRounds+5; i++ {
		many = append(many, TriageRound{Round: 1, Mode: rigor.Pro, Level: policy.LevelL2})
	}
	if tr := NewTriage(many); len(tr.Rounds) != MaxTriageRounds {
		t.Errorf("NewTriage = %d rounds, want %d", len(tr.Rounds), MaxTriageRounds)
	}
	var entries []TriageEntry
	for i := 0; i < MaxTriageEntries+5; i++ {
		entries = append(entries, entry)
	}
	// The cap cuts the list and Total is what keeps the cut from being silent:
	// a review round's findings are bounded by nothing, so a round that read
	// more than the cap is recorded as its first MaxTriageEntries verdicts and
	// says how many it read, the way the tolerated, accepted and
	// owner-decision lists do.
	if tr := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL2, Entries: entries}}); len(tr.Rounds[0].Entries) != MaxTriageEntries || tr.Rounds[0].Total != MaxTriageEntries+5 {
		t.Errorf("NewTriage = %d entries, total %d, want %d and %d", len(tr.Rounds[0].Entries), tr.Rounds[0].Total, MaxTriageEntries, MaxTriageEntries+5)
	}
	// Total is the constructor's and not the caller's: a round that reported
	// fewer verdicts than it holds would be the same silent truncation.
	if tr := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL1, Entries: []TriageEntry{entry}, Total: 99}}); tr.Rounds[0].Total != 1 {
		t.Errorf("NewTriage total = %d, want the 1 entry it was given", tr.Rounds[0].Total)
	}

	for _, tc := range []struct {
		name string
		r    TriageRound
	}{
		{"a round the run never numbered", TriageRound{Round: 0, Mode: rigor.Pro, Level: policy.LevelL1}},
		{"a mode outside the vocabulary", TriageRound{Round: 1, Mode: rigor.Rigor("paranoid"), Level: policy.LevelL1}},
		{"a level outside the vocabulary", TriageRound{Round: 1, Mode: rigor.Pro, Level: policy.Level("l4")}},
		{"no level", TriageRound{Round: 1, Mode: rigor.Pro}},
	} {
		if got := NewTriage([]TriageRound{tc.r}); got != nil {
			t.Errorf("%s: NewTriage = %+v, want nil", tc.name, got)
		}
	}
	for _, tc := range []struct {
		name string
		e    TriageEntry
	}{
		{"no key", TriageEntry{Verdict: VerdictDefer, Reason: "why", Source: TriageSourceAgent}},
		{"no reason", TriageEntry{Key: "k", Verdict: VerdictDefer, Source: TriageSourceAgent}},
		{"an index below the round", TriageEntry{Index: -1, Key: "k", Verdict: VerdictDefer, Reason: "why", Source: TriageSourceAgent}},
		{"a verdict outside the two", TriageEntry{Key: "k", Verdict: TriageVerdict("maybe"), Reason: "why", Source: TriageSourceAgent}},
		{"a source outside the four", TriageEntry{Key: "k", Verdict: VerdictDefer, Reason: "why", Source: TriageSource("judge")}},
		{"no source", TriageEntry{Key: "k", Verdict: VerdictDefer, Reason: "why"}},
	} {
		got := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL1, Entries: []TriageEntry{tc.e}}})
		if got == nil || len(got.Rounds[0].Entries) != 0 {
			t.Errorf("%s: NewTriage stored the entry: %+v", tc.name, got)
		}
	}
	if tr := NewTriage(nil); tr != nil {
		t.Errorf("NewTriage(nil) = %+v, want nil", tr)
	}
}

// TestNewTriageKeepsACauseOnlyForAFailedRound: the cause is why a round failed
// — or, since a round can be skipped before any call is made, why it did not run
// (TestNewTriageKeepsACauseForASkippedRound) — and the field is the round's own,
// so the two cannot disagree in the record: a round the constructor stored as
// neither carries no cause whatever the caller passed with it, and a cause
// longer than MaxTriageLine is clipped like the reason and the group are. It is
// clipped here as well as where it is read off the call (internal/runner's
// triageCause) because this constructor is what writes the record: a caller that
// handed it a paragraph would otherwise put one in the run's own document, which
// every listing reads.
func TestNewTriageKeepsACauseOnlyForAFailedRound(t *testing.T) {
	answered := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL2, Cause: "a cause on a round that answered"}})
	if answered == nil || answered.Rounds[0].Cause != "" {
		t.Errorf("NewTriage = %+v, want the cause dropped for a round that is not failed", answered)
	}
	long := strings.Repeat("x", MaxTriageLine+50)
	failed := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL2, Failed: true, Cause: long}})
	if failed == nil {
		t.Fatal("NewTriage dropped a round whose call failed")
	}
	if got := len([]rune(failed.Rounds[0].Cause)); got != MaxTriageLine {
		t.Errorf("cause length = %d, want %d", got, MaxTriageLine)
	}
	if !failed.Rounds[0].Failed {
		t.Errorf("the round = %+v, want the failure it was given kept", failed.Rounds[0])
	}
}

// TestNewTriageKeepsACauseForASkippedRound: a skipped round is the other kind
// that carries one — the run made no call at all, and the cause is what the
// report, the stage row and `fugaro diagnose` say in place of a verdict
// (TriageCauseNoAccount) — and it is not a failure, so it stays out of Failed: a
// reader that told the two apart by that field alone would say the call went out
// and broke.
func TestNewTriageKeepsACauseForASkippedRound(t *testing.T) {
	skipped := NewTriage([]TriageRound{{Round: 1, Mode: rigor.Pro, Level: policy.LevelL2, Skipped: true, Cause: TriageCauseNoAccount}})
	if skipped == nil {
		t.Fatal("NewTriage dropped a skipped round")
	}
	if got := skipped.Rounds[0]; got.Cause != TriageCauseNoAccount || !got.Skipped || got.Failed {
		t.Errorf("the round = %+v, want the cause kept on a skipped round and Failed false", got)
	}
}

// TestTriageSkipClauseSaysTheRoundWasNotAsked: the clause the two readers of
// the record write a skipped round in says that triage did not run and why, and
// never that a judge answered nothing: a reader who saw the failure clause over
// such a round would go looking for a call that was never made.
func TestTriageSkipClauseSaysTheRoundWasNotAsked(t *testing.T) {
	for _, tc := range []struct {
		name  string
		level policy.Level
		round int
		cause string
		want  string
	}{
		{"the one cause a skip carries", policy.LevelL2, 1, TriageCauseNoAccount,
			"triage did not run for round 1 of level 2: " + TriageCauseNoAccount},
		// A hand-edited record, or one whose cause a later reader clipped: the
		// clause claims only that triage did not run.
		{"no cause kept", policy.LevelL3, 2, "", "triage did not run for round 2 of level 3"},
		{"a level nobody defined", policy.Level("l9"), 1, TriageCauseNoAccount,
			"triage did not run for round 1: " + TriageCauseNoAccount},
	} {
		if got := TriageSkipClause(tc.level, tc.round, tc.cause); got != tc.want {
			t.Errorf("%s: TriageSkipClause(%q, %d, %q) = %q, want %q", tc.name, tc.level, tc.round, tc.cause, got, tc.want)
		}
	}
	// The two clauses name the same round and must not read alike: one is a call
	// that went out, the other a call that was never made.
	if a, b := TriageFailureClause(policy.LevelL2, 1, TriageCauseNoAnswer), TriageSkipClause(policy.LevelL2, 1, TriageCauseNoAccount); a == b {
		t.Errorf("a failed and a skipped round both read as %q", a)
	}
}

// TestTriageFailureClauseSaysWhatEachCauseIs: the clause two readers of the
// record write a failed round in — the pull request's status section and
// `fugaro diagnose` — is true of the cause it is given, which is the whole of
// why it exists: a judge that answered nothing and a judge whose answer could
// not be read are two different facts, and "the judge did not run" is true of
// neither the second one nor a call a service refused with words of its own.
func TestTriageFailureClauseSaysWhatEachCauseIs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		level policy.Level
		round int
		cause string
		want  string
	}{
		{"an answer the reader refused", policy.LevelL2, 2, TriageCauseUnreadable,
			"the judge's answer for round 2 of level 2 could not be read"},
		{"no words at all", policy.LevelL2, 1, TriageCauseNoAnswer, "the judge did not answer for round 1 of level 2"},
		{"a service's own words", policy.LevelL3, 3, "Invalid API key", "the judge did not answer for round 3 of level 3: Invalid API key"},
		// A record written before the field existed, or a hand-edited one: the
		// round says it bought no verdict and does not say which way, so the
		// clause claims only what both readings share.
		{"a round with no cause kept", policy.LevelL2, 1, "", "the judge did not answer for round 1 of level 2"},
		// A level a hand-edited record invented: the clause names the round and
		// claims nothing about a level it cannot read.
		{"a level nobody defined", policy.Level("l9"), 1, TriageCauseNoAnswer, "the judge did not answer for round 1"},
		{"no level at all", "", 1, TriageCauseNoAnswer, "the judge did not answer for round 1"},
	} {
		if got := TriageFailureClause(tc.level, tc.round, tc.cause); got != tc.want {
			t.Errorf("%s: TriageFailureClause(%q, %d, %q) = %q, want %q", tc.name, tc.level, tc.round, tc.cause, got, tc.want)
		}
	}
	// Both levels number a round 1 (D1847), so the level is the whole of what
	// tells the two rounds apart in the one line a reader gets: a clause
	// spelling the number alone would say the same sentence twice about two
	// different judges.
	first, second := TriageFailureClause(policy.LevelL1, 1, TriageCauseNoAnswer), TriageFailureClause(policy.LevelL2, 1, TriageCauseNoAnswer)
	if first == second {
		t.Errorf("both levels' first rounds read as %q, want two clauses a reader can tell apart", first)
	}
}

// TestTriageSourcesCoverTheStagesVocabulary: the record's four sources hold
// internal/triage's three, spelled the same way, and add the cap's. The two
// vocabularies are separate declarations — the record restates the stage's
// rather than importing it, because it holds one value the stage's does not
// (D1858) — so nothing but this test stops them drifting: NewTriage and
// NewDeferred drop an unrecognised source rather than failing, so a spelling
// changed on one side alone would silently empty the other's records instead of
// breaking a build.
//
// The cap's source is asserted to be outside the stage's vocabulary, which is
// what makes the record's set the larger one rather than a restatement.
func TestTriageSourcesCoverTheStagesVocabulary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stage  triage.Source
		record TriageSource
	}{
		{"a judge's own verdict", triage.SourceAgent, TriageSourceAgent},
		{"the table's own call", triage.SourceTable, TriageSourceTable},
		{"the failed call's fallback", triage.SourceFailSafe, TriageSourceFailSafe},
	} {
		if TriageSource(tc.stage) != tc.record {
			t.Errorf("%s: the record spells it %q and internal/triage spells it %q", tc.name, tc.record, tc.stage)
		}
		if !knownSource(TriageSource(tc.stage)) {
			t.Errorf("%s: the record does not know internal/triage's %q", tc.name, tc.stage)
		}
	}
	if !knownSource(TriageSourceCap) {
		t.Errorf("the record does not know its own cap source %q", TriageSourceCap)
	}
	for _, s := range []triage.Source{triage.SourceAgent, triage.SourceTable, triage.SourceFailSafe} {
		if TriageSource(s) == TriageSourceCap {
			t.Errorf("the cap's source %q is internal/triage's %q: it is the record's own", TriageSourceCap, s)
		}
	}
}

// TestNewDeferredBoundsWhatItStores: the deferred block holds the findings
// whose deferral took effect and is what a follow-up is filed from, so it is
// bounded the way the tolerated block is — the list at MaxDeferred, the
// finding's summary at MaxToleratedTitle, the reason and the group at
// MaxTriageLine — and an entry a follow-up cannot be built from is not stored:
// one with no key to name it by, no summary to carry, no reason to print, or a
// source outside the four. An empty block is nil.
func TestNewDeferredBoundsWhatItStores(t *testing.T) {
	entry := DeferredFinding{Key: "9f2a1c", Summary: "a long comment restates the function", Reason: "doc drift", Source: TriageSourceTable}
	df := NewDeferred([]DeferredFinding{entry})
	if df == nil || df.Total != 1 || len(df.Findings) != 1 {
		t.Fatalf("NewDeferred = %+v, want the finding it was given", df)
	}

	long := strings.Repeat("x", MaxToleratedTitle+50)
	df = NewDeferred([]DeferredFinding{{Key: "k", Summary: long, Reason: long, Group: long, Source: TriageSourceCap}})
	if got := len([]rune(df.Findings[0].Summary)); got != MaxToleratedTitle {
		t.Errorf("summary length = %d, want %d", got, MaxToleratedTitle)
	}
	if got := len([]rune(df.Findings[0].Reason)); got != MaxTriageLine {
		t.Errorf("reason length = %d, want %d", got, MaxTriageLine)
	}
	if got := len([]rune(df.Findings[0].Group)); got != MaxTriageLine {
		t.Errorf("group length = %d, want %d", got, MaxTriageLine)
	}

	var many []DeferredFinding
	for i := 0; i < MaxDeferred+5; i++ {
		many = append(many, entry)
	}
	if df := NewDeferred(many); len(df.Findings) != MaxDeferred || df.Total != MaxDeferred+5 {
		t.Errorf("NewDeferred = %d findings, total %d, want %d and %d", len(df.Findings), df.Total, MaxDeferred, MaxDeferred+5)
	}

	for _, tc := range []struct {
		name string
		f    DeferredFinding
	}{
		{"no key", DeferredFinding{Summary: "s", Reason: "why", Source: TriageSourceAgent}},
		{"no summary", DeferredFinding{Key: "k", Reason: "why", Source: TriageSourceAgent}},
		{"no reason", DeferredFinding{Key: "k", Summary: "s", Source: TriageSourceAgent}},
		{"a source outside the four", DeferredFinding{Key: "k", Summary: "s", Reason: "why", Source: TriageSource("judge")}},
		{"no source", DeferredFinding{Key: "k", Summary: "s", Reason: "why"}},
	} {
		if got := NewDeferred([]DeferredFinding{tc.f}); got != nil {
			t.Errorf("%s: NewDeferred = %+v, want nil", tc.name, got)
		}
	}
	if df := NewDeferred(nil); df != nil {
		t.Errorf("NewDeferred(nil) = %+v, want nil", df)
	}

	// A person's commit is a source of this block alone, and Split sets it apart.
	own := DeferredFinding{Key: "p", Summary: "s", Reason: "why", Source: TriageSourcePerson}
	followUps, person := NewDeferred([]DeferredFinding{entry, own, {Key: "dropped"}}).Split()
	if followUps == nil || len(followUps.Findings) != 1 || followUps.Findings[0] != entry || followUps.Total != 2 {
		t.Errorf("Split's follow-ups = %+v, want the table's deferral and the dropped one counted", followUps)
	}
	if person == nil || len(person.Findings) != 1 || person.Findings[0] != own || person.Total != 1 {
		t.Errorf("Split's person deferrals = %+v, want the one", person)
	}
	// Past the cap the dropped ones still count on their own side.
	for name, tc := range map[string]struct{ kept, dropped DeferredFinding }{
		"a person's dropped": {entry, own}, "a follow-up dropped": {own, entry},
	} {
		all := append(slices.Repeat([]DeferredFinding{tc.kept}, MaxDeferred), tc.dropped, tc.dropped)
		followUps, person := NewDeferred(all).Split()
		if tc.kept == own {
			followUps, person = person, followUps
		}
		if followUps == nil || len(followUps.Findings) != MaxDeferred || followUps.Total != MaxDeferred ||
			person == nil || len(person.Findings) != 0 || person.Total != 2 {
			t.Errorf("%s: Split = %+v and %+v, want %d kept and 2 only counted", name, followUps, person, MaxDeferred)
		}
	}
	// A record from before person_total is read by what it lists.
	followUps, person = (&DeferredFindings{Findings: []DeferredFinding{entry, own}, Total: 2}).Split()
	if followUps == nil || followUps.Total != 1 || person == nil || person.Total != 1 {
		t.Errorf("an older record's Split = %+v and %+v, want one each", followUps, person)
	}
	if knownSource(TriageSourcePerson) {
		t.Error("a triage round may carry a person's source, which the schema refuses there")
	}
}

// TestToleratedKeepsItsMeaning: the triage block is a new block beside
// tolerated and never a reuse of it (F10, D1850). A record can carry both, and
// tolerated still says exactly what it said — the findings the mode's table let
// through, with the score it read and the word for that score — while a verdict,
// a reason and a source live in the two new blocks: no member is added to a
// tolerated entry, and the format's version stays 1.
func TestToleratedKeepsItsMeaning(t *testing.T) {
	s := newStore(t)
	tolerated := NewTolerated([]ToleratedFinding{
		{Title: "a long comment restates the function", Mode: rigor.Startup, Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Cosmetic},
	})
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady,
		StartedAt: time.Now().UTC(), Tolerated: tolerated,
		Triage: NewTriage([]TriageRound{{Round: 1, Mode: rigor.Startup, Level: policy.LevelL2,
			Entries: []TriageEntry{{Index: 0, Key: "9f2a1c", Verdict: VerdictDefer, Reason: "doc drift", Source: TriageSourceTable}}}}),
		Deferred: NewDeferred([]DeferredFinding{
			{Key: "9f2a1c", Summary: "a long comment restates the function", Reason: "the mode's table tolerates this finding", Source: TriageSourceTable},
		}),
	}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Tolerated, tolerated) {
		t.Fatalf("ReadRecord tolerated = %+v, want %+v", got.Tolerated, tolerated)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1: the two blocks are additive and tolerated is untouched", got.Version)
	}

	// The stored tolerated entry is the seven members it always had: the block
	// the triage verdicts need is beside it, never inside it.
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var tol struct {
		Findings []map[string]json.RawMessage `json:"findings"`
		Total    int                          `json:"total"`
	}
	if err := json.Unmarshal(doc["tolerated"], &tol); err != nil {
		t.Fatal(err)
	}
	want := []string{"title", "label", "mode", "likelihood", "impact", "fix_cost", "class"}
	if len(tol.Findings) != 1 || len(tol.Findings[0]) != len(want) {
		t.Fatalf("a tolerated entry = %v, want the seven members %v", tol.Findings, want)
	}
	for _, name := range want {
		if _, ok := tol.Findings[0][name]; !ok {
			t.Errorf("a tolerated entry lost its %q member", name)
		}
	}
	for _, name := range []string{"verdict", "reason", "group", "source"} {
		if _, ok := tol.Findings[0][name]; ok {
			t.Errorf("a tolerated entry gained a %q member: verdicts live in the triage block (D1850)", name)
		}
	}
	// The two blocks say the same finding two different ways: the triage entry
	// records the placement, and the deferred entry is what a follow-up is
	// filed from.
	if len(got.Triage.Rounds) != 1 || got.Triage.Rounds[0].Entries[0].Key != got.Deferred.Findings[0].Key {
		t.Errorf("triage = %+v and deferred = %+v, want the same finding key in both", got.Triage, got.Deferred)
	}
}

// TestNewReviewScopeBoundsWhatItStores: the comparison's Outside is the
// review range's paths less the implement set's, and the block is bounded —
// each list at MaxReviewScopeFiles, the two lists together at
// MaxReviewScopeBytes, each path at MaxReviewScopePath — with
// Truncated saying when anything was cut, so a stored set is never presented
// as the whole one. A set the runner did not read stores no list at all,
// which is a different fact from a set that is empty.
//
// The blocks that record an Outside carry a WhyNot, the shape a run writes:
// Applicable is true only where the two sets were read from one revision, so
// an applicable comparison has nothing outside (ReviewScope's doc). The
// schema states that shape but does not enforce it — it carries no
// constraint tying applicable to outside — so this test pins the blocks the
// runner builds, not the schema.
func TestNewReviewScopeBoundsWhatItStores(t *testing.T) {
	sc := NewReviewScope(false, ReviewScopeNoNarrowerRange, []string{"a.txt", "b.txt"}, []string{"a.txt", "b.txt", "c.txt"})
	if sc.Applicable || sc.WhyNot != ReviewScopeNoNarrowerRange || !slices.Equal(sc.Outside, []string{"c.txt"}) {
		t.Errorf("NewReviewScope = %+v, want c.txt outside a range kept wide", sc)
	}
	if sc.Truncated {
		t.Error("a comparison of three paths is recorded as truncated")
	}
	sc = NewReviewScope(false, ReviewScopeFollowUp, nil, nil)
	if sc == nil || sc.Applicable || sc.WhyNot != ReviewScopeFollowUp {
		t.Fatalf("NewReviewScope on no sets = %+v, want the reason alone", sc)
	}
	if sc.ImplementFiles != nil || sc.ReviewFiles != nil || sc.Outside != nil {
		t.Errorf("NewReviewScope on no sets stores %v/%v/%v, want no lists", sc.ImplementFiles, sc.ReviewFiles, sc.Outside)
	}
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"implement_files"`)) || bytes.Contains(data, []byte(`"review_files"`)) || bytes.Contains(data, []byte(`"outside"`)) {
		t.Errorf("a comparison with no sets marshals lists: %s", data)
	}

	var implement, review []string
	for i := 0; i < MaxReviewScopeFiles+5; i++ {
		p := fmt.Sprintf("p%03d.txt", i)
		implement = append(implement, p)
		review = append(review, p)
	}
	sc = NewReviewScope(true, "", implement, review)
	if len(sc.ImplementFiles) != MaxReviewScopeFiles || len(sc.ReviewFiles) != MaxReviewScopeFiles || !sc.Truncated {
		t.Errorf("NewReviewScope = %d/%d paths, truncated %v, want %d and true",
			len(sc.ImplementFiles), len(sc.ReviewFiles), sc.Truncated, MaxReviewScopeFiles)
	}
	if len(sc.Outside) != 0 {
		t.Errorf("outside = %v, want nothing outside an equal pair", sc.Outside)
	}

	// The two lists share one byte budget, so a directory rename's worth of
	// paths stops there rather than putting the block past MaxRecordBytes.
	wide := strings.Repeat("d", 200)
	var many []string
	for i := range MaxReviewScopeFiles {
		many = append(many, fmt.Sprintf("%03d/%s", i, wide))
	}
	sc = NewReviewScope(true, "", many, many)
	if !sc.Truncated {
		t.Error("a set past the byte budget is not recorded as truncated")
	}
	var stored int
	for _, p := range sc.ImplementFiles {
		stored += len(p)
	}
	for _, p := range sc.ReviewFiles {
		stored += len(p)
	}
	if stored > MaxReviewScopeBytes {
		t.Errorf("stored %d bytes of path, over the bound of %d", stored, MaxReviewScopeBytes)
	}
	if len(sc.ImplementFiles) == len(many) {
		t.Errorf("stored all %d paths, want the byte bound to cut the list", len(many))
	}

	long := strings.Repeat("x", MaxReviewScopePath+50)
	sc = NewReviewScope(false, ReviewScopeNoNarrowerRange, nil, []string{long})
	if got := len([]rune(sc.Outside[0])); got != MaxReviewScopePath {
		t.Errorf("outside path length = %d, want %d", got, MaxReviewScopePath)
	}
	if !sc.Truncated {
		t.Error("a clipped path is not recorded as truncated")
	}

	// An empty path is not a path, and a set that came to nothing stores no
	// list rather than an empty one.
	if sc := NewReviewScope(true, "", []string{""}, []string{""}); sc.ImplementFiles != nil || sc.ReviewFiles != nil {
		t.Errorf("NewReviewScope on an empty path stores %v/%v, want no lists", sc.ImplementFiles, sc.ReviewFiles)
	}
}

// TestNewCheckpointBoundsWhatItStores: the three fields a model answers the
// checkpoint prompt with are a model's output in a record every listing
// reads, so each is clipped to MaxCheckpointText; the trigger and the money
// figure are the runner's own and pass through. A checkpoint a governance
// halt writes before the checkpoint stage exists carries the trigger alone,
// and that marshals as the trigger alone — an absent field, not an empty
// string, which is how a reader tells "the agent said nothing" from "nothing
// asked it".
func TestNewCheckpointBoundsWhatItStores(t *testing.T) {
	long := strings.Repeat("w", MaxCheckpointText+50)
	cp := NewCheckpoint(Checkpoint{
		Trigger:          string(HaltStageBudget),
		Done:             long,
		WhyOver:          long,
		Next:             long,
		HardInstructions: long,
		EstimateUSD:      1.25,
	})
	for name, got := range map[string]string{
		"done":              cp.Done,
		"why_over":          cp.WhyOver,
		"next":              cp.Next,
		"hard_instructions": cp.HardInstructions,
	} {
		if n := len([]rune(got)); n != MaxCheckpointText {
			t.Errorf("%s = %d runes, want %d", name, n, MaxCheckpointText)
		}
	}
	if cp.Trigger != string(HaltStageBudget) || cp.EstimateUSD != 1.25 {
		t.Errorf("NewCheckpoint = %+v, want the trigger and the figure as written", cp)
	}

	data, err := json.Marshal(NewCheckpoint(Checkpoint{Trigger: string(HaltFanout)}))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"trigger":"fanout"}` {
		t.Errorf("a checkpoint of the trigger alone marshals %s", data)
	}
}

func TestCancelMarker(t *testing.T) {
	s := newStore(t)
	if ok, err := s.CancelRequested(ctx); err != nil || ok {
		t.Fatalf("CancelRequested before = %v, %v", ok, err)
	}
	if err := s.RequestCancel(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CancelRequested(ctx); err != nil || !ok {
		t.Fatalf("CancelRequested after = %v, %v", ok, err)
	}
}

func TestPutFileUnderPrefix(t *testing.T) {
	b := memblob.OpenBucket(nil)
	defer b.Close()
	s := Open(b, "acme-app", runID)
	if err := s.PutFile(ctx, "transcripts/implement-1.jsonl", []byte("{}\n"), "application/x-ndjson"); err != nil {
		t.Fatal(err)
	}
	key := "runs/acme-app/" + runID + "/transcripts/implement-1.jsonl"
	if ok, _ := b.Exists(ctx, key); !ok || s.Prefix() != "runs/acme-app/"+runID+"/" {
		t.Fatalf("object %s missing or prefix %q wrong", key, s.Prefix())
	}
}

// ctxAwareBucket is an in-memory bucket driver whose Delete refuses to work on
// a context that is already done, the way a real backend's does — the request
// carries the context, and GCS does not delete an object for a cancelled one.
// gocloud's memblob and fileblob both ignore the context in Delete, which is
// why the store's other tests cannot tell a detached cleanup from one that
// runs on the caller's cancelled context and fails; this one can.
type ctxAwareBucket struct {
	driver.Bucket // nil: only the methods below are reached
	mu            sync.Mutex
	data          map[string][]byte
}

func (d *ctxAwareBucket) ErrorCode(error) gcerrors.ErrorCode { return gcerrors.Unknown }
func (d *ctxAwareBucket) As(any) bool                        { return false }
func (d *ctxAwareBucket) ErrorAs(error, any) bool            { return false }
func (d *ctxAwareBucket) Close() error                       { return nil }

func (d *ctxAwareBucket) NewTypedWriter(ctx context.Context, key, _ string, _ *driver.WriterOptions) (driver.Writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ctxAwareWriter{d: d, key: key}, nil
}

func (d *ctxAwareBucket) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.data[key]; !ok {
		return fmt.Errorf("no object %s", key)
	}
	delete(d.data, key)
	return nil
}

// has reads the driver's own map, so an assertion about what is left does not
// depend on a reader this driver does not implement.
func (d *ctxAwareBucket) has(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.data[key]
	return ok
}

type ctxAwareWriter struct {
	d   *ctxAwareBucket
	key string
	buf bytes.Buffer
}

func (w *ctxAwareWriter) Write(p []byte) (int, error) { return w.buf.Write(p) }

func (w *ctxAwareWriter) Close() error {
	w.d.mu.Lock()
	defer w.d.mu.Unlock()
	w.d.data[w.key] = w.buf.Bytes()
	return nil
}

// TestDeleteFileDeletesWhenItsContextIsAlreadyCancelled: the upload step cleans
// up after a failed attempt with this delete, on the run's own context — the
// one that has expired, or was cancelled, is usually the reason there is
// anything to clean up at all. The delete is therefore detached from its
// caller's context (deleteDetached), and this is the test that says so: the
// context is cancelled before the call, and both objects still have to be
// gone, with no error to report.
//
// Mutation (deleteDetached drops the detach and deletes on ctx): the driver
// refuses, DeleteFile returns context.Canceled, and both objects are still at
// their keys, so this test fails on the error and on the objects.
func TestDeleteFileDeletesWhenItsContextIsAlreadyCancelled(t *testing.T) {
	d := &ctxAwareBucket{data: map[string][]byte{}}
	s := Open(blob.NewBucket(d), "acme-app", runID)
	names := []string{"artifacts/a.png", "artifacts/b.png"}
	for _, name := range names {
		if err := s.PutFile(ctx, name, []byte("sizzle"), "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, name := range names {
		if err := s.DeleteFile(cancelled, name); err != nil {
			t.Fatalf("DeleteFile(%s) under a cancelled context = %v", name, err)
		}
		if key := s.prefix + name; d.has(key) {
			t.Fatalf("%s is still in the bucket: the cleanup delete did not survive the context", key)
		}
	}
}

func TestParseRef(t *testing.T) {
	if slug, id, err := ParseRef("acme-app/" + runID); err != nil || slug != "acme-app" || id != runID {
		t.Fatalf("ParseRef = %q %q %v", slug, id, err)
	}
	// Every slug task.Slug produces for a valid repo must parse back.
	for _, repo := range []string{"acme/my_service", "Acme/Server", "acme/app.v2", "org/sub/repo-x"} {
		spec := &task.Spec{Version: 1, RunID: runID, Repo: repo, Ref: "main", Task: "t"}
		if err := spec.Validate(); err != nil {
			t.Fatalf("%s: %v", repo, err)
		}
		want, err := task.Slug("github", repo)
		if err != nil {
			t.Fatalf("%s: %v", repo, err)
		}
		if slug, id, err := ParseRef(want + "/" + runID); err != nil || slug != want || id != runID {
			t.Errorf("ParseRef(Slug(%q)) = %q %q %v", repo, slug, id, err)
		}
	}
	for _, bad := range []string{"", "acme-app", "a/b/c", "acme-app/not-a-run", "./" + runID, "../" + runID, "acme.app/" + runID} {
		if _, _, err := ParseRef(bad); err == nil {
			t.Errorf("ParseRef(%q) succeeded", bad)
		}
	}
}

// TestFinalizeReserve: the record carries the run's finalize reserve, so
// cancel can floor its grace without a checkout; an older record has none.
func TestFinalizeReserve(t *testing.T) {
	if d, ok := (&Record{FinalizeReserveS: 90}).FinalizeReserve(); !ok || d != 90*time.Second {
		t.Fatalf("FinalizeReserve = %v, %v", d, ok)
	}
	if d, ok := (&Record{}).FinalizeReserve(); ok || d != 0 {
		t.Fatalf("FinalizeReserve of a record without one = %v, %v", d, ok)
	}
}

func TestRecordFollowUpRoundTrip(t *testing.T) {
	s := newStore(t)
	fu := &FollowUp{
		PR: 12, PreviousRun: "20260925-000000-0a1b", StartSHA: "0123456789abcdef0123456789abcdef01234567",
		Session: "fresh", SessionNote: "no saved session", Comments: 3,
		Authors: map[string]int{"Ada": 2, "Linus": 1}, UntrustedAuthors: []string{"mallory"},
		Omitted:       map[string]int{"self": 1, "untrusted_author": 1},
		AuthorReasons: map[string][]string{"Ada": {"listed"}, "Linus": {"write_access", "fugaro_role"}},
		AuthorLinks:   map[string]string{"Ada": LinkLinked, "Linus": LinkNotLinked},
		TrustNotes:    []string{"3 authors were not asked about"},
	}
	rec := &Record{Version: 1, RunID: runID, Status: StatusRunning, Outcome: OutcomeNone, StartedAt: time.Now().UTC(), FollowUp: fu}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || !reflect.DeepEqual(got.FollowUp, fu) {
		t.Fatalf("ReadRecord follow_up = %+v, %v", got.FollowUp, err)
	}
	data, _ := json.Marshal(got)
	if !strings.Contains(string(data), `"follow_up":{"pr":12,"previous_run":"20260925-000000-0a1b"`) {
		t.Fatalf("encoded record = %s", data)
	}

	// A record written before follow-ups existed still parses, without one.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z","pr":{"number":3,"url":"u"}}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || got.FollowUp != nil || got.PushedHead != "" || got.PR.Number != 3 {
		t.Fatalf("old record = %+v, %v", got, err)
	}
	// And a first run's record encodes neither field.
	data, _ = json.Marshal(&Record{Version: 1, RunID: runID})
	if strings.Contains(string(data), "follow_up") || strings.Contains(string(data), "pushed_head") {
		t.Fatalf("empty fields encoded: %s", data)
	}
}

// TestStageTimingCallsRoundTrip pins the record's own contract for the stage
// counters (docs/task-governance constraint G5): absent is not zero. A stage
// nobody counted -- an oauth run's calls, absent because no gateway reported
// them and no result event supplies a figure, and every record written before
// repeats existed -- keeps the field absent, while a stage counted at zero
// carries 0.
func TestStageTimingCallsRoundTrip(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)
	calls, agents, repeats, zero := 12, 2, 4, 0
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady, StartedAt: at,
		Stages: []StageTiming{
			{Name: "implement", StartedAt: at, DurationS: 61, Calls: &calls, Agents: &agents, Repeats: &repeats},
			{Name: "review", StartedAt: at, DurationS: 30},
			{Name: "fix", StartedAt: at, DurationS: 9, Calls: &zero, Agents: &zero, Repeats: &zero},
		}}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Stages) != 3 {
		t.Fatalf("ReadRecord stages = %+v", got.Stages)
	}
	if got.Stages[0].Calls == nil || *got.Stages[0].Calls != 12 || got.Stages[0].Agents == nil || *got.Stages[0].Agents != 2 ||
		got.Stages[0].Repeats == nil || *got.Stages[0].Repeats != 4 {
		t.Fatalf("stage with counts = %+v", got.Stages[0])
	}
	if got.Stages[1].Calls != nil || got.Stages[1].Agents != nil || got.Stages[1].Repeats != nil {
		t.Fatalf("stage with no count gained one: %+v", got.Stages[1])
	}
	if got.Stages[2].Calls == nil || *got.Stages[2].Calls != 0 || got.Stages[2].Agents == nil || *got.Stages[2].Agents != 0 ||
		got.Stages[2].Repeats == nil || *got.Stages[2].Repeats != 0 {
		t.Fatalf("stage with zero counts = %+v", got.Stages[2])
	}

	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"name":"implement","started_at":"2026-10-26T10:00:00Z","duration_s":61,"calls":12,"agents":2,"repeats":4`) {
		t.Fatalf("counted stage encoded = %s", data)
	}
	if !strings.Contains(string(data), `"name":"review","started_at":"2026-10-26T10:00:00Z","duration_s":30}`) {
		t.Fatalf("uncounted stage encoded = %s", data)
	}
	if !strings.Contains(string(data), `"name":"fix","started_at":"2026-10-26T10:00:00Z","duration_s":9,"calls":0,"agents":0,"repeats":0}`) {
		t.Fatalf("zero-count stage encoded = %s", data)
	}
}

func TestStageSkillsAbsentWhenNil(t *testing.T) {
	for want, skills := range map[string]*StageSkills{
		`"duration_s":0}`:                                               nil,
		`"skills":{"listed":["go-style"]}}`:                             {Listed: []string{"go-style"}},
		`"skills":{"listed":["a","b"],"loaded":["a"],"missing":["b"]}}`: {Listed: []string{"a", "b"}, Loaded: []string{"a"}, Missing: []string{"b"}},
	} {
		data, err := json.Marshal(StageTiming{Name: "implement", Skills: skills})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(data), want) {
			t.Errorf("stage = %s, want it to end %s", data, want)
		}
	}
}

func TestRecordPushedHead(t *testing.T) {
	s := newStore(t)
	head := "0123456789abcdef0123456789abcdef01234567"
	if err := s.WriteRecord(ctx, &Record{Version: 1, RunID: runID, Status: StatusRunning, PushedHead: head}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || got.PushedHead != head {
		t.Fatalf("PushedHead = %q, %v", got.PushedHead, err)
	}
}

// TestReviewSummaryRecordsModelEffortAndHead: a review entry carries what
// reviewed it — the model the stage was pinned to and the reasoning effort it
// ran at — beside the commit it read, so a reader of the record can tell which
// model reviewed which head (CLI 0.16.0, docs/c39-review-identity). A round
// that recorded neither stays without them, so both are omitted rather than
// written empty, and a record written before the two fields existed still
// decodes.
func TestReviewSummaryRecordsModelEffortAndHead(t *testing.T) {
	s := newStore(t)
	head := "0123456789abcdef0123456789abcdef01234567"
	if err := s.WriteRecord(ctx, &Record{Version: 1, RunID: runID, Status: StatusSucceeded, StartedAt: time.Now().UTC(),
		Reviews: []ReviewSummary{
			{Round: 1, Tier: TierSenior, Verdict: "ship", Model: "claude-opus-5-5", Effort: "high", Head: head},
			{Round: 2, Tier: TierAdversarial, Verdict: "changes", Findings: 1, Model: "claude-sonnet-5"},
			{Round: 3, Tier: TierFirst, Verdict: "ship"},
		}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Reviews) != 3 {
		t.Fatalf("ReadRecord reviews = %+v, want 3", got.Reviews)
	}
	first := got.Reviews[0]
	if first.Model != "claude-opus-5-5" || first.Effort != "high" || first.Head != head {
		t.Fatalf("senior review = %+v, want model %q, effort %q and head %q", first, "claude-opus-5-5", "high", head)
	}
	if second := got.Reviews[1]; second.Model != "claude-sonnet-5" || second.Effort != "" {
		t.Fatalf("adversarial review = %+v, want model %q and no effort: the level named none", second, "claude-sonnet-5")
	}
	if third := got.Reviews[2]; third.Model != "" || third.Effort != "" || third.Head != "" {
		t.Fatalf("first-line review = %+v, want no model, effort or head", third)
	}

	// Both are omitted when absent, so a round that recorded neither is
	// byte-identical to one written before the fields existed.
	data, err := json.Marshal(&Record{Version: 1, RunID: runID,
		Reviews: []ReviewSummary{{Round: 1, Tier: TierSenior, Verdict: "ship"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"model":`) || strings.Contains(string(data), `"effort":`) {
		t.Fatalf("an empty model or effort encoded: %s", data)
	}

	// A record written before the two fields existed still parses, with its
	// reviews intact.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z","reviews":[{"round":1,"tier":"senior","verdict":"ship","findings":0,"head":"` + head + `"}]}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || len(got.Reviews) != 1 {
		t.Fatalf("old record reviews = %+v, %v", got.Reviews, err)
	}
	if r := got.Reviews[0]; r.Model != "" || r.Effort != "" || r.Head != head {
		t.Fatalf("old record review = %+v, want no model and no effort, and the head it carried", r)
	}
}

// TestReviewSummaryHeadRoundTrip: the commit a review read survives the trip
// beside its verdict — the levels of one round can approve different heads,
// which is what the PR body reports and what the record has to carry
// (docs/review-levels-ab-jobmax L4.1, D727) — while a review that recorded
// none stays without one, so the field is omitted rather than written empty,
// and a record written before it existed still decodes.
func TestReviewSummaryHeadRoundTrip(t *testing.T) {
	s := newStore(t)
	head := "0123456789abcdef0123456789abcdef01234567"
	if err := s.WriteRecord(ctx, &Record{Version: 1, RunID: runID, Status: StatusSucceeded, StartedAt: time.Now().UTC(),
		Reviews: []ReviewSummary{
			{Round: 2, Tier: TierSenior, Verdict: "ship", Head: head},
			{Round: 3, Tier: TierAdversarial, Verdict: "changes", Findings: 1},
		}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Reviews) != 2 {
		t.Fatalf("ReadRecord reviews = %+v, want 2", got.Reviews)
	}
	if got.Reviews[0].Tier != TierSenior || got.Reviews[0].Head != head {
		t.Fatalf("senior review = %+v, want tier %q and head %q", got.Reviews[0], TierSenior, head)
	}
	if got.Reviews[1].Tier != TierAdversarial || got.Reviews[1].Head != "" {
		t.Fatalf("adversarial review = %+v, want tier %q and no head", got.Reviews[1], TierAdversarial)
	}

	// Empty is omitted, so a review that read no commit is byte-identical to
	// one written before the field existed.
	data, err := json.Marshal(&Record{Version: 1, RunID: runID,
		Reviews: []ReviewSummary{{Round: 1, Tier: TierSenior, Verdict: "ship"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"head":`) {
		t.Fatalf("empty Head encoded: %s", data)
	}

	// A record written before this field existed still parses, with its
	// reviews intact.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z","reviews":[{"round":1,"tier":"senior","verdict":"ship","findings":0}]}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReadRecord(ctx)
	if err != nil || len(got.Reviews) != 1 || got.Reviews[0].Head != "" || got.Reviews[0].Tier != TierSenior {
		t.Fatalf("old record reviews = %+v, %v", got.Reviews, err)
	}
}

func TestSibling(t *testing.T) {
	b := memblob.OpenBucket(nil)
	defer b.Close()
	s := Open(b, "acme-app", runID)
	const other = "20260925-000000-0a1b"
	sib := s.Sibling(other)
	if sib.RunID() != other || sib.Slug() != "acme-app" || sib.Prefix() != "runs/acme-app/"+other+"/" {
		t.Fatalf("Sibling = %q %q %q", sib.RunID(), sib.Slug(), sib.Prefix())
	}
	// It shares the bucket: what one writes, the other's opener reads.
	if err := sib.WriteRecord(ctx, &Record{Version: 1, RunID: other, Status: StatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(b, "acme-app", other).ReadRecord(ctx); err != nil || got.RunID != other {
		t.Fatalf("sibling's record = %+v, %v", got, err)
	}
	if s.RunID() != runID {
		t.Fatalf("Sibling changed its receiver: %q", s.RunID())
	}
}

func TestRecordHaltRoundTrip(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	rec := &Record{Version: 1, RunID: runID, Status: StatusHalted, Outcome: OutcomeDraft, StartedAt: at,
		Halt: &Halt{Reason: HaltRunCap, Scope: "run", At: at, Detail: "run spent $5.00 of $5.00"}}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || got.Status != StatusHalted || got.Halt == nil || *got.Halt != *rec.Halt {
		t.Fatalf("ReadRecord = %+v, %v", got, err)
	}
	// A record from before halts existed still parses, with no halt.
	old := `{"version":1,"run_id":"` + runID + `","status":"failed","stage":"fix","outcome":"draft","cost_usd":1,"started_at":"2026-09-30T10:00:00Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	if got, err = s.ReadRecord(ctx); err != nil || got.Halt != nil || got.Status != StatusFailed {
		t.Fatalf("old record = %+v, %v", got, err)
	}
	data, _ := json.Marshal(&Record{Version: 1})
	if strings.Contains(string(data), `"halt"`) {
		t.Fatalf("an unset halt is written: %s", data)
	}
}

// TestHaltWorkspaceRefusalIsAdditive: the marker a workspace's refusal leaves
// on a run's halt (docs/stateless-orchestrator/reconciliation.md U12, D2022's
// O19) is written only where a workspace refused the run, and a halt without one
// is the record this project wrote before the field existed — byte for byte,
// because a reader that predates the field, and an installation that deploys no
// workspace at all, must see the record they always saw.
func TestHaltWorkspaceRefusalIsAdditive(t *testing.T) {
	at := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	plain := Halt{Reason: HaltBudgetUnavailable, Scope: "run", At: at, Detail: "d"}
	data, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	// The bytes of a halt no workspace refused, pinned: an added key here would
	// be a record every reader of the old shape has to be taught about.
	const want = `{"reason":"budget_unavailable","scope":"run","at":"2026-10-02T12:00:00Z","detail":"d"}`
	if string(data) != want {
		t.Fatalf("a halt no workspace refused is written\n %s\nwant\n %s", data, want)
	}
	// And on a whole record: the halt node carries the four keys it carried
	// before, and nothing beside them.
	recData, err := json.Marshal(&Record{Version: 1, RunID: runID, Status: StatusHalted, Halt: &plain})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recData), "workspace_refusal") {
		t.Fatalf("a record no workspace refused names the marker: %s", recData)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(recData, &doc); err != nil {
		t.Fatal(err)
	}
	var haltNode map[string]json.RawMessage
	if err := json.Unmarshal(doc["halt"], &haltNode); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range haltNode {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"at", "detail", "reason", "scope"}) {
		t.Fatalf("a halt no workspace refused carries the keys %v, want the four it always carried", keys)
	}

	// Each of the workspace's three refusals survives the round trip, so the
	// value the wire carries is the value the record keeps.
	for _, reason := range gateway.WorkspaceRefusals() {
		marked := plain
		marked.WorkspaceRefusal = reason
		markedData, err := json.Marshal(marked)
		if err != nil {
			t.Fatal(err)
		}
		var back Halt
		if err := json.Unmarshal(markedData, &back); err != nil {
			t.Fatal(err)
		}
		if back != marked || back.WorkspaceRefusal != reason {
			t.Fatalf("the workspace's %s refusal round-tripped to %+v", reason, back)
		}
	}

	// A record written before the field existed reads as one no workspace
	// refused — never as an empty refusal, and never as an error.
	var old Halt
	if err := json.Unmarshal([]byte(want), &old); err != nil {
		t.Fatal(err)
	}
	if old.WorkspaceRefusal != "" || old != plain {
		t.Fatalf("the old record's halt read as %+v", old)
	}
}

// TestRecordABRoundTrip: the pair block survives the record's round trip
// unchanged, and the patch object's own two facts with it (A2.1 uploads one
// for both arms, capped, with the truncation recorded rather than hidden).
func TestRecordABRoundTrip(t *testing.T) {
	s := newStore(t)
	// The one spelling of the patch's leaf, which the runner that uploads it
	// and the reader that scores the pair both use.
	patchKey := PatchKey(s.Prefix())
	if want := "runs/acme-app/" + runID + "/ab/patch.diff"; patchKey != want {
		t.Fatalf("PatchKey = %q, want %q", patchKey, want)
	}
	ab := &task.AB{PairID: runID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
		Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner}
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeNone,
		StartedAt: time.Now().UTC(), AB: ab, PatchObject: patchKey, PatchTruncated: true}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.AB == nil || *got.AB != *ab {
		t.Fatalf("ReadRecord ab = %+v, want %+v", got.AB, ab)
	}
	if got.PatchObject != rec.PatchObject || !got.PatchTruncated {
		t.Fatalf("ReadRecord patch = %q, truncated %v, want %q, true", got.PatchObject, got.PatchTruncated, rec.PatchObject)
	}
}

// TestRecordABSlotRoundTrip: the slot and the champion's run survive the
// record's round trip (D728, B1.1), and a record whose block carries neither —
// every record A1.1's release wrote — still reads as the coder pair it was:
// the field is additive, so the format's version stays 1 and an old reader
// sees the block it always saw.
func TestRecordABSlotRoundTrip(t *testing.T) {
	s := newStore(t)
	championRun := "20261028-090000-1a2b"
	ab := &task.AB{PairID: runID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
		Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner,
		Slot: task.ABSlotL2, ChampionRun: championRun}
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeNone,
		StartedAt: time.Now().UTC(), AB: ab}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.AB == nil || got.AB.Slot != task.ABSlotL2 || got.AB.ChampionRun != championRun {
		t.Fatalf("ReadRecord ab = %+v, want slot %q and champion run %q", got.AB, task.ABSlotL2, championRun)
	}
	// The record A1.1 wrote, with a block that names no slot.
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback",` +
		`"outcome":"none","cost_usd":1,"started_at":"2026-09-26T22:15:30Z",` +
		`"ab":{"pair_id":"` + runID + `","arm":"challenger","publish":"none",` +
		`"challenger":"invented-challenger-1","challenger_source":"owner"}}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	before, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("an A1.1 record: %v", err)
	}
	if before.AB == nil || before.AB.EffectiveSlot() != task.ABSlotCoder {
		t.Fatalf("an A1.1 record = %+v, want a coder pair", before.AB)
	}
}

// TestRecordABOmittedWhenEmpty: a run that was not sampled carries no pair
// block and no patch object, so its result.json is byte-for-byte what the
// release before these fields wrote — and a record written before them still
// decodes, which is the compatibility claim the unchanged version rests on.
func TestRecordABOmittedWhenEmpty(t *testing.T) {
	data, err := json.Marshal(&Record{Version: 1, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ab", "patch_object", "patch_truncated"} {
		if strings.Contains(string(data), `"`+key+`"`) {
			t.Fatalf("an unset %s is written: %s", key, data)
		}
	}

	s := newStore(t)
	old := `{"version":1,"run_id":"` + runID + `","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-09-26T22:15:30Z"}`
	if err := s.PutFile(ctx, "result.json", []byte(old), "application/json"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil || got.AB != nil || got.PatchObject != "" || got.PatchTruncated {
		t.Fatalf("old record = %+v, %v", got, err)
	}
}

// TestStageNamesTheCredentialThatServedIt is the record's own contract for
// StageTiming.ServedBy (plan AK3 of docs/api-key-review, F18, D1415): the new
// field names the credential a stage ran on, the run's own included, which is
// the case Credential excludes. Both shapes round-trip -- a stage the run's
// own api-key credential served carries served_by and no credential, and a
// stage an account served carries served_by beside credential -- and both
// survive the record's own encoding.
func TestStageNamesTheCredentialThatServedIt(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	rec := &Record{Version: 1, RunID: runID, Status: StatusSucceeded, Outcome: OutcomeReady, StartedAt: at,
		Stages: []StageTiming{
			{Name: "implement", StartedAt: at, DurationS: 61, Model: "claude-sonnet-5-5", ModelUSD: 0.04,
				ServedBy: CredentialAPIKey},
			{Name: "review", StartedAt: at, DurationS: 42, Model: "claude-opus-5", ModelUSD: 0.42,
				ModelNotionalUSD: 0.42, Credential: CredentialOAuth, ServedBy: CredentialOAuth},
		}}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Stages) != 2 {
		t.Fatalf("ReadRecord stages = %+v", got.Stages)
	}
	if own := got.Stages[0]; own.ServedBy != CredentialAPIKey || own.Credential != "" {
		t.Errorf("the run's own credential's stage = %+v, want served_by %q and no credential", own, CredentialAPIKey)
	}
	if account := got.Stages[1]; account.ServedBy != CredentialOAuth || account.Credential != CredentialOAuth {
		t.Errorf("the account's stage = %+v, want served_by beside credential, both %q", account, CredentialOAuth)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"served_by":"api-key"`) {
		t.Errorf("the stage the run's own credential served encodes no served_by: %s", data)
	}
	if !strings.Contains(string(data), `"credential":"oauth","served_by":"oauth"`) {
		t.Errorf("the account's stage does not carry served_by beside credential: %s", data)
	}
}

// TestStageCredentialKeepsItsMeaning is AK3's other direction, and the one
// D1415's recommendation exists for: the new field is additive, so credential
// keeps its stated meaning -- the credential that served the stage when it was
// NOT the run's own -- and its single value. A stage the run's own key served
// carries served_by and no credential at all (which is the mutation this test
// catches: writing "api-key" into credential instead), a record written before
// the field existed still parses, and the published schema still closes
// credential's set at ["oauth"] with served_by beside it.
func TestStageCredentialKeepsItsMeaning(t *testing.T) {
	at := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	data, err := json.Marshal(StageTiming{Name: "implement", StartedAt: at, DurationS: 61, ModelUSD: 0.04,
		ServedBy: CredentialAPIKey})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"credential"`) {
		t.Errorf("a stage the run's own credential served carries credential: %s", data)
	}
	if !strings.Contains(string(data), `"served_by":"api-key"`) {
		t.Errorf("a stage the run's own credential served does not name it: %s", data)
	}
	// Additive: a stage written before the field existed parses, and its
	// ServedBy is the absent empty value rather than a wrong one.
	var old StageTiming
	if err := json.Unmarshal([]byte(`{"name":"review","started_at":"2026-11-05T10:00:00Z","duration_s":42,`+
		`"credential":"oauth","model_usd":0.42,"model_notional_usd":0.42}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.ServedBy != "" || old.Credential != CredentialOAuth {
		t.Errorf("a record written before the field = %+v, want credential %q alone", old, CredentialOAuth)
	}

	// The published contract, in the schema's own words: credential is still
	// the one value, and the new field sits beside it, optional.
	props, required := resultStageProperties(t)
	cred, ok := props["credential"].(map[string]any)
	if !ok {
		t.Fatalf("result.schema.json's credential property = %v", props["credential"])
	}
	if got := schemaEnum(cred["enum"]); !slices.Equal(got, []string{CredentialOAuth}) {
		t.Errorf("result.schema.json's credential enum = %v, want %v alone: the new field is additive, not a widening",
			got, CredentialOAuth)
	}
	if desc, _ := cred["description"].(string); !strings.Contains(desc, "when it was not the run's own") {
		t.Errorf("result.schema.json's credential description no longer states the field's meaning: %q", desc)
	}
	served, ok := props["served_by"].(map[string]any)
	if !ok {
		t.Fatalf("result.schema.json has no served_by beside credential: a stage carrying one is schema-invalid (%v)",
			schemaNames(props))
	}
	if got := schemaEnum(served["enum"]); !slices.Equal(got, []string{CredentialOAuth, CredentialAPIKey}) {
		t.Errorf("result.schema.json's served_by enum = %v, want [%s %s]", got, CredentialOAuth, CredentialAPIKey)
	}
	if desc, _ := served["description"].(string); !strings.Contains(desc, "the run's own") {
		t.Errorf("result.schema.json's served_by description does not say it includes the run's own credential: %q", desc)
	}
	for _, name := range required {
		if name == "served_by" || name == "credential" {
			t.Errorf("result.schema.json requires %v: both are optional, and absent is what every record written before them carries", name)
		}
	}
}

// resultStageProperties is schemas/result.schema.json's stages item: its
// properties and what it requires of a stage. The record's contract is that
// file, and a test that pins a field's meaning reads it here rather than
// restating it.
func resultStageProperties(t *testing.T) (map[string]any, []any) {
	t.Helper()
	data, err := os.ReadFile("../../schemas/result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties struct {
			Stages struct {
				Items struct {
					Properties map[string]any `json:"properties"`
					Required   []any          `json:"required"`
				} `json:"items"`
			} `json:"stages"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	props := doc.Properties.Stages.Items.Properties
	if len(props) == 0 {
		t.Fatal("result.schema.json's stages item has no properties: this test's anchor moved")
	}
	return props, doc.Properties.Stages.Items.Required
}

// schemaEnum is a schema property's enum as strings, so a comparison reads as
// the values rather than as the JSON.
func schemaEnum(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		s, _ := e.(string)
		out = append(out, s)
	}
	return out
}

// schemaNames is a schema object's property names, sorted, for a failure that
// names what the contract does carry.
func schemaNames(props map[string]any) []string {
	out := make([]string, 0, len(props))
	for name := range props {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// TestCredentialForAuth (RA14, D3767) pins the answer ServedBy is written
// from now that a repository has no auth setting: the credentials service chooses
// the credential per call, so no single class is the run's own. The account's
// own credential reaches the record through StageTiming.Credential, and
// TestStageNamesTheCredentialThatServedIt pins that.
func TestCredentialForAuth(t *testing.T) {
	if got := CredentialForAuth(); got != "" {
		t.Errorf("CredentialForAuth() = %q, want no class: the service chooses the credential per call", got)
	}
}

// statusConstants is the string value of every Status constant runstore.go
// declares, in source order, read from the source rather than listed here: the
// vocabulary has one spelling in this package, and a constant added without
// Statuses is what the test below exists to catch.
func statusConstants(t *testing.T) []Status {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "runstore.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []Status
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Status" {
				continue
			}
			for _, v := range vs.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("runstore.go: a Status constant's value is %T, not a string literal", v)
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, Status(s))
			}
		}
	}
	return out
}

// TestRunstoreStatusesAreTheWireVocabulary pins Statuses to the Status
// constants this package declares, both directions and in order. Statuses is
// the one spelling of the run status set: result.schema.json's status enum
// (schemas/schemas_test.go) and internal/digest's closed set are read from it
// instead of restating the words, so a value this package can write and
// Statuses lacks would be a record those two readers render differently from
// the run that wrote it. Mutation (run, restored): drop a name from Statuses,
// or add a Status constant and leave it out, and this names the side that has
// it.
func TestRunstoreStatusesAreTheWireVocabulary(t *testing.T) {
	declared := statusConstants(t)
	if len(declared) == 0 {
		t.Fatal("no Status constants found in runstore.go: this test proves nothing")
	}
	if !slices.Equal(Statuses, declared) {
		t.Errorf("runstore.Statuses = %v, the Status constants runstore.go declares = %v", Statuses, declared)
	}
}

// A plain cancel after a --now one leaves it a --now one; the other order
// makes it one.
func TestCancelNowMarkerStands(t *testing.T) {
	s := newStore(t)
	for i, mark := range []func(context.Context) error{s.RequestCancel, s.RequestCancelNow, s.RequestCancel} {
		if err := mark(ctx); err != nil {
			t.Fatal(err)
		}
		if now, err := s.CancelNowRequested(ctx); err != nil || now != (i > 0) {
			t.Fatalf("after mark %d: now = %v, %v", i, now, err)
		}
	}
}

func TestCutPushes(t *testing.T) {
	old := Record{CutHead: "a"}
	if got := old.CutPushes(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("an older release's record: %q", got)
	}
	var rec Record
	for i := range maxCutHeads + 2 {
		rec.NoteCut(fmt.Sprint(i))
		rec.NoteCut(fmt.Sprint(i))
	}
	rec.CutHead = fmt.Sprint(maxCutHeads + 1)
	if got := rec.CutPushes(); len(got) != maxCutHeads || got[0] != rec.CutHead || got[len(got)-1] != "2" {
		t.Errorf("%d cut pushes, %q to %q", len(got), got[0], got[len(got)-1])
	}
}

func TestMergeLinks(t *testing.T) {
	for _, c := range [][3]string{
		{"", LinkLinked, LinkLinked},
		{LinkLinked, LinkLinked, LinkLinked},
		{LinkLinked, LinkUnknown, LinkUnknown},
		{LinkUnknown, LinkNotLinked, LinkNotLinked},
		{LinkLinked, LinkNotLinked, LinkNotLinked},
	} {
		if MergeLinks(c[0], c[1]) != c[2] || MergeLinks(c[1], c[0]) != c[2] {
			t.Errorf("MergeLinks(%q, %q) = %q and %q, want %q", c[0], c[1], MergeLinks(c[0], c[1]), MergeLinks(c[1], c[0]), c[2])
		}
	}
}

// A cancel always outranks the daemon's own marker, in either order.
func TestReplacedMarkerGivesWayToACancel(t *testing.T) {
	for name, cancel := range map[string]func(*Store) error{
		"cancel":       func(s *Store) error { return s.RequestCancel(ctx) },
		"cancel --now": func(s *Store) error { return s.RequestCancelNow(ctx) },
	} {
		for _, first := range []bool{true, false} {
			s := newStore(t)
			if !first {
				for range 2 {
					if err := s.MarkReplaced(ctx); err != nil {
						t.Fatal(err)
					}
				}
				if ok, err := s.Replaced(ctx); err != nil || !ok {
					t.Fatalf("replaced = %v, %v", ok, err)
				}
				if ok, err := s.CancelRequested(ctx); err != nil || !ok {
					t.Fatalf("an older reader sees no marker: %v, %v", ok, err)
				}
			}
			if err := cancel(s); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkReplaced(ctx); !errors.Is(err, ErrCancelled) {
				t.Errorf("%s, first %v: %v", name, first, err)
			}
			if now, err := s.CancelNowRequested(ctx); err != nil || now != (name == "cancel --now") {
				t.Errorf("%s, first %v: now = %v, %v", name, first, now, err)
			}
		}
	}
}
