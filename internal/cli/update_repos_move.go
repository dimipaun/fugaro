package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The names the repo settings had before this release: the local file's
// suffix, the bucket object and the per-repository copies nothing reads now.
const (
	legacyReposFileSuffix = ".layer.yaml"
	legacyReposKey        = "fugaro/project-layer.yaml"
)

func legacyReposCopyKey(slug string) string { return "builds/" + slug + "/project-layer.yaml" }

// reposMoveStage moves the repo settings from the names an older release used
// (R20). Nothing is deleted before its replacement is written, and a run in
// flight carries its settings in its task, so no run reads what is removed.
type reposMoveStage struct {
	e *initEngine
	// pending is set while the published object is still under its old name:
	// the layer stage then leaves the project's settings alone, because
	// publishing a stale local file over the missing new object would drop
	// what the old one holds.
	pending bool
}

// reposMoveBeforeDelete is a seam for the test that fails between the copy and
// the delete.
var reposMoveBeforeDelete = func() error { return nil }

// reposMoveBeforeCopy is a seam for the test that publishes between the read of
// the new object and the copy.
var reposMoveBeforeCopy = func() {}

// moveReposObject is a seam for the test that fails the move.
var moveReposObject = (*reposMoveStage).moveObject

func newReposMoveStage(e *initEngine) *reposMoveStage {
	s := &reposMoveStage{e: e}
	e.reposMove = s
	return s
}

func (*reposMoveStage) Name() string { return initflow.ReposMove }

// SelfConfirming: the move asks nothing; it loses no data and copies before it deletes.
func (*reposMoveStage) SelfConfirming() {}
func (*reposMoveStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.ReposMove, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

type reposMovePlan struct {
	newPath, oldPath   string
	fileMove, fileBoth bool
	url                string
	object             bool // an old object is left in the bucket
}

func (s *reposMoveStage) plan(ctx context.Context) (*reposMovePlan, error) {
	lc := s.e.r.lc
	p := &reposMovePlan{}
	np, err := localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return nil, userErr("the repo settings: %v", err)
	}
	p.newPath = np
	p.oldPath = legacyReposFile(np)
	if _, oerr := os.Lstat(p.oldPath); oerr == nil {
		if _, nerr := os.Lstat(np); nerr == nil {
			p.fileBoth = true
		} else {
			p.fileMove = true
		}
	}
	if projectLayerBucketNote(lc) == "" && !fakeEndpointsOnGS(lc, recordReadURL(lc)) {
		p.url = recordReadURL(lc)
		b, berr := openRecordBucket(ctx, p.url)
		// An open error leaves the layer stage unable to read the bucket too, so it
		// publishes nothing; a read error on the old key alone is owed.
		if berr == nil {
			defer b.Close()
			_, _, rerr := b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes)
			p.object = !errors.Is(rerr, blobx.ErrNotExist)
		}
	}
	return p, nil
}

func (s *reposMoveStage) Check(ctx context.Context) (initflow.Status, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Status{}, err
	}
	if !p.fileMove && !p.fileBoth && !p.object {
		return initflow.Status{State: initflow.Skipped, Detail: "the repo settings are where this release reads them", Idle: true}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: "the repo settings are under their old names"}, nil
}

func (s *reposMoveStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	st, err := s.Check(ctx)
	if err != nil {
		return initflow.Plan{}, err
	}
	if st.State == initflow.Skipped {
		return initflow.Plan{NothingToDo: true, Detail: st.Detail}, nil
	}
	return initflow.Plan{Detail: "move the repo settings file and object to their new names"}, nil
}

func (s *reposMoveStage) Apply(ctx context.Context, _ initflow.Env) (initflow.Outcome, error) {
	r := s.e.r
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	changed := false
	switch {
	case p.fileMove:
		if err := os.Rename(p.oldPath, p.newPath); err != nil {
			return initflow.Outcome{}, userErr("moving %s to %s: %v", p.oldPath, p.newPath, oneLineCLI(err.Error()))
		}
		fmt.Fprintf(r.w, "moved %s to %s\n", p.oldPath, p.newPath)
		changed = true
		// The layer stage planned before the rename, for a file that was not there.
		s.forgetLayer()
		if s.e.rewritesTheLayer() {
			if err := s.e.stripTheLocalLayerFile(ctx); err != nil {
				return initflow.Outcome{}, err
			}
		}
	case p.fileBoth:
		fmt.Fprintf(r.w, "warning: kept %s; compare it with %s, then delete the old file\n", p.newPath, p.oldPath)
	}
	if p.object {
		if agentMarker(os.Getenv, r.stdinTerminal()) != "" {
			s.pending = true
			s.forgetLayer()
			return initflow.Outcome{Changed: changed, Detail: "the published object waits for the owner", Left: &initflow.Left{Stage: initflow.ReposMove, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}}, nil
		}
		if err := settingsAccessGate(ctx, r.lc, "moving the published repo settings"); err != nil {
			s.pending = true
			s.forgetLayer()
			fmt.Fprintf(r.w, "warning: the published repo settings stay under their old name: %s\n", oneLineCLI(strings.TrimPrefix(err.Error(), "nothing was written: ")))
			return initflow.Outcome{Changed: changed, Warned: true, Detail: "left the published object"}, nil
		}
		if err := moveReposObject(s, ctx, p); err != nil {
			s.pending = true
			s.forgetLayer()
			if _, differs := err.(reposDifferErr); differs || errors.Is(err, errReposMoved) {
				fmt.Fprintf(r.w, "warning: %s\n", err)
				return initflow.Outcome{Changed: changed, Warned: true, Detail: "left the published object"}, nil
			}
			fmt.Fprintf(r.w, "warning: %s was not moved: %s; fix that and run `fugaro update` again\n", legacyReposKey, oneLineCLI(err.Error()))
			return initflow.Outcome{Changed: changed, Warned: true, Detail: "left the published object"}, nil
		}
		changed = true
		// The object was not where the first strip read it.
		err := s.e.stripTheLayerFirst(ctx)
		s.e.layer.forget()
		if err != nil {
			return initflow.Outcome{}, err
		}
	}
	return initflow.Outcome{Changed: changed, Detail: "moved the repo settings", Summary: "moved the repo settings"}, nil
}

// reposDifferErr is the move's refusal when the new object holds other bytes
// than the old one: it is its own whole line, not a step's error wrapped.
type reposDifferErr struct{ gen int64 }

func (e reposDifferErr) Error() string {
	return fmt.Sprintf("project-repos.yaml differs from project-layer.yaml (generation %d); compare, keep one", e.gen)
}

// reposMoveTries is how many times one update tries a move another writer keeps
// overtaking.
const reposMoveTries = 5

// errReposMoved is one try's report that the bucket changed under it, and past
// the last try the whole line a person reads.
var errReposMoved = errors.New("the repo settings move did not finish: the bucket kept changing; run `fugaro update` again")

// moveObject merges this machine's file with the old object when the bucket
// moved past the generation the file was written from, copies the object to its
// new key, and only then deletes the old one and the old per-repository copies,
// which nothing reads. A failure leaves the old object for the next update.
func (s *reposMoveStage) moveObject(ctx context.Context, p *reposMovePlan) error {
	var err error
	for range reposMoveTries {
		if err = s.moveObjectOnce(ctx, p); !errors.Is(err, errReposMoved) {
			break
		}
	}
	return err
}

func (s *reposMoveStage) moveObjectOnce(ctx context.Context, p *reposMovePlan) error {
	r := s.e.r
	lc := r.lc
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		return remote(fmt.Errorf("opening %s to move the repo settings: %w", p.url, err))
	}
	defer b.Close()
	old, oldGen, err := b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes)
	if errors.Is(err, blobx.ErrNotExist) {
		// Another update finished the move since this one planned it.
		if _, _, nerr := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes); nerr == nil {
			return nil
		}
	}
	if err != nil {
		return remote(fmt.Errorf("reading %s: %w", legacyReposKey, err))
	}
	cur, _, nerr := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
	switch {
	case nerr == nil:
		// An older CLI's publish after the move lands here: deleting the old object
		// would let the next merge drop that edit, so differing bytes keep both.
		if !bytes.Equal(cur, old) {
			return reposDifferErr{oldGen}
		}
	case !errors.Is(nerr, blobx.ErrNotExist):
		return remote(fmt.Errorf("reading %s: %w", config.ReposKey, nerr))
	default:
		// Merged without the retired keys, which this update strips once it is moved.
		clean, _, _ := retiredKeysRemoved(old, config.InProject)
		record, err := reposMergeBeforeMove(ctx, r.w, b, lc, p.newPath, clean, oldGen, r.o.layerMerge)
		if err != nil {
			return err
		}
		reposMoveBeforeCopy()
		newGen, err := b.Create(ctx, config.ReposKey, old, "application/yaml")
		if errors.Is(err, blobx.ErrExists) {
			// Published since the read above: compare before anything is deleted.
			return errReposMoved
		}
		if err != nil {
			return remote(fmt.Errorf("writing %s: %w", config.ReposKey, err))
		}
		if record && lc.LayerGeneration != "" && newGen != 0 {
			if err := layerGenerationRecord(r.w, policyConfigPath(lc), lc, newGen); err != nil {
				return err
			}
		}
	}
	env := &cloudEnv{lc: lc, bucket: b}
	for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
		slug, serr := env.repoSlug(ctx, repo, checkoutOf(ctx, repo))
		if serr != nil {
			continue
		}
		if derr := b.Delete(ctx, legacyReposCopyKey(slug)); derr != nil && gcerrors.Code(derr) != gcerrors.NotFound {
			return remote(fmt.Errorf("removing %s: %w", legacyReposCopyKey(slug), derr))
		}
	}
	if err := reposMoveBeforeDelete(); err != nil {
		return err
	}
	switch derr := b.DeleteIf(ctx, legacyReposKey, oldGen, old); {
	case derr == nil, gcerrors.Code(derr) == gcerrors.NotFound && !errors.Is(derr, blobx.ErrForbidden):
	case errors.Is(derr, blobx.ErrConflict):
		// Read again: the same bytes are deleted, others are named as a difference.
		return errReposMoved
	default:
		return remote(fmt.Errorf("removing %s: %w", legacyReposKey, derr))
	}
	fmt.Fprintf(r.w, "moved %s to %s\n", legacyReposKey, config.ReposKey)
	return nil
}

// reposMergeBeforeMove is today's pull-merge, against the old object: a file
// written from an older generation takes in what was published since, so the
// move carries no edit away. It answers whether the copy may be recorded as the
// file's generation: the file is the copy, or it merged into it.
//
// A generation the bucket no longer holds is no base to merge against (D4091).
// The copy still happens — it loses nothing — but it is not this file's
// generation, so the layer stage refuses over a file it cannot place and names
// fugaro config pull, which works from the object the move left at its new name.
func reposMergeBeforeMove(ctx context.Context, w io.Writer, b *blobx.Bucket, lc *localcfg.Config, file string, old []byte, oldGen int64, resolve configmerge.Resolution) (bool, error) {
	rec, rerr := strconv.ParseInt(lc.LayerGeneration, 10, 64)
	if rerr != nil || oldGen == 0 || rec == oldGen {
		return true, nil
	}
	local, err := readReposFile(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	case err != nil:
		return false, userErr("reading %s to merge it: %s", file, oneLineCLI(err.Error()))
	case bytes.Equal(local, old):
		return true, nil
	}
	if _, berr := readBaseGeneration(ctx, b, legacyReposKey, rec); errors.Is(berr, blobx.ErrNotExist) {
		return false, nil
	}
	l, ps := projectLayerProblems(local, lc)
	if len(ps) > 0 {
		return false, userErr("%s is invalid and older than the published settings", file)
	}
	lr := layerRecord{path: policyConfigPath(lc), lc: lc, file: file, resolve: resolve}
	next, merged, err := layerToWrite(ctx, w, b, legacyReposKey, l, old, oldGen, nil, lr)
	if err != nil {
		return false, err
	}
	if merged {
		return true, writeMergedLayer(w, layerMergedLine, file, local, next.Raw)
	}
	return true, nil
}

func (s *reposMoveStage) Verify(ctx context.Context) error {
	p, err := s.plan(ctx)
	if err != nil {
		return err
	}
	if p.fileMove {
		return fmt.Errorf("%s is still there", p.oldPath)
	}
	return nil
}

func (s *reposMoveStage) forgetLayer() {
	if s.e.layer != nil {
		s.e.layer.forget()
	}
}
