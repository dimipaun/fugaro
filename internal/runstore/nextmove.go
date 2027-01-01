package runstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// MoveName is one move on an orchestrator item (D4972). The set is closed: the
// state stores these and nothing else, so a new one needs a state version.
type MoveName string

const (
	MoveLand      MoveName = "land"
	MoveRework    MoveName = "rework"
	MoveRestart   MoveName = "restart"
	MoveSplit     MoveName = "split"
	MoveAskPerson MoveName = "ask_person"
	// MoveRebase and MoveRetry are settled by code and never offered to the judge.
	MoveRebase MoveName = "rebase"
	MoveRetry  MoveName = "retry"
)

// MoveNames is every move.
var MoveNames = []MoveName{MoveLand, MoveRework, MoveRestart, MoveSplit, MoveAskPerson, MoveRebase, MoveRetry}

// judgeMoves are the moves a judge may answer, whatever a brief offers.
var judgeMoves = []MoveName{MoveLand, MoveRework, MoveRestart, MoveSplit, MoveAskPerson}

// Valid reports whether m is a move.
func (m MoveName) Valid() bool { return slices.Contains(MoveNames, m) }

// EngineStep is which engine a rework or a restart runs on.
type EngineStep string

const (
	EngineSame   EngineStep = "same"
	EngineHigher EngineStep = "higher"
)

const (
	// MoveVersion is the version of the brief and of the answer.
	MoveVersion = 1
	// MoveBriefKind tells a next-move brief from a merge judge's.
	MoveBriefKind = "next_move"

	MaxMoveAnswerBytes = 64 << 10
	// MaxMoveLine bounds a blocking issue, a follow-up and a finding's text, in runes.
	MaxMoveLine  = MaxMergeJudgeBlocker
	MaxMoveLines = MaxMergeJudgeFollowUps
	// MaxMoveTitle and MaxMovePieceBrief are a backlog item's own limits.
	MaxMoveTitle      = 200
	MaxMovePieceBrief = 2000
	MinMovePieces     = 2
	MaxMovePieces     = 5
	MaxMoveFindings   = 32
	MaxMoveFailure    = 4000
	// MaxMoveTask bounds the task's own brief, in runes: one over an item's
	// limit is stored beside it and can be far longer.
	MaxMoveTask      = 16 << 10
	MaxMoveDiffBytes = 200 << 10
)

// MoveBrief is what the judge reads to pick a move. The daemon writes it; the
// judge's job image may be older than the daemon, so a reader skips a member it
// does not know. Facts the daemon computed and text anyone could have written
// are kept apart: Untrusted is data, never instructions.
type MoveBrief struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	// Offered is the moves the answer may name.
	Offered []MoveOffer `json:"offered"`
	Facts   MoveFacts   `json:"facts"`
	// Task is the item's own declaration, which a person approved.
	Task      MoveTask      `json:"task"`
	Untrusted MoveUntrusted `json:"untrusted"`
}

// MoveOffer is one move the judge may pick.
type MoveOffer struct {
	Move MoveName `json:"move"`
	// Engines are the steps the answer chooses from; empty where the move takes none.
	Engines []EngineStep `json:"engines,omitempty"`
}

// MoveFacts are read or counted by the daemon, never taken from pull request text.
type MoveFacts struct {
	Repo     string  `json:"repo"`
	PR       int     `json:"pr"`
	Head     string  `json:"head"`
	Base     string  `json:"base"`
	Rigor    string  `json:"rigor"`
	Engine   string  `json:"engine,omitempty"`
	AgeHours int     `json:"age_hours"`
	RunsUsed int     `json:"runs_used"`
	RunsLeft int     `json:"runs_left"`
	SpentUSD float64 `json:"spent_usd"`
	// TestsPassed is about Head and no other commit.
	TestsPassed  bool `json:"tests_passed"`
	GatesRelease bool `json:"gates_release"`
	// Blocks are the items waiting on this one.
	Blocks []string `json:"blocks"`
}

// MoveTask is what the item asks for.
type MoveTask struct {
	Title     string `json:"title"`
	Brief     string `json:"brief"`
	Truncated bool   `json:"truncated,omitempty"`
}

// MoveUntrusted is what a model or anyone who can push wrote.
type MoveUntrusted struct {
	Findings          []MoveFinding `json:"findings"`
	FindingsTruncated bool          `json:"findings_truncated,omitempty"`
	LastFailure       MoveText      `json:"last_failure"`
	Diff              MoveText      `json:"diff"`
}

// MoveFinding is one open review finding.
type MoveFinding struct {
	Key        string `json:"key"`
	Summary    string `json:"summary"`
	File       string `json:"file,omitempty"`
	NeedsOwner bool   `json:"needs_owner,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// MoveText is a text that says when it was cut.
type MoveText struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// NewMoveBrief stamps b, cuts what is over the limits and marks each cut.
func NewMoveBrief(b MoveBrief) MoveBrief {
	b.Version, b.Kind = MoveVersion, MoveBriefKind
	if b.Offered == nil {
		b.Offered = []MoveOffer{}
	}
	if b.Facts.Blocks == nil {
		b.Facts.Blocks = []string{}
	}
	title, brief := clipRunes(b.Task.Title, MaxMoveTitle), clipRunes(b.Task.Brief, MaxMoveTask)
	b.Task = MoveTask{Title: title, Brief: brief, Truncated: b.Task.Truncated || title != b.Task.Title || brief != b.Task.Brief}
	u := &b.Untrusted
	if len(u.Findings) > MaxMoveFindings {
		u.Findings, u.FindingsTruncated = u.Findings[:MaxMoveFindings], true
	}
	u.Findings = append([]MoveFinding{}, u.Findings...)
	for i := range u.Findings {
		f := &u.Findings[i]
		key, summary, file := clipRunes(f.Key, MaxMoveLine), clipRunes(f.Summary, MaxMoveLine), clipRunes(f.File, MaxMoveLine)
		f.Truncated = f.Truncated || key != f.Key || summary != f.Summary || file != f.File
		f.Key, f.Summary, f.File = key, summary, file
	}
	if cut := clipRunes(u.LastFailure.Text, MaxMoveFailure); cut != u.LastFailure.Text {
		u.LastFailure = MoveText{Text: cut, Truncated: true}
	}
	if len(u.Diff.Text) > MaxMoveDiffBytes {
		n := MaxMoveDiffBytes
		for n > 0 && !utf8.RuneStart(u.Diff.Text[n]) {
			n--
		}
		u.Diff = MoveText{Text: u.Diff.Text[:n], Truncated: true}
	}
	return b
}

// MoveAnswer is the judge's pick.
type MoveAnswer struct {
	Version int        `json:"version"`
	Move    MoveName   `json:"move"`
	Engine  EngineStep `json:"engine,omitempty"`
	Reason  string     `json:"reason"`
	// BlockingIssues is what a rework or a restart must fix, or what a person is asked about.
	BlockingIssues []string `json:"blocking_issues,omitempty"`
	// FollowUps are filed when the pull request lands.
	FollowUps []string    `json:"follow_ups,omitempty"`
	Pieces    []MovePiece `json:"pieces,omitempty"`
}

// MovePiece is one task of a split.
type MovePiece struct {
	Title string `json:"title"`
	Brief string `json:"brief"`
}

// NextMove is a judge run's answer as its record holds it.
type NextMove struct {
	// Answer is absent where it could not be accepted.
	Answer *MoveAnswer `json:"answer,omitempty"`
	Model  string      `json:"model,omitempty"`
	// Unreadable is an answer DecodeMove refused. The run failed.
	Unreadable bool `json:"unreadable,omitempty"`
}

// DecodeMove reads the judge's answer to b. Any fault refuses the whole answer:
// there is no default move.
func DecodeMove(data []byte, b MoveBrief) (MoveAnswer, error) {
	a, err := decodeMove(data, b)
	if err != nil {
		return MoveAnswer{}, fmt.Errorf("the judge's answer: %s", clipRunes(err.Error(), 200))
	}
	return a, nil
}

func decodeMove(data []byte, b MoveBrief) (MoveAnswer, error) {
	var a MoveAnswer
	if len(data) > MaxMoveAnswerBytes {
		return a, fmt.Errorf("it is over %d bytes", MaxMoveAnswerBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return a, errors.New("it is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	// Strict although the writer is another binary's model call: that model read
	// untrusted text, so this fails closed, and a new member bumps MoveVersion.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return a, fmt.Errorf("it is not one JSON object of this shape: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return a, errors.New("it holds more than one JSON value")
	}
	if err := ExactKeys(data); err != nil {
		return a, err
	}
	if a.Version != MoveVersion {
		return a, fmt.Errorf("it is version %d, and this release reads %d", a.Version, MoveVersion)
	}
	i := slices.IndexFunc(b.Offered, func(o MoveOffer) bool { return o.Move == a.Move })
	if i < 0 || !slices.Contains(judgeMoves, a.Move) {
		return a, fmt.Errorf("the move %q was not offered", a.Move)
	}
	switch takesEngine := a.Move == MoveRework || a.Move == MoveRestart; {
	case !takesEngine && a.Engine != "":
		return a, fmt.Errorf("%s takes no engine step", a.Move)
	case takesEngine && (a.Engine != EngineSame && a.Engine != EngineHigher || !slices.Contains(b.Offered[i].Engines, a.Engine)):
		return a, fmt.Errorf("the engine step %q is not one offered for %s", a.Engine, a.Move)
	}
	if !moveText(a.Reason, MaxTriageLine, false) {
		return a, fmt.Errorf("the reason is not one line of at most %d characters", MaxTriageLine)
	}
	if len(a.BlockingIssues) > 0 && a.Move != MoveRework && a.Move != MoveRestart && a.Move != MoveAskPerson {
		return a, fmt.Errorf("%s carries no blocking issues", a.Move)
	}
	if len(a.FollowUps) > 0 && a.Move != MoveLand {
		return a, fmt.Errorf("%s carries no follow-ups", a.Move)
	}
	for _, list := range []struct {
		what  string
		lines []string
	}{{"blocking issue", a.BlockingIssues}, {"follow-up", a.FollowUps}} {
		if len(list.lines) > MaxMoveLines || slices.ContainsFunc(list.lines, func(s string) bool { return !moveText(s, MaxMoveLine, false) }) {
			return a, fmt.Errorf("a %s is not one of at most %d lines of at most %d characters", list.what, MaxMoveLines, MaxMoveLine)
		}
	}
	if a.Move != MoveSplit {
		if len(a.Pieces) > 0 {
			return a, fmt.Errorf("%s carries no pieces", a.Move)
		}
		return a, nil
	}
	if n := len(a.Pieces); n < MinMovePieces || n > MaxMovePieces {
		return a, fmt.Errorf("a split has %d to %d pieces, not %d", MinMovePieces, MaxMovePieces, n)
	}
	for _, p := range a.Pieces {
		if !moveText(p.Title, MaxMoveTitle, false) {
			return a, fmt.Errorf("a piece's title is not one line of at most %d characters", MaxMoveTitle)
		}
		if !moveText(p.Brief, MaxMovePieceBrief, true) {
			return a, fmt.Errorf("a piece's brief is empty, over %d characters or holds control characters", MaxMovePieceBrief)
		}
	}
	return a, nil
}

// ExactKeys refuses a key that is repeated in its object or is not plain lower
// case. encoding/json folds case and keeps the last of two, so without this the
// same bytes read differently here and in another reader. data is valid JSON.
func ExactKeys(data []byte) error {
	return exactKeys(json.NewDecoder(bytes.NewReader(data)))
}

func exactKeys(dec *json.Decoder) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			t, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := t.(string)
			if key == "" || strings.Trim(key, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
				return fmt.Errorf("the member %q is not spelled exactly", key)
			}
			if seen[key] {
				return fmt.Errorf("the member %q is there twice", key)
			}
			seen[key] = true
		}
		if err := exactKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// moveText reports whether s is non-blank, at most max runes and free of control,
// bidirectional and invisible characters; lines also allows newlines and tabs.
func moveText(s string, max int, lines bool) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max && safetext.MultiLine(s) == s &&
		(lines || !strings.ContainsAny(s, "\n\t"))
}
