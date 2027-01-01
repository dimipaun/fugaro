package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// fugaro orchestrator run --all: one process serves every project this machine
// opts in or joined.
//
// It is what the login unit runs, and it exists because a machine with several
// project configs used to crash-loop the daemon: the single-project command
// selects one project, and a machine with three configs and nothing selecting
// one made it exit 1 at once — which the unit's KeepAlive restarted forever,
// with nothing logged. Here the selection is not asked for at all: the daemon
// lists the machine's project configs each cycle, and runs one loop for every
// project whose config says `orchestrator_daemon: true`, and for every joined
// project without a local config: the daemon starts only what its own person
// approved, so a join needs no switch. Adding or removing a project is a config
// edit, a join or a leave, never a unit.
//
// Nothing about the lease changes: each loop drives its own id
// (`<project>` or `<project>~<name>`), takes its own lease and keeps its own
// state, exactly as a single-project daemon does. What the supervisor adds is
// only that the loops share one process — so one project's fault, a bad config,
// a refused launch or a panic, is a line and not the daemon's death, and the
// unit never sees an exit to restart.

// errBinaryMoved is what a loop returns when the binary the login unit names has
// moved on from the one this process runs (orchestrator_version.go): the whole
// process must exit 0 so the unit starts the new one, and the supervisor sees it
// from any project's loop and stops the rest. It is the supervisor's own
// signal and never the process's exit: run returns nil for it, exactly as one
// project's daemon does.
var errBinaryMoved = errors.New("the binary the login unit names has moved on")

// orchestratorSupervisor is `fugaro orchestrator run --all`.
type orchestratorSupervisor struct {
	interval time.Duration
	// getenv is where the project configs are found, a field so a test points
	// it at a temporary config home rather than the developer's own.
	getenv func(string) string
	// start opens one project's loop for a cycle: how to run it, and how to
	// release the clients opening it took. It is the seam a test replaces with
	// one that records its calls and can panic; production builds the same
	// daemon a single-project run does, and its release closes the project's
	// budget client and the daemon's cloud environment.
	start func(ctx context.Context, lc *localcfg.Config) (projectLoop, error)
	out   io.Writer
	warn  io.Writer
	// once is --once: one cycle over every opted-in project, then return.
	once bool

	mu      sync.Mutex
	running map[string]bool
	// sources is where each running loop's config is from: "" for a local file,
	// the GCP project for a joined one.
	sources map[string]string
	// stops ends one project's loop: a project whose config stops loading or
	// stops opting in has its loop cancelled at the next cycle rather than
	// driven until the process restarts (stopDropped).
	stops map[string]context.CancelFunc
	// named is the GCP projects the last cycle read; only cycle touches it.
	named map[string]bool
	// wg counts the loops that are going, so a stop waits for every one of them
	// to release its lease and close its endpoint before the process leaves.
	wg sync.WaitGroup
	// said holds the warning lines already printed, keyed by project and
	// message, so a project that fails the same way every cycle says it once
	// and not once per interval: the fifty-thousand-line restart loop this
	// command replaces was a log nobody could read.
	said map[string]bool
	// saidWaiting is whether the "no project to serve" line has been printed for
	// the current streak.
	saidWaiting bool
	// moved is closed by the first loop that reports the binary moved on.
	moved     chan struct{}
	movedOnce sync.Once
}

func newOrchestratorSupervisor(cmd *cobra.Command, o *orchestratorRunOptions) *orchestratorSupervisor {
	s := &orchestratorSupervisor{
		interval: o.interval,
		getenv:   os.Getenv,
		out:      cmd.OutOrStdout(),
		warn:     cmd.ErrOrStderr(),
		once:     o.once,
		running:  map[string]bool{},
		sources:  map[string]string{},
		stops:    map[string]context.CancelFunc{},
		said:     map[string]bool{},
		moved:    make(chan struct{}),
	}
	s.start = func(ctx context.Context, lc *localcfg.Config) (projectLoop, error) {
		db, err := openBudgetFor(ctx, lc)
		if err != nil {
			return projectLoop{}, err
		}
		d, err := orchestratorDaemonFor(ctx, o, lc, db, s.out, s.warn)
		if err != nil {
			db.Close()
			return projectLoop{}, err
		}
		loop := projectLoop{
			run: func(ctx context.Context) error {
				if err := d.start(ctx); err != nil {
					return err
				}
				if d.handedOver {
					// A moved binary is not this daemon's clean exit any more: it
					// is the machine's, because every project's unit is the same
					// file naming the same program (errBinaryMoved).
					return errBinaryMoved
				}
				return nil
			},
			// Both clients the loop opened, closed together and on every path
			// drive takes: a project whose lease another machine holds is
			// rebuilt the next cycle, so a loop that returned without closing
			// them is a client set per project per interval, forever.
			close: func() {
				d.close()
				db.Close()
			},
		}
		return loop, nil
	}
	return s
}

// projectLoop is one project's loop as the supervisor drives it: what runs the
// daemon, and what releases what opening it took. They are one value because
// they are one lifetime — every way a loop ends (a clean return, a standby
// lease, a per-cycle failure, a panic) goes through drive, which takes the
// release with the loop and runs it on the way out whatever happened.
type projectLoop struct {
	run   func(ctx context.Context) error
	close func()
}

// run is the supervisor's loop: a cycle now, then one every interval until the
// context ends, a loop reports the binary moved on, or --once has run its one
// cycle. A handover ends the process the way it ends one project's daemon — a
// clean return — because the unit starts the binary it names and reads a
// nonzero status as a crash (orchestrator_version.go, O8, and the doctor read
// service.Status feeds). The project's loop said its own line; the supervisor
// adds nothing.
func (s *orchestratorSupervisor) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		if s.once {
			// --once runs one cycle per project and no more: the loops are not
			// stopped mid-cycle, so the wait comes before the cancel.
			s.wg.Wait()
			cancel()
			return
		}
		cancel()
		s.wg.Wait()
	}()
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	for {
		if err := s.cycle(ctx); err != nil {
			return err
		}
		if s.once {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.moved:
			return nil
		case <-tick.C:
		}
	}
}

// cycle lists the machine's projects and makes sure every one that opts in, or
// is joined, has a loop going. A config that cannot be read is a line and not the
// cycle's failure: the projects that do load are served regardless, which is
// the whole of what "one project's fault does not stop the others" means.
func (s *orchestratorSupervisor) cycle(ctx context.Context) error {
	names, err := localcfg.Projects(s.getenv)
	if err != nil {
		s.warnf("orchestrator", "the project configs could not be listed: %s", safetext.OneLine(err.Error()))
		return nil
	}
	joined, badJoins, joinedErr := localcfg.ReadJoined(s.getenv)
	if joinedErr != nil {
		s.warnf("orchestrator", "the joined projects could not be listed: %s", safetext.OneLine(joinedErr.Error()))
	}
	for name, err := range badJoins {
		if !slices.Contains(names, name) {
			s.warnf("project "+name, "%s", safetext.OneLine(err.Error()))
		}
	}
	// false is a loop on a config from another source: stopDropped ends it, and
	// a later cycle starts it on this one.
	serving := map[string]bool{}
	serve := func(name, source string, config func(context.Context) (*localcfg.Config, error)) {
		loopCtx, stop := context.WithCancel(ctx)
		started, current := s.begin(name, source, stop)
		serving[name] = current
		if !started {
			stop()
			return
		}
		s.wg.Add(1)
		go s.drive(loopCtx, name, config)
	}
	named := map[string]bool{}
	var opted []*localcfg.Config
	hosts := map[string]string{}
	for _, name := range names {
		lc, _, err := localcfg.LoadProject(s.getenv, name)
		if err != nil {
			s.warnf("project "+name, "%s", safetext.OneLine(err.Error()))
			continue
		}
		if !lc.OrchestratorDaemon {
			continue
		}
		opted = append(opted, lc)
		// Each cycle, so that a fixed config gives up the address it named wrongly.
		registerSession(lc)
		named[lc.GCPProject] = true
		if host := addressHost(configuredCredentialsServiceURL(lc)); host != "" {
			if gcp, named := hosts[host]; named && gcp != lc.GCPProject {
				hosts[host] = ""
			} else {
				hosts[host] = lc.GCPProject
			}
		}
	}
	sharedAddressesMu.Lock()
	localAddresses = hosts
	sharedAddressesMu.Unlock()
	for _, lc := range opted {
		host := addressHost(configuredCredentialsServiceURL(lc))
		if host != "" && hosts[host] != lc.GCPProject {
			// Nobody can say whose token belongs there.
			s.warnf("project "+lc.Name, "another project on this machine names the same service %s: fix the wrong config", safetext.Field(host))
			continue
		}
		serve(lc.Name, "", func(context.Context) (*localcfg.Config, error) { return lc, nil })
	}
	for name, gcp := range joined {
		if slices.Contains(names, name) {
			continue // the local config wins, and says whether to serve it
		}
		named[gcp] = true
		// Read in the loop's own goroutine, and only to start one: a slow or
		// failed read holds back no other project and stops no running loop.
		serve(name, gcp, func(ctx context.Context) (*localcfg.Config, error) { return s.joinedConfig(ctx, name, gcp) })
	}
	s.keepUnlisted(names, serving, func(name string) bool { return joinedErr != nil || badJoins[name] != nil })
	s.stopDropped(serving)
	for gcp := range s.named {
		switch {
		case named[gcp]:
		case joinedErr != nil || len(badJoins) != 0:
			named[gcp] = true // whether it was left is not known
		default:
			googlecred.Release(gcp)
		}
	}
	s.named = named
	s.noteWaiting(len(serving))
	return nil
}

// joinedConfig is the published config of a joined project, whose credentials
// service is checked before the loop sends it anything, as openDaemonBudget does.
func (s *orchestratorSupervisor) joinedConfig(ctx context.Context, name, gcp string) (*localcfg.Config, error) {
	if err := refuseHTTP2Debug(s.getenv); err != nil {
		return nil, err
	}
	// The cache may hold a config that was refused and is fixed by now.
	lc, note, err := sharedFetch(withoutFreshCache(ctx), s.getenv, time.Now(), name, gcp)
	if err != nil {
		return nil, err
	}
	if note != "" {
		s.warnf("project "+name, "%s", safetext.OneLine(note))
	}
	lc.MarkPublished()
	var unread strings.Builder
	err = checkPublishedAddress(ctx, lc, func() io.Writer { return &unread })
	if unread.Len() != 0 {
		s.warnf("project "+name, "%s", safetext.OneLine(strings.TrimSpace(unread.String())))
	}
	if err != nil {
		return nil, err
	}
	registerSession(lc)
	return lc, nil
}

// keepUnlisted counts a joined project's running loop as served in a cycle that
// could not read its join: whether it was left is not known.
func (s *orchestratorSupervisor) keepUnlisted(local []string, serving map[string]bool, unread func(name string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.running {
		if s.sources[name] != "" && !slices.Contains(local, name) && unread(name) {
			serving[name] = true
		}
	}
}

// stopDropped ends the loops of the projects this cycle is not serving: the
// key, or the join, is the switch, so removing it stops that project's loop and
// releases its lease at the next cycle rather than leaving it driving until the
// process is restarted. A config that stopped loading takes its loop out the same way,
// with the warning this cycle already printed naming the cause.
func (s *orchestratorSupervisor) stopDropped(serving map[string]bool) {
	s.mu.Lock()
	var stops []context.CancelFunc
	for name, stop := range s.stops {
		if serving[name] {
			continue
		}
		stops = append(stops, stop)
		delete(s.stops, name)
	}
	s.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// standbyLine is what the supervisor says when another daemon holds a project's
// lease. It carries no last beat and gives no advice: the beat moves every cycle,
// and the line is deduped by its own text (warnf); and the reader is a machine
// standing by for an id another machine's daemon is driving, not a person who
// started a second daemon by hand.
const standbyLine = "another daemon holds this project's lease: standing by, and the next cycle tries again"

// drive runs one project's loop, on the config config reads, and contains
// whatever it does: a returned error, a panic, or the binary moving on. It never
// returns an error to the caller — the supervisor has no exit of its own for a project's fault, and the
// unit must never see one to restart.
func (s *orchestratorSupervisor) drive(ctx context.Context, name string, config func(context.Context) (*localcfg.Config, error)) {
	defer s.wg.Done()
	defer s.end(name)
	defer func() {
		if r := recover(); r != nil {
			s.warnf("project "+name, "the orchestrator stopped on an internal fault and is starting again: %v", r)
		}
	}()
	var loop projectLoop
	lc, err := config(ctx)
	if err == nil {
		loop, err = s.start(ctx, lc)
	}
	if err == nil {
		// Released on every way out of this function, the panic included:
		// whichever reason below is the one, it is a loop that ended, and the
		// next cycle opens these clients again.
		defer loop.close()
		err = loop.run(ctx)
	}
	switch {
	case err == nil:
		// A loop that ended cleanly (its lease went to another daemon, or
		// --once) is not a fault: the next cycle starts it again.
	case errors.Is(err, errBinaryMoved):
		s.movedOnce.Do(func() { close(s.moved) })
	case errors.Is(err, errLeaseHeld):
		// The standby case: another machine's daemon holds this id, which is the
		// documented topology on a project two machines work on, and it is one
		// cause whose line is one — so it is said here rather than by the daemon's
		// own sentence, which carries the last beat and would be a new line every
		// cycle. Nothing is wrong and nothing needs doing: the next cycle tries
		// the lease again.
		s.warnf("project "+name, "%s", standbyLine)
	case ctx.Err() != nil:
		// The process is stopping: the loop's own line already said why.
	default:
		s.warnf("project "+name, "%s", safetext.OneLine(err.Error()))
	}
}

// begin reports whether name's loop should be started: false while one is
// already going, so a cycle that runs while a loop is still driving does not
// start a second one on the same id. current is whether the loop that goes on is
// on a config from source. The stop it takes is how a later cycle ends that loop
// (stopDropped).
func (s *orchestratorSupervisor) begin(name, source string, stop context.CancelFunc) (started, current bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[name] {
		return false, s.sources[name] == source
	}
	s.running[name] = true
	s.sources[name] = source
	s.stops[name] = stop
	return true, true
}

func (s *orchestratorSupervisor) end(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, name)
	delete(s.sources, name)
	delete(s.stops, name)
}

// noteWaiting says, once per streak, that this machine has no project to serve:
// the daemon then waits rather than exiting, because one can be joined or opt in
// later and a unit that exited would be restarted with nothing to drive.
func (s *orchestratorSupervisor) noteWaiting(opted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if opted > 0 {
		s.saidWaiting = false
		return
	}
	if s.saidWaiting {
		return
	}
	s.saidWaiting = true
	fmt.Fprintf(s.out, "%s orchestrator: no project on this machine to serve (join one, or add orchestrator_daemon: true to a project config); waiting\n", time.Now().UTC().Format(time.RFC3339))
}

// warnf prints a warning once per project and message, and swallows the
// repeats: a loop that fails the same way every cycle is one cause with one
// line, which is what a person reading the log needs.
func (s *orchestratorSupervisor) warnf(project, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	key := project + "\x00" + msg
	s.mu.Lock()
	if s.said[key] {
		s.mu.Unlock()
		return
	}
	s.said[key] = true
	s.mu.Unlock()
	fmt.Fprintf(s.warn, "%s %s: %s\n", time.Now().UTC().Format(time.RFC3339), project, msg)
}
