package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
)

// recipesStore is the project recipe store as the cleanup diff reads it: which
// repository's copies are looked up (its provider and repository, which
// recipe.LookupOrder spells the copy's name from) and the sha256 the store
// holds under each name the order can give. A name the store does not hold is
// absent, never an empty sum, so a stored file whose text is empty is told
// apart from one that is not there.
type recipesStore struct {
	provider string
	repo     string
	sums     map[string]string
}

// recipeFile is one file of a .fugaro/recipes/ the cleanup diff reads: the
// repository path it is at, the recipe name its file name gives ("" where it
// gives none, so nothing is looked up for it) and the sha256 of its text (""
// where it could not be read).
type recipeFile struct {
	path string
	name string
	sum  string
}

// recipesCleanupLines is the diff that deletes a checkout's .fugaro/recipes/,
// the offer validate makes (and doctor and the launch make, L5's move) once the
// folder is no longer a recipe's home: a run resolves the project store now
// (spec §5.5), and the files in the repository are the leftovers (D3296).
//
// A file whose text the store already holds is one line naming the name it is
// stored under, and the removal is offered — one line for the whole folder, and
// only when EVERY file in it is stored, because git rm -r takes the ones that
// are not with the ones that are. A file with no copy gets fugaro recipes
// publish <file> first instead, and no removal is offered at all: the file is
// the only place that text exists, so deleting the folder would lose it. The
// path goes into that command as one shell word (quoteWord): a repository names
// its own files, and the line is printed to be pasted, so a name holding ; or
// $( is a word of its own and not one the shell reads.
//
// Nothing is deleted and nothing is asked — the lines are the diff a person
// runs, the same offer the plugin pin removal makes. root is the checkout and
// store is the project store as a caller already read it, so this reaches
// nothing itself: a caller with no store in reach (--offline, no bucket) prints
// nothing rather than a guess.
func recipesCleanupLines(root string, store recipesStore) []config.Problem {
	return recipesCleanupDiff(checkoutRecipeFiles(root), store)
}

// recipesCleanupDiff is the diff for one folder's files against the store: the
// two readers of a folder hand their own listing in (checkoutRecipeFiles,
// refRecipeFiles) and share every line, so the folder a launch refuses and the
// folder validate offers to delete read the same way.
func recipesCleanupDiff(files []recipeFile, store recipesStore) []config.Problem {
	var lines []config.Problem
	stored := 0
	for _, f := range files {
		if n, ok := store.storedAs(f.name, f.sum); ok {
			lines = append(lines, config.Problem{Path: f.path, Message: "is in the project store as " + n})
			stored++
			continue
		}
		lines = append(lines, config.Problem{Path: f.path, Message: "has no copy in the project store: run `fugaro recipes publish " + quoteWord(f.path) + "` first"})
	}
	if len(files) > 0 && stored == len(files) {
		lines = append(lines, config.Problem{Path: recipe.RepoDir, Message: "every file here is in the project store: remove the folder with `git rm -r " + recipe.RepoDir + "`"})
	}
	return lines
}

// checkoutRecipeFiles lists the folder in the checkout at root: every entry
// os.ReadDir gives, the ones the runner never read included, because they are
// in the diff git rm -r applies, so a folder that still holds one cannot go and
// the publish named for it is the command that says why it cannot be stored. A
// file the store cannot hold (a stray name, a .txt, a directory) is left to
// that refusal rather than being guessed at here.
func checkoutRecipeFiles(root string) []recipeFile {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(recipe.RepoDir)))
	if err != nil {
		return nil
	}
	files := make([]recipeFile, 0, len(entries))
	for _, e := range entries {
		f := recipeFile{path: recipe.RepoDir + "/" + e.Name()}
		if name, ok := strings.CutSuffix(e.Name(), ".yaml"); ok {
			f.name = name
			if data, found, rerr := recipe.ReadRepoFile(root, name); rerr == nil && found {
				f.sum = recipe.Sum(data)
			}
		}
		files = append(files, f)
	}
	return files
}

// refRecipeFiles lists the folder as a ref of the checkout at root holds it,
// with each file's text read from that same ref: the default branch's own
// folder, which is what release B refuses a launch on (XB2, R16), read where
// the person's checkout happens to stand rather than where the folder is.
// known is false for a git read that failed, which is not the same answer as a
// folder that is not there.
//
// git ls-tree -r lists the files under the directory, where the working tree's
// own listing reads a subdirectory as one entry: either way nothing of the
// folder is left unnamed, and a path the store cannot hold is a publish line.
func refRecipeFiles(ctx context.Context, root, ref string) (files []recipeFile, known bool) {
	out, err := gitCmd(ctx, root, "ls-tree", "-r", "-z", "--name-only", ref, "--", recipe.RepoDir).Output()
	if err != nil {
		return nil, false
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != recipe.RepoDir && !strings.HasPrefix(p, recipe.RepoDir+"/") {
			continue
		}
		f := recipeFile{path: p}
		if name, ok := strings.CutSuffix(strings.TrimPrefix(p, recipe.RepoDir+"/"), ".yaml"); ok && recipe.NameRE.MatchString(name) {
			f.name = name
			if data, err := gitCmd(ctx, root, "cat-file", "blob", ref+":"+p).Output(); err == nil {
				f.sum = recipe.Sum(data)
			}
		}
		files = append(files, f)
	}
	return files, true
}

// storedAs is the name of the lookup order whose store text has sum, if one
// has it (D3303): the repository's own copy first, then the flat name, which
// is where a name nothing else answers resolves. Both count as stored — a
// project recipe every repository reads is a copy of this file too, and the
// flat name is in this repository's order either way — and the sums are what
// keep two recipes of one name apart (a copy holding other text is not this
// file).
func (s recipesStore) storedAs(name, sum string) (string, bool) {
	if name == "" || sum == "" {
		return "", false
	}
	for _, n := range recipe.LookupOrder(name, s.provider, s.repo) {
		if got, ok := s.sums[n]; ok && got == sum {
			return n, true
		}
	}
	return "", false
}

// recipesStoreOf reads the project store for the checkout at root: for every
// <name>.yaml in .fugaro/recipes/, the names recipe.LookupOrder can resolve it
// to for this repository, and the sha256 the store holds under each.
//
// It reads only those keys — two at most per file — rather than listing the
// namespace, which grows a copy per repository: a folder of three files costs a
// handful of reads, not the whole store. A key that is not there, or cannot be
// read, is simply absent, and the cleanup diff then says the file has no copy:
// the safe way round, since a removal offered without the text in hand is the
// one mistake that loses a recipe.
func recipesStoreOf(ctx context.Context, env *cloudEnv, provider, repo, root string) recipesStore {
	return recipesStoreFor(ctx, env, provider, repo, checkoutRecipeFiles(root))
}

// recipesStoreFor is recipesStoreOf for a folder a caller has already listed,
// whichever reader listed it: the names are the folder's own file names, so a
// store read for the default branch's folder asks about the files that are
// there and not about the ones in the working tree.
func recipesStoreFor(ctx context.Context, env *cloudEnv, provider, repo string, files []recipeFile) recipesStore {
	store := recipesStore{provider: provider, repo: repo, sums: map[string]string{}}
	names := map[string]bool{}
	for _, f := range files {
		for _, n := range recipe.LookupOrder(f.name, provider, repo) {
			if recipe.NameRE.MatchString(n) || recipe.IsCopyName(n) {
				names[n] = true
			}
		}
	}
	for n := range names {
		data, _, err := env.bucket.ReadMaxStrict(ctx, recipe.ObjectKey(n), recipe.MaxBytes)
		if err != nil {
			continue
		}
		store.sums[n] = recipe.Sum(data)
	}
	return store
}
