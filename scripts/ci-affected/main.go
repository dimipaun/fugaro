// Command ci-affected prints what this repository's verify step should test for
// the change in a checkout: what the working tree differs from the base branch
// in, mapped through the reverse import graph and the committed read map
// (internal/ciselect's SelectVerify).
//
// It is what fugaro.yaml's commands.test calls, so that the step runs the
// packages a change can reach rather than the whole tree at every head. The
// packages go to standard output on one line, space separated, and go test
// takes them as its arguments. Behind --tests each package comes with the tests
// of it the change reaches, one line per package (internal/testlabels), which
// is what a step that narrows by name reads.
//
// The doubt is the empty answer, and it is not an error: a change the selector
// cannot place — a doubt of R8, a diff or a read map that could not be read, a
// path no test is known to read, or a tree too old to carry this program —
// prints no package at all and says why on standard error, and the caller runs
// everything it would have run without a selector. A selector that failed open
// would run fewer tests than the change can break, which is the one direction
// it may not fail in.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/dimipaun/fugaro/internal/ciselect"
	"github.com/dimipaun/fugaro/internal/testlabels"
)

func main() {
	root := flag.String("root", ".", "the checkout to measure the change in")
	base := flag.String("base", "", "the commit to measure the change from, as the checkout names it (origin/main)")
	tests := flag.Bool("tests", false, "print each package's tests the change reaches, by label")
	flag.Parse()
	if err := run(context.Background(), os.Stdout, os.Stderr, *root, *base, *tests); err != nil {
		fmt.Fprintln(os.Stderr, "ci-affected:", err)
		os.Exit(1)
	}
}

// selectVerify is ciselect.SelectVerify: a variable so a test drives the
// command without a module for `go list` to read.
var selectVerify = func(ctx context.Context, root, base string) ciselect.VerifySelection {
	return ciselect.SelectVerify(ctx, ciselect.Input{Root: root, Base: base})
}

func run(ctx context.Context, out, errOut io.Writer, root, base string, tests bool) error {
	if base == "" {
		return fmt.Errorf("--base names no commit: there is nothing to measure the change from")
	}
	sel := selectVerify(ctx, root, base)
	// The reason goes to the log on both answers: with packages it says what
	// was selected and from what, and with none it is the doubt the caller is
	// widening on, which is what a person reading the run needs to see.
	fmt.Fprintln(errOut, "ci-affected:", sel.Reason)
	if !tests {
		if line := ciselect.VerifyLine(sel); line != "" {
			fmt.Fprintln(out, line)
		}
		return nil
	}
	// The diff is measured again here, the way the package selector measured
	// it: this program is the seam between the two, and the labelled answer
	// needs the paths and not only the packages.
	in := testlabels.Input{Root: root, Base: base, Packages: sel.Packages, Command: ciselect.ExecCommand{}}
	for _, line := range testlabels.Lines(testlabels.Select(ctx, in)) {
		fmt.Fprintln(out, line)
	}
	return nil
}
