package budget

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// Hold stops new runs from starting; a run in progress never reads it. At and
// Until are epoch milliseconds, and Until 0 is no end.
type Hold struct {
	On     bool   `json:"on"`
	By     string `json:"by,omitempty"`
	At     int64  `json:"at,omitempty"`
	Reason string `json:"reason,omitempty"`
	Until  int64  `json:"until,omitempty"`
}

// InForce reports whether the hold stands at now. An ended one needs no cleanup.
func (h Hold) InForce(now time.Time) bool {
	return h.On && (h.Until == 0 || now.UnixMilli() < h.Until)
}

// Setter is who set or lifted the hold, short enough for one line.
func (h Hold) Setter() string {
	by, _, _ := strings.Cut(safetext.Strip(h.By), "@")
	return safetext.Clip(by, 30)
}

// Clock is a hold's time on this machine, with the date when it is not now's.
func Clock(ms int64, now time.Time) string {
	t, layout := time.UnixMilli(ms), "15:04"
	if t.Format(time.DateOnly) != now.Local().Format(time.DateOnly) {
		layout = "Jan 2 15:04"
	}
	return t.Format(layout)
}

// Text is the hold as one line: its reason, who set it, when, and its end.
func (h Hold) Text(now time.Time) string {
	var parts []string
	if by := h.Setter(); by != "" {
		parts = append(parts, by)
	}
	if h.At != 0 {
		parts = append(parts, Clock(h.At, now))
	}
	if h.Until != 0 {
		parts = append(parts, "until "+Clock(h.Until, now))
	}
	var out []string
	if r := safetext.Clip(safetext.Strip(h.Reason), 50); r != "" {
		out = append(out, `"`+r+`"`)
	}
	if len(parts) > 0 {
		out = append(out, "("+strings.Join(parts, ", ")+")")
	}
	return strings.Join(out, " ")
}

// HoldJSON is a hold as every JSON document spells it, times in RFC 3339 UTC.
type HoldJSON struct {
	By     string `json:"by,omitempty"`
	At     string `json:"at,omitempty"`
	Reason string `json:"reason,omitempty"`
	Until  string `json:"until,omitempty"`
}

// JSON is h for a document written at now, nil when it is not in force.
func (h *Hold) JSON(now time.Time) *HoldJSON {
	if h == nil || !h.InForce(now) {
		return nil
	}
	stamp := func(ms int64) string {
		if ms == 0 {
			return ""
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	return &HoldJSON{By: safetext.Strip(h.By), At: stamp(h.At), Reason: safetext.Strip(h.Reason), Until: stamp(h.Until)}
}

// Holds are the two holds a launch honours; nil is an absent node.
type Holds struct{ Global, Repo *Hold }

// InForce is the hold to name and its scope, "project" or "repo"; nil and ""
// when neither stands. The project's wins.
func (h Holds) InForce(now time.Time) (*Hold, string) {
	if h.Global != nil && h.Global.InForce(now) {
		return h.Global, "project"
	}
	if h.Repo != nil && h.Repo.InForce(now) {
		return h.Repo, "repo"
	}
	return nil, ""
}

// ClearSince is the instant since which no hold has stood: now while one is in
// force, zero if none is known to have ended.
func (h Holds) ClearSince(now time.Time) time.Time {
	if in, _ := h.InForce(now); in != nil {
		return now
	}
	var since time.Time
	for _, x := range []*Hold{h.Global, h.Repo} {
		if x == nil {
			continue
		}
		end := x.At
		if x.On {
			end = x.Until
		}
		if t := time.UnixMilli(end); end != 0 && t.After(since) {
			since = t
		}
	}
	return since
}

// holdNode is killNode for a hold: a node that does not decode is one.
type holdNode struct{ Hold }

func unreadableHold() Hold { return Hold{On: true, Reason: "unreadable hold"} }

func (n *holdNode) UnmarshalJSON(b []byte) error {
	type plain Hold
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		n.Hold = unreadableHold()
		return nil
	}
	n.Hold = Hold(p)
	return nil
}

// AllHolds is every hold of a project; Repos is keyed as the database is (Key).
type AllHolds struct {
	Global *Hold
	Repos  map[string]Hold
}

// For is the pair a launch of slug honours.
func (a AllHolds) For(slug string) Holds { return a.ForKey(seg("slug", slug)) }

// ForKey is For for a caller that has the database's key of the slug.
func (a AllHolds) ForKey(key string) Holds {
	h := Holds{Global: a.Global}
	if r, ok := a.Repos[key]; ok {
		h.Repo = &r
	}
	return h
}

// ReadHolds reads the holds a launch of slug honours. It reads config/hold
// whole, so a stray value there holds here as it does for ReadAllHolds.
func ReadHolds(ctx context.Context, db KillGetter, slug string) (Holds, error) {
	a, err := ReadAllHolds(ctx, db)
	if err != nil {
		return Holds{}, err
	}
	return a.For(slug), nil
}

// ReadGlobalHold is ReadHolds for a caller with no repository.
func ReadGlobalHold(ctx context.Context, db KillGetter) (Holds, error) {
	a, err := ReadAllHolds(ctx, db)
	return Holds{Global: a.Global}, err
}

// ReadAllHolds reads the project's hold and every repository's.
func ReadAllHolds(ctx context.Context, db KillGetter) (AllHolds, error) {
	var raw json.RawMessage
	found, err := db.Get(ctx, PathHold, &raw)
	if err != nil || !found {
		return AllHolds{}, err
	}
	return DecodeHolds(raw), nil
}

// DecodeHolds is the holds of a config/hold node already read, none for no
// bytes.
func DecodeHolds(raw json.RawMessage) AllHolds {
	if len(raw) == 0 {
		return AllHolds{}
	}
	var node struct {
		Global *holdNode           `json:"global"`
		Repos  map[string]holdNode `json:"repos"`
	}
	if json.Unmarshal(raw, &node) != nil {
		h := unreadableHold()
		return AllHolds{Global: &h}
	}
	a := AllHolds{Repos: map[string]Hold{}}
	if node.Global != nil {
		a.Global = &node.Global.Hold
	}
	for k, n := range node.Repos {
		a.Repos[k] = n.Hold
	}
	return a
}

// SetHold writes h at path (PathHoldGlobal or PathHoldRepo), replacing what is
// there.
func SetHold(ctx context.Context, db KillDB, path string, h Hold) (prev Hold, err error) {
	prev, _, err = writeHold(ctx, db, path, func(Hold) (Hold, bool) { return h, true })
	return prev, err
}

// LiftHold ends the hold at path. One that is not in force is left as it is, so
// that its end time stays true.
func LiftHold(ctx context.Context, db KillDB, path, by string, now time.Time) (prev Hold, lifted bool, err error) {
	return writeHold(ctx, db, path, func(cur Hold) (Hold, bool) {
		return Hold{By: by, At: now.UnixMilli()}, cur.InForce(now)
	})
}

// SetHoldUnlessHeld writes h at path unless a hold other than dead is in force
// there. dead is one whose writer is known to be gone, nil for none.
func SetHoldUnlessHeld(ctx context.Context, db KillDB, path string, h Hold, dead *Hold, now time.Time) (set bool, err error) {
	_, set, err = writeHold(ctx, db, path, func(cur Hold) (Hold, bool) {
		return h, !cur.InForce(now) || dead != nil && cur == *dead
	})
	return set, err
}

// LiftOwnHold ends own at path, and leaves any other hold as it is.
func LiftOwnHold(ctx context.Context, db KillDB, path string, own Hold, now time.Time) (lifted bool, err error) {
	_, lifted, err = writeHold(ctx, db, path, func(cur Hold) (Hold, bool) {
		return Hold{By: own.By, At: now.UnixMilli()}, cur == own
	})
	return lifted, err
}

func writeHold(ctx context.Context, db KillDB, path string, next func(cur Hold) (Hold, bool)) (Hold, bool, error) {
	for attempt := 1; attempt <= SetAttempts; attempt++ {
		var cur holdNode
		etag, _, err := db.GetETag(ctx, path, &cur)
		if err != nil {
			return Hold{}, false, &KillError{Err: err}
		}
		h, write := next(cur.Hold)
		if !write {
			return cur.Hold, false, nil
		}
		err = db.PutIfMatch(ctx, path, etag, h)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		if err != nil {
			return cur.Hold, false, &KillError{Write: true, Err: err}
		}
		return cur.Hold, true, nil
	}
	return Hold{}, false, ErrKillContention
}
