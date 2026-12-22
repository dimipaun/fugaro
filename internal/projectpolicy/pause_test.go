package projectpolicy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// pauseNode is the node a project that has published its pause settings holds:
// the credentials block the settings act on, and the block itself.
func pauseNode(block string) string {
	return `{"version": ` + itoa(Version) + `,` +
		`"budget": {"mode": "enforce", "per_run_usd": 5},` +
		`"credentials": {"fallback": "auto", "wait_threshold": "15m"},` +
		`"pause": ` + block + `}`
}

// TestPauseSettingsDefaults: R11's three defaults (D3184, D3187, D3190), read
// through the accessors a consumer uses — the credentials service is the one
// that decides between waiting, pausing and halting by them (PR3).
//
// An absent block, a written empty one and a block that writes one member are
// asserted together, because "absent" and "empty" must not be two answers and a
// member left out is its default rather than a zero: a zero wait_in_job
// suspends a run the moment a source is exhausted, and a zero max_pause is a
// chain that may not pause at all.
func TestPauseSettingsDefaults(t *testing.T) {
	for _, tc := range []struct{ name, block string }{
		{"no block at all", ""},
		{"a written empty block", `{}`},
	} {
		node := `{"version": ` + itoa(Version) + `}`
		if tc.block != "" {
			node = pauseNode(tc.block)
		}
		p, found, err := Decode([]byte(node))
		if err != nil || !found || p == nil {
			t.Fatalf("%s: Decode = (%v, %v, %v), want a policy", tc.name, p, found, err)
		}
		z := p.Pause
		if got := z.WaitInJobDuration(); got != 5*time.Minute {
			t.Errorf("%s: wait_in_job = %s, want 5m (R11, D3184)", tc.name, got)
		}
		if got := z.MinPauseDuration(); got != 30*time.Minute {
			t.Errorf("%s: min_pause = %s, want 30m (R11, D3190 as amended)", tc.name, got)
		}
		if got := z.MaxPauseDuration(); got != 6*time.Hour {
			t.Errorf("%s: max_pause = %s, want 6h (R11, D3187)", tc.name, got)
		}
	}
	// A block that writes a member keeps it and defaults the rest, which is the
	// pair above read the other way round: the accessor answers the written value
	// and not the default beside it, and a member left out is still its default.
	p, _, err := Decode([]byte(pauseNode(`{"wait_in_job": "10m", "max_pause": "2h"}`)))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Pause.WaitInJobDuration(); got != 10*time.Minute {
		t.Errorf("wait_in_job = %s, want the written 10m", got)
	}
	if got := p.Pause.MaxPauseDuration(); got != 2*time.Hour {
		t.Errorf("max_pause = %s, want the written 2h", got)
	}
	if got := p.Pause.MinPauseDuration(); got != 30*time.Minute {
		t.Errorf("min_pause = %s, want the default 30m beside the two written members", got)
	}
	q, _, err := Decode([]byte(pauseNode(`{"min_pause": "45m"}`)))
	if err != nil {
		t.Fatal(err)
	}
	if got := q.Pause.MinPauseDuration(); got != 45*time.Minute {
		t.Errorf("min_pause = %s, want the written 45m", got)
	}
	if got := q.Pause.WaitInJobDuration(); got != 5*time.Minute {
		t.Errorf("wait_in_job = %s, want the default 5m under a minimum written alone", got)
	}
	if got := q.Pause.MaxPauseDuration(); got != 6*time.Hour {
		t.Errorf("max_pause = %s, want the default 6h under a minimum written alone", got)
	}
}

// TestPauseSettingsAreOrdered: R11's one rule about the three together — the
// in-job floor under the minimum pause under the maximum — is the node's own,
// so a project cannot publish settings the service would have to choose between.
//
// The refusals are the rule's four edges: each pair the wrong way round, and the
// document that writes one member of a pair and is held to the other's default
// (the backoff pair's reading, D153). The two rows that are accepted are the
// other half: a written order, and a boundary stated once — min_pause ==
// max_pause is a chain allowed one pause of exactly the minimum, and
// wait_in_job == min_pause is a wait that is also the shortest pause, and
// neither is a contradiction.
func TestPauseSettingsAreOrdered(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block string
		want  string
		ok    bool
	}{
		{"the written order", `{"wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`, "", true},
		{"the whole block at its defaults", `{"wait_in_job": "5m", "min_pause": "30m", "max_pause": "6h"}`, "", true},
		{"a boundary stated once", `{"wait_in_job": "30m", "min_pause": "30m", "max_pause": "30m"}`, "", true},
		{"the in-job floor above the minimum", `{"wait_in_job": "40m", "min_pause": "30m"}`, "pause.wait_in_job", false},
		{"the minimum above the maximum", `{"min_pause": "8h", "max_pause": "6h"}`, "pause.min_pause", false},
		// An absent member is its default, so these two are the same two
		// refusals with one member written: a 5m floor is above a 4m maximum's
		// minimum, and a 30m minimum is below a 20m maximum.
		{"a maximum below the default minimum", `{"max_pause": "20m"}`, "pause.max_pause", false},
		{"an in-job floor above the default minimum", `{"wait_in_job": "45m"}`, "pause.wait_in_job", false},
		{"a value that is not a duration", `{"min_pause": "half an hour"}`, "pause.min_pause", false},
		{"a duration of zero", `{"max_pause": "0m"}`, "pause.max_pause", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Decode([]byte(pauseNode(tc.block)))
			if tc.ok {
				if err != nil {
					t.Fatalf("the node was refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("the node carrying %s was read, and the rule refuses it", tc.block)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not name %s: %v", tc.want, err)
			}
		})
	}
	// The block's member names are the documented ones, and the two reads split
	// the way they do for the routing table: the WRITER refuses a member this
	// release does not model (a misspelt name is not left at its default under
	// a node that appears to state it), while the READER skips one — the node
	// is written by the CLI and read by the credentials service, a separately
	// deployed binary, so a member a later release adds must not halt every run
	// of a project whose service predates it.
	if _, _, err := DecodeStrict([]byte(pauseNode(`{"wait_injob": "10m"}`))); err == nil {
		t.Error("the writer read a node spelling the member wait_injob: the name is not one the block is spelled with")
	}
	if _, _, err := Decode([]byte(pauseNode(`{"wait_injob": "10m"}`))); err != nil {
		t.Errorf("the reader refused a node with a member it does not model: %v", err)
	}
	// A member this release does model with a bad value is refused by both: the
	// tolerance is for the unknown, never for the known-and-wrong.
	if _, _, err := Decode([]byte(pauseNode(`{"min_pause": "half an hour"}`))); err == nil {
		t.Error("the reader read a min_pause that is not a duration: a known member with a bad value is refused")
	}
}

// TestPauseModeOff: the project's own switch (the owner's answer of
// 2026-12-07) — a written `pause.mode` turns pausing off, and every other
// spelling is the behaviour every release has had. An absent member and
// PauseModeOn are one answer through the accessor, a value the block does not
// know is refused naming the key and its two words, and min_pause/max_pause
// written beside `off` are accepted and ignored — a halt reads neither, so
// their order is not a rule it can break.
func TestPauseModeOff(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block string
		off   bool
	}{
		{"an absent member is on", `{"wait_in_job": "2m"}`, false},
		{"a written on is on", `{"mode": "on"}`, false},
		{"a written off is off", `{"mode": "off"}`, true},
		{"off beside the durations is off", `{"mode": "off", "wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, err := Decode([]byte(pauseNode(tc.block)))
			if err != nil {
				t.Fatalf("the node was refused: %v", err)
			}
			if got := p.Pause.PauseOff(); got != tc.off {
				t.Errorf("PauseOff() = %v, want %v for %s", got, tc.off, tc.block)
			}
		})
	}

	// The writer reads the same node: mode is a member this release models.
	if _, _, err := DecodeStrict([]byte(pauseNode(`{"mode": "off"}`))); err != nil {
		t.Errorf("the writer refuses a node carrying mode it is about to publish: %v", err)
	}

	// A value the block does not know is refused by ValidPause, naming the key
	// and the two words it accepts.
	_, _, err := Decode([]byte(pauseNode(`{"mode": "maybe"}`)))
	if err == nil {
		t.Fatal("a node spelling mode maybe was read")
	}
	for _, want := range []string{"pause.mode", `"maybe"`, `"on"`, `"off"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}

	// Pausing off makes min_pause and max_pause decide nothing, so a pair the
	// order rule would refuse on its own is accepted beside it — a halt reads
	// neither — while the in-job floor still applies and is still a duration.
	if _, _, err := Decode([]byte(pauseNode(`{"mode": "off", "min_pause": "8h", "max_pause": "6h"}`))); err != nil {
		t.Errorf("a node turning pausing off refused an out-of-order pair it ignores: %v", err)
	}
	if _, _, err := Decode([]byte(pauseNode(`{"mode": "off", "wait_in_job": "half an hour"}`))); err == nil {
		t.Error("a node turning pausing off read a wait_in_job that is not a duration: the in-job floor still applies")
	}
	// A written mode on its own is a block that states a member, so a publish
	// round-trips it: only a block that sets nothing at all is no block.
	p, _, err := Decode([]byte(pauseNode(`{"mode": "on"}`)))
	if err != nil || p.Pause == nil {
		t.Fatalf("a block carrying only mode = %+v, %v; want a block that states a member", p.Pause, err)
	}
	if z, _, err := Decode([]byte(pauseNode(`{}`))); err != nil || z.Pause != nil {
		t.Errorf("an empty block = %+v, %v; want no block", z.Pause, err)
	}
}

// TestAReaderThatPredatesThePauseKeyToleratesIt is the compatibility story of an
// unknown TOP-LEVEL key (R21, F49, contract-pause.md): the reader modelled here
// is older than the key itself — no release has shipped without `pause` since
// v0.30, so this is a binary from before the block existed — and it lists the
// key in UnknownKeys and reads every block it does know, `credentials` above
// all, which is the block the pause settings act on.
//
// It is NOT the release behind this one: that reader knows the key and decodes
// the block strictly, and the member this release adds inside it is refused by
// it whole (TestTheReleaseBehindRefusesAMemberInsidePause).
//
// The node is the case the acceptance names: this release writes `pause` beside
// `credentials`, and a reader that predates the key refuses nothing.
func TestAReaderThatPredatesThePauseKeyToleratesIt(t *testing.T) {
	raw := pauseNode(`{"wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`)
	p, found, err := Decode([]byte(raw))
	if err != nil || !found || p.Pause == nil {
		t.Fatalf("this Fugaro does not read its own node = (%v, %v, %v)", p, found, err)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("UnknownKeys = %v, want none: pause is a key this Fugaro reads", p.UnknownKeys)
	}

	preKey := make(map[string]bool, len(knownTopLevelKeys))
	for k, v := range knownTopLevelKeys {
		preKey[k] = v
	}
	delete(preKey, "pause")
	q, found, err := decodeWithKeys([]byte(raw), preKey)
	if err != nil || !found {
		t.Fatalf("the reader that predates the key refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"pause"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("the reader that predates the key lists UnknownKeys = %v, want %v", q.UnknownKeys, want)
	}
	// The credentials block is what that reader serves the project from, and it
	// is byte for byte what this release publishes: the settings travel beside it
	// and never inside it.
	if q.Credentials == nil || q.Credentials.Fallback != FallbackAuto || q.Credentials.WaitThreshold != "15m" {
		t.Errorf("the reader that predates the key did not read credentials whole: %+v", q.Credentials)
	}
	if q.Budget.Mode != "enforce" || q.Budget.PerRunUSD != 5 {
		t.Errorf("the rest of the policy is not in force beside the key: %+v", q.Budget)
	}

	// The writer is the same read with the strict half on: the block is one this
	// release models member by member, so a command lands it (DecodeStrict) and
	// its members are held to their spelling and their order.
	if _, _, err := DecodeStrict([]byte(raw)); err != nil {
		t.Errorf("the writer refuses a node it is about to publish: %v", err)
	}
	if _, _, err := DecodeStrict([]byte(pauseNode(`{"min_pause": "30m", "wait_in_job": "45m"}`))); err == nil {
		t.Error("the writer would land a node whose settings are out of order")
	}
}

// previousPause is the pause block as the release BEHIND this one spells it: the
// three durations R11 shipped (D3184, D3187, D3190) and no member beside them.
// It is written out here because no fixture can reach that binary, whose struct
// predates `mode` — the members are the difference a reader of that age carries
// and this node cannot state.
type previousPause struct {
	WaitInJob string `json:"wait_in_job"`
	MinPause  string `json:"min_pause"`
	MaxPause  string `json:"max_pause"`
}

// previousPauseRead is the reader that release is: it knows the `pause` key, and
// it decodes the block strictly (both of its sides did), so a member it does not
// model is an error, and its decodePolicy returns that error for the WHOLE
// policy — a run of that release meets a node carrying one and halts.
func previousPauseRead(t *testing.T, node string) error {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(node), &doc); err != nil {
		t.Fatalf("the fixture node is not an object: %v", err)
	}
	raw, ok := doc["pause"]
	if !ok {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var block previousPause
	return dec.Decode(&block)
}

// TestTheReleaseBehindRefusesAMemberInsidePause is the hazard the switch is
// written under, asked of the reader that carries it rather than the one this
// release adds: that release knows the key — it shipped with it — and decodes
// the block strictly, so a member inside the block it does not model is refused
// whole, and every run of the project halts on a policy it cannot read.
//
// The block this release publishes for a project that states nothing is the
// three members that reader reads; the same node carrying `mode` is refused. So
// the tolerance added to this release's own reader (Decode skips a member it
// does not model, the routing table's pair and the ground rule) is a change
// that reader never had and cannot be had by it, and it is why a publish writes
// `mode` only when the owner wrote the switch: a member put into the block by
// anything else would do to a service of the release behind what `mode` would
// have done to one of the release before this.
func TestTheReleaseBehindRefusesAMemberInsidePause(t *testing.T) {
	if err := previousPauseRead(t, pauseNode(`{"wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`)); err != nil {
		t.Errorf("the release behind refused the block it shipped with: %v", err)
	}
	err := previousPauseRead(t, pauseNode(`{"mode": "off", "wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`))
	if err == nil {
		t.Fatal("the release behind's reader read a node carrying mode: its decode of the block is strict, and the whole policy is what it answers that error for")
	}
	if !strings.Contains(err.Error(), "mode") {
		t.Errorf("the refusal does not name the member the reader does not know: %v", err)
	}
	// This release's reader is the other answer, and it is the one the node is
	// read by from here on: the same node is read whole and the switch with it.
	p, _, err := Decode([]byte(pauseNode(`{"mode": "off", "wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}`)))
	if err != nil || p.Pause == nil || !p.Pause.PauseOff() {
		t.Errorf("this release's reader refused or dropped the switch: (%+v, %v)", p.Pause, err)
	}
}

// TestUnsetOnExhaustedIsPause: version 13's default (D3853), read through the
// accessor a consumer uses — the credentials service walks the list (T2). An
// absent member and a written empty list are one answer, [pause], the behaviour
// every release has had; a written list reads as itself, in the order the
// operator wrote it, and the accessor hands the caller its own copy.
func TestUnsetOnExhaustedIsPause(t *testing.T) {
	var nilPause *Pause
	if got := nilPause.OnExhaustedSteps(); !slices.Equal(got, []string{"pause"}) {
		t.Errorf("a nil block answers %v, want [pause]", got)
	}
	for _, tc := range []struct {
		name  string
		block string
		want  []string
	}{
		{"no member at all", `{"wait_in_job": "2m"}`, []string{"pause"}},
		{"a written empty list", `{"on_exhausted": []}`, []string{"pause"}},
		{"a written pause", `{"on_exhausted": ["pause"]}`, []string{"pause"}},
		{"a written halt", `{"on_exhausted": ["halt"]}`, []string{"halt"}},
		{"the order is the operator's", `{"on_exhausted": ["pause", "halt"]}`, []string{"pause", "halt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, err := Decode([]byte(pauseNode(tc.block)))
			if err != nil {
				t.Fatalf("the node was refused: %v", err)
			}
			if got := p.Pause.OnExhaustedSteps(); !slices.Equal(got, tc.want) {
				t.Errorf("OnExhaustedSteps() = %v, want %v for %s", got, tc.want, tc.block)
			}
		})
	}
	// The accessor hands back the caller's own slice: mutating it does not reach
	// the policy's own list.
	p, _, err := Decode([]byte(pauseNode(`{"on_exhausted": ["halt"]}`)))
	if err != nil {
		t.Fatal(err)
	}
	got := p.Pause.OnExhaustedSteps()
	got[0] = "pause"
	if again := p.Pause.OnExhaustedSteps(); again[0] != "halt" {
		t.Errorf("OnExhaustedSteps() answered %v after the caller mutated the slice it was given, want the policy's own halt", again)
	}
	// An empty list states nothing: a block whose only member is one is no block,
	// the rule the empty block itself follows (SetsNothing).
	if q, _, err := Decode([]byte(pauseNode(`{"on_exhausted": []}`))); err != nil || q.Pause != nil {
		t.Errorf("a block whose only member is an empty list = %+v, %v; want no block", q.Pause, err)
	}
}

// TestOnExhaustedMustEndInHaltOrPause: version 13's one rule about the list
// (D3853) — it ends in a step a run may finish on, halt or pause, and every
// step is one this release serves — and the two refusals it words. The
// `continue:<token>` step T6 adds is refused here, both alone (the terminal
// rule names it) and earlier in a list (the membership rule names its place);
// the reader and the writer refuse the same bad values, because a known member
// with a bad value is refused by both (the block's pair, TestPauseSettingsAreOrdered).
func TestContinueStepNeedsATokenAndAnExpiry(t *testing.T) {
	tok, exp, ok := ContinueStep("continue:team-1@2027-01-31T00:00:00Z")
	if !ok || tok != "team-1" || exp.Year() != 2027 {
		t.Fatalf("a well-formed step was read as %q %v %v", tok, exp, ok)
	}
	for _, bad := range []string{"continue:team-1", "continue:@2027-01-31T00:00:00Z", "continue:a b@2027-01-31T00:00:00Z", "continue:t@2027-01-31", "halt"} {
		if _, _, ok := ContinueStep(bad); ok {
			t.Errorf("%q was read as a continue step", bad)
		}
	}
}

func TestOnExhaustedMustEndInHaltOrPause(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block string
		want  []string
	}{
		{"a continue step alone", `{"on_exhausted": ["continue:next"]}`, []string{"pause.on_exhausted", "must end in", `"halt"`, `"pause"`}},
		{"a continue step after a halt", `{"on_exhausted": ["halt", "continue:next"]}`, []string{"pause.on_exhausted", "must end in"}},
		{"a continue step with no expiry", `{"on_exhausted": ["continue:next", "halt"]}`, []string{"pause.on_exhausted[0]", "needs an expiry"}},
		{"a continue step with a bad expiry", `{"on_exhausted": ["continue:next@soon", "pause"]}`, []string{"pause.on_exhausted[0]", "needs an expiry"}},
		{"a continue step alone with an expiry", `{"on_exhausted": ["continue:next@2027-01-31T00:00:00Z"]}`, []string{"must end in"}},
		{"a word that is no step", `{"on_exhausted": ["wait", "halt"]}`, []string{"pause.on_exhausted[0]", "not a step this release serves"}},
		{"an empty step", `{"on_exhausted": [""]}`, []string{"pause.on_exhausted", "must end in"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, strict := range []bool{false, true} {
				var err error
				if strict {
					_, _, err = DecodeStrict([]byte(pauseNode(tc.block)))
				} else {
					_, _, err = Decode([]byte(pauseNode(tc.block)))
				}
				if err == nil {
					t.Fatalf("strict=%v: the node carrying %s was read, and the rule refuses it", strict, tc.block)
				}
				for _, want := range tc.want {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("strict=%v: the refusal does not name %s: %v", strict, want, err)
					}
				}
			}
		})
	}
	// The lists that obey the rule are read by the writer: one step alone, and
	// the two in either order.
	for _, block := range []string{
		`{"on_exhausted": ["halt"]}`,
		`{"on_exhausted": ["pause"]}`,
		`{"on_exhausted": ["halt", "pause"]}`,
		`{"on_exhausted": ["pause", "halt"]}`,
		`{"on_exhausted": ["continue:next@2027-01-31T00:00:00Z", "pause"]}`,
		`{"on_exhausted": ["continue:next@2027-01-31T00:00:00Z", "halt"]}`,
	} {
		if _, _, err := DecodeStrict([]byte(pauseNode(block))); err != nil {
			t.Errorf("the writer refuses a list that obeys the rule, %s: %v", block, err)
		}
	}
}

// pauseV12 is the pause block as the release BEHIND this one spells it: the
// three durations R11 shipped and the `mode` switch version 12 added, and no
// member beside them. It is written out here because no fixture can reach that
// binary, whose struct predates `on_exhausted`.
type pauseV12 struct {
	Mode      string `json:"mode"`
	WaitInJob string `json:"wait_in_job"`
	MinPause  string `json:"min_pause"`
	MaxPause  string `json:"max_pause"`
}

// pauseV12Read is the reader that release is, modelled on what it really does.
// It refuses a node ahead of it BY VERSION, before it reads any block: its gate
// is this release's (policy.go's `p.Version != Version && !ReadsVersion(
// p.Version)`), and a reader at 12 has no shape-free step to 13, so a version-13
// node is a VersionError for the whole policy. The `pause` block it does read is
// TOLERANT, as R11 made it: it skips a member it does not model, so a node that
// carried `on_exhausted` at a version it understands would read as one that
// pauses rather than fail — the silence the bump is what breaks.
func pauseV12Read(t *testing.T, node string) (*pauseV12, error) {
	t.Helper()
	var doc struct {
		Version int       `json:"version"`
		Pause   *pauseV12 `json:"pause"`
	}
	if err := json.Unmarshal([]byte(node), &doc); err != nil {
		t.Fatalf("the fixture node is not a policy object: %v", err)
	}
	const understood = 12
	if doc.Version > understood {
		return nil, &VersionError{Found: doc.Version, Understood: understood}
	}
	return doc.Pause, nil
}

// TestTheReleaseBehindRefusesOnExhausted is the hazard the bump to version 13
// is written under (F5), asked of the reader that carries it: the release
// behind knows the `pause` key — it shipped with it — but reads it TOLERANTLY
// (R11), so a member inside the block it does not model is skipped, not refused:
// it would read a node carrying `on_exhausted` as one that pauses, silently,
// which is the wrong answer the bump has to turn into a refusal. The refusal it
// does have is the version gate: the node this release publishes is version 14,
// and a reader at 12 refuses it whole, naming the two versions and no member.
//
// This release's own reader is the other answer, and it is the one the node is
// read by from here on.
func TestTheReleaseBehindRefusesOnExhausted(t *testing.T) {
	// The release behind reads the block it shipped with, tolerantly.
	block, err := pauseV12Read(t, `{"version": 12, "pause": {"wait_in_job": "2m", "min_pause": "30m", "max_pause": "6h"}}`)
	if err != nil || block == nil || block.WaitInJob != "2m" {
		t.Fatalf("the release behind did not read the block it shipped with: (%+v, %v)", block, err)
	}
	// A member it does not model is skipped, not refused — the durations are
	// read and the list is dropped, which is the silence the bump breaks.
	block, err = pauseV12Read(t, `{"version": 12, "pause": {"on_exhausted": ["halt"], "wait_in_job": "2m"}}`)
	if err != nil {
		t.Fatalf("the release behind's block read refused a member it does not model, and its reader is tolerant: %v", err)
	}
	if block == nil || block.WaitInJob != "2m" {
		t.Fatalf("the release behind read no durations from a node carrying on_exhausted: %+v", block)
	}
	// The refusal is the version: the node this release publishes is version 14,
	// and a reader at 12 refuses it whole.
	_, err = pauseV12Read(t, pauseNode(`{"on_exhausted": ["halt"]}`))
	ve, ok := err.(*VersionError)
	if !ok {
		t.Fatalf("the release behind answered the version-%d node with %v, want a VersionError: a reader at 12 has no shape-free step to it", Version, err)
	}
	if ve.Found != Version || ve.Understood != 12 {
		t.Errorf("the refusal names Found=%d, Understood=%d, want %d and 12", ve.Found, ve.Understood, Version)
	}
	sentence := SkewSentence(ve, ReaderRunner)
	for _, want := range []string{itoa(Version), "12"} {
		if !strings.Contains(sentence, want) {
			t.Errorf("the refusal sentence %q does not name %s", sentence, want)
		}
	}
	if strings.Contains(sentence, "on_exhausted") {
		t.Errorf("the refusal sentence %q names a member, and the refusal is by version, not by member", sentence)
	}
	// This release's reader is the other answer: the same node is read whole and
	// the list with it.
	p, _, err := Decode([]byte(pauseNode(`{"on_exhausted": ["halt"], "wait_in_job": "2m"}`)))
	if err != nil || p.Pause == nil {
		t.Fatalf("this release's reader refused or dropped the list: (%+v, %v)", p.Pause, err)
	}
	if got := p.Pause.OnExhaustedSteps(); !slices.Equal(got, []string{"halt"}) {
		t.Errorf("OnExhaustedSteps() = %v, want the written [halt]", got)
	}
}
