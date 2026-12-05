package watch

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dimipaun/fugaro/internal/report"
)

// The Bubble Tea model of `fugaro watch` (plan W14, D13). It is a thin shell:
// the supervisor's Updates are folded into a State (State.Handle), Build makes
// the View, Render draws it, and the kill and resume keys go to the pure Flow
// of keys.go. Redraws are coalesced: events only mark the model dirty and a
// 250 ms tick rebuilds the frame, so a storm of events costs one Build per
// quarter second (key presses rebuild at once).

const (
	// RenderEvery is the redraw period (~4 frames per second).
	RenderEvery = 250 * time.Millisecond
	// killingFor is how long "killing…" shows after a write, unless the
	// stream delivers the change first.
	killingFor = 5 * time.Second
	// drainMax bounds how many queued updates one message carries.
	drainMax = 256
)

// execGrace is how long past ExecuteTimeout the model waits for an Exec that
// ignores its context, before it gives up and frees the flow.
var execGrace = 2 * time.Second

// TUIOptions is everything the screen needs.
type TUIOptions struct {
	In  io.Reader
	Out io.Writer

	Project string
	Updates <-chan Update // the supervisor's stream; closing it ends the screen
	Config  Config
	RepoKey string // --repo's wire key, "" for all
	Repo    string // --repo as given
	// RunFilter narrows the running and finished rows the screen draws, by
	// state, launcher and recipe (D3706); the zero value keeps every row. It is
	// applied beside RepoKey's own narrowing.
	RunFilter RunFilter
	// Queued is the latest queued-run and finished-run rows and degrade
	// note, read fresh on every rebuild; nil when the project has no
	// queued-run source.
	Queued func() ([]QueuedRun, []FinishedRun, string)
	// Facts is what each run's own launch.json says about it — the Cloud Run
	// job it is in, the (profile, provider, account) that job's name was
	// computed from, and who started it — read fresh on every rebuild like
	// Queued, and nil in degraded mode, which reads no bucket and so has no
	// launch.json to take them from. Neither fact is in the registry entry a
	// live row is built from (facts.go), so without this the screen names no
	// launcher and no job for a running run.
	Facts func() Facts
	// Paused is what each paused run's own pause says about it — the instant
	// its resume is due at and the run that resumed it — read fresh on every
	// rebuild like Facts, and nil in degraded mode, which reads no budget
	// backend and so has no paused subtree to take them from. A paused run it
	// does not name keeps the word its own record carries and nothing else.
	Paused func() Pauses

	// All, Keep and KeepCount seed the finished-run filter (design
	// generic-tool §10.3); Keep <= 0 means FinishedKeep (3m), KeepCount <= 0
	// means 15.
	All       bool
	Keep      time.Duration
	KeepCount int
	// AckPath is the acknowledgements file (AckPath's default when ""); a
	// bad or missing file is the empty set (LoadAcks never fails).
	AckPath string
	// PRState filters the ready list by what the operator's own gh says about
	// each pull request. The command always passes one: --no-pr-state gives a
	// disabled resolver (NewPRState(PRStateOptions{Disabled: true})), which
	// lists every ready row and runs nothing. It is asked on every rebuild and
	// answers from its cache, so the screen never waits for it; a new answer is
	// picked up by the next tick (Version). Its methods are nil-safe, so a
	// caller that builds TUIOptions by hand may leave it nil.
	PRState *PRState

	ASCII, NoColor bool
	// Exec runs a confirmed kill or resume (Execute against the database).
	// Nil: the screen has no kill keys.
	Exec func(ctx context.Context, req Request) Outcome
	// Stop is called when the user leaves, to cancel the supervisor; the
	// cloud jobs are not touched.
	Stop func()

	// Width and Height are the size until the terminal reports one.
	Width, Height int
	// AltScreen uses the terminal's alternate screen.
	AltScreen bool
	// Now is the clock of the "killing…" timeout and of the first frame
	// (default: the local one).
	Now func() time.Time
}

// ---------------------------------------------------------------- messages

type supMsg struct {
	us     []Update
	closed bool
}

type renderMsg struct{}

type actionDoneMsg struct {
	req Request
	out Outcome
}

// pending is a write the stream has not shown yet.
type pending struct {
	req   Request
	until time.Time
}

type model struct {
	o   TUIOptions
	ctx context.Context

	st   *State
	flow *Flow
	now  time.Time // the supervisor's (server-adjusted) time, from the last update

	filter Filter
	acks   *Acks

	w, h      int
	cur       Cursor
	rows      []Cursor // the rows cur was last resolved against, for the next rebuild
	expanded  map[Cursor]bool
	collapsed map[string]bool
	scroll    int
	follow    bool
	help      bool

	view   View
	dirty  bool
	prSeen uint64 // the PRState version the last frame was drawn at
	// factsSeen is the run facts the last frame was drawn from: the scan
	// answers off this loop, so a new map is a reason to redraw even though
	// no row and no update changed. pausesSeen is the same for the pauses
	// read, which lands off this loop the same way.
	factsSeen  Facts
	pausesSeen Pauses
	frame      string
	notice     string
	pend       *pending
	closed     bool
	act        Kind // the kind of the write in flight or pending
}

func newModel(ctx context.Context, o TUIOptions) *model {
	keep, keepCount := o.Keep, o.KeepCount
	if keep <= 0 {
		keep = FinishedKeep
	}
	if keepCount <= 0 {
		keepCount = 15
	}
	ackPath := o.AckPath
	if ackPath == "" {
		ackPath = AckPath(os.Getenv)
	}
	m := &model{o: o, ctx: ctx, st: NewState(), flow: NewFlow(o.Project), expanded: map[Cursor]bool{}, collapsed: map[string]bool{}, w: o.Width, h: o.Height, dirty: true,
		filter: Filter{All: o.All, Keep: keep, KeepCount: keepCount, FailedKeep: FinishedKeep}, acks: LoadAcks(ackPath)}
	if m.w <= 0 {
		m.w = 80
	}
	if m.h <= 0 {
		m.h = 24
	}
	m.now = m.clock()
	m.rebuild()
	return m
}

func (m *model) clock() time.Time {
	if m.o.Now != nil {
		return m.o.Now().UTC()
	}
	return time.Now().UTC()
}

// ------------------------------------------------------------------ tea

func (m *model) Init() tea.Cmd { return tea.Batch(m.wait(), m.tick()) }

func (m *model) tick() tea.Cmd {
	return tea.Tick(RenderEvery, func(time.Time) tea.Msg { return renderMsg{} })
}

// wait blocks for the supervisor's next update, then takes whatever else is
// already queued so one message carries a burst.
func (m *model) wait() tea.Cmd {
	ch := m.o.Updates
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		u, ok := <-ch
		if !ok {
			return supMsg{closed: true}
		}
		us := []Update{u}
		for len(us) < drainMax {
			select {
			case u, ok := <-ch:
				if !ok {
					return supMsg{us: us, closed: true}
				}
				us = append(us, u)
			default:
				return supMsg{us: us}
			}
		}
		return supMsg{us: us}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case supMsg:
		for _, u := range msg.us {
			_ = m.st.Handle(u) // a bad event leaves the tree as it was
			if !u.Now.IsZero() {
				m.now = u.Now
			}
			m.dirty = true
		}
		if msg.closed {
			m.closed = true
			return m, m.leave() // the supervisor stopped: nothing more will come
		}
		return m, m.wait()
	case renderMsg:
		// A PR-state answer lands off the render loop; the tick is what turns
		// it into the next frame, so a merged PR leaves the list within one
		// redraw period of the answer. The run facts arrive the same way: a
		// run that started between two scans gains its job and its launcher
		// with no change to any row, so the map is part of what a frame says
		// and so part of what makes one (watchStream, internal/cli).
		if m.dirty || (m.o.PRState != nil && m.o.PRState.Version() != m.prSeen) ||
			!maps.Equal(m.facts(), m.factsSeen) || !maps.Equal(m.pauses(), m.pausesSeen) {
			m.rebuild()
		}
		return m, m.tick()
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.rebuild()
		// A terminal reflows the old frame on a resize and the renderer's
		// line count no longer matches it: clear, then redraw the whole frame.
		return m, tea.ClearScreen
	case actionDoneMsg:
		m.flow.Done()
		m.notice = msg.out.Notice
		if msg.out.Written {
			m.pend = &pending{req: msg.req, until: m.clock().Add(killingFor)}
		}
		m.rebuild()
		return m, nil
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *model) View() string { return m.frame }

// leave stops the supervisor and ends the program; cloud jobs keep running.
func (m *model) leave() tea.Cmd {
	if m.o.Stop != nil {
		m.o.Stop()
	}
	return tea.Quit
}

// live is true when the data may be acted on: fresh, not stale or offline.
func (m *model) live() bool {
	if m.dirty {
		m.rebuild()
	}
	k := m.view.Conn.Kind
	return k == ConnLive || k == ConnPolling
}

// facts is the run facts of the latest scan, nil when the screen has no scan
// to ask (a project with no runs bucket, degraded mode, a hand-built
// TUIOptions). It is asked directly, never cached here: the scan behind it
// reads the bucket in its own goroutine and the tick is what notices a new
// answer (factsSeen).
func (m *model) facts() Facts {
	if m.o.Facts == nil {
		return nil
	}
	return m.o.Facts()
}

// pauses is the pauses of the latest read, nil when the screen has no paused
// subtree to ask (degraded mode, a hand-built TUIOptions). Like facts it is
// asked directly and never cached here: the read behind it runs in its own
// goroutine and the tick is what notices a new answer (pausesSeen).
func (m *model) pauses() Pauses {
	if m.o.Paused == nil {
		return nil
	}
	return m.o.Paused()
}

// rebuild recomputes the view and the frame.
func (m *model) rebuild() {
	v := Build(m.st, m.now, m.o.Config)
	if m.o.Queued != nil {
		rows, finished, note := m.o.Queued()
		v = MergeQueued(v, m.o.Config, rows, note, m.now)
		v = MergeFinished(v, m.o.Config, finished, m.now)
	}
	// After the rows are merged, so a queued or finished row gets its facts
	// too, and outside the Queued guard: a live run's facts are in the same
	// place theirs are (facts.go).
	facts := m.facts()
	v = MergeFacts(v, facts)
	m.factsSeen = facts
	// After the facts, so the resumer a pause names is stamped from the same
	// read the rows were (PausesOf joined them before this point).
	pauses := m.pauses()
	v = MergePaused(v, pauses)
	m.pausesSeen = pauses
	if m.o.RepoKey != "" {
		v = FilterRepo(v, m.o.RepoKey)
	}
	v = FilterRuns(v, m.o.RunFilter)
	ready := ReadyRowsOf(v) // before the filter: a ready PR outlives --keep (design generic-tool §10.1)
	// A pull request the operator's own gh reports merged or closed is not
	// ready for review any more, whatever result.json said. The list is drawn
	// from the cache as it is now; a lookup still running leaves the row
	// listed (fail open) and the next tick redraws once it answers.
	//
	// The version is read BEFORE the filter, so it names the cache this frame
	// was drawn from. An answer landing during the build is then a version the
	// frame has not shown, and the next tick redraws it; reading it afterwards
	// would treat that answer as already drawn — and since a merged answer is
	// never re-asked and its URL is no longer busy, no later bump would come
	// to correct it: the row would stay on screen for the life of the screen.
	prVersion := m.o.PRState.Version()
	ready = m.o.PRState.Filter(ready)
	v, _ = m.filter.Apply(v, m.acks.Has)
	v = DropEmptyFinishedBlocks(v)
	m.view = v
	pruneExpanded(m.expanded, v)
	rows := Rows(v, m.collapsed)
	m.cur = Resolve(rows, m.rows, m.cur)
	m.rows = rows
	m.settle()

	foot := m.footer()
	fr := Render(v, RenderOptions{
		Width: m.w, Height: m.h, Project: m.o.Project, ASCII: m.o.ASCII, Color: !m.o.NoColor,
		Selected: m.cur, Expanded: m.expanded, Collapsed: m.collapsed, Scroll: m.scroll, Follow: m.follow, Help: m.help,
		Footer: foot, Keys: m.o.Exec != nil, Repo: m.o.Repo, FilterAll: m.filter.All, Ready: ready,
		PRNote: m.o.PRState.Note(),
	})
	m.scroll, m.follow = fr.Scroll, false
	m.frame = fr.String()
	m.dirty = false
	m.prSeen = prVersion
}

// dismissSelected dismisses the selected row (key x) when it names a finished
// run — succeeded, failed or cancelled alike (owner spec 2026-10-22, item 4);
// it is a no-op on anything else (a live run, a header), and writes nothing.
// A write failure is shown as a notice: the dismissal is local and best
// effort, so losing it only shows the run again. Under --all every finished
// row shows regardless of a dismissal, so x would otherwise look like it did
// nothing; a notice says it still recorded.
func (m *model) dismissSelected() {
	for _, b := range m.view.Repos {
		if b.Slug != m.cur.Slug {
			continue
		}
		for _, r := range b.Finished {
			if r.Run == m.cur.Run {
				if err := m.acks.Ack(b.Slug, r.Run, m.clock()); err != nil {
					m.notice = "could not save the dismissal: " + oneLine(err.Error())
				} else if m.filter.All {
					m.notice = "dismissed (hidden in the recent view)"
				}
				return
			}
		}
	}
}

// settle drops a pending write once the stream shows it or time is up.
func (m *model) settle() {
	if m.pend == nil {
		return
	}
	p := m.pend
	shown := false
	if p.req.Kind.all() {
		shown = m.view.Project.Kill.On == p.req.Kind.kill()
	} else {
		shown = !p.req.Kind.kill() // a resumed repository may vanish from the view
		for _, r := range m.view.Repos {
			if r.Slug == p.req.Target.Slug {
				shown = r.Kill.On == p.req.Kind.kill()
			}
		}
	}
	if shown || m.clock().After(p.until) {
		m.pend = nil
	}
}

// footer is the prompt, else the progress or last notice.
func (m *model) footer() []string {
	if m.flow.Active() {
		return []string{m.flow.Prompt() + "_"}
	}
	var out []string
	if m.flow.InFlight() || m.pend != nil {
		word := "killing"
		if !m.act.kill() {
			word = "resuming"
		}
		ell := "…"
		if m.o.ASCII {
			ell = "..."
		}
		out = append(out, word+ell)
	}
	switch {
	case m.flow.Notice() != "":
		out = append(out, m.flow.Notice())
	case m.notice != "":
		out = append(out, m.notice)
	}
	return out
}

// ------------------------------------------------------------------ keys

func (m *model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.Type == tea.KeyCtrlC {
		return m, m.leave()
	}
	defer m.rebuild() // a key shows at once, not at the next tick
	if m.flow.Active() {
		return m.promptKey(k)
	}
	if k.Alt {
		return m, nil
	}
	switch k.Type {
	case tea.KeyEsc:
		if m.help {
			m.help = false
			return m, nil
		}
		return m, m.leave()
	case tea.KeyUp:
		m.move(-1)
	case tea.KeyDown:
		m.move(1)
	case tea.KeyPgUp:
		m.scroll = max(m.scroll-max(m.h/2, 1), 0)
	case tea.KeyPgDown:
		m.scroll += max(m.h/2, 1)
	case tea.KeySpace:
		m.space()
	case tea.KeyRunes:
		if k.Paste {
			return m, nil
		}
		switch string(k.Runes) {
		case "q":
			return m, m.leave()
		case "?":
			m.help = !m.help
		case " ":
			m.space()
		case "a":
			m.filter.All = !m.filter.All
		case "x":
			m.dismissSelected()
		case "k":
			return m, m.start(KillRepo)
		case "K":
			return m, m.start(KillAll)
		case "r":
			return m, m.start(ResumeRepo)
		case "R":
			return m, m.start(ResumeAll)
		}
	}
	return m, nil
}

func (m *model) move(d int) {
	if len(m.rows) == 0 {
		return
	}
	i := 0
	for idx, r := range m.rows {
		if r == m.cur {
			i = idx
			break
		}
	}
	i = min(max(i+d, 0), len(m.rows)-1)
	m.cur, m.follow = m.rows[i], true
}

// pruneExpanded drops expanded's entries for runs no longer in v (finished,
// or their block gone): expanded must not grow forever, and a stale entry
// must not resurrect a vanished run's detail should a later run reuse its
// id. It is based on v's runs directly, not Rows(v, collapsed): folding a
// block must not forget which of its runs were expanded.
func pruneExpanded(expanded map[Cursor]bool, v View) {
	if len(expanded) == 0 {
		return
	}
	present := make(map[Cursor]bool)
	for _, b := range v.Repos {
		for _, r := range b.Runs {
			present[Cursor{Slug: b.Slug, Run: r.Run}] = true
		}
	}
	for c := range expanded {
		if !present[c] {
			delete(expanded, c)
		}
	}
}

// space is ignored while help covers the screen (today's "folds a hidden
// block" bug, design generic-tool §10.2); otherwise it toggles the selected
// run's detail, or folds the selected header's block.
func (m *model) space() {
	if m.help {
		return
	}
	if m.cur.Run == "" {
		m.collapsed[m.cur.Slug] = !m.collapsed[m.cur.Slug]
	} else {
		m.expanded[m.cur] = !m.expanded[m.cur]
	}
	m.follow = true
}

// start opens a prompt on the repository selected NOW (the Flow captures the
// target; blocks keep a stable order, so a later rebuild cannot retarget it).
func (m *model) start(kind Kind) tea.Cmd {
	m.notice = ""
	if m.o.Exec == nil {
		return nil
	}
	var t Target
	for _, b := range m.view.Repos {
		if b.Slug == m.cur.Slug {
			t = Target{Slug: b.Slug, Name: b.Name}
			break
		}
	}
	m.flow.Start(kind, t, m.live())
	return nil
}

func (m *model) promptKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	live := m.live()
	var req *Request
	switch k.Type {
	case tea.KeyEsc:
		m.flow.Esc()
	case tea.KeyEnter:
		req = m.flow.Enter(live)
	case tea.KeyBackspace, tea.KeyCtrlH:
		m.flow.Backspace()
	case tea.KeySpace:
		req = m.flow.Type(" ", live)
	case tea.KeyRunes:
		s := string(k.Runes)
		// A pasted lone y is not a keystroke answering the y/n prompt.
		if k.Paste && (s == "y" || s == "Y") {
			break
		}
		req = m.flow.Type(s, live)
	}
	if req == nil {
		return m, nil
	}
	m.act = req.Kind
	return m, m.exec(*req)
}

// exec runs a confirmed request in a command. It always answers: a panic or a
// call that ignores its context cannot keep the flow in flight forever.
func (m *model) exec(req Request) tea.Cmd {
	run, ctx := m.o.Exec, m.ctx
	return func() tea.Msg {
		ch := make(chan Outcome, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					ch <- Outcome{Err: fmt.Errorf("panic: %v", r), Notice: "the write failed unexpectedly; check with fugaro budget show"}
				}
			}()
			ch <- run(ctx, req)
		}()
		select {
		case o := <-ch:
			return actionDoneMsg{req, o}
		case <-time.After(ExecuteTimeout + execGrace):
			return actionDoneMsg{req, Outcome{Err: context.DeadlineExceeded, Notice: "the write did not answer in time; check with fugaro budget show before retrying"}}
		}
	}
}

// ------------------------------------------------------------------- run

// UseASCII is true when the output should avoid box-drawing, block and
// symbol characters: --ascii, or a locale that is not UTF-8.
func UseASCII(flag bool, getenv func(string) string) bool {
	if flag {
		return true
	}
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(k); v != "" {
			v = strings.ToLower(v)
			return !(strings.Contains(v, "utf-8") || strings.Contains(v, "utf8"))
		}
	}
	return false // no locale set: assume a modern terminal
}

// UseNoColor is true for --no-color, NO_COLOR (any value) and TERM=dumb. The
// rule itself is the reporter's (T4(a)): the watch screen and a converge
// command must not answer the colour question differently, and this keeps the
// name the watch callers already use.
func UseNoColor(flag bool, getenv func(string) string) bool {
	return report.NoColor(flag, getenv)
}

// RunTUI runs the interactive screen until the user leaves, ctx ends or the
// supervisor's stream closes. Leaving calls o.Stop; the cloud jobs keep going.
func RunTUI(ctx context.Context, o TUIOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, o)
	opts := []tea.ProgramOption{tea.WithContext(ctx)}
	if o.In != nil {
		opts = append(opts, tea.WithInput(o.In))
	}
	if o.Out != nil {
		opts = append(opts, tea.WithOutput(o.Out))
	} else {
		opts = append(opts, tea.WithOutput(os.Stdout))
	}
	if o.AltScreen {
		opts = append(opts, tea.WithAltScreen())
	}
	_, err := tea.NewProgram(m, opts...).Run()
	if err != nil && ctx.Err() != nil {
		return nil // the context ended: a clean exit
	}
	return err
}
