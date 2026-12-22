// Package catalog resolves a project's image catalog (docs/project-image-
// catalog/spec.md) into what a build reads: the Dockerfile bytes of an
// entry's source, fetched from a repository through the project's existing
// git credentials or taken from the entry's own inline definition, and the
// selection among entries (PIC5).
package catalog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// MaxDockerfileBytes bounds a resolved Dockerfile, whatever its source:
// gitprov.MaxContentsBytes, the ceiling a contents read already has, applied
// to an inline definition too. What is fetched is copied into the project's
// bucket and handed to a build, so a definition larger than this is refused
// where it is resolved rather than carried.
const MaxDockerfileBytes = gitprov.MaxContentsBytes

// BuildsImage reports whether a Fugaro catalog build writes an image from e's
// source kind (PIC4). It is the classification two readers share — the
// deploy-time job spec, which refuses a prebuilt entry on a baked job (D1191,
// infra's unbuiltOnBaked), and the resolver's own reading of the default a job
// cannot run — so neither can hold an entry to be built that the other refuses
// to run.
//
// builtSourceKinds is what a build writes rather than what it does not, so a
// kind added to the catalog later is classified as prebuilt until someone
// states that a build writes it. That is the direction the failure is safe in:
// the list lagging behind a kind the catalog gains refuses a configuration by
// name, and the refusal names both ways out, where the opposite list would
// hold a kind to be built that no build in this installation writes — the
// shape D1191 refuses.
func BuildsImage(e config.Entry) bool {
	return slices.Contains(builtSourceKinds, e.Source.Kind)
}

// builtSourceKinds are the catalog source kinds a Fugaro build writes an image
// from (PIC4): a Dockerfile at a repository or inline in the catalog.
var builtSourceKinds = []config.SourceKind{config.SourceDockerfile, config.SourceInline}

// MaxContextBytes and MaxContextFiles bound a catalog entry's build context
// (D1398): the bytes its tree may hold together and how many files it may
// hold. Both are checked against the provider's own listing before a byte of
// the context is fetched, so an entry whose context is over either is refused
// where the copy resolves it — naming the entry, before a build is paid for —
// rather than as a Cloud Build that ran out of workspace or timed out.
//
// The numbers are this package's, not a host's: a context is a repository's
// source tree, which a Dockerfile copies and an image layer then carries, and
// these are the ceilings past which that stops being a build context and
// starts being a payload. A file count bounds the reads a copy makes — one
// per file, so the count is also the copy's cost — and the byte total bounds
// what a build uploads.
const (
	MaxContextBytes int64 = 64 << 20
	MaxContextFiles       = 4000
)

// Resolved is what a copy stages for one catalog entry (D1394, D1395): the
// Dockerfile bytes a build reads, the commit they were read at, and the digest
// of the build context beside them.
//
// Commit is the commit the entry's branch resolved to, and the Dockerfile and
// the context were both read at it, so the two are one read of one tree rather
// than two reads that can disagree. It is "" for an inline entry, which has no
// repository and no commit: an entry with no context keeps the commit its
// submission recorded before this existed, which is the operator's own
// checkout.
//
// ContextHash is the digest of the context tree (contextDigest), and "" for an
// entry that names no context — the shape every entry had before the key
// existed.
type Resolved struct {
	Dockerfile  []byte
	Commit      string
	ContextHash string
}

// Resolve resolves e's source into what a copy stages (D1394, D1395, D1401):
// the Dockerfile bytes a build reads, the commit the entry's branch resolved
// to, and the digest of the context that commit holds.
//
// A repository reference is read out of the named repository, at the commit
// the named branch resolves to, through the provider the opener returns — the
// project's existing credentials, and no other access (F9) — and an inline
// definition is taken from the entry itself, with no repository involved. open
// and kind are the project's git provider opener and kind (gitprov.KindGitHub
// or KindBitbucket, both of which read a file); a kind whose provider cannot
// read one (Readable) is refused, and an inline entry needs neither.
//
// The ref is resolved once and both reads happen at the commit it answered, so
// the Dockerfile a build reads and the context it builds on are one revision
// of one repository: a read at the branch would answer whatever the branch is
// at the moment of each read, and a copy whose two reads landed either side of
// a push would stage a definition and a context that never existed together.
//
// What the reads below refuse, this refuses the same way and with the same
// sentences: the validation of the repository, the path and the ref, the
// credential, the definition that carries one, and the ceiling a definition
// may be. The credential the opener returns is dropped here — nothing in this
// function writes it, returns it or puts it in a failure — and what a caller
// prints is the entry's repository and path and the file's own bytes, through
// pluginwire.Printable, the rule every value that reaches a log follows: the
// catalog's own validation is not this package's to rely on, and a name or a
// repository that carried an escape sequence would carry it into whatever
// reads the message.
func Resolve(ctx context.Context, open gitprov.Opener, kind string, e config.Entry) (Resolved, error) {
	return ResolveWithProgress(ctx, open, kind, e, nil)
}

// ResolveWithProgress is Resolve that calls progress, when set, after each
// context file is read, with the commit the context is read at.
func ResolveWithProgress(ctx context.Context, open gitprov.Opener, kind string, e config.Entry, progress func(commit string, done, total int)) (Resolved, error) {
	switch e.Source.Kind {
	case config.SourceInline:
		data, err := definition(e, []byte(e.Source.Inline))
		return Resolved{Dockerfile: data}, err
	case config.SourceDockerfile:
		data, commit, p, err := fetchDockerfileAt(ctx, open, kind, e)
		if err != nil {
			return Resolved{}, err
		}
		hash, err := contextHash(ctx, p, kind, e, commit, progress)
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{Dockerfile: data, Commit: commit, ContextHash: hash}, nil
	case config.SourceImage:
		return Resolved{}, fmt.Errorf("the catalog entry %s has no Dockerfile: its source is a prebuilt image, so there is nothing to build or copy", nameOf(e))
	default:
		return Resolved{}, fmt.Errorf("the catalog entry %s has no source kind this build knows (%s)", nameOf(e), strings.Join(config.SourceKinds, ", "))
	}
}

// contextHash reads the context tree an entry names at the commit its
// Dockerfile was read at, and answers with the digest that stands for it
// (D1401). The digest is taken here, at copy time, because the nightly check
// has no checkout and no credential: it compares the value staged beside the
// Dockerfile, the way it compares the definition's own sha256 today.
//
// The read is bounded before it happens (MaxContextBytes, MaxContextFiles), so
// an entry whose context is too large is refused by name rather than built, and
// a context that holds no files at all is refused too: a tree read cannot tell
// an empty directory from one that is not there, and an entry whose context is
// either is an entry whose context is a mistake.
func contextHash(ctx context.Context, p gitprov.Provider, kind string, e config.Entry, commit string, progress func(commit string, done, total int)) (string, error) {
	if e.Source.Context == "" {
		return "", nil
	}
	tr, ok := p.(gitprov.TreeReader)
	if !ok {
		return "", fmt.Errorf("the catalog entry %s: the %s provider cannot read a directory out of %s, so its context cannot be resolved; name a context on a repository whose provider can, or none",
			nameOf(e), pluginwire.Printable(kind), pluginwire.Printable(e.Source.Repo))
	}
	limit := gitprov.TreeLimit{MaxFiles: MaxContextFiles, MaxBytes: MaxContextBytes}
	if progress != nil {
		limit.Progress = func(done, total int) { progress(commit, done, total) }
	}
	files, err := tr.Tree(ctx, e.Source.Context, commit, limit)
	if err != nil {
		return "", fmt.Errorf("the catalog entry %s: reading the context %s from %s: %w", nameOf(e), pluginwire.Printable(e.Source.Context), pluginwire.Printable(e.Source.Repo), err)
	}
	if len(files) == 0 {
		return "", fmt.Errorf("the catalog entry %s: the context %s holds no files at %s, so there is nothing for a build to run on",
			nameOf(e), pluginwire.Printable(e.Source.Context), pluginwire.Printable(e.Source.Repo))
	}
	return contextDigest(files), nil
}

// contextDigest is the identity of a context tree: a sha256 over the tree's
// paths and the digest of each file's bytes, in path order (D1401). It is a
// function of the tree alone — no clock, no machine, no git version, no order
// the read happened to answer in — so a context that did not move digests to
// the same value wherever the copy runs, and the read-compare-write beside the
// Dockerfile leaves the staged object alone.
//
// The paths are sorted here rather than trusted to the read: a tree that came
// back in another order would digest to another value, and the nightly check
// would rebuild an entry nothing had changed.
func contextDigest(files []gitprov.TreeFile) string {
	ordered := slices.Clone(files)
	slices.SortFunc(ordered, func(a, b gitprov.TreeFile) int { return strings.Compare(a.Path, b.Path) })
	h := sha256.New()
	for _, f := range ordered {
		sum := sha256.Sum256(f.Data)
		fmt.Fprintf(h, "%s\x00%x\n", f.Path, sum)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// validSource is a dockerfile source's repository, path and ref, checked before
// the provider is opened rather than only where the catalog is validated: this
// is where all three reach an API path and a build, and a value that got past a
// validation is still not one to hand a provider (a path outside the
// repository, an owner/name that is not one, a ref the API would read as
// something else). The ref is held to config.ValidBranchName, the rule the
// catalog's own validation applies, so this guard tightens or loosens with that
// one instead of being a second, weaker rule that reads like a safety net.
func validSource(e config.Entry) error {
	s := e.Source
	if !validRepo(s.Repo) {
		return fmt.Errorf("the catalog entry %s: the source's repository is not the owner/name of a repository of this project", nameOf(e))
	}
	if !gitprov.ValidRepoPath(s.Path) {
		return fmt.Errorf("the catalog entry %s: the source's path must be a relative path inside %s, with no .. segment", nameOf(e), pluginwire.Printable(s.Repo))
	}
	if s.Branch != "" && !config.ValidBranchName(s.Branch) {
		return fmt.Errorf("the catalog entry %s: the source's branch must be a git branch name", nameOf(e))
	}
	return nil
}

// openEntryProvider is the provider an entry's repository is read through, and
// the one sentence an opener that cannot answer gets. It is one function because
// Resolve and ResolveRef open the same repository through the same seam, and a
// person has to read the same words whichever of the two reached it.
func openEntryProvider(ctx context.Context, open gitprov.Opener, kind string, e config.Entry) (gitprov.Provider, error) {
	if open == nil {
		return nil, fmt.Errorf("the catalog entry %s: no git provider was given to read %s with", nameOf(e), pluginwire.Printable(e.Source.Repo))
	}
	p, _, err := open(ctx, kind, e.Source.Repo)
	if err != nil {
		return nil, fmt.Errorf("the catalog entry %s: opening the provider of %s: %w", nameOf(e), pluginwire.Printable(e.Source.Repo), err)
	}
	return p, nil
}

// fetchDockerfileAt reads a dockerfile source's file out of its repository, at
// the commit its branch resolves to, and answers with that commit as well: it
// is what the read happened at, so it is what a caller records and what the
// context beside the file is read at.
//
// The resolved commit is held to gitops.ValidCommitSHA for the same reason the
// source is validated before the provider is opened: it reaches a build's `git
// fetch`, the revision label and the record, and each of those reads a ref that
// is not a commit as something else.
func fetchDockerfileAt(ctx context.Context, open gitprov.Opener, kind string, e config.Entry) ([]byte, string, gitprov.Provider, error) {
	s := e.Source
	if err := validSource(e); err != nil {
		return nil, "", nil, err
	}
	p, err := openEntryProvider(ctx, open, kind, e)
	if err != nil {
		return nil, "", nil, err
	}
	r, ok := p.(gitprov.ContentsReader)
	if !ok {
		return nil, "", nil, UnreadableRefusal(e, kind)
	}
	commit, err := resolveRef(ctx, p, e)
	if err != nil {
		return nil, "", nil, err
	}
	data, err := r.Contents(ctx, s.Path, commit)
	if err != nil {
		// The path is printed through pluginwire.Printable like every other
		// value that reaches a message here: gitprov.ValidRepoPath lets a
		// formatting (bidi) character through, so the path a person reads
		// back is escaped rather than taken at its word.
		return nil, "", nil, fmt.Errorf("the catalog entry %s: reading %s from %s: %w", nameOf(e), pluginwire.Printable(s.Path), pluginwire.Printable(s.Repo), err)
	}
	data, err = definition(e, data)
	if err != nil {
		return nil, "", nil, err
	}
	return data, commit, p, nil
}

// resolveRef is the commit a dockerfile source's branch names, read once
// before the Dockerfile is (D1394). A branch is not a commit, and a build, a
// record and a label all carry the value as one, so what comes back is checked
// to be a full commit here rather than where it is used.
//
// A provider that cannot answer is refused with a sentence of its own: the
// kinds that read a file are the kinds that resolve a ref, and a provider that
// answers the first and not the second would otherwise fail later, as a
// definition read at an empty ref — the branch's own bytes, from a copy that
// believes it pinned a commit.
func resolveRef(ctx context.Context, p gitprov.Provider, e config.Entry) (string, error) {
	r, ok := p.(gitprov.CommitReader)
	if !ok {
		return "", fmt.Errorf("the catalog entry %s: the provider of %s cannot resolve %s to a commit, so its Dockerfile cannot be pinned to the commit it is read at",
			nameOf(e), pluginwire.Printable(e.Source.Repo), pluginwire.Printable(cmp.Or(e.Source.Branch, "its default branch")))
	}
	commit, err := r.Commit(ctx, e.Source.Branch)
	if err != nil {
		return "", fmt.Errorf("the catalog entry %s: resolving %s in %s: %w", nameOf(e), pluginwire.Printable(cmp.Or(e.Source.Branch, "the default branch")), pluginwire.Printable(e.Source.Repo), err)
	}
	if !gitops.ValidCommitSHA(commit) {
		return "", fmt.Errorf("the catalog entry %s: %s resolved to %s, which is not a full commit", nameOf(e), pluginwire.Printable(cmp.Or(e.Source.Branch, "the default branch")), pluginwire.Printable(commit))
	}
	return commit, nil
}

// ResolveRef is a dockerfile source's ref read on its own: the commit its
// branch names, or the default branch's when it names none (resolveRef, D1394).
// It is the read Resolve makes first — through the same opener and with the
// same words, so the two cannot report one fact two ways — exported for the
// callers that have to tell a ref the repository no longer has from a definition
// this release refuses. Nothing else about the entry is read and nothing is
// judged: a definition Resolve would refuse answers here as a commit.
//
// A source that is not a Dockerfile names no branch to resolve, so it is
// refused by name rather than answered with a ref of some other source's.
func ResolveRef(ctx context.Context, open gitprov.Opener, kind string, e config.Entry) (string, error) {
	if e.Source.Kind != config.SourceDockerfile {
		return "", fmt.Errorf("the catalog entry %s has no ref to resolve: only a Dockerfile source names a branch, and this one is %s",
			nameOf(e), pluginwire.Printable(string(e.Source.Kind)))
	}
	if err := validSource(e); err != nil {
		return "", err
	}
	p, err := openEntryProvider(ctx, open, kind, e)
	if err != nil {
		return "", err
	}
	return resolveRef(ctx, p, e)
}

// definition is what both of a source's shapes hand back: bytes bounded to
// what a build may read, which carry no credential in their own text. It is
// one function for the two sources because the objection to a
// definition that names a credential is not to how the file was found — an
// inline entry and a fetched one reach the same bucket key and the same build.
func definition(e config.Entry, data []byte) ([]byte, error) {
	data, err := bounded(e, data)
	if err != nil {
		return nil, Refused(err)
	}
	if err := refuseCredentialIn(e, data); err != nil {
		return nil, Refused(err)
	}
	return data, nil
}

// Refused marks err as this package's refusal of a definition's own text: a
// secret a RUN asks for, a credential-shaped ARG or ENV, a URL with a
// credential in its userinfo, a definition over the ceiling a build may read.
//
// The mark is what tells a read that repeats from one that may not: these
// bytes answer the same way every time, where a read that failed — a provider
// this run could not open, a network error, a context the caller cancelled —
// may answer differently on the next run. It is a mark and not a second
// sentence (Error and Unwrap hand the caller exactly the refusal the guard
// wrote), because what a person reads has to stay the refusal that names the
// line and the fix.
//
// What reads it is a caller that has to decide whether to hand its reader a
// command it has already watched refuse: internal/cli's catalog step, where
// the owner's 0.26.0 update offered `fugaro image build go` for an entry whose
// pinned branch mounted a secret, a command that fails the same way and says
// nothing about what to change.
func Refused(err error) error {
	if err == nil {
		return nil
	}
	return &refusedError{err: err}
}

// refusedError is Refused's mark, carrying the refusal it was given.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }
func (e *refusedError) Unwrap() error { return e.err }

// IsRefused reports whether err is a refusal this package made of a
// definition's own text, at any depth.
func IsRefused(err error) bool {
	var r *refusedError
	return errors.As(err, &r)
}

// refuseCredentialIn refuses a definition whose own text carries a credential:
// an ARG or an ENV whose name is credential-shaped, a URL with userinfo in it
// (the https://user:token@host shape), or a secret of its own — a RUN that
// mounts one (RUN --mount=type=secret) or a builder flag that names one
// (--secret). The first two put the value into the definition itself — which is
// copied into the project's bucket and read by a build — and a build argument or
// an environment variable reaches an image layer, which is what D1150 and the
// runtime contract keep a secret out of. The third asks a build for a secret no
// catalog entry may have (D2311): the checkout the entry's build needs is
// supplied by a step Fugaro generates entirely, which alone holds that
// credential and which no entry RUN can reach (B8), so an entry that mounts one
// is refused rather than served — and the refusal names the line it is written
// on, because that is where its author has to take it out.
//
// It reads the text and not the built image: a credential a repository's own
// build step passes in behind a secret mount is not this guard's to see, and a
// definition written by hand or generated by the images skill is what it is
// for. It is a heuristic on purpose, and an honest one: the two shapes it
// knows are the ones a definition gets wrong (ARG NPM_TOKEN=<token> and a
// clone URL with the token in its userinfo), its marker list is a denylist a
// name can be written around, and an ARG that says nothing (ARG NPM_TOKEN with
// the value from --build-arg) is refused on the name alone because the value
// reaches the layer either way. The one thing a name alone cannot decide is
// whether it names a credential or a pointer to one, so a variable the line
// gives a path is let through — see pathValue, which is what keeps the
// platform's own GOOGLE_APPLICATION_CREDENTIALS definition buildable.
//
// The heuristic's limits are named rather than left to be found. The guard
// reads instructions whose name is ARG, ENV or ONBUILD of either, and not a
// RUN that exports a variable itself: a credential written into an image by a
// build step is a scan's to catch (images/scan.sh is one), and a scan of the
// built image is the layer this one does not pretend to be. A heredoc body
// (RUN <<EOF ...) is read as instructions, because the guard does not track
// where a body ends: a body line that spells an ARG or an ENV whose name is
// credential-shaped is refused, which errs toward refusing and says so in the
// message. A URL with userinfo is refused wherever it is written, a comment
// included, because the whole definition is what the bucket holds: the guard
// cannot tell a real token from one written as an example, and the way out for
// prose that needs the shape is to write it without the userinfo. All of it
// holds for a definition whose author is not looking for the guard — an author
// who is can name the ARG anything, which no reading of the text can prevent.
//
// The refusal never repeats what it found. A URL with userinfo holds the
// credential itself, and a refusal that echoed it would leak it into the log
// the rule keeps it out of; the ARG or ENV name is printed instead, through
// pluginwire.Printable like every other value this package prints.
func refuseCredentialIn(e config.Entry, data []byte) error {
	lines, esc := dockerfileLines(data)
	for _, line := range lines {
		if asksForASecret(line.text) {
			err := SecretRefusal(e.Name, line.line)
			if e.Source.Kind == config.SourceDockerfile {
				// The file is read at the entry's own branch, which can be an
				// old one that still carries what main no longer does.
				return fmt.Errorf("%w (read from %s at %s)", err, pluginwire.Printable(e.Source.Repo), pluginwire.Printable(cmp.Or(e.Source.Branch, "its default branch")))
			}
			return err
		}
		if err := refuseCredentialNames(e, line.text, esc); err != nil {
			return err
		}
	}
	// The URL is read twice, because each reading catches text the other does
	// not. The logical lines catch a URL a build reads but whose credential is
	// split across a continuation: joining the lines is what makes it one URL
	// again. The raw bytes catch a URL in a comment inside a continuation, which
	// dockerfileLines drops with the continuation it belongs to — the definition
	// is copied into the project's bucket whole, comments and all, so that token
	// is in the project whether or not a build reads the line it is written on.
	// (A comment on a line of its own is a logical line and is read by both.)
	if urlUserinfoRE.MatchString(joinTexts(lines)) || urlUserinfoRE.Match(data) {
		return fmt.Errorf("the catalog entry %s: its Dockerfile carries a URL with a credential in its userinfo, the part between // and @; a clone URL with a token in it reaches the image, so write the URL without a credential — the clone step supplies the checkout",
			nameOf(e))
	}
	return nil
}

// AskSecret is the reading of one definition's text that `fugaro doctor` and
// `fugaro update` make of an entry already published in the project's bucket:
// the line a definition asks for a secret of its own on, and whether it has one
// at all (SecretRefusal).
//
// It is the same reading the refusal makes of an entry a person publishes now,
// exported for the entries nobody can publish any more: an object written by a
// release behind this one is in the bucket until somebody changes the entry's
// Dockerfile and builds it again, and a build of it would submit exactly the
// shape D2311 refuses. The readers of that object are what tell its owner, so
// they read it rather than trust the copy that was accepted once.
func AskSecret(data []byte) (int, bool) {
	lines, _ := dockerfileLines(data)
	for _, l := range lines {
		if asksForASecret(l.text) {
			return l.line, true
		}
	}
	return 0, false
}

// SecretRefusal is the sentence an entry that asks for a secret of its own gets,
// naming the line it is written on. It is one function so the refusal a publish
// gets and the report `fugaro doctor` and `fugaro update` print for an entry
// already in the bucket cannot word the same fact two ways.
//
// The line is a number and never the line's text: the text is what carries the
// secret, and a refusal that echoed it would put into the log exactly what this
// guard keeps out of the definition (the rule the URL refusal follows too). The
// entry's name goes through pluginwire.Printable like every other value this
// package prints.
func SecretRefusal(entry string, line int) error {
	return fmt.Errorf("the catalog entry %s: line %d of its Dockerfile asks for a secret; a catalog entry carries no secret of its own — the clone step supplies the checkout — so remove it",
		pluginwire.Printable(entry), line)
}

// asksForASecret reports whether one logical line asks a build for a secret: a
// RUN whose builder flags mount one (--mount=type=secret) or name one
// (--secret), and the same on an ONBUILD RUN, which a child image runs.
//
// Only a RUN is read, because a builder flag is only legal on one and a flag on
// any other instruction is a definition the parser refuses whole. The id the
// flag names is not read: every secret a build is offered comes from the one
// place that holds credentials, and an entry asking for any of them is asking
// for something no entry may have (D2311).
func asksForASecret(line string) bool {
	inst, flags, rest := splitFlags(line)
	if inst == "ONBUILD" {
		inst, flags, _ = splitFlags(rest)
	}
	if inst != "RUN" {
		return false
	}
	for _, flag := range flags {
		name, value, _ := strings.Cut(unquoteFlag(flag), "=")
		if name == "--secret" {
			return true
		}
		if name != "--mount" {
			continue
		}
		for _, field := range strings.Split(value, ",") {
			// Folded: a build that folds the option's own value hands
			// `type=SECRET` the mount this refuses, and the fold costs nothing
			// where it does not — a mount of another type is one this guard has
			// no opinion on whatever its case, and a spelling no build accepts
			// being refused with the mount's own message is the direction a
			// refusal may be wrong in.
			if strings.EqualFold(strings.TrimSpace(field), "type=secret") {
				return true
			}
		}
	}
	return false
}

// unquoteFlag strips the quotes a builder flag may be written with, so that a
// flag's name and value are read the way the parser reads them
// (extractBuilderFlags): --mount="type=secret" asks a build for the same mount
// as the unquoted spelling, and a guard that tested the raw word would miss it.
func unquoteFlag(flag string) string {
	return strings.NewReplacer(`"`, "", `'`, "").Replace(flag)
}

// joinTexts is a definition's logical lines as one text, which is the shape the
// URL reading below wants: a URL whose credential is split across a
// continuation is one URL again once the lines are joined.
func joinTexts(lines []dockerLine) string {
	texts := make([]string, 0, len(lines))
	for _, l := range lines {
		texts = append(texts, l.text)
	}
	return strings.Join(texts, "\n")
}

// refuseCredentialNames checks one logical line's ARG and ENV names, and the
// ARG and ENV an ONBUILD line defers to a child image: both are instructions
// whose variable reaches a layer, so both are read. esc is the definition's
// own escape character (dockerfileLines), which decides how the line is cut
// into words.
//
// A name is refused on its own only when the line gives it no path: see
// pathValue for the one shape that is let through, a variable that points at a
// file rather than carrying one.
func refuseCredentialNames(e config.Entry, line string, esc byte) error {
	inst, rest := splitInstruction(line)
	if inst == "ONBUILD" {
		inst, rest = splitInstruction(rest)
	}
	if inst != "ARG" && inst != "ENV" {
		return nil
	}
	for _, v := range instructionVars(inst, rest, esc) {
		if credentialShaped(v.name) && !pathValue(v.value) {
			return fmt.Errorf("the catalog entry %s: its Dockerfile sets %s %s, a name a credential is carried in; a build argument or an environment variable with a secret in it reaches the image, so name no credential here — the clone step supplies the checkout",
				nameOf(e), inst, pluginwire.Printable(v.name))
		}
	}
	return nil
}

// instructionVar is one variable an ARG or ENV line sets, with the value the
// line gives it: empty where the line gives none (ARG FOO, or ENV FOO with
// nothing after it), which is not the same as a variable set to nothing, but is
// the same to the one reader here.
type instructionVar struct{ name, value string }

// pathValue reports whether a value a definition gives a variable is a path
// rather than a credential. A value that begins with `/`, `./`, `../` or `~/`
// names a location, and a location is not a secret: the credential, where there
// is one, is the file behind it — which is the shape the generated clone step
// the refusal names hands the checkout in — while a token written into a
// Dockerfile does not begin with a path separator (NPM's npm_..., GitHub's
// ghp_..., AWS's AKIA... and base64 with one lead byte of 64 chance at the
// most).
//
// The test is on the value rather than on the name because the name cannot
// carry the difference: GOOGLE_APPLICATION_CREDENTIALS, AWS_SHARED_CREDENTIALS_FILE,
// API_KEY_PATH and SSH_PRIVATE_KEY_PATH are pointers — the platform's own
// variables name files, and the path literals an author writes for them are
// values that carry no credential — and
// refusing them would refuse a definition that carries no credential at all,
// with a remedy (rename the variable) that is not open to a reserved name.
// docs/gcp-live-checklist.md's Check 291 builds such a Dockerfile.
//
// The exemption is a path literal, and not a path written through a variable:
// ENV X=$HOME/.aws/credentials is refused with the rest, because a reference is
// where a value comes from rather than a value, and there is nothing here to
// read. That errs toward refusing, which is the direction this guard errs in.
func pathValue(value string) bool {
	value = strings.TrimSpace(value)
	for _, prefix := range []string{"/", "./", "../", "~/"} {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

// dockerfileLines returns a definition's logical lines: an instruction whose
// physical line ends in a backslash continues on the next one, and what the
// parser makes one instruction of is what the guard above must read as one too.
//
// The reading follows the parser rather than a tidier rule of its own, because
// both ways of being wrong cost something: read the definition more loosely
// than a build does and a name a build sets goes unchecked, more strictly and a
// definition that carries no credential is refused. So everything that decides
// a joined name is the parser's own — the escape character, which the leading
// comments may set with `# escape=`, and which no directive after the parser's
// own first non-directive line changes; the leading whitespace of a fresh line,
// dropped; the leading whitespace of a continuation line, kept, which is what
// separates the words of a joined line (ARG NPM_\ over an indented TOKEN is the
// two build arguments NPM_ and TOKEN, and not the one harmless NPM_); a comment
// or a blank line inside a continuation, dropped with it (ARG NPM_\ over a
// comment over TOKEN is the one arg NPMTOKEN); and a comment's own trailing
// backslash, which continues nothing, because the parser skips a comment whole.
// The parser's own idea of whitespace is the one used here, unicode and not
// "space and tab": a name after a vertical tab is a name to a build. All of it
// was checked against BuildKit's own parser.
//
// It returns the lines and the escape character it read the definition with,
// which a caller needs as well: the same character decides how a line is cut
// into the words an instruction is parsed from (dockerfileWords).
//
// Each line carries the physical line it starts on, 1-based, which is what a
// refusal names: an entry refused over something written on a line is told
// which line, and the number is what the refusal prints rather than the line's
// text, which may be what carries the secret.
func dockerfileLines(data []byte) ([]dockerLine, byte) {
	// A byte-order mark is stripped from the first line and nowhere else, as
	// the parser strips it: left in place it becomes part of the first
	// instruction's name, and an ARG under one is an ARG no longer.
	text := strings.TrimPrefix(string(data), "\ufeff")
	esc := dockerfileEscape(text)
	var lines []dockerLine
	var cont strings.Builder
	joining := false
	start := 0
	for i, physical := range strings.Split(text, "\n") {
		num := i + 1
		// Every trailing carriage return goes, as the parser trims them all
		// (trimNewline is bytes.TrimRight(src, "\r\n")): one left behind is a
		// character of the line, and a line that ends `\r\r` then hides its own
		// continuation from trimContinuation and reads as a name no marker
		// matches.
		line := strings.TrimRight(physical, "\r")
		comment := strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "#")
		if comment || joining {
			if joining && strings.TrimSpace(line) == "" {
				continue
			}
			if comment {
				// A comment is dropped whole and continues nothing, so a
				// backslash at the end of one is text and not a join.
				if !joining {
					lines = append(lines, dockerLine{text: strings.TrimLeftFunc(line, unicode.IsSpace), line: num})
				}
				continue
			}
		}
		if !joining {
			line = strings.TrimLeftFunc(line, unicode.IsSpace)
			start = num
		}
		body, more := trimContinuation(line, esc)
		cont.WriteString(body)
		if more {
			joining = true
			continue
		}
		lines = append(lines, dockerLine{text: cont.String(), line: start})
		cont.Reset()
		joining = false
	}
	if cont.Len() > 0 {
		lines = append(lines, dockerLine{text: cont.String(), line: start})
	}
	return lines, esc
}

// dockerLine is one logical line of a definition with the physical line it
// starts on. The text is what the guard reads; the number is what a refusal
// names, because the text is what may carry the secret.
type dockerLine struct {
	text string
	line int
}

// trimContinuation removes a line's continuation escape character and the
// blanks after it, reporting whether the line carries one. Two rules are the
// parser's: an escape character at the end of a line continues it even when it
// is the line's only character, and one that another escape character precedes
// is an escaped character rather than a continuation.
func trimContinuation(line string, esc byte) (string, bool) {
	line = strings.TrimRight(line, " \t")
	if n := len(line); n > 0 && line[n-1] == esc && (n == 1 || line[n-2] != esc) {
		return line[:n-1], true
	}
	return line, false
}

// directiveRE is the parser's own idea of a parser directive
// (DirectiveParser.ParseLine): a comment whose whole body is key=value. A
// comment that is not one — a plain note, or anything else without the '='
// shape — is not a directive, and the parser stops looking for directives at
// the first line that is not one. The '#' is cut before the match
// (bytes.CutPrefix) and what follows is left-trimmed of unicode whitespace,
// which is what the caller does.
var directiveRE = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)\s*=\s*(.+?)\s*$`)

// dockerfileEscape returns the character a definition continues a line with:
// the parser's own backslash, unless a parser directive before the first
// instruction sets `# escape=` to the backtick. Reading a definition with the
// wrong one joins lines a build keeps apart and splits lines it joins, and the
// name a build sets is the one this guard has to read.
//
// The scan stops where the parser's own directive parser stops
// (DirectiveParser.ParseLine): the first line that is not a key=value comment
// naming a directive the parser knows ends the block. A blank line, a plain
// comment and a comment naming anything else (# foo=bar) all end it, so an
// `# escape=` written after one of them is a comment to a build and is not
// followed here either. Only `syntax` and `check` carry the scan on. What may
// sit in front of the '#' is the parser's own reading too: the first physical line of
// a logical line is stripped of its leading whitespace before the directive is
// matched, and every line here is a first line (a comment never continues one).
func dockerfileEscape(data string) byte {
	for _, physical := range strings.Split(data, "\n") {
		line := strings.TrimLeftFunc(strings.TrimRight(physical, "\r\n"), unicode.IsSpace)
		if !strings.HasPrefix(line, "#") {
			break
		}
		m := directiveRE.FindStringSubmatch(strings.TrimLeftFunc(line[1:], unicode.IsSpace))
		if m == nil {
			break
		}
		switch strings.ToLower(m[1]) {
		case "escape":
			// The parser admits the backtick and the backslash and refuses a
			// definition that names anything else, so that one never builds
			// and this reading of it does not matter.
			if m[2] == "`" {
				return '`'
			}
			return '\\'
		case "syntax", "check":
			// Directives the parser knows and this guard has no use for: they
			// do not end the block, so the scan carries on. `check` is one of
			// them from the dockerfile:1.8 frontend on — the pinned
			// dockerfile:1.10 build has it, and internal/config's
			// knownDirectives carries the same three names — so a definition
			// may write `# check=skip=all` in front of its `# escape=` and a
			// build still honours the escape.
		default:
			// A key the parser does not know ends the block with the rest.
			return '\\'
		}
	}
	return '\\'
}

// dockerSpace is the whitespace the parser separates an instruction from its
// arguments with, which is not every byte a Go reader would call a space: a
// vertical tab or a form feed separates them to a build, and an instruction
// read with either in it is an instruction the guard does not see.
const dockerSpace = " \t\v\f\r"

// splitInstruction cuts one logical line into its instruction and the
// arguments it is parsed from: the instruction upper-cased, because Dockerfile
// instructions are case-insensitive, and the arguments with the builder flags
// the parser takes off the front of them removed, because a flag is not an
// argument of ARG or ENV. A blank line, a comment and the parser directive
// return no instruction.
func splitInstruction(line string) (string, string) {
	inst, args := splitRawInstruction(line)
	if inst == "" {
		return "", ""
	}
	_, rest := builderFlags(args)
	return inst, rest
}

// splitFlags cuts one logical line into its instruction, the builder flags the
// parser would take off the front of its arguments, and the arguments that are
// left. It is splitInstruction's sibling, and the secret reading (askForASecret)
// is what needs the flags themselves: a mount is asked for by a flag, which
// splitInstruction drops by design.
func splitFlags(line string) (inst string, flags []string, rest string) {
	inst, args := splitRawInstruction(line)
	flags, rest = builderFlags(args)
	return inst, flags, rest
}

// splitRawInstruction cuts one logical line into its instruction, upper-cased
// because Dockerfile instructions are case-insensitive, and its arguments with
// the builder flags still on them. A blank line, a comment and the parser
// directive return no instruction.
func splitRawInstruction(line string) (string, string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", ""
	}
	i := strings.IndexAny(line, dockerSpace)
	if i < 0 {
		return strings.ToUpper(line), ""
	}
	return strings.ToUpper(line[:i]), strings.TrimLeft(line[i:], dockerSpace)
}

// builderFlags cuts the builder flags off the front of a line's arguments, the
// way the parser does before an instruction is parsed (splitCommand's
// extractBuilderFlags): a leading run of words that begin with `--` is flags,
// and a bare `--` ends the run and is a flag itself. Without this, a bare `--`
// reads as the first name and the name a build sets — `ENV -- NPM_TOKEN=1` is
// the environment variable NPM_TOKEN — goes unchecked; the flags may be quoted,
// so a word is cut the same way the parser cuts it.
//
// The remainder is the arguments with the whitespace around them trimmed, which
// is splitCommand's own last step (strings.TrimSpace(args)). The trim is not
// decoration: without it the arguments after a bare `--` begin with the space
// the `--` left behind, and a leading space is a name to the legacy form of an
// ENV (ENV -- NPM_TOKEN value sets NPM_TOKEN to a build) while the empty name it
// reads here is credential-shaped in no way at all.
//
// A flag word is returned as it was written, quotes and all: the one reader that
// takes them apart is unquoteFlag's, at the point where a flag's name and value
// are read.
func builderFlags(rest string) ([]string, string) {
	const (
		inSpaces = iota // looking for start of a word
		inWord
		inQuote
	)
	var flags []string
	phase, wordStart := inSpaces, 0
	var quote byte
	for pos := 0; pos <= len(rest); pos++ {
		if phase == inSpaces {
			if pos == len(rest) {
				return flags, ""
			}
			if unicode.IsSpace(rune(rest[pos])) {
				continue
			}
			// Only a word that starts with `--` is a flag; the run of them ends
			// at the first word that does not, which is where the arguments are.
			if rest[pos] != '-' || pos+1 == len(rest) || rest[pos+1] != '-' {
				return flags, strings.TrimSpace(rest[pos:])
			}
			phase, wordStart = inWord, pos
			continue
		}
		if pos == len(rest) {
			// The last word ran to the end of the line: a flag, or nothing.
			return append(flags, rest[wordStart:pos]), ""
		}
		switch phase {
		case inWord:
			if unicode.IsSpace(rune(rest[pos])) {
				if rest[wordStart:pos] == "--" {
					// A bare `--` is a flag itself, and the run of flags ends
					// with it (extractBuilderFlags).
					return append(flags, rest[wordStart:pos]), strings.TrimSpace(rest[pos:])
				}
				flags = append(flags, rest[wordStart:pos])
				phase = inSpaces
				continue
			}
			if rest[pos] == '\'' || rest[pos] == '"' {
				quote = rest[pos]
				phase = inQuote
				continue
			}
			if rest[pos] == '\\' && pos+1 < len(rest) {
				pos++ // the parser's own escape in a flag, always the backslash
			}
		case inQuote:
			if rest[pos] == quote {
				phase = inWord
				continue
			}
			if rest[pos] == '\\' && pos+1 < len(rest) {
				pos++
			}
		}
	}
	return flags, ""
}

// instructionVars returns the variables one ARG or ENV line sets, each with the
// value the line gives it, from the line's arguments (splitInstruction) and the
// definition's escape character.
func instructionVars(inst, rest string, esc byte) []instructionVar {
	if inst == "ARG" {
		// Every word of an ARG line is its own build argument (ARG FOO BAR
		// declares both, and each takes the value of a --build-arg of its own
		// name), so every word is a name this guard has to read and not only
		// the first: a credential-shaped name written second is declared by a
		// build all the same. A word is a name, or a name=default, so the name
		// ends at its '='. The words are the parser's own (parseWords) and not
		// a plain split on whitespace: a quoted default holds blanks, and
		// cutting one into words would read a value as a name and refuse a
		// definition that sets none.
		var vars []instructionVar
		for _, word := range dockerfileWords(rest, esc) {
			name, value, _ := strings.Cut(word, "=")
			if name != "" {
				vars = append(vars, instructionVar{name: name, value: value})
			}
		}
		return vars
	}
	return envVars(rest, esc)
}

// dockerfileWords cuts a line's arguments into the words the parser cuts them
// into (parseWords): whitespace separates words — the parser's own whitespace,
// unicode and not "space and tab" — while a quoted stretch is one word, quotes
// and all (the name check trims them), and the definition's escape character
// keeps the character after it in the word rather than ending it. Nothing here
// reads a value: what the words are for is the name at the front of each.
//
// The line is cut by runes and not by bytes, as the parser cuts it
// (utf8.DecodeRuneInString): the parser's whitespace includes multi-byte runes
// (U+00A0, U+2000, U+3000), and a reader that tests one byte at a time sees
// their bytes as ordinary characters, so it keeps as one word what a build
// splits in two — and a credential-shaped name written after such a rune is a
// name the build sets and the guard never looks at.
func dockerfileWords(rest string, esc byte) []string {
	const (
		inSpaces = iota // looking for start of a word
		inWord
		inQuote
	)
	var words []string
	phase := inSpaces
	word := ""
	var quote, ch rune
	chWidth := 0
	blankOK := false
	for pos := 0; pos <= len(rest); pos += chWidth {
		if pos != len(rest) {
			ch, chWidth = utf8.DecodeRuneInString(rest[pos:])
		}
		if phase == inSpaces {
			if pos == len(rest) {
				break
			}
			if unicode.IsSpace(ch) {
				continue
			}
			phase = inWord
		}
		if (phase == inWord || phase == inQuote) && pos == len(rest) {
			if blankOK || len(word) > 0 {
				words = append(words, word)
			}
			break
		}
		if phase == inWord {
			if unicode.IsSpace(ch) {
				phase = inSpaces
				if blankOK || len(word) > 0 {
					words = append(words, word)
				}
				word, blankOK = "", false
				continue
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				blankOK = true
				phase = inQuote
			}
			if ch == rune(esc) {
				if pos+chWidth == len(rest) {
					continue // an escape character at the end of the line
				}
				word += string(ch)
				pos += chWidth
				ch, chWidth = utf8.DecodeRuneInString(rest[pos:])
			}
			word += string(ch)
			continue
		}
		// inQuote: the same reading, with only the quote that opened it ending
		// the stretch — the escape character cannot escape a single quote, as
		// the parser has it.
		if ch == quote {
			phase = inWord
		}
		if ch == rune(esc) && quote != '\'' {
			if pos+chWidth == len(rest) {
				phase = inWord
				continue
			}
			pos += chWidth
			word += string(ch)
			ch, chWidth = utf8.DecodeRuneInString(rest[pos:])
		}
		word += string(ch)
	}
	return words
}

// envVars returns the variables an ENV line sets, each with its value: the
// modern form is one or more key=value pairs on the one line, the legacy one a
// single name with the value after it. Both forms are still written, and a
// Dockerfile mixes them.
//
// Which form the line is, and where one pair ends and the next begins, is the
// parser's own reading (parseNameVal): the words are the parser's words
// (dockerfileWords), the form is decided by whether the first of them holds an
// '=', and in the key=value form each word is one pair, its name ending at its
// first '='. Cutting the pairs by hand instead — reading a quoted value up to
// the next quote byte, and ignoring the escape character — reads the line a
// build does not: in ENV A="\" B=" NPM_TOKEN=1 the escaped quote is a character
// of the first value to a build, which then goes on to set NPM_TOKEN.
func envVars(rest string, esc byte) []instructionVar {
	words := dockerfileWords(rest, esc)
	if len(words) == 0 {
		return nil
	}
	if !strings.Contains(words[0], "=") {
		// Legacy: ENV name value..., where the name is what stands before the
		// first whitespace of the line as it was written (the parser splits the
		// raw text here, not the words), and the value is the rest of the line
		// (parseNameVal joins the words after the name).
		sp := strings.IndexAny(rest, dockerSpace)
		if sp < 0 {
			return []instructionVar{{name: rest}}
		}
		value := ""
		if len(words) > 1 {
			value = strings.Join(words[1:], " ")
		}
		return []instructionVar{{name: rest[:sp], value: value}}
	}
	var vars []instructionVar
	for _, word := range words {
		// A word with no '=' is a syntax error to a build, so nothing after it
		// is a pair either.
		name, value, ok := strings.Cut(word, "=")
		if !ok {
			break
		}
		if name != "" {
			vars = append(vars, instructionVar{name: name, value: value})
		}
	}
	return vars
}

// credentialMarkers are the substrings that make a variable name
// credential-shaped. They are matched against the name with its punctuation
// and case folded out (credentialSeparators), so one marker covers API_KEY,
// api-key and APIKEY alike.
//
// The list is a denylist, and deliberately a short one: a word here refuses a
// definition, so a word that also names something harmless (auth, key, pass,
// user) would refuse definitions that carry no credential. What the name alone
// cannot settle is a pointer: GOOGLE_APPLICATION_CREDENTIALS and
// AWS_SHARED_CREDENTIALS_FILE hold credential and are set on every GCP and AWS
// image, and API_KEY_PATH and SSH_PRIVATE_KEY_PATH hold apikey and privatekey
// and name a file. Those are held back by the value and not by the list
// (pathValue), so no marker is dropped for them. The words that are
// here name a credential and nothing else, and the ones that are not are
// covered by the shape they are written in — AWS_SECRET_ACCESS_KEY and
// AWS_ACCESS_KEY_ID are here through secret and accesskey, GITHUB_TOKEN and
// NPM_TOKEN through token, and a GPG_KEY is a public key as often as a private
// one. Two entries cost something and are kept anyway: pwd is how a password is
// written short (DB_PWD), and it refuses the shell's own PWD and OLDPWD, which
// a definition has no reason to set and Docker maintains itself; token refuses
// TOKENIZERS_PARALLELISM, a tokenizer's parallelism setting that carries no
// credential. The refusal does not tell the two apart — it names the secret
// mount, which is not advice about a parallelism setting — so the way out for a
// definition that has to set one is to rename it, and an entry that cannot be
// renamed is an issue rather than something a guard can be taught.
var credentialMarkers = []string{
	"token", "secret", "passwd", "password", "passphrase", "pwd",
	"credential", "credentials", "creds",
	"apikey", "accesskey", "privatekey", "secretkey", "signingkey", "sshkey", "authkey",
}

// credentialSeparators is the punctuation a variable name is written with,
// removed so the markers above match a name however it is spelled.
var credentialSeparators = strings.NewReplacer("_", "", "-", "", ".", "", " ", "")

// credentialShaped reports whether name is a name a credential is carried in.
func credentialShaped(name string) bool {
	n := credentialSeparators.Replace(strings.ToLower(strings.Trim(name, `"'`)))
	for _, marker := range credentialMarkers {
		if strings.Contains(n, marker) {
			return true
		}
	}
	return false
}

// urlUserinfoRE matches a URL that carries userinfo: a scheme, then something
// before the first '/' that ends in an '@'. The credential can be the password
// (https://user:token@host) or the user name itself, which is how a GitHub
// token is passed (https://TOKEN@host), so any userinfo is refused and the two
// are not told apart. The cost of not telling them apart is that a URL naming
// only the user is refused with them (ssh://git@host, postgres://user@db),
// which is deliberate: the userinfo is where a token is written when it is
// written as the user name, and the two shapes cannot be told apart by reading
// them — a refusal an operator meets once is cheaper than a token in a layer.
//
// The whole definition is read and not only its instructions: a comment is
// copied into the bucket with the rest of the text, so a URL written into one
// is refused like any other.
//
// The userinfo may carry no '/' and no whitespace, so the match cannot run out
// of the URL's own authority section, and an '@' after the first '/' (an email
// in a comment, a path) is not userinfo. The scp-like clone form
// (git@host:owner/repo) carries no scheme and is not a URL: it names the git
// user and can hold no password, so it is left alone.
var urlUserinfoRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^/?#\s@]+@`)

// Readable reports whether the adapter for a provider kind reads a file out
// of its repository (gitprov.ContentsReader): the GitHub and the Bitbucket
// adapters do, and that is what this list is — a kind whose adapter does not
// is refused wherever a dockerfile source is resolved or accepted.
//
// It is the offline half of the read, for a caller that has no provider open
// and no credential to open one with, and must still refuse a dockerfile
// source before anything is built (fugaro image add, fugaro validate). What a
// read actually gets is the type assertion in fetchDockerfileAt, which stays
// where it is: an opener may return a provider of a kind this list admits and
// that still cannot answer, and then the read is what refuses it.
func Readable(kind string) bool {
	switch kind {
	case gitprov.KindGitHub, gitprov.KindBitbucket:
		return true
	}
	return false
}

// UnreadableRefusal is the refusal a dockerfile source on a provider that
// cannot read a file gets, in one place: fetchDockerfileAt's own refusal and
// the commands that refuse the source before a build ever starts (fugaro
// image add, fugaro validate) print the same sentence, so an operator who
// meets it early meets the one the build would have given.
func UnreadableRefusal(e config.Entry, kind string) error {
	return fmt.Errorf("the catalog entry %s: the %s provider cannot read a file out of %s, so its Dockerfile cannot be fetched; use an inline definition or a repository on a provider that can",
		nameOf(e), pluginwire.Printable(kind), pluginwire.Printable(e.Source.Repo))
}

// bounded refuses a definition larger than MaxDockerfileBytes. It is applied
// to a fetched file as well as to an inline one, because a provider's own
// ceiling is not this package's to rely on: what is bounded here is what
// this package hands on.
func bounded(e config.Entry, data []byte) ([]byte, error) {
	if len(data) > MaxDockerfileBytes {
		return nil, fmt.Errorf("the catalog entry %s: its Dockerfile is %d bytes, more than the %d a definition may be", nameOf(e), len(data), MaxDockerfileBytes)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("the catalog entry %s: its Dockerfile is empty", nameOf(e))
	}
	return data, nil
}

// nameOf is e's name for a message this package writes, made safe to print
// (pluginwire.Printable): the name is validated where a catalog is
// published, and this package is not that place, so it prints the name the
// way every value that reaches a log is printed rather than trusting it.
func nameOf(e config.Entry) string { return pluginwire.Printable(e.Name) }

// validRepo reports whether repo is the owner/name of a repository: two
// non-empty segments that name a repository rather than a path above the
// host's root. gitprov.SplitRepo cuts the two apart and nothing more, and
// an owner of ".." or "." reaches an API path that means something else.
func validRepo(repo string) bool {
	owner, name, ok := gitprov.SplitRepo(repo)
	if !ok {
		return false
	}
	for _, seg := range []string{owner, name} {
		if seg == "." || seg == ".." || strings.ContainsAny(seg, `\`) {
			return false
		}
	}
	return true
}
