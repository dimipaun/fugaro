// Package repofiles reads the files of every repository `fugaro update` can
// name: each one's default-branch fugaro.yaml, and the .fugaro/recipes/ files
// beside it, which is what the L8 migration plans from
// (docs/repo-override-rulings, D3306, R12).
//
// The list is D3306's real list: the local config's repositories and every
// canonical "provider/owner/name" the published policy admits. An admit that is
// a pattern ("*", "github/acme/*") cannot be expanded into names and is
// answered beside the repositories, never guessed at, so `update` prints it and
// the owner lists the repository by name (release A's notes say the same).
//
// Nothing here reads a working directory and nothing here refuses: a repository
// the reader cannot read is one entry carrying the one sentence why, and the
// migration goes on for every other (D3306, R12). The error is the caller's own
// cancellation alone.
//
// The provider is the caller's seam (gitprov.Opener), so a read is made with
// the credential the caller already holds for that repository and no new
// access is added. A read is a read of the repository's own default branch, all
// of it at the one commit gitprov.CommitReader resolves that branch to:
// fugaro.yaml through gitprov.ContentsReader, and the recipes folder through
// gitprov.TreeReader. Where the provider can list the root (gitprov.DirLister),
// a path the root does not hold is not asked for.
//
// A caller may ask for paths of its own beside those files (Input.ExtraPaths):
// the plugin pin's .claude/settings.json and the backlog's docs/backlog/ are
// what `fugaro update` reads there. They cost an exchange each, so they are
// read only when asked for, and the answer carries the default branch's name
// and its head commit beside every file, which is what tells a caller which
// revision it is looking at (R1).
//
// Repositories are read atOnce at a time, so an Opener is called concurrently.
package repofiles

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// YAML is the file a repository writes its own overrides in.
const YAML = "fugaro.yaml"

// atOnce is how many repositories one read has in flight.
const atOnce = 8

// MaxRecipeFiles bounds one repository's recipes folder by count, and
// MaxRecipeFiles*recipe.MaxBytes by size in all: a tree read's ceiling is the
// folder's, so one recipe's own bound times the number of files a folder may
// hold is what an ordinary repository's recipes fit in. A folder over either is
// answered as a repository that could not be read rather than carried in part.
// One file larger than a recipe may be is recipe.Parse's to refuse (R12): this
// read carries bytes and paths, and judging them is the parser's.
const MaxRecipeFiles = 64

// MaxExtraFiles and MaxExtraBytes bound one extra path read as a tree, the way
// MaxRecipeFiles bounds the recipes folder: a folder over either is a
// repository that could not be read rather than one carried in part. The
// numbers are a caller's own folder of small files — the backlog's briefs are
// the tree this reads today — and they are ceilings on what one read of one
// repository costs, not a judgement of what a folder may hold.
const (
	MaxExtraFiles = 256
	MaxExtraBytes = 8 << 20
)

// Listed is a repository the caller can name: its owner/name, and the git
// provider kind it is on.
type Listed struct {
	// Repo is owner/name, the spelling the local config's repos map and the
	// policy's admits use ("acme/app").
	Repo string
	// Provider is the git provider kind (config.Providers). Empty means this
	// machine does not know it, which is a repository named as unread rather
	// than one opened on a guess.
	Provider string
}

// Input is what the reader lists.
type Input struct {
	// Repos are the local config's repositories.
	Repos []Listed
	// Admits is the published policy's allow_repos. A canonical entry
	// ("github/acme/app") adds a repository the local config need not hold;
	// anything else — a pattern, or an entry that names no provider — is
	// answered unexpanded rather than guessed at.
	Admits []string
	// ExtraPaths are repository-relative paths to read beside the files L8
	// needs, each at the commit the default branch resolved to. A path ending
	// in "/" is a directory and is read as a tree; anything else is one file.
	// A path the repository does not hold answers no files, which is the
	// ordinary case for both of the ones `fugaro update` asks for (a
	// repository that pins no plugin, one that keeps no backlog) and never a
	// repository nobody could read.
	//
	// None is read when the list is empty, so a caller that needs only L8's
	// files pays no exchange for them.
	ExtraPaths []string
	// Progress, when set, is told how many of the repositories a read fetches
	// are answered: none before the first, then after each. Calls never overlap.
	Progress func(answered, total int)
	// StopOnThrottle starts no further repository once one is throttled: each
	// is answered unread with that Throttle.
	StopOnThrottle bool
}

// Want is a repository already read and the paths still wanted from it.
type Want struct {
	Repo  Repo
	Paths []string
}

// File is one file of a repository's recipes folder: its path relative to
// that folder (".fugaro/recipes/review.yaml" is "review.yaml"), and its bytes.
type File struct {
	Path string
	Data []byte
}

// Extra is one extra path's answer: the path the read was asked for, and the
// files it holds, each at its repository-relative path (a tree read answers
// paths relative to the directory it read, which is not what a caller that
// named the path from the repository root holds).
type Extra struct {
	// Path is the path as the caller spelled it.
	Path string
	// Files are the files at that path: one entry for a file path, whose Path
	// is the path itself, and a directory's files, in path order. None is a
	// path the repository does not hold.
	Files []File
}

// Repo is one listed repository and what its default branch holds. Exactly one
// of Unread and the files is the answer: Unread is set when the repository
// could not be read, and then YAML, Recipes and Extra are not that repository's
// files, nor are Branch and Head the branch they came from — a caller must not
// plan from them (D3306: a repository update cannot read is not migrated, and
// its lifted values are dropped, never moved).
type Repo struct {
	Repo     string
	Provider string
	// Branch is the default branch's name, as the host names it ("main"); ""
	// when the host named none, which is a host with no default branch to
	// name rather than a repository nobody could read.
	Branch string
	// Head is the commit the default branch resolved to: the revision every
	// file of this answer was read at (D1394).
	Head string
	// YAML is the default branch's fugaro.yaml, and nil when the repository
	// does not hold one, which is a repository that overrides nothing rather
	// than a read that failed.
	YAML []byte
	// Recipes are the files under .fugaro/recipes/ on the default branch, in
	// path order. An empty list is a repository that keeps no recipes folder,
	// which is the ordinary case: the folder is read, its absence is not a
	// failure, and every file it holds is carried — a symbolic link among
	// them included, which the read returns as a file and the recipe's own
	// parse then judges (U3, R12).
	Recipes []File
	// Extra are the files the extra paths hold, one entry per path asked for,
	// in the order asked.
	Extra []Extra
	// Unread is the one-line reason this repository could not be read, "" when
	// it could. It carries no prompt and no repository name: the caller names
	// the repository in its own line.
	Unread string
	// Throttle is set beside Unread when Bitbucket's rate limit is why.
	Throttle *Throttled
}

// Read lists the repositories of in and reads each one's default branch
// through open.
//
// It answers every repository it listed, in the order it listed them, and the
// admits it could not expand. It returns an error only for a context that is
// done, which is the caller's own and not a repository's (the rule
// `fugaro image survey` keeps): one repository nobody could read is not a
// reason to refuse the others.
func Read(ctx context.Context, in Input, open gitprov.Opener) ([]Repo, []string, error) {
	named, patterns := listed(in)
	out := make([]Repo, len(named))
	todo := make([]int, len(named))
	for i, n := range named {
		out[i], todo[i] = Repo{Repo: n.Repo, Provider: n.Provider}, i
	}
	if err := each(ctx, in, out, todo, func(i int) (Repo, error) {
		return readOne(ctx, named[i], in.ExtraPaths, open)
	}); err != nil {
		return nil, nil, err
	}
	return out, patterns, nil
}

// ReadPaths reads each want's paths at its repository's Head, and answers the
// repositories in want's order, each with those paths appended to Extra. One
// that was unread, or wants no path, is answered as it came. A failed read
// answers that repository unread, so the caller keeps what it held. Of in, only
// Progress and StopOnThrottle apply.
func ReadPaths(ctx context.Context, in Input, want []Want, open gitprov.Opener) ([]Repo, error) {
	out := make([]Repo, len(want))
	var todo []int
	for i, w := range want {
		out[i] = w.Repo
		if w.Repo.Unread == "" && len(w.Paths) > 0 {
			todo = append(todo, i)
		}
	}
	if err := each(ctx, in, out, todo, func(i int) (Repo, error) {
		return readPaths(ctx, want[i], open)
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// each replaces out[i] by read(i) for every i of todo, atOnce at a time. read
// fails only for a done context.
func each(ctx context.Context, in Input, out []Repo, todo []int, read func(int) (Repo, error)) error {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // held over Progress, so its calls never overlap
		stopped  *Throttled
		answered int
	)
	report := func() {
		if in.Progress != nil && len(todo) > 0 {
			in.Progress(answered, len(todo))
		}
	}
	report()
	slots := make(chan struct{}, atOnce)
	for _, i := range todo {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			// Freed last, so the next repository sees this one's throttle.
			defer func() { <-slots }()
			mu.Lock()
			t := stopped
			mu.Unlock()
			var r Repo
			if t != nil {
				r = Repo{Repo: out[i].Repo, Provider: out[i].Provider, Unread: t.Error(), Throttle: t}
			} else {
				var err error
				if r, err = read(i); err != nil {
					return
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if in.StopOnThrottle && stopped == nil {
				stopped = r.Throttle
			}
			out[i] = r
			answered++
			report()
		})
	}
	wg.Wait()
	return ctx.Err()
}

// listed is every repository the reader can name, in the order it can name
// them — the local config's repositories, then the concrete names the admits
// add — and every admit it could not expand.
//
// A name both halves hold is listed once, with the provider the local config
// names when it names one: the config is this machine's own record of its
// repositories, and an admit a person wrote is the project's. Nothing else is
// read off an admit: it decides who is migrated, never what a repository's
// files are (D3306).
func listed(in Input) ([]Listed, []string) {
	var out []Listed
	at := map[string]int{}
	add := func(repo, provider string) {
		if i, ok := at[repo]; ok {
			if out[i].Provider == "" {
				out[i].Provider = provider
			}
			return
		}
		at[repo] = len(out)
		out = append(out, Listed{Repo: repo, Provider: provider})
	}
	for _, r := range in.Repos {
		add(r.Repo, r.Provider)
	}
	var patterns []string
	printed := map[string]bool{}
	for _, admit := range in.Admits {
		provider, repo, qualified := strings.Cut(admit, "/")
		// A canonical repository is "<provider>/<owner>/<name>", so an admit
		// with two segments names no provider at all ("acme/app" is one
		// repository's path and not its kind): it is answered unexpanded, as
		// projectpolicy.ValidPattern refuses it at publish time.
		if strings.Contains(admit, "*") || !qualified || provider == "" || !strings.Contains(repo, "/") {
			if !printed[admit] {
				printed[admit] = true
				patterns = append(patterns, admit)
			}
			continue
		}
		add(repo, provider)
	}
	return out, patterns
}

// reads is one opened repository and the three reads it must have.
type reads struct {
	gitprov.Provider
	contents gitprov.ContentsReader
	tree     gitprov.TreeReader
	commits  gitprov.CommitReader
}

// opened opens r's repository. With no reads, the Repo is the answer: r and why.
func opened(ctx context.Context, r Repo, open gitprov.Opener) (*reads, Repo, error) {
	switch {
	case r.Repo == "":
		r.Unread = "the entry names no repository"
		return nil, r, nil
	case r.Provider == "":
		r.Unread = "no git provider is known for it: name one in the local config's repos entry for this repository, or admit it as <provider>/<owner>/<name>"
		return nil, r, nil
	case open == nil:
		r.Unread = "no git provider was given to read it with"
		return nil, r, nil
	}
	p, _, err := open(ctx, r.Provider, r.Repo)
	if err != nil {
		r, err = failed(ctx, r, "its provider could not be opened", err)
		return nil, r, err
	}
	// A host that cannot answer one of these three reads cannot answer the
	// repository: a file read is how its fugaro.yaml is read, a commit read is
	// what a tree read of a directory is made at, and without a tree read its
	// recipes folder cannot be listed at all. Naming the repository is the
	// whole answer then — a caller that planned from the two reads it did get
	// would move half a repository (D3306).
	contents, ok := p.(gitprov.ContentsReader)
	if !ok {
		r.Unread = cannotRead(r.Provider, "a file")
		return nil, r, nil
	}
	tree, ok := p.(gitprov.TreeReader)
	if !ok {
		r.Unread = cannotRead(r.Provider, "a directory")
		return nil, r, nil
	}
	commits, ok := p.(gitprov.CommitReader)
	if !ok {
		r.Unread = cannotRead(r.Provider, "a ref")
		return nil, r, nil
	}
	return &reads{p, contents, tree, commits}, r, nil
}

// readPaths reads w's paths at the commit w's repository was read at.
func readPaths(ctx context.Context, w Want, open gitprov.Opener) (Repo, error) {
	p, r, err := opened(ctx, Repo{Repo: w.Repo.Repo, Provider: w.Repo.Provider}, open)
	if p == nil {
		return r, err
	}
	r = w.Repo
	r.Extra = slices.Clip(r.Extra)
	for _, path := range w.Paths {
		e, err := readExtra(ctx, path, r.Head, p.Provider, p.contents, p.tree)
		if err != nil {
			return failed(ctx, r, "its "+path+" could not be read", err)
		}
		r.Extra = append(r.Extra, e)
	}
	return r, nil
}

// readOne reads one repository's default branch, or answers the reason it
// could not, and reads the extra paths of its caller when it holds any. The
// only error it returns is the caller's own cancellation: a read that failed
// is a field of the answer (surveyRepo's rule).
func readOne(ctx context.Context, n Listed, extras []string, open gitprov.Opener) (Repo, error) {
	p, r, err := opened(ctx, Repo{Repo: n.Repo, Provider: n.Provider}, open)
	if p == nil {
		return r, err
	}
	info, err := p.Repository(ctx)
	if err != nil {
		return failed(ctx, r, "the repository could not be read", err)
	}
	// The branch is the name the host itself gives, off the repository read
	// above rather than a call of its own, and it is carried as it came: a
	// host that names none leaves it empty, and only an adapter that needs the
	// name to resolve the commit refuses that.
	r.Branch = info.DefaultBranch
	// Bitbucket's empty ref costs a second read of the repository document, so
	// it is asked by the name just read. Every other host is asked by the empty
	// ref: a name there could also match a tag.
	ref := ""
	if n.Provider == gitprov.KindBitbucket {
		ref = info.DefaultBranch
	}
	// The commit is resolved before anything is read, so every file is one
	// revision's: a tree read of a directory is made at a commit, and one asked
	// for a branch answers nothing or the wrong tree (D1394).
	commit, err := p.commits.Commit(ctx, ref)
	if err != nil {
		return failed(ctx, r, "its default branch could not be resolved", err)
	}
	r.Head = commit
	lacks := rootLacks(ctx, p.Provider, commit)
	if !lacks(YAML) {
		data, err := p.contents.Contents(ctx, YAML, commit)
		if err == nil {
			err = config.CheckFugaroYAMLSize(int64(len(data)))
		}
		switch {
		case err == nil:
			r.YAML = data
		case absent(err):
			// Not there: the repository writes no overrides of its own, which is
			// a repository with nothing to migrate rather than one nobody could
			// read. Its recipes are read all the same — a repository that writes
			// no fugaro.yaml still sends the recipes it keeps (D3301).
		default:
			return failed(ctx, r, "its "+YAML+" could not be read", err)
		}
	}
	if !lacks(recipe.RepoDir) {
		files, err := p.tree.Tree(ctx, recipe.RepoDir, commit, gitprov.TreeLimit{
			MaxFiles: MaxRecipeFiles,
			MaxBytes: MaxRecipeFiles * recipe.MaxBytes,
		})
		switch {
		case err == nil:
			for _, f := range files {
				r.Recipes = append(r.Recipes, File{Path: f.Path, Data: f.Data})
			}
			slices.SortFunc(r.Recipes, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
		case absent(err), confirmedAbsent(ctx, p.Provider, recipe.RepoDir, commit):
			// The folder is not there, which is the ordinary repository: most
			// keep no recipes of their own.
		default:
			return failed(ctx, r, "its "+recipe.RepoDir+"/ could not be read", err)
		}
	}
	// The caller's own paths come last, at the same commit, so a caller that
	// asks for none pays no exchange beyond L8's read: the list is the one
	// caller's own constants, and nothing a repository holds decides it.
	for _, path := range extras {
		if lacks(path) {
			r.Extra = append(r.Extra, Extra{Path: path})
			continue
		}
		e, err := readExtra(ctx, path, commit, p.Provider, p.contents, p.tree)
		if err != nil {
			return failed(ctx, r, "its "+path+" could not be read", err)
		}
		r.Extra = append(r.Extra, e)
	}
	return r, nil
}

// rootLacks lists the repository's root at commit once and answers whether a
// path cannot be there, because the root holds no entry of its first segment.
// Only a listing that names something proves an absence: with none, a failed
// one or an empty one every path is read, and so is a path that is not clean,
// whose first segment says nothing about where it leads.
func rootLacks(ctx context.Context, p gitprov.Provider, commit string) func(path string) bool {
	var root []gitprov.DirEntry
	if l, ok := p.(gitprov.DirLister); ok {
		if entries, err := l.Entries(ctx, "", commit); err == nil {
			root = entries
		}
	}
	return func(path string) bool {
		if len(root) == 0 || !gitprov.ValidRepoPath(strings.TrimSuffix(path, "/")) {
			return false
		}
		first, _, _ := strings.Cut(path, "/")
		return !slices.ContainsFunc(root, func(e gitprov.DirEntry) bool { return e.Name == first })
	}
}

// readExtra is one extra path's answer: a directory read through the tree read
// (a path ending in "/"), or one file read through the contents read, both at
// the commit the default branch resolved to. What is not there answers no files
// rather than an error, which is the ordinary case for the two paths `fugaro
// update` asks for — a repository that pins no plugin and one that keeps no
// backlog. The one error is a read that failed, which is the repository's own
// and leaves it unread (D3306: half a repository is not a repository).
func readExtra(ctx context.Context, path, commit string, p gitprov.Provider, contents gitprov.ContentsReader, tree gitprov.TreeReader) (Extra, error) {
	e := Extra{Path: path}
	if strings.HasSuffix(path, "/") {
		files, err := tree.Tree(ctx, path, commit, gitprov.TreeLimit{MaxFiles: MaxExtraFiles, MaxBytes: MaxExtraBytes})
		switch {
		case err == nil:
			for _, f := range files {
				e.Files = append(e.Files, File{Path: under(path, f.Path), Data: f.Data})
			}
			slices.SortFunc(e.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
		case absent(err), confirmedAbsent(ctx, p, path, commit):
		default:
			return Extra{}, err
		}
		return e, nil
	}
	data, err := contents.Contents(ctx, path, commit)
	switch {
	case err == nil:
		e.Files = []File{{Path: path, Data: data}}
	case errors.Is(err, gitprov.ErrContentsEmpty):
		// The file is there and holds nothing, which is a file all the same:
		// the contents read refuses one because a definition read has no use
		// for an empty definition, and what these bytes mean is the caller's
		// to judge — an empty .claude/settings.json is a repository that pins
		// nothing, not one nobody could read.
		e.Files = []File{{Path: path}}
	case absent(err):
	default:
		return Extra{}, err
	}
	return e, nil
}

// under is a tree file's path as the caller named the directory: a tree read
// answers paths relative to the directory it read, and an extra path's answer
// carries them where they stand in the repository ("docs/backlog/1234-x.md"),
// so a file read at the root answers the path the adapter gave.
func under(dir, path string) string {
	if dir == "" || dir == "." || dir == "./" {
		return path
	}
	return strings.TrimSuffix(dir, "/") + "/" + path
}

// failed is one repository's answer when a read of it did not happen: the
// reason, unless the context is done — a cancelled read is the caller's own
// and never a repository's, so it is returned rather than recorded (surveyRepo
// keeps the same rule). What a read did get before it failed is dropped: half a
// repository is exactly what a caller must not plan from (D3306), so an answer
// that carries Unread carries nothing else — the branch and the commit the
// files would have come from included, since neither is a fact a stage that may
// not touch this repository has any use for.
func failed(ctx context.Context, r Repo, what string, err error) (Repo, error) {
	if cerr := ctx.Err(); cerr != nil {
		return Repo{}, cerr
	}
	r.Branch, r.Head = "", ""
	r.YAML, r.Recipes, r.Extra = nil, nil, nil
	r.Unread = what + ": " + safetext.OneLine(reason(err))
	if t, ok := ThrottleOf(err); ok {
		r.Throttle = &t
	}
	return r, nil
}

// reason is err as a reader of one line needs it. An HTTP failure is its status
// and the host's message, without the method, the URL or the wrapping that the
// line's own 200 characters would otherwise go on; any other error is its text.
// An error that merely wraps a status with a sentence of its own keeps it.
func reason(err error) string {
	if t, ok := ThrottleOf(err); ok {
		return t.Error()
	}
	var se *httpjson.StatusError
	if !errors.As(err, &se) || !strings.HasSuffix(err.Error(), se.Error()) {
		return err.Error()
	}
	return "HTTP " + strconv.Itoa(se.Status) + ": " + statusMessage(se.Body)
}

// Throttled is a read the credentials service refused because Bitbucket's rate
// limit holds its tokens.
type Throttled struct {
	// Until is when to try again, zero when the answer named no wait.
	Until time.Time
}

func (t Throttled) Error() string {
	const head = "Bitbucket rate limit reached; retry "
	if t.Until.IsZero() {
		return head + "later"
	}
	return head + "after " + t.Until.Local().Format("15:04")
}

// ThrottleOf reports whether err is a throttle: a Throttled, or the service's
// 429 exhausted_until answer. A bare 429 from anyone else is not one.
func ThrottleOf(err error) (Throttled, bool) {
	var t Throttled
	if errors.As(err, &t) {
		return t, true
	}
	var se *httpjson.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusTooManyRequests {
		return Throttled{}, false
	}
	var b struct {
		Error   string `json:"error"`
		ResetAt int64  `json:"reset_at"` // unix milliseconds
	}
	// "exhausted_until" is credsvc.ErrorExhaustedUntil: that package is the
	// service's and is not linked into a reader of its wire.
	if json.Unmarshal([]byte(se.Body), &b) != nil || b.Error != "exhausted_until" {
		return Throttled{}, false
	}
	if b.ResetAt > 0 {
		return Throttled{Until: time.UnixMilli(b.ResetAt)}, true
	}
	if secs, err := strconv.Atoi(se.RetryAfter); err == nil && secs > 0 {
		return Throttled{Until: time.Now().Add(time.Duration(secs) * time.Second)}, true
	}
	return Throttled{}, true
}

// statusMessage is Bitbucket's error.message for its JSON error, and the class
// for the credentials service's refusal, whose message is written for an
// operator's log and never printed (internal/credsvc/wire.go). Anything else is
// the body as it came.
func statusMessage(body string) string {
	var b struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(body), &b) != nil || len(b.Error) == 0 {
		return body
	}
	var bb struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b.Error, &bb) == nil && bb.Message != "" {
		return bb.Message
	}
	var class string
	if json.Unmarshal(b.Error, &class) == nil && class != "" {
		return class
	}
	return body
}

// confirmedAbsent reports that a listing of dir that failed with an error
// absent does not match is a directory the repository does not hold, by listing
// each parent one level at the same commit. Any failed or unavailable
// confirmation is false, so the original failure stands and is never turned
// into "no files" (D4170).
func confirmedAbsent(ctx context.Context, p gitprov.Provider, dir, commit string) bool {
	l, ok := p.(gitprov.DirLister)
	if !ok {
		return false
	}
	at := ""
	for _, seg := range strings.Split(strings.Trim(dir, "/"), "/") {
		entries, err := l.Entries(ctx, at, commit)
		if err != nil {
			return false
		}
		if !slices.ContainsFunc(entries, func(e gitprov.DirEntry) bool { return e.Name == seg && e.Dir }) {
			return true
		}
		at = strings.TrimPrefix(at+"/"+seg, "/")
	}
	return false
}

// cannotRead is the one line a host that has no read of this kind gets. The
// kind is printed as the caller wrote it, because that is what names the
// provider a person has to look at.
func cannotRead(kind, what string) string {
	return "the " + safetext.OneLine(kind) + " provider cannot read " + what + " out of a repository, so its default branch cannot be listed"
}

// absent reports whether err is the host's answer that what was asked for is
// not there: a fugaro.yaml, for a repository that overrides nothing, a recipes
// folder, which most repositories keep none of, or one of the caller's extra
// paths, which a repository need not hold either. Neither is a repository
// nobody could read.
//
// The two adapters answer it differently, and only one of them types it:
// GitHub's calls and Bitbucket's listing carry httpjson.StatusError, while
// Bitbucket's src file read answers a plain error whose first field is the
// status ("GET: HTTP 404: ..."), which is the only handle that read gives. So
// the status is read off the error when it is typed and off that field when it
// is not — the same thing internal/gitprov/github's launcher reader does with
// GitHub's own untyped "Not Found" body (fileread.go's confirmAbsent), and for
// the same reason that reader confirms the repository first: a repository this
// credential cannot reach was refused by the repository read the caller has
// already made, so what is left here is a path this repository does not hold.
//
// Which way a mistake would fall is why it is worth deciding at all. A failure
// read as absence leaves a repository's own keys unlifted, which is D3306's
// outcome for a repository update could not read and never a value moved out of
// a repository nobody read; absence read as a failure would leave every
// repository without a fugaro.yaml unmigrated, its recipes unrenamed, and its
// launches refused by R16's gate with no `fugaro update` able to clear them.
func absent(err error) bool {
	// Also a 404: a commit gone since it was resolved says nothing about a path.
	if errors.Is(err, bitbucket.ErrRefNotFound) {
		return false
	}
	var se *httpjson.StatusError
	if errors.As(err, &se) {
		return se.Status == http.StatusNotFound
	}
	return strings.Contains(err.Error(), "HTTP 404:")
}
