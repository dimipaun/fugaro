package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// catalogBehind is what the guard read of an entry whose branch is past the
// commit its last build recorded.
type catalogBehind struct{ Built, Head string }

// stageCatalogHead is a rebuild's `head` (imageBuildOptions): called by the
// nested resubmit once the gate admitted it, it stages a fresh copy of the
// entry's definition at its branch head and answers that commit and the copy's
// generation for the build to pin. A zero head with an info line means the entry
// keeps its recorded commit: not behind, --plan-only, or a copy it may not
// write (builds/catalog/ is outside a launcher's grant) or cannot read.
func (e *initEngine) stageCatalogHead(ctx context.Context, ent config.Entry) (head catalogHead, info string) {
	b, behind := e.catalogBehind[ent.Name]
	if !behind {
		return catalogHead{}, ""
	}
	line := headBehindLine(ent.Name, b.Built, b.Head)
	e.headMu.Lock()
	defer e.headMu.Unlock()
	if e.r.o.planOnly {
		return catalogHead{}, line
	}
	head, err := e.stageHeadOf(ctx, ent)
	if err != nil {
		fmt.Fprintf(e.r.stageDetail(), "fugaro: %s: its branch head was not staged: %s\n", pluginwire.Printable(ent.Name), oneLineCLI(err.Error()))
		if _, ok := repofiles.ThrottleOf(err); ok {
			return catalogHead{err: throttledRebuild(err)}, line
		}
		return catalogHead{}, line
	}
	return head, ""
}

func (e *initEngine) stageHeadOf(ctx context.Context, ent config.Entry) (catalogHead, error) {
	r, ok := e.lc.RepoFor(ent.Source.Repo)
	if !ok || r.Provider == "" {
		return catalogHead{}, errors.New("its repository is not in this config")
	}
	g := &catalogGuard{e: e}
	open, err := g.openRepo(ctx, ent.Source.Repo, r.Provider)
	if err != nil {
		return catalogHead{}, fmt.Errorf("its repository could not be read: %w", err)
	}
	rb, err := openRecordBucket(ctx, recordReadURL(e.lc))
	if err != nil {
		return catalogHead{}, err
	}
	defer func() { _ = rb.Close() }()
	return stageHead(ctx, rb, open, r.Provider, ent)
}

// stageHead writes the fresh copy and answers its commit and generation. The
// checkout stage the current copy bakes is composed back in, or every job on
// the image would clone at start. Update holds the entry's lease when the
// project has a lease store; without one (no state bucket, or an agent session
// outside a managed gate) nothing orders it against another build, so the copy
// is read back and refused unless it is exactly the bytes just written, and the
// build is pinned to the generation read (ResubmitAt). The write itself is
// conditional on the generation read first (writeCatalogObject). Only the build
// input moves: no image, run or record does.
func stageHead(ctx context.Context, rb *blobx.Bucket, open gitprov.Opener, kind string, ent config.Entry) (catalogHead, error) {
	none := catalogHead{}
	key, err := config.CatalogDockerfileKey(ent.Name)
	if err != nil {
		return none, err
	}
	old, _, err := rb.ReadMax(ctx, key, catalog.MaxDockerfileBytes)
	if err != nil {
		return none, fmt.Errorf("reading the copy at %s: %w", key, err)
	}
	repos, err := catalogBakedRepos(old, ent.Name)
	if err != nil {
		return none, err
	}
	src, _, err := writeCatalogDockerfile(ctx, rb, open, kind, ent, imagebake.Plan{Baked: repos})
	if err != nil {
		return none, err
	}
	catalogCopyRace(ctx, rb, ent)
	data, gen, err := rb.ReadMax(ctx, key, catalog.MaxDockerfileBytes)
	if err != nil {
		return none, fmt.Errorf("reading the copy at %s: %w", key, err)
	}
	if !bytes.Equal(data, src.Dockerfile) {
		return none, errors.New("the copy changed while it was staged")
	}
	if ent.Source.Context != "" {
		commitKey, _ := config.CatalogContextCommitKey(ent.Name)
		hashKey, _ := config.CatalogContextHashKey(ent.Name)
		commit, _, cerr := rb.ReadMax(ctx, commitKey, catalogIdentityBytes)
		hash, _, herr := rb.ReadMax(ctx, hashKey, catalogIdentityBytes)
		if err := errors.Join(cerr, herr); err != nil {
			return none, err
		}
		if err := refuseMixedCatalogCopy(ent, src, data, string(commit), string(hash)); err != nil {
			return none, err
		}
	}
	return catalogHead{Commit: src.Commit, Generation: gen}, nil
}

// headBehindLine is the info for an entry whose rebuild is not at its branch
// head: what it is built at and where its branch is, with no command.
func headBehindLine(entry, built, head string) string {
	return fmt.Sprintf("%s: built at %s, its branch is at %s", pluginwire.Printable(entry), shortGitHead(built), shortGitHead(head))
}
