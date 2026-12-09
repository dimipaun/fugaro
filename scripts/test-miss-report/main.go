// Command test-miss-report reports the failures a labelled selection would have
// missed: the tests that failed in a full run and that the selector would not
// have chosen for the change the run covered. It is the report of
// docs/test-level-selection's spec item 6 (implementation-plan.md, T6): a
// labelled selection that skips a test the change reaches is a wrong map entry,
// and this is what finds it.
//
// Two modes, one comparison. With --failed it is the live report: the failed
// tests a full run's shards uploaded (a `test-failed-*` artifact each) against
// the change since the last green full run. With --replay it is Check 1024's
// replay: a list of commits, each with its own change and the tests that failed
// in its full run, replayed one by one.
//
// It exits 0 on both: a miss is a finding for a person to read, not an error of
// this program. The selector answers a change it cannot place with the whole
// run, and then nothing is missed — the one direction the labels may not fail
// in (D3834).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dimipaun/fugaro/internal/ciselect"
	"github.com/dimipaun/fugaro/internal/testlabels"
)

func main() {
	root := flag.String("root", ".", "the checkout the diff and the test files are read from")
	base := flag.String("base", "", "the commit to measure the live change from (the last green full run's head)")
	failed := flag.String("failed", "", "a file or directory of failed tests, one <package>\\t<Test> per line (a test-failed-* artifact)")
	replay := flag.String("replay", "", "a file of <base>\\t<head>\\t<package>\\t<Test> lines to replay (Check 1024)")
	flag.Parse()
	if err := run(context.Background(), os.Stdout, *root, *base, *failed, *replay); err != nil {
		fmt.Fprintln(os.Stderr, "test-miss-report:", err)
		os.Exit(1)
	}
}

// failure is one failed test: the package go test named it in, in the "./x" form
// the selector uses, and the test's own name.
type failure struct {
	Package string
	Test    string
}

// replayEntry is one line of Check 1024's list: the change a commit covered,
// measured from Base to Head, and a test that failed in its full run.
type replayEntry struct {
	Base, Head string
	Failure    failure
}

// selectPackages is ciselect.SelectVerify: a variable so a test answers the
// packages without a module for `go list` to read.
var selectPackages = func(ctx context.Context, in ciselect.Input) ciselect.VerifySelection {
	return ciselect.SelectVerify(ctx, in)
}

func run(ctx context.Context, out io.Writer, root, base, failed, replay string) error {
	switch {
	case replay != "" && (failed != "" || base != ""):
		return errors.New("--replay carries its own base and heads, so --base and --failed are not read with it")
	case replay != "":
		entries, err := readReplay(root, replay)
		if err != nil {
			return err
		}
		replayMisses(ctx, out, root, entries)
		return nil
	case failed == "":
		return errors.New("nothing to report: --failed names a full run's failures, --replay a list of commits")
	case base == "":
		return errors.New("--base names no commit: the live report measures the change from the last green full run")
	}
	failures, err := readFailures(root, failed)
	if err != nil {
		return err
	}
	for _, f := range misses(ctx, root, base, ciselect.ExecCommand{}, failures) {
		fmt.Fprintf(out, "%s %s\n", f.Package, f.Test)
	}
	return nil
}

// misses is the failures a labelled selection would not have run for the change
// in root measured from base.
func misses(ctx context.Context, root, base string, cmd testlabels.Command, failed []failure) []failure {
	sel := selectPackages(ctx, ciselect.Input{Root: root, Base: base, Command: cmd})
	if len(sel.Packages) == 0 {
		// The selector could not place the change, so the step it answers for
		// runs everything it would have run without a selector: nothing is missed.
		return nil
	}
	whole := map[string]bool{}
	narrowed := map[string]map[string]bool{}
	for _, s := range testlabels.Select(ctx, testlabels.Input{
		Root: root, Base: base, Packages: sel.Packages, Command: cmd,
	}) {
		if len(s.Tests) == 0 {
			whole[s.Package] = true
			continue
		}
		set := make(map[string]bool, len(s.Tests))
		for _, t := range s.Tests {
			set[t] = true
		}
		narrowed[s.Package] = set
	}
	var out []failure
	for _, f := range failed {
		// A package the selector runs whole runs every test of it; a package it
		// never names runs none; a narrowed one runs only what it lists. The
		// selector lists top-level names and its -run pattern is anchored at the
		// top level alone, so naming a test runs its subtests too: a failed
		// subtest is inside the selection when its top-level name is.
		if whole[f.Package] {
			continue
		}
		if set, ok := narrowed[f.Package]; ok && set[topLevel(f.Test)] {
			continue
		}
		out = append(out, f)
	}
	return sortedUnique(out)
}

// topLevel is a go-test name's top-level test: the part before the first "/",
// which is the name the selector lists and whose -run pattern runs the subtests.
func topLevel(name string) string {
	if i := strings.IndexByte(name, '/'); i >= 0 {
		return name[:i]
	}
	return name
}

// replayMisses groups the entries by the change they were measured over and
// prints, for each, the failures that change's selection would not have run:
// `<head> <package> <Test>`.
func replayMisses(ctx context.Context, out io.Writer, root string, entries []replayEntry) {
	type change struct{ base, head string }
	groups := map[change][]failure{}
	var order []change
	for _, e := range entries {
		c := change{e.Base, e.Head}
		if _, ok := groups[c]; !ok {
			order = append(order, c)
		}
		groups[c] = append(groups[c], e.Failure)
	}
	for _, c := range order {
		cmd := rangeCommand{base: c.base, head: c.head, real: ciselect.ExecCommand{}}
		for _, f := range misses(ctx, root, c.base, cmd, groups[c]) {
			fmt.Fprintf(out, "%s %s %s\n", c.head, f.Package, f.Test)
		}
	}
}

// rangeCommand answers the selector's diff question with the change a commit
// covered rather than the working tree's: the selector asks for
// `git diff --name-only --no-renames <base>`, and the replay wants <base>
// against <head>. The base is the diff's last argument whatever flags precede
// it, so that is what it matches on — a stricter match on the whole command
// would answer the working tree's diff, silently, the day a flag changes. Every
// other call — the go tool's — passes through untouched.
type rangeCommand struct {
	base, head string
	real       testlabels.Command
}

func (c rangeCommand) Output(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if name == "git" && len(args) > 1 && args[0] == "diff" && args[len(args)-1] == c.base {
		args = append(append([]string(nil), args...), c.head)
	}
	return c.real.Output(ctx, dir, name, args...)
}

// readFailures reads the failed tests a full run's shards wrote: one
// `<package>\t<Test>` line per failure. The path is a file or a directory —
// `gh run download` puts each artifact in its own subdirectory — and every file
// under it is read. The package is normalized to the "./x" form the selector
// uses.
func readFailures(root, path string) ([]failure, error) {
	files, err := failedFiles(path)
	if err != nil {
		return nil, err
	}
	module := modulePath(root)
	var out []failure
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			f, ok := parseFailure(module, line)
			if ok {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// failedFiles is the files to read: the path itself when it is a file, and
// every regular file under it when it is a directory.
func failedFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	var files []string
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// parseFailure reads one `<package>\t<Test>` line. A blank line, or one that
// starts with `#`, is skipped.
func parseFailure(module, line string) (failure, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 || strings.HasPrefix(fields[0], "#") || len(fields) != 2 {
		return failure{}, false
	}
	return failure{Package: packageForm(module, fields[0]), Test: fields[1]}, true
}

// readReplay reads Check 1024's list: one `<base>\t<head>\t<package>\t<Test>`
// line per failure a commit's full run recorded, the change measured from base
// to head.
func readReplay(root, path string) ([]replayEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	module := modulePath(root)
	var out []replayEntry
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 4 {
			return nil, fmt.Errorf("%s: %q is not a <base>\\t<head>\\t<package>\\t<Test> line", path, strings.TrimSpace(line))
		}
		out = append(out, replayEntry{
			Base: fields[0], Head: fields[1],
			Failure: failure{Package: packageForm(module, fields[2]), Test: fields[3]},
		})
	}
	return out, nil
}

// modulePath is the module's import path, read from the checkout's go.mod, or
// "" where it cannot be read.
func modulePath(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			return f[1]
		}
	}
	return ""
}

// packageForm is an import path in the "./x" form the selector names packages
// in: `github.com/dimipaun/fugaro/internal/cli` becomes `./internal/cli`. A path
// that is already relative, or outside the module, is returned as it is.
func packageForm(module, p string) string {
	if module == "" {
		return p
	}
	if p == module {
		return "."
	}
	if rest, ok := strings.CutPrefix(p, module+"/"); ok {
		return "./" + rest
	}
	return p
}

// sortedUnique is the failures, each once, ordered by package then name, so two
// runs of the same input print the same lines.
func sortedUnique(in []failure) []failure {
	seen := map[failure]bool{}
	out := make([]failure, 0, len(in))
	for _, f := range in {
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Package != out[j].Package {
			return out[i].Package < out[j].Package
		}
		return out[i].Test < out[j].Test
	})
	return out
}
