package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// The catalog images are the slowest thing an update waits for, and they are
// built in Cloud Build, so the update submits them as soon as the base they
// start FROM is pinned and collects them in its catalog-images stage, after the
// steps that ran beside them (docs/update-early-builds).

// errLeftToCollect is an entry another machine is building: the wait for that
// build is the catalog-images stage's, not one the steps in between pay for.
var errLeftToCollect = errors.New("another update is building it")

// earlyBuild is one build submitted ahead of the catalog-images stage. Its
// goroutine outlives the stage that started it, so once the build is submitted
// it reads nothing of the engine and prints nothing: id is set before ready
// closes, and res and took are read only after done closes.
type earlyBuild struct {
	se    catalogStaleEntry
	id    string
	res   catalogBuildResult
	took  time.Duration
	ready chan struct{}
	done  chan struct{}
	once  sync.Once
}

// submitted is the build's own signal that the caller may go on.
func (b *earlyBuild) submitted() { b.once.Do(func() { close(b.ready) }) }

// notEarly is why no entry is submitted early, "" when they may be.
func (s *imagesStage) notEarly() string {
	switch {
	case agentMarker(os.Getenv, s.e.r.stdinTerminal()) != "" && !s.e.r.gateUnderway():
		// The step would stop for a person here, and the steps after it with it.
		return "a coding agent's session submits no build outside the managed gate"
	case s.e.newMachine != "":
		return "this run changes nothing in the cloud"
	case configuredCredentialsServiceURL(s.e.lc) == "":
		return "the credentials service has no address yet"
	case s.catalogBaseTarget() != releaseVersion():
		// The build's credential step is the base image's own fugaro, and one of
		// another release may not wait out the service's replacement
		// (mintRetrying).
		return "the base image is not this release's"
	}
	return ""
}

// earlySet is the stale entries this run may submit early.
func (s *imagesStage) earlySet(ctx context.Context, migrate bool) []catalogStaleEntry {
	if s.notEarly() != "" {
		return nil
	}
	set := s.staleCatalog(ctx, migrate)
	if !set.any() {
		return nil
	}
	entries, _ := s.registryRecreation(ctx, set.entries)
	return entries
}

// submitEarly starts up to catalogRebuildAtOnce of the entries' builds and
// returns once each is submitted or has ended. One that ended in an error
// before it was submitted is dropped: nothing was paid for, and the
// catalog-images stage tries it again and reports why.
func (s *imagesStage) submitEarly(ctx context.Context, entries []catalogStaleEntry) {
	entries = entries[:min(len(entries), catalogRebuildAtOnce)]
	if len(entries) == 0 {
		return
	}
	env := s.catalogLeases(ctx)
	builds := make([]*earlyBuild, len(entries))
	for i, se := range entries {
		builds[i] = &earlyBuild{se: se, ready: make(chan struct{}), done: make(chan struct{})}
	}
	subs := s.rebuildCommands(ctx, len(entries), func(i int) *catalogBuildResult { return &builds[i].res })
	var wg sync.WaitGroup
	for i, b := range builds {
		wg.Go(func() {
			start := time.Now()
			s.rebuildCatalogEntry(ctx, subs[i], b.se, &b.res, env, b)
			b.took = time.Since(start)
			close(b.done)
			b.submitted()
		})
	}
	go func() {
		wg.Wait()
		env.close()
	}()
	for _, b := range builds {
		<-b.ready
		if b.id == "" {
			// The build ended without naming itself: done closed before ready.
			if <-b.done; b.res.err != nil {
				continue
			}
		}
		s.e.earlyBuilds = append(s.e.earlyBuilds, b)
	}
}

// catalogBuilt is one entry's rebuild and what it came to.
type catalogBuilt struct {
	se  catalogStaleEntry
	res *catalogBuildResult
}

// collectEarly waits for the builds this run submitted early and takes them off
// the engine.
func (s *imagesStage) collectEarly() []catalogBuilt {
	r := s.e.r
	var out []catalogBuilt
	for _, b := range s.e.earlyBuilds {
		name := pluginwire.Printable(b.se.entry.Name)
		select {
		case <-b.done:
		default:
			fmt.Fprintf(r.w, "  waiting for the build of %s%s\n", name, catalogBuildPhrase(b.id))
			<-b.done
		}
		for _, w := range b.res.warns {
			r.warn(w)
		}
		if b.res.err == nil {
			fmt.Fprintf(r.w, "  %s took %s\n", name, b.took.Round(time.Second))
		}
		out = append(out, catalogBuilt{b.se, &b.res})
	}
	s.e.earlyBuilds = nil
	return out
}

// earlyEntries is the entries whose early builds are not collected yet.
func (e *initEngine) earlyEntries() []catalogStaleEntry {
	var out []catalogStaleEntry
	for _, b := range e.earlyBuilds {
		out = append(out, b.se)
	}
	return out
}

// earlyCancelLimit bounds the whole of settleEarlyBuilds: a stopped run ends.
const earlyCancelLimit = 30 * time.Second

// settleEarlyBuilds ends the builds a stopped run submitted and never
// collected. Before the policy is published the project is still on the old
// release, and a build that landed would put the new image live there, so each
// is cancelled and its lease released. After it the builds are wanted: they
// finish on their own, and the next update waits on their leases.
func (e *initEngine) settleEarlyBuilds(ctx context.Context, res *initflow.Result) {
	builds := slices.DeleteFunc(e.earlyBuilds, func(b *earlyBuild) bool {
		select {
		case <-b.done:
			// A wait that ended in an error, as Ctrl-C ends it, says nothing
			// about the build.
			return b.res.err == nil || b.id == ""
		default:
			return b.id == ""
		}
	})
	e.earlyBuilds = nil
	if len(builds) == 0 || policyReached(res) {
		return
	}
	// The run may be stopping because its own context ended.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), earlyCancelLimit)
	defer stop()
	refused := 0
	var cause error
	var cancelled []*earlyBuild
	cb, err := newCloudBuilder(ctx, e.lc)
	for _, b := range builds {
		if err != nil {
			refused, cause = refused+1, err
			continue
		}
		if cerr := cb.Cancel(ctx, b.id); cerr != nil {
			// A build that has ended refuses the cancel too.
			if status, err := cb.Status(ctx, b.id); err != nil || !gcp.TerminalStatus(status) {
				refused, cause = refused+1, cerr
			}
			continue
		}
		cancelled = append(cancelled, b)
	}
	if refused > 0 {
		e.r.warn(cappedLine(oneLineCLI(fmt.Sprintf("%d catalog image build(s) could not be cancelled and go on: %v", refused, cause))))
	}
	for _, b := range cancelled {
		select {
		case <-b.done:
		case <-ctx.Done():
			return
		}
	}
}

// policyReached reports whether the run got past the policy stage.
func policyReached(res *initflow.Result) bool {
	return res != nil && slices.ContainsFunc(res.Stages, func(s initflow.StageResult) bool {
		return s.Name == initflow.Policy && (s.State == initflow.Done || s.State == initflow.Changed || s.State == initflow.Skipped)
	})
}

// catalogSubmitStage starts the catalog images' builds, so that they run beside
// the update's other steps. It never fails: what it could not start is the
// catalog-images stage's to build and to report.
type catalogSubmitStage struct{ e *initEngine }

func newCatalogSubmitStage(e *initEngine) *catalogSubmitStage { return &catalogSubmitStage{e: e} }

func (s *catalogSubmitStage) Name() string                 { return initflow.CatalogSubmit }
func (s *catalogSubmitStage) SelfConfirming()              {}
func (s *catalogSubmitStage) Verify(context.Context) error { return nil }
func (s *catalogSubmitStage) Left() initflow.Left {
	return promptLeft(initflow.CatalogSubmit, "run the command below: it asks you nothing and starts the catalog image builds", s.e.r.o.doorName())
}

func (s *catalogSubmitStage) Check(ctx context.Context) (initflow.Status, error) {
	if set := s.e.images.earlySet(ctx, false); len(set) > 0 {
		return initflow.Status{State: initflow.Todo, Detail: earlyPlanDetail(set)}, nil
	}
	return initflow.Status{State: initflow.Skipped, Detail: "no catalog image to start"}, nil
}

func (s *catalogSubmitStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	if set := s.e.images.earlySet(ctx, false); len(set) > 0 {
		return initflow.Plan{Detail: earlyPlanDetail(set)}, nil
	}
	return initflow.Plan{NothingToDo: true, Detail: "No changes"}, nil
}

func (s *catalogSubmitStage) Apply(ctx context.Context, _ initflow.Env) (initflow.Outcome, error) {
	st := s.e.images
	st.submitEarly(ctx, st.earlySet(ctx, true))
	started := catalogEntryNames(s.e.earlyEntries())
	if len(started) == 0 {
		return initflow.Outcome{Detail: "No changes"}, nil
	}
	n := len(started)
	return initflow.Outcome{
		Changed: true,
		Detail:  fmt.Sprintf("started %d catalog image build(s): %s", n, strings.Join(started, ", ")),
		Summary: fmt.Sprintf("%d catalog image %s started", n, plural(n, "build", "builds")),
	}, nil
}

func earlyPlanDetail(set []catalogStaleEntry) string {
	set = set[:min(len(set), catalogRebuildAtOnce)]
	return fmt.Sprintf("starts %d catalog image build(s) with Cloud Build (%s)", len(set), strings.Join(catalogEntryNames(set), ", "))
}

func collectDetail(early []catalogStaleEntry) string {
	return fmt.Sprintf("waits for the %d catalog image build(s) this run started (%s)", len(early), strings.Join(catalogEntryNames(early), ", "))
}

// withoutEntries is entries without the ones named by built.
func withoutEntries(entries []catalogStaleEntry, built []catalogBuilt) []catalogStaleEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(se catalogStaleEntry) bool {
		return slices.ContainsFunc(built, func(b catalogBuilt) bool { return b.se.entry.Name == se.entry.Name })
	})
}
