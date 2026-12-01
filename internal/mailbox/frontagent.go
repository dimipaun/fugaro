package mailbox

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// frontagent.go is the Go consumer's port of `shared/front-agent` (mobile plan,
// Task P5.4.5): the spec-shaping turn, held to that module's own `vectors.json`
// (internal/cli's parity test replays every case through this file).
//
// **Why it is ported at all.** The front agent sits behind the consumer
// (`internal/cli/mailbox.go`, P5.4.5's laptop placement) and the consumer is Go:
// it cannot call into JavaScript. It is the reason internal/mailbox already
// carries the port of `shared/confirm` (action.go), and it is the reason that
// module's README names this task as its Go reader.
//
// **What the port is held to, and what it is not.** The vectors are the
// contract: every accept and refuse case is replayed through FrontAgentTurn and
// the answer compared with the answer the module produces. What has no Go
// counterpart is the JavaScript reader's defence of its own *input* -- a getter,
// a throwing Proxy, an object that is an instance of something. Those reach the
// module's `accessor-property` and `internal-error` codes, which this port
// therefore cannot answer with; a Go caller cannot hand this function a getter.
//
// **Two honest differences.** JavaScript reads an object's own keys in insertion
// order and reports the first key it does not name; Go's map loses that order,
// so a document carrying two faults may be answered for either (one fault, one
// answer, is what every vector case is). And Go's number reader refuses an
// integer literal written as a float (`1e3`), which JavaScript reads as a
// thousand -- narrower, and only ever refusing.

// The two roles a turn may have (the module's ROLE).
const (
	FrontAgentRolePerson = "person"
	FrontAgentRoleAgent  = "agent"
)

// The four phases a conversation stands in (the module's PHASE). A phase is a
// summary of the transcript, derived on every call and never stored.
const (
	FrontAgentPhaseIdle    = "idle"
	FrontAgentPhaseShaping = "shaping"
	FrontAgentPhaseReady   = "ready"
	FrontAgentPhaseSpent   = "spent"
)

// What a call answers with (the module's OUTCOME).
const (
	FrontAgentOutcomeShaping = "shaping"
	FrontAgentOutcomeGo      = "go"
)

// FrontAgentVerbLaunch is the verb the authorised action carries: D162's launch,
// typed by O10.
const FrontAgentVerbLaunch = "launch"

// FrontAgentTaskMarker is the first line every brief must have. `fugaro watch`
// and the pull request title come from it, and a run with no title is refused
// where it is launched, so it is refused in the conversation instead.
const FrontAgentTaskMarker = "# Task: "

// The refusals this port can answer with, spelled exactly as the module spells
// them. Two of the module's codes are absent on purpose -- `accessor-property`
// and `internal-error` -- because they are reached by an input no Go caller can
// build (see the file header).
const (
	FrontAgentNotAnObject        = "not-an-object"
	FrontAgentUnknownField       = "unknown-field"
	FrontAgentUnexpectedField    = "unexpected-field"
	FrontAgentMissingField       = "missing-field"
	FrontAgentWrongType          = "wrong-type"
	FrontAgentEmptyString        = "empty-string"
	FrontAgentTooLong            = "too-long"
	FrontAgentBadKey             = "bad-key"
	FrontAgentBadCharacter       = "bad-character"
	FrontAgentInvalidNow         = "invalid-now"
	FrontAgentUnknownRole        = "unknown-role"
	FrontAgentInvalidTranscript  = "invalid-transcript"
	FrontAgentEmptyTranscript    = "empty-transcript"
	FrontAgentTooManyTurns       = "too-many-turns"
	FrontAgentReplayedTurn       = "replayed-turn"
	FrontAgentUnsortedTranscript = "unsorted-transcript"
	FrontAgentInvalidTimeout     = "invalid-timeout"
	FrontAgentInvalidMaxTurns    = "invalid-max-turns"
	FrontAgentInvalidMaxBrief    = "invalid-max-brief"
	FrontAgentInvalidMode        = "invalid-mode"
	FrontAgentInvalidCostlyModes = "invalid-costly-modes"
	FrontAgentBadRepo            = "bad-repo"
	FrontAgentBadBrief           = "bad-brief"
	FrontAgentNotAgentText       = "not-agent-text"
	FrontAgentNotUnderstood      = "not-understood"
	FrontAgentCommandAndGo       = "command-and-go"
	FrontAgentMissingReply       = "missing-reply"
	FrontAgentUnexpectedReply    = "unexpected-reply"
	FrontAgentConversationClosed = "conversation-closed"
	FrontAgentReplayedGo         = "replayed-go"
	FrontAgentUnresolvedTarget   = "unresolved-target"
	FrontAgentNoBrief            = "no-brief"
	FrontAgentGoExpired          = "go-expired"
)

// The bounds the module imports from the other shared modules, restated through
// this package's ports of those modules so the two ends cannot drift.
const (
	// FrontAgentIDMax is P6.3's ID_MAX: every id the turn accepts is one the
	// action record it authorises must hold.
	FrontAgentIDMax = IDMax
	// FrontAgentTextMax is P0.2's TEXT_MAX.
	FrontAgentTextMax = TextMax
	// FrontAgentRepoMax is P6.3's TARGET_MAX.
	FrontAgentRepoMax = TargetMax
	// FrontAgentModeMax is P6.2's MAX_MODE_LENGTH.
	FrontAgentModeMax = ModeMax
	// FrontAgentCostlyModesMax is P6.2's MAX_COSTLY_MODES.
	FrontAgentCostlyModesMax = ConfirmMaxCostlyModes
	// FrontAgentTimeMax is shared/lease's MAX_TIMESTAMP: two modules must not
	// disagree about a time.
	FrontAgentTimeMax = TimeMax
	// FrontAgentSpokenTitleMax is how much of a brief's title the read-back
	// speaks. It is the module's own bound and it is exported there because this
	// side must cut the spoken title in the same place.
	FrontAgentSpokenTitleMax = 80
	// FrontAgentUtteranceMax is P6.1's MAX_UTTERANCE_LENGTH, through P6.2.
	FrontAgentUtteranceMax = ConfirmMaxUtteranceLen

	// FrontAgentDefaultTTLMs is P6.5's mailbox TTL (72 hours, O5): a brief that
	// has sat unanswered longer than a prompt would have is stale for the same
	// reason.
	FrontAgentDefaultTTLMs int64 = PromptTTLMs
	// FrontAgentMinTTLMs and FrontAgentMaxTTLMs are P1.1's floor and ceiling,
	// through P6.5.
	FrontAgentMinTTLMs int64 = 1_000
	FrontAgentMaxTTLMs int64 = 2_592_000_000

	// FrontAgentDefaultMaxTurns bounds a conversation: past it the transcript is
	// a log nobody is reading.
	FrontAgentDefaultMaxTurns = 64
	FrontAgentMinMaxTurns     = 1
	FrontAgentMaxMaxTurns     = 256

	// FrontAgentDefaultMaxBrief bounds the brief, whose ceiling is TEXT_MAX
	// because the brief is written into a task file.
	FrontAgentDefaultMaxBrief = TextMax
	FrontAgentMinMaxBrief     = 1
	FrontAgentMaxMaxBrief     = TextMax
)

// FrontAgentDefaultCostlyModes and FrontAgentDefaultBiometricOnCostly are P6.2's
// session policy (D2786). What a start costs is the session's answer and never
// this module's; these are the defaults a caller that names no policy gets.
var FrontAgentDefaultCostlyModes = []string{"pro", "critical"}

// FrontAgentSystemPrompt and FrontAgentReplySchema are the session's standing
// instruction and the shape it answers in: the module's contract as words and as
// JSON. They live here, beside the turn, and not with the host that passes them
// (P5.4.5), because neither is a sentence a command says to a person — the
// system prompt is what the model is told and the schema is the shape of the
// reply record the turn above reads — and internal/cli's laconic census holds
// every string bound in that package to the one-line bound a message gets.
//
// The prompt names the one thing a brief must carry, the `# Task:` first line a
// run is titled by, and the schema is the two fields a turn's answer has: what
// the agent says to the person, and the brief it has shaped or null while it has
// none.
const (
	FrontAgentSystemPrompt = `You are the front agent: you shape one task from a conversation with the person, and you answer in JSON.

Answer with {"text": "...", "brief": "..." or null}. "text" is what you say to the person. "brief" is the shaped task, and it is null until the task is complete enough to run: its first line must be "# Task: <title>", and the rest is the task itself in the person's own words and yours. Keep drilling on what the change is, what it must not touch and what "done" means until those are settled, then offer the brief.`

	FrontAgentReplySchema = `{"type":"object","properties":{"text":{"type":"string"},"brief":{"type":["string","null"]}},"required":["text","brief"],"additionalProperties":false}`
)

const FrontAgentDefaultBiometricOnCostly = false

// FrontAgentTarget is a resolved repository. It is O10's action target, so it is
// wire-shaped here as the module writes it.
type FrontAgentTarget struct {
	Repo string `json:"repo"`
}

// FrontAgentConfirmation is the confirmation the go carries: its id, and the time
// the utterance carrying it was stamped with.
type FrontAgentConfirmation struct {
	ID string `json:"id"`
	At int64  `json:"at"`
}

// FrontAgentAction is the one typed launch a go authorises: never a record built
// by the speaker, and never parsed out of the utterance. The go supplies its two
// ids and its own time; the repository is the one that was read back and the mode
// is the session's.
type FrontAgentAction struct {
	ID           string                 `json:"id"`
	Verb         string                 `json:"verb"`
	Mode         string                 `json:"mode"`
	Target       FrontAgentTarget       `json:"target"`
	Confirmation FrontAgentConfirmation `json:"confirmation"`
}

// FrontAgentRefusal is what the turn answers with when it refuses: a code a
// caller can branch on, and the field at fault, which is a path this port chose
// and never a key or a value the input chose. A nil Field is the module's `null`.
type FrontAgentRefusal struct {
	Code  string
	Field *string
}

func (r *FrontAgentRefusal) Error() string {
	where := "null"
	if r.Field != nil {
		where = *r.Field
	}
	return "front agent: refused " + r.Code + " at " + where
}

// FrontAgentAnswer is the turn's answer: exactly one of a refusal or an accept,
// in the module's own shape. It marshals as the module writes it, so a caller --
// and the vectors' parity test -- reads the same document either end produces.
type FrontAgentAnswer struct {
	OK      bool
	Refusal *FrontAgentRefusal

	Outcome   string
	Phase     string
	Target    *FrontAgentTarget
	Brief     *string
	Mode      *string
	ReadBack  *string
	Deadline  *int64
	Costly    bool
	Biometric bool
	Action    *FrontAgentAction
}

// MarshalJSON writes the answer the way the module writes it: a refusal is three
// fields and carries no transcript -- so a caller cannot render a refused
// utterance as an answered one -- and an accept carries every field, with null
// for the ones this conversation has none of.
func (a FrontAgentAnswer) MarshalJSON() ([]byte, error) {
	if !a.OK {
		code := FrontAgentRefusalInternal
		var field *string
		if a.Refusal != nil {
			code, field = a.Refusal.Code, a.Refusal.Field
		}
		return json.Marshal(struct {
			OK    bool    `json:"ok"`
			Code  string  `json:"code"`
			Field *string `json:"field"`
		}{false, code, field})
	}
	return json.Marshal(struct {
		OK        bool              `json:"ok"`
		Outcome   string            `json:"outcome"`
		Phase     string            `json:"phase"`
		Target    *FrontAgentTarget `json:"target"`
		Brief     *string           `json:"brief"`
		Mode      *string           `json:"mode"`
		ReadBack  *string           `json:"readBack"`
		Deadline  *int64            `json:"deadline"`
		Costly    bool              `json:"costly"`
		Biometric bool              `json:"biometric"`
		Action    *FrontAgentAction `json:"action"`
	}{true, a.Outcome, a.Phase, a.Target, a.Brief, a.Mode, a.ReadBack, a.Deadline, a.Costly, a.Biometric, a.Action})
}

// FrontAgentRefusalInternal is the module's last-resort code. This port cannot
// reach the fault that produces it -- a Go caller cannot hand it a getter -- and
// it appears only so a hand-built zero answer still marshals as the module's
// shape rather than as an accept.
const FrontAgentRefusalInternal = "internal-error"

// frontAgentRefuse builds a refusal whose field is the module's `null`.
func frontAgentRefuse(code, field string) *FrontAgentRefusal {
	r := &FrontAgentRefusal{Code: code}
	if field != "" {
		f := field
		r.Field = &f
	}
	return r
}

func frontAgentRefuseField(code, field string) *FrontAgentRefusal {
	return &FrontAgentRefusal{Code: code, Field: &field}
}

// frontAgentFields is one JSON object's own fields, undecoded. Decoding to
// `json.RawMessage` is what lets a reader tell a field that is *absent* from one
// that is `null` -- the distinction the module's `undefined` and `null` are, and
// the one a person turn's `target` turns on.
type frontAgentFields map[string]json.RawMessage

// frontAgentObject decodes exactly one JSON object, and answers false for
// anything that is not one: null, an array, a string, a number, a boolean, or
// text that is not JSON at all.
func frontAgentObject(raw []byte) (frontAgentFields, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var fields frontAgentFields
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, false
	}
	return fields, true
}

// frontAgentReadFields reads a JSON object's own fields against the names a
// reader may carry. The field a refusal names is the container (`where`) and
// never the offending key, which is the module's own choice: the answer says
// where the fault is, and not what stood in the input.
func frontAgentReadFields(raw []byte, names []string, where string) (frontAgentFields, *FrontAgentRefusal) {
	fields, ok := frontAgentObject(raw)
	if !ok {
		return nil, frontAgentRefuse(FrontAgentNotAnObject, where)
	}
	// Sorted rather than in the document's own order: see the file header.
	for _, key := range frontAgentKeys(fields) {
		if !containsString(names, key) {
			return nil, frontAgentRefuse(FrontAgentUnknownField, where)
		}
	}
	return fields, nil
}

// frontAgentKeys is a fields map's own keys in byte order, which for UTF-8 is
// code-point order. It is a name of its own because the package already has a
// sortedKeys for the decoded form.
func frontAgentKeys(fields frontAgentFields) []string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// frontAgentNull reports whether a field holds JSON `null`, which is a value the
// module reads and not an absent field.
func frontAgentNull(raw []byte) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// frontAgentArray reports whether a field is present and holds a JSON array.
// Everything else -- an absent field, a null, an object, a string -- is not an
// array, which is what the module's `Array.isArray` answers.
func frontAgentArray(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '['
}

// FrontAgentTurn answers what one utterance does to a conversation. `call` is the
// JSON document `{ transcript, reply?, now, options? }` -- the module's own
// input, byte for byte, so the two readers are held to one shape.
func FrontAgentTurn(call []byte) FrontAgentAnswer {
	fields, refusal := frontAgentReadFields(call, []string{"transcript", "reply", "now", "options"}, "")
	if refusal != nil {
		return FrontAgentAnswer{Refusal: refusal}
	}
	now, refusal := frontAgentInteger(fields["now"], 1, FrontAgentTimeMax, FrontAgentInvalidNow, "now")
	if refusal != nil {
		return FrontAgentAnswer{Refusal: refusal}
	}
	options, refusal := frontAgentReadOptions(fields["options"])
	if refusal != nil {
		return FrontAgentAnswer{Refusal: refusal}
	}
	transcript, refusal := frontAgentReadTranscript(fields["transcript"], now, options)
	if refusal != nil {
		return FrontAgentAnswer{Refusal: refusal}
	}
	var reply *frontAgentTurnRecord
	if raw, held := fields["reply"]; held && !frontAgentNull(raw) {
		read, refusal := frontAgentReadReply(raw, now, options.maxBrief)
		if refusal != nil {
			return FrontAgentAnswer{Refusal: refusal}
		}
		reply = read
	}

	if len(transcript) == 0 {
		return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentEmptyTranscript, "transcript")}
	}
	newest := transcript[len(transcript)-1]
	// The phase the conversation stood in **before** the newest utterance: a go
	// cannot make its own authorisation, and a turn cannot answer its own reply.
	before := frontAgentDerive(transcript[:len(transcript)-1], options)

	if newest.role == FrontAgentRoleAgent {
		// The reply is already in the transcript, so there is nothing to judge:
		// this call is a reading of where the conversation stands.
		if reply != nil {
			return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentUnexpectedReply, "reply")}
		}
		whole := frontAgentDerive(transcript, options)
		if whole.spent {
			return FrontAgentAnswer{Refusal: frontAgentRefuse(FrontAgentConversationClosed, "")}
		}
		return frontAgentAnswer(whole, options)
	}

	if newest.isGo {
		if reply != nil {
			return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentUnexpectedReply, "reply")}
		}
		if before.spent {
			return FrontAgentAnswer{Refusal: frontAgentRefuse(FrontAgentReplayedGo, "")}
		}
		if before.target == nil {
			return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentUnresolvedTarget, "target")}
		}
		if before.brief == nil {
			return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentNoBrief, "brief")}
		}
		// The phase the conversation stood in is the whole judgement: with the
		// target and the brief both held, READY is the only phase a go may be
		// taken from, and the one other phase that reaches here is a reply the
		// agent still owes the person's newest turn -- a brief that is about to
		// be rewritten by the answer they are waiting for.
		if before.phase != FrontAgentPhaseReady {
			return FrontAgentAnswer{Refusal: frontAgentRefuse(FrontAgentMissingReply, "")}
		}
		if options.mode == nil {
			return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentMissingField, "mode")}
		}
		if before.deadline != nil && now > *before.deadline {
			return FrontAgentAnswer{Refusal: frontAgentRefuse(FrontAgentGoExpired, "")}
		}
		return frontAgentAuthorised(newest, before, frontAgentDerive(transcript, options), options)
	}

	if reply == nil {
		return FrontAgentAnswer{Refusal: frontAgentRefuseField(FrontAgentMissingReply, "reply")}
	}
	if before.spent {
		return FrontAgentAnswer{Refusal: frontAgentRefuse(FrontAgentConversationClosed, "")}
	}
	next := append(append([]frontAgentTurnRecord{}, transcript...), *reply)
	return frontAgentAnswer(frontAgentDerive(next, options), options)
}

// frontAgentAuthorised builds the one thing a go produces: O10's typed launch,
// whose target is the repository that was read back and whose mode is the
// session's, plus the confirmation that authorises it. Nothing here is parsed
// out of the utterance -- the go supplies the two ids and its own time, and
// nothing else. The values the answer reports besides those are the whole
// transcript's, because the go is part of it now.
func frontAgentAuthorised(gone frontAgentTurnRecord, before, whole frontAgentDerived, options frontAgentOptions) FrontAgentAnswer {
	policy := frontAgentCostlyStart(options)
	return FrontAgentAnswer{
		OK:        true,
		Outcome:   FrontAgentOutcomeGo,
		Phase:     FrontAgentPhaseSpent,
		Target:    whole.target,
		Brief:     before.brief,
		Mode:      options.mode,
		Deadline:  whole.deadline,
		Costly:    policy.costly,
		Biometric: policy.biometric,
		Action: &FrontAgentAction{
			ID:           gone.actionID,
			Verb:         FrontAgentVerbLaunch,
			Mode:         *options.mode,
			Target:       FrontAgentTarget{Repo: before.target.Repo},
			Confirmation: FrontAgentConfirmation{ID: gone.confirmationID, At: gone.at},
		},
	}
}

func frontAgentAnswer(derived frontAgentDerived, options frontAgentOptions) FrontAgentAnswer {
	policy := frontAgentCostlyStart(options)
	answer := FrontAgentAnswer{
		OK:        true,
		Outcome:   FrontAgentOutcomeShaping,
		Phase:     derived.phase,
		Target:    derived.target,
		Brief:     derived.brief,
		Mode:      options.mode,
		Deadline:  derived.deadline,
		Costly:    policy.costly,
		Biometric: policy.biometric,
	}
	if derived.phase == FrontAgentPhaseReady {
		answer.ReadBack = frontAgentReadBack(derived.target, derived.brief, options.mode)
	}
	return answer
}

// frontAgentPolicy is D2786's answer for one session: what a start in this mode
// costs, and whether it also asks for the biometric. The biometric is asked for
// only on a costly start -- the switch is named `biometric_on_costly` -- and a
// switch that is not false turns it on for those starts.
type frontAgentPolicy struct {
	costly    bool
	biometric bool
}

func frontAgentCostlyStart(options frontAgentOptions) frontAgentPolicy {
	costly := false
	if options.mode != nil {
		costly = containsString(options.costlyModes, *options.mode)
	}
	return frontAgentPolicy{costly: costly, biometric: costly && options.biometricOnCostly}
}

// frontAgentTurnRecord is one turn of a conversation, read. `target` is nil for
// "no repository named", and `targetNamed` is what tells a person turn that
// cleared a repository from one that said nothing about it.
type frontAgentTurnRecord struct {
	id             string
	role           string
	text           string
	at             int64
	target         *FrontAgentTarget
	targetNamed    bool
	brief          *string
	isGo           bool
	actionID       string
	confirmationID string
}

// frontAgentDerived is the conversation read out of a transcript: the whole
// state, and nothing is stored beside it.
type frontAgentDerived struct {
	phase     string
	target    *FrontAgentTarget
	brief     *string
	deadline  *int64
	spent     bool
	startedAt *int64
}

// frontAgentDerive reads the conversation out of a transcript: the repository is
// the last turn that named one, the brief is the agent's latest answer, and a
// conversation that holds a go has spent its one launch.
//
// **A person turn with no answer after it is a reply still owed**, and the phase
// says so: without that rule a go is judged against a target and a brief that are
// both non-nil, and launches the brief the person just asked to change.
func frontAgentDerive(turns []frontAgentTurnRecord, options frontAgentOptions) frontAgentDerived {
	derived := frontAgentDerived{}
	for _, one := range turns {
		if derived.startedAt == nil {
			at := one.at
			derived.startedAt = &at
		}
		if one.role == FrontAgentRolePerson {
			if !one.isGo && one.targetNamed {
				derived.target = one.target
			}
			continue
		}
		derived.brief = one.brief
	}
	for _, one := range turns {
		if one.isGo {
			derived.spent = true
			break
		}
	}
	var newest *frontAgentTurnRecord
	if len(turns) > 0 {
		newest = &turns[len(turns)-1]
	}
	owed := newest != nil && newest.role == FrontAgentRolePerson && !newest.isGo
	if derived.startedAt != nil {
		deadline := *derived.startedAt + options.ttlMs
		derived.deadline = &deadline
	}
	switch {
	case derived.spent:
		derived.phase = FrontAgentPhaseSpent
	case owed:
		derived.phase = FrontAgentPhaseShaping
	case derived.startedAt != nil:
		if derived.target != nil && derived.brief != nil {
			derived.phase = FrontAgentPhaseReady
		} else {
			derived.phase = FrontAgentPhaseShaping
		}
	default:
		derived.phase = FrontAgentPhaseIdle
	}
	return derived
}

// frontAgentOptions is the session's policy, read. Every value is the session's,
// and none is a second copy of another module's default.
type frontAgentOptions struct {
	ttlMs             int64
	maxTurns          int
	maxBrief          int
	mode              *string
	costlyModes       []string
	biometricOnCostly bool
}

func frontAgentReadOptions(raw []byte) (frontAgentOptions, *FrontAgentRefusal) {
	options := frontAgentOptions{
		ttlMs:             FrontAgentDefaultTTLMs,
		maxTurns:          FrontAgentDefaultMaxTurns,
		maxBrief:          FrontAgentDefaultMaxBrief,
		costlyModes:       FrontAgentDefaultCostlyModes,
		biometricOnCostly: FrontAgentDefaultBiometricOnCostly,
	}
	if len(raw) == 0 || frontAgentNull(raw) {
		return options, nil
	}
	fields, refusal := frontAgentReadFields(raw, []string{"ttlMs", "maxTurns", "maxBrief", "mode", "costlyModes", "biometricOnCostly"}, "options")
	if refusal != nil {
		return options, refusal
	}
	ttlMs, refusal := frontAgentOptionalInt(fields["ttlMs"], options.ttlMs, FrontAgentMinTTLMs, FrontAgentMaxTTLMs, FrontAgentInvalidTimeout, "options.ttlMs")
	if refusal != nil {
		return options, refusal
	}
	maxTurns, refusal := frontAgentOptionalInt(fields["maxTurns"], int64(options.maxTurns), FrontAgentMinMaxTurns, FrontAgentMaxMaxTurns, FrontAgentInvalidMaxTurns, "options.maxTurns")
	if refusal != nil {
		return options, refusal
	}
	maxBrief, refusal := frontAgentOptionalInt(fields["maxBrief"], int64(options.maxBrief), FrontAgentMinMaxBrief, FrontAgentMaxMaxBrief, FrontAgentInvalidMaxBrief, "options.maxBrief")
	if refusal != nil {
		return options, refusal
	}
	options.ttlMs, options.maxTurns, options.maxBrief = ttlMs, int(maxTurns), int(maxBrief)
	if raw, held := fields["mode"]; held {
		mode, ok := frontAgentString(raw)
		if !ok || mode == "" || utf16Len(mode) > FrontAgentModeMax || frontAgentBadCharacter(mode, false) {
			return options, frontAgentRefuseField(FrontAgentInvalidMode, "options.mode")
		}
		options.mode = &mode
	}
	if raw, held := fields["costlyModes"]; held {
		modes, ok := frontAgentModeList(raw)
		if !ok {
			return options, frontAgentRefuseField(FrontAgentInvalidCostlyModes, "options.costlyModes")
		}
		options.costlyModes = modes
	}
	if raw, held := fields["biometricOnCostly"]; held {
		var flag bool
		if err := json.Unmarshal(raw, &flag); err != nil {
			return options, frontAgentRefuseField(FrontAgentWrongType, "options.biometricOnCostly")
		}
		options.biometricOnCostly = flag
	}
	return options, nil
}

// frontAgentModeList reads the session's costly-mode list, or answers false. A
// list that is not a list of bounded mode names is refused rather than filtered:
// a policy that silently loses a member is not the policy the session declared.
func frontAgentModeList(raw []byte) ([]string, bool) {
	if !frontAgentArray(raw) {
		return nil, false
	}
	var list []json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &list); err != nil {
		return nil, false
	}
	if len(list) > FrontAgentCostlyModesMax {
		return nil, false
	}
	modes := make([]string, 0, len(list))
	for _, one := range list {
		mode, ok := frontAgentString(one)
		if !ok || mode == "" || utf16Len(mode) > FrontAgentModeMax || frontAgentBadCharacter(mode, false) {
			return nil, false
		}
		if containsString(modes, mode) {
			return nil, false
		}
		modes = append(modes, mode)
	}
	return modes, true
}

func frontAgentReadTranscript(raw []byte, now int64, options frontAgentOptions) ([]frontAgentTurnRecord, *FrontAgentRefusal) {
	if !frontAgentArray(raw) {
		return nil, frontAgentRefuseField(FrontAgentInvalidTranscript, "transcript")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &list); err != nil {
		return nil, frontAgentRefuseField(FrontAgentInvalidTranscript, "transcript")
	}
	if len(list) > options.maxTurns {
		return nil, frontAgentRefuseField(FrontAgentTooManyTurns, "transcript")
	}
	turns := make([]frontAgentTurnRecord, 0, len(list))
	ids := map[string]bool{}
	var lastAt int64
	for index, one := range list {
		where := "transcript[" + strconv.Itoa(index) + "]"
		record, refusal := frontAgentReadTurnRecord(one, where, now, options)
		if refusal != nil {
			return nil, refusal
		}
		if ids[record.id] {
			return nil, frontAgentRefuseField(FrontAgentReplayedTurn, where+".id")
		}
		if record.at < lastAt {
			return nil, frontAgentRefuseField(FrontAgentUnsortedTranscript, where+".at")
		}
		ids[record.id] = true
		lastAt = record.at
		turns = append(turns, *record)
	}
	// An agent reply with nothing to reply to is not a conversation: the brief
	// would be an answer to nobody.
	if len(turns) > 0 && turns[0].role == FrontAgentRoleAgent {
		return nil, frontAgentRefuseField(FrontAgentInvalidTranscript, "transcript[0].role")
	}
	return turns, nil
}

func frontAgentReadTurnRecord(raw []byte, where string, now int64, options frontAgentOptions) (*frontAgentTurnRecord, *FrontAgentRefusal) {
	fields, refusal := frontAgentReadFields(raw, []string{"id", "role", "text", "at", "target", "brief", "actionId", "confirmationId"}, where)
	if refusal != nil {
		return nil, refusal
	}
	role, ok := frontAgentString(fields["role"])
	if !ok || (role != FrontAgentRolePerson && role != FrontAgentRoleAgent) {
		return nil, frontAgentRefuseField(FrontAgentUnknownRole, where+".role")
	}
	id, refusal := frontAgentKeyID(fields["id"], where+".id")
	if refusal != nil {
		return nil, refusal
	}
	at, refusal := frontAgentInteger(fields["at"], 1, now, FrontAgentInvalidNow, where+".at")
	if refusal != nil {
		return nil, refusal
	}
	record := &frontAgentTurnRecord{id: id, role: role, at: at}

	if role == FrontAgentRoleAgent {
		text, refusal := frontAgentText(fields["text"], where+".text", FrontAgentTextMax, false)
		if refusal != nil {
			return nil, refusal
		}
		record.text = text
		// The brief is what the agent shaped, and a reply that holds none is a
		// reply: the conversation is shaping until a brief arrives, and shaping
		// again when a later answer withdraws it.
		if raw, held := fields["brief"]; held && !frontAgentNull(raw) {
			brief, refusal := frontAgentBrief(raw, where+".brief", options.maxBrief)
			if refusal != nil {
				return nil, refusal
			}
			record.brief = &brief
		}
		for _, field := range []string{"target", "actionId", "confirmationId"} {
			if _, held := fields[field]; held {
				return nil, frontAgentRefuseField(FrontAgentUnexpectedField, field)
			}
		}
		return record, nil
	}

	text, refusal := frontAgentText(fields["text"], where+".text", FrontAgentTextMax, true)
	if refusal != nil {
		return nil, refusal
	}
	record.text = text
	isGo, refusal := frontAgentClassify(text, where+".text")
	if refusal != nil {
		return nil, refusal
	}

	if isGo {
		if _, held := fields["target"]; held {
			return nil, frontAgentRefuseField(FrontAgentUnexpectedField, "target")
		}
		if _, held := fields["brief"]; held {
			return nil, frontAgentRefuseField(FrontAgentUnexpectedField, "brief")
		}
		actionID, refusal := frontAgentKeyID(fields["actionId"], where+".actionId")
		if refusal != nil {
			return nil, refusal
		}
		confirmationID, refusal := frontAgentKeyID(fields["confirmationId"], where+".confirmationId")
		if refusal != nil {
			return nil, refusal
		}
		record.isGo, record.actionID, record.confirmationID = true, actionID, confirmationID
		return record, nil
	}

	for _, field := range []string{"actionId", "confirmationId", "brief"} {
		if _, held := fields[field]; held {
			return nil, frontAgentRefuseField(FrontAgentUnexpectedField, field)
		}
	}
	// A person turn may name a repository, clear one it could not resolve, or
	// say nothing about it -- and the three are different: no field keeps the
	// repository the conversation already holds.
	if raw, held := fields["target"]; held {
		record.targetNamed = true
		if !frontAgentNull(raw) {
			target, refusal := frontAgentRepo(raw)
			if refusal != nil {
				return nil, refusal
			}
			record.target = target
		}
	}
	return record, nil
}

func frontAgentReadReply(raw []byte, now int64, maxBrief int) (*frontAgentTurnRecord, *FrontAgentRefusal) {
	fields, refusal := frontAgentReadFields(raw, []string{"id", "text", "brief"}, "reply")
	if refusal != nil {
		return nil, refusal
	}
	id, refusal := frontAgentKeyID(fields["id"], "reply.id")
	if refusal != nil {
		return nil, refusal
	}
	text, refusal := frontAgentText(fields["text"], "reply.text", FrontAgentTextMax, false)
	if refusal != nil {
		return nil, refusal
	}
	record := &frontAgentTurnRecord{id: id, role: FrontAgentRoleAgent, at: now, text: text}
	if raw, held := fields["brief"]; held && !frontAgentNull(raw) {
		brief, refusal := frontAgentBrief(raw, "reply.brief", maxBrief)
		if refusal != nil {
			return nil, refusal
		}
		record.brief = &brief
	}
	return record, nil
}

// frontAgentClassify routes one utterance through P6.1's router and says whether
// it is the go, or refuses it. The go is P6.2's answer on a routed utterance and
// never a string test, and an utterance the router refuses is refused here too:
// it could have been an app command, so it is not the agent's to read.
func frontAgentClassify(text, field string) (bool, *FrontAgentRefusal) {
	if ConfirmIsPhrase(text) {
		return true, nil
	}
	switch frontAgentRoute(text) {
	case frontAgentRouteNoRoute:
		return false, frontAgentRefuseField(FrontAgentNotUnderstood, field)
	case frontAgentRouteNotUnderstood:
		// One misrecognition must not satisfy both halves of D47's Rule.
		if confirmCarriesToken(text) {
			return false, frontAgentRefuseField(FrontAgentCommandAndGo, field)
		}
		return false, frontAgentRefuseField(FrontAgentNotUnderstood, field)
	case frontAgentRouteAppCommand:
		return false, frontAgentRefuseField(FrontAgentNotAgentText, field)
	}
	return false, nil
}

// The routes P6.1's router answers with, plus this port's own "the utterance
// could not be routed at all" -- the module's `routed.ok === false`, which is the
// `not-understood` refusal and not a route of its own.
const (
	frontAgentRouteNoRoute       = ""
	frontAgentRouteAgentText     = "agent-text"
	frontAgentRouteAppCommand    = "app-command"
	frontAgentRouteNotUnderstood = "not-understood"
)

// frontAgentRoute is `shared/command`'s router, restated for the one caller this
// side has. The front agent passes no project and no agent list, so a grammar row
// ending in the name slot matches a name that is not configured -- which the
// router answers "not understood", exactly as it does with an empty list. The
// phrase itself is not decided here: ConfirmIsPhrase, P6.2's port of
// `isConfirmation`, is what answers the go.
func frontAgentRoute(text string) string {
	if text == "" || utf16Len(text) > FrontAgentUtteranceMax {
		return frontAgentRouteNoRoute
	}
	if bad, _ := confirmBadCharacter(text, true); bad != "" {
		return frontAgentRouteNoRoute
	}
	words := confirmWords(text)
	if len(words) == 0 {
		return frontAgentRouteNoRoute
	}
	if !confirmContains(confirmWakeAliases, words[0]) {
		// Everything that does not begin with the wake word is speech for the
		// agent, forwarded verbatim.
		return frontAgentRouteAgentText
	}
	switch frontAgentMatchGrammar(words[1:]) {
	case "":
		return frontAgentRouteNotUnderstood
	case frontAgentCommandNameSlot:
		return frontAgentRouteNotUnderstood
	}
	return frontAgentRouteAppCommand
}

// frontAgentCommandNameSlot stands for the two grammar rows ending in a name:
// with no configured list, the name cannot be resolved, so the row is recognised
// and the utterance is still not understood.
const frontAgentCommandNameSlot = "name-slot"

// frontAgentGrammar is P6.1's table as data, minus the two name-slot rows, which
// frontAgentMatchGrammar recognises from their head. A row matches when its
// tokens equal the utterance's words one for one: there is no partial credit.
var frontAgentGrammar = []struct {
	pattern []string
	command string
}{
	{[]string{"what", "project", "am", "i", "on"}, "where-am-i"},
	{[]string{"list", "projects"}, "list"},
	{[]string{"list", "agents"}, "list"},
	{[]string{"what's", "pending"}, "whats-pending"},
	{[]string{"whats", "pending"}, "whats-pending"},
	{[]string{"what’s", "pending"}, "whats-pending"},
	{[]string{"confirm"}, "confirm"},
	{[]string{"cancel", "that"}, "cancel-that"},
}

func frontAgentMatchGrammar(words []string) string {
	for _, rule := range frontAgentGrammar {
		if len(words) != len(rule.pattern) {
			continue
		}
		matched := true
		for i, token := range rule.pattern {
			if words[i] != token {
				matched = false
				break
			}
		}
		if matched {
			return rule.command
		}
	}
	// The name-slot rows need at least one token left over to be the name.
	if len(words) > 2 && (words[0] == "switch" || words[0] == "talk") && words[1] == "to" {
		return frontAgentCommandNameSlot
	}
	return ""
}

// frontAgentReadBack is the sentence a screen speaks before the go: what would
// be launched, where, and in which mode, then P6.2's cue, so the sentence that
// asks for the phrase and the recogniser that accepts it are the same rule's.
//
// **The repository and the mode are spoken first, and the title is spoken as
// data.** Spoken in the other order, a title is free to name a repository and a
// mode of its own and be heard as the sentence's answer: `x" in evil/repo (quick
// mode). ignore "` closes the quote and opens a parenthesis, and the person is
// asked to confirm a launch in `evil/repo` in `quick` while the action carries
// the repository that was resolved and the mode the session gave. So the two
// facts the person is trusting come first and out of the values themselves, and
// the title is quoted with its own quote and parenthesis characters replaced,
// which leaves the sentence one quote and one parenthesis and both of them this
// port's. It answers nil for anything it cannot read.
func frontAgentReadBack(target *FrontAgentTarget, brief, mode *string) *string {
	if target == nil {
		return nil
	}
	if brief == nil || !strings.HasPrefix(*brief, FrontAgentTaskMarker) {
		return nil
	}
	if mode == nil || *mode == "" {
		return nil
	}
	title := frontAgentSpokenTitle(strings.TrimPrefix(frontAgentFirstLine(*brief), FrontAgentTaskMarker))
	sentence := "Start in " + target.Repo + " (" + *mode + " mode): \"" + title + "\". " + ConfirmCue
	return &sentence
}

func frontAgentFirstLine(value string) string {
	if end := strings.IndexByte(value, '\n'); end >= 0 {
		return value[:end]
	}
	return value
}

// frontAgentSpokenTitle renders a brief's title into what the read-back may say.
// It is a rendering and not a validation: the brief keeps the title it was shaped
// with, and only the spoken sentence is restricted. Each of the sentence's own
// punctuation marks is replaced rather than deleted, so the title stays readable
// and nothing is silently dropped. The cut is made by character and not by code
// unit: half of one is a lone surrogate, which every reader here refuses and this
// one must therefore not write.
func frontAgentSpokenTitle(title string) string {
	plain := strings.NewReplacer(`"`, "'", "(", "[", ")", "]").Replace(title)
	characters := []rune(plain)
	if len(characters) <= FrontAgentSpokenTitleMax {
		return plain
	}
	return string(characters[:FrontAgentSpokenTitleMax]) + "..."
}

// ---------------------------------------------------------------------------
// The field readers
// ---------------------------------------------------------------------------

// frontAgentString reads a JSON string, and answers false for anything else.
func frontAgentString(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

// frontAgentInteger reads an integer inside a closed range. A field that is
// absent, null, not a number, or outside the range is refused with the same code:
// the module asks one question of `now` and of `at`, and the answer is the same
// either way.
func frontAgentInteger(raw []byte, min, max int64, code, field string) (int64, *FrontAgentRefusal) {
	var value int64
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil || value < min || value > max {
		return 0, frontAgentRefuseField(code, field)
	}
	return value, nil
}

// frontAgentOptionalInt reads an optional integer inside a closed range, or the
// fallback where the field is absent. A field present but not an integer in range
// is refused: the module refuses a null here exactly as it refuses a string.
func frontAgentOptionalInt(raw []byte, fallback, min, max int64, code, field string) (int64, *FrontAgentRefusal) {
	if len(raw) == 0 {
		return fallback, nil
	}
	return frontAgentInteger(raw, min, max, code, field)
}

// frontAgentKeyID validates a required id: a non-empty string that is a Realtime
// Database key, so the id can be stored under its own node. P6.3's reader refuses
// the same set -- the forbidden key characters, the control characters, a lone
// surrogate and the two line separators -- because this id is the one an action
// record carries, and the two readers must not disagree.
func frontAgentKeyID(raw []byte, field string) (string, *FrontAgentRefusal) {
	if len(raw) == 0 {
		return "", frontAgentRefuseField(FrontAgentMissingField, field)
	}
	value, ok := frontAgentString(raw)
	if !ok {
		return "", frontAgentRefuseField(FrontAgentWrongType, field)
	}
	if value == "" {
		return "", frontAgentRefuseField(FrontAgentEmptyString, field)
	}
	if utf16Len(value) > FrontAgentIDMax {
		return "", frontAgentRefuseField(FrontAgentTooLong, field)
	}
	if frontAgentBadKey(value) {
		return "", frontAgentRefuseField(FrontAgentBadKey, field)
	}
	return value, nil
}

// frontAgentBadKey reports whether an id carries a character a database key may
// not contain, a control character, a line separator or a lone surrogate.
func frontAgentBadKey(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || frontAgentSeparator(r) || strings.ContainsRune("%.$#[]/", r) {
			return true
		}
	}
	return frontAgentHasLoneSurrogate(value)
}

// frontAgentText validates a required, bounded string. `singleLine` is what an
// utterance is -- a person says one thing, and the router reads it as words --
// while a reply may hold paragraphs.
func frontAgentText(raw []byte, field string, max int, singleLine bool) (string, *FrontAgentRefusal) {
	if len(raw) == 0 {
		return "", frontAgentRefuseField(FrontAgentMissingField, field)
	}
	value, ok := frontAgentString(raw)
	if !ok {
		return "", frontAgentRefuseField(FrontAgentWrongType, field)
	}
	if value == "" {
		return "", frontAgentRefuseField(FrontAgentEmptyString, field)
	}
	if utf16Len(value) > max {
		return "", frontAgentRefuseField(FrontAgentTooLong, field)
	}
	if frontAgentBadCharacter(value, !singleLine) {
		return "", frontAgentRefuseField(FrontAgentBadCharacter, field)
	}
	return value, nil
}

// frontAgentBrief validates the brief: a bounded block of text whose FIRST LINE
// is a `# Task: <title>` line. The marker is the whole reason this is checked
// here rather than trusted.
func frontAgentBrief(raw []byte, field string, max int) (string, *FrontAgentRefusal) {
	value, ok := frontAgentString(raw)
	if !ok {
		return "", frontAgentRefuseField(FrontAgentWrongType, field)
	}
	if value == "" {
		return "", frontAgentRefuseField(FrontAgentEmptyString, field)
	}
	if utf16Len(value) > max {
		return "", frontAgentRefuseField(FrontAgentTooLong, field)
	}
	if frontAgentBadCharacter(value, true) {
		return "", frontAgentRefuseField(FrontAgentBadCharacter, field)
	}
	line := frontAgentFirstLine(value)
	if !strings.HasPrefix(line, FrontAgentTaskMarker) {
		return "", frontAgentRefuseField(FrontAgentBadBrief, field)
	}
	if strings.TrimSpace(strings.TrimPrefix(line, FrontAgentTaskMarker)) == "" {
		return "", frontAgentRefuseField(FrontAgentBadBrief, field)
	}
	return value, nil
}

// frontAgentRepo validates the resolved target: exactly one repository,
// `owner/name`, each segment shaped so that neither the repository nor a segment
// can begin with the `-` or `.` that would make it a flag or a path to git or gh.
// Whatever the target is that is not a repository -- an array, a string, an
// object with a field this port does not name -- the answer is the same one: this
// is not a target, so there is nothing to launch in.
func frontAgentRepo(raw []byte) (*FrontAgentTarget, *FrontAgentRefusal) {
	fields, refusal := frontAgentReadFields(raw, []string{"repo"}, "target")
	if refusal != nil {
		return nil, frontAgentRefuseField(FrontAgentBadRepo, "target")
	}
	repo, ok := frontAgentString(fields["repo"])
	if !ok || repo == "" || utf16Len(repo) > FrontAgentRepoMax {
		return nil, frontAgentRefuseField(FrontAgentBadRepo, "target.repo")
	}
	segments := strings.Split(repo, "/")
	if len(segments) != 2 {
		return nil, frontAgentRefuseField(FrontAgentBadRepo, "target.repo")
	}
	for _, part := range segments {
		if utf16Len(part) > ConfirmRepoSegmentMax || !confirmRepoSegment(part) {
			return nil, frontAgentRefuseField(FrontAgentBadRepo, "target.repo")
		}
	}
	return &FrontAgentTarget{Repo: repo}, nil
}

// frontAgentSeparator is U+2028 LINE SEPARATOR and U+2029 PARAGRAPH SEPARATOR,
// refused where P6.3 refuses them: the title is interpolated verbatim into the
// read-back, the single sentence the person is meant to trust, where either
// character is a line break inside it.
func frontAgentSeparator(r rune) bool { return r == 0x2028 || r == 0x2029 }

// frontAgentBadCharacter reports whether a string carries a control character (a
// newline only where the field is a block of lines), a lone surrogate, an
// invisible format character or a line separator. P6.1 refuses the format
// characters for the utterance and for the same reason: what is shown must be
// what is judged, or "con​firm" reads as "confirm" on a screen and as something
// else here. Its newline rule is narrower than this package's confirm port --
// only U+000A is admitted here, which is what the front-agent module admits.
func frontAgentBadCharacter(value string, allowsNewline bool) bool {
	for _, r := range value {
		if r == '\n' && allowsNewline {
			continue
		}
		if r < 0x20 || r == 0x7f || frontAgentSeparator(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return frontAgentHasLoneSurrogate(value)
}

func frontAgentHasLoneSurrogate(value string) bool { return confirmHasLoneSurrogate(value) }

func containsString(list []string, value string) bool { return confirmContains(list, value) }
