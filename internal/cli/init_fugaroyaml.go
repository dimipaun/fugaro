package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// gcpProjectFieldSince is the first fugaro release whose fugaro.yaml parser
// knows gcp_project:. A job image built by an older binary refuses the key.
// It must equal the release that ships the field: docs/release.md ("Before
// you tag") has the release checklist verify it.
const gcpProjectFieldSince = "0.4.0"

var (
	// A top-level project: line that is safe to insert after: a plain or
	// quoted scalar on one line, then at most a trailing comment. A block
	// scalar (> |), a flow collection, an anchor, a tag or a quote that does
	// not close on the line do not match.
	projectLineRE = regexp.MustCompile(`^project:[ \t]+(?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*'|[^\s"'>|\[\]{}&*!#%@` + "`" + `,][^#]*?)[ \t]*(?:#.*)?$`)
	// Any line that is a top-level project: key at all.
	projectKeyRE = regexp.MustCompile(`^["']?project["']?[ \t]*:`)
	// Any line that looks like a top-level gcp_project key, quoted or not.
	gcpProjectKeyRE = regexp.MustCompile(`^["']?gcp_project["']?[ \t]*:`)
	versionPrefixRE = regexp.MustCompile(`^v?(\d{1,9})\.(\d{1,9})\.(\d{1,9})`)
)

// byHandError is an edit setGCPProjectLine will not make: the file's shape
// leaves no safe insertion point, or the result would not read back as
// intended. The line is the user's to add.
type byHandError struct{ reason, id string }

func (e *byHandError) Error() string {
	return e.reason + "; fugaro.yaml is not edited: add this line to it by hand, at the top level: " + e.line()
}

func (e *byHandError) line() string { return "gcp_project: " + e.id }

// setGCPProjectLine inserts gcp_project: id on the line after the top-level
// project: line, leaving every other byte as it is. It is a no-op when the
// file already holds id (in any quoting), and an error when it holds
// anything else (a reviewed value is never rewritten), id is not a GCP
// project ID, or the project: line is not a simple one-line scalar. The
// result is parsed again and must read back with no new problems, the same
// project and the new gcp_project; otherwise nothing is edited (*byHandError).
func setGCPProjectLine(data []byte, id string) (out []byte, changed bool, err error) {
	if !config.GCPProjectRE.MatchString(id) {
		return nil, false, fmt.Errorf("%q is not a GCP project ID", id)
	}
	byHand := func(format string, args ...any) error {
		return &byHandError{reason: fmt.Sprintf(format, args...), id: id}
	}
	cur, err := config.GCPProjectOf(data)
	if err != nil {
		return nil, false, byHand("fugaro.yaml cannot be read for gcp_project (%v)", err)
	}
	if cur == id {
		return data, false, nil
	}
	if cur != "" {
		return nil, false, fmt.Errorf("fugaro.yaml has gcp_project: %s, not %s: not rewritten; change it by hand if that is intended", cur, id)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	at := -1
	for i, l := range lines {
		t := bytes.TrimRight(l, "\r\n")
		switch {
		case gcpProjectKeyRE.Match(t):
			return nil, false, byHand("fugaro.yaml has a gcp_project: line with no usable value")
		case at < 0 && projectKeyRE.Match(t):
			if !projectLineRE.Match(t) {
				return nil, false, byHand("the project: line is not a simple one-line value")
			}
			if i+1 < len(lines) {
				next := lines[i+1]
				if rest := bytes.TrimLeft(next, " \t"); len(rest) < len(next) && len(bytes.TrimSpace(rest)) > 0 && rest[0] != '#' {
					return nil, false, byHand("the project: value continues on the next line")
				}
			}
			at = i
		}
	}
	if at < 0 {
		return nil, false, byHand("fugaro.yaml has no top-level project: line to put it after")
	}
	l := lines[at]
	var ins []byte
	var eol string
	switch {
	case bytes.HasSuffix(l, []byte("\r\n")):
		eol = "\r\n"
		ins = []byte("gcp_project: " + id + eol)
	case bytes.HasSuffix(l, []byte("\n")):
		eol = "\n"
		ins = []byte("gcp_project: " + id + eol)
	default: // the last line, unterminated: the new line is unterminated too
		ins = []byte("\ngcp_project: " + id)
	}
	out = bytes.Join(lines[:at+1], nil)
	out = append(out, ins...)
	out = append(out, bytes.Join(lines[at+1:], nil)...)
	// Read it back: the file must mean what it did, plus the one line.
	_, before := config.Parse(data)
	cfg, after := config.Parse(out)
	oldProject, _ := config.ProjectOf(data)
	newProject, perr := config.ProjectOf(out)
	got, gerr := config.GCPProjectOf(out)
	if cfg == nil || len(after) != len(before) || perr != nil || newProject != oldProject || gerr != nil || got != id {
		return nil, false, byHand("the edited file would not read back as intended")
	}
	return out, true, nil
}

// imagePredates reports whether a build record's fugaro version is older
// than since: the image holds a binary that does not know the field. A
// missing version is older; a version that is not a release number (a dev
// build) is not judged.
func imagePredates(recordVersion, since string) bool {
	if recordVersion == "" {
		return true
	}
	a, ok := parseNumeric(recordVersion)
	if !ok {
		return false
	}
	b, ok := parseNumeric(since)
	if !ok {
		return false
	}
	return slices.Compare(a, b) < 0
}

func parseNumeric(v string) ([]int, bool) {
	m := versionPrefixRE.FindStringSubmatch(v)
	if m == nil {
		return nil, false
	}
	var n []int
	for _, s := range m[1:] {
		x, _ := strconv.Atoi(s)
		n = append(n, x)
	}
	return n, true
}

// anchorEdit is the gcp_project line's edit of a checkout's fugaro.yaml,
// prepared and not yet written.
type anchorEdit struct {
	path, id string
	old, out []byte
	changed  bool // false: the file already holds the line
}

func (a *anchorEdit) line() string { return "gcp_project: " + a.id }

// customBucketNote is why lc's checkouts get no gcp_project line, or "":
// teammates find the bucket from the line alone, so it is written only for
// the default runs-bucket name.
func customBucketNote(lc *localcfg.Config) string {
	if want := "fugaro-runs-" + lc.GCPProject; lc.RunsBucketName() != want {
		return fmt.Sprintf("gcp_project is not written to fugaro.yaml: shared config needs the default runs-bucket name %s (this installation's is %q)", want, lc.RunsBucketName())
	}
	return ""
}

// prepareAnchor reads the fugaro.yaml of the checkout at root and makes the
// edit that adds lc's gcp_project line (setGCPProjectLine). A file shape the
// edit refuses is a *byHandError, a differing value a user error.
func prepareAnchor(lc *localcfg.Config, root string) (*anchorEdit, error) {
	path := filepath.Join(root, "fugaro.yaml")
	old, err := requireFugaroYAML(path)
	if err != nil {
		return nil, err
	}
	out, changed, err := setGCPProjectLine(old, lc.GCPProject)
	var bh *byHandError
	switch {
	case errors.As(err, &bh):
		return nil, err
	case err != nil:
		return nil, userErr("%v", err)
	}
	return &anchorEdit{path: path, id: lc.GCPProject, old: old, out: out, changed: changed}, nil
}

// anchorGate is the gate the gcp_project edit is offered through, as the facts
// a door holds (F38, R8): the run that writes the line in a checkout has an
// initRun, and `fugaro project repos add` — which offers the same edit in the
// same checkout — has none, so the arms below read these and not a run.
type anchorGate struct {
	// w is where the diff, the gate's own sentence and the line to add go.
	w io.Writer
	// planOnly prints what it would do and writes nothing.
	planOnly bool
	// managed is the run's own gate (initRun.gateStandsIn) and person is
	// initflow.PersonAtTheTerminal of the same run's conditions: together they
	// are the arm that prints the sentence saying why nothing is asked.
	managed, person bool
	// yes is --yes, and interactive whether a person is at the terminal: a
	// session with neither is handed the line to add.
	yes, interactive bool
	// confirm is the door's own confirmation, asked where the arms above did
	// not answer and refusing a coding agent's session.
	confirm func(string) (bool, error)
}

// write is the one write of the line, after the plugin stage's pattern: the
// diff, then --yes writes, a person at the terminal writes having read the
// diff, and anything else leaves the file alone and prints the line to add.
// Nothing is typed for it (T7, docs/no-prompt-policy: the [y/N] this used to
// ask for is gone, and --ask is the flag that puts the question back).
// planOnly prints what it would do and writes nothing. It reports whether
// the file was written; an edit with nothing to change writes nothing and
// prints nothing.
//
// A managed project's own terminal is asked nothing here either (the owner's
// ruling of 2026-11-06): the diff above is the whole of what the owner reads,
// the line to add is not needed because the write is made, and the sentence
// says why. It is read before --yes, so an owner who passed the flag reads the
// managed sentence rather than a line about a flag the project's marks already
// answered for. Nothing else moves: a project that is not managed, a mark that
// did not answer and a coding agent's session keep the arms below exactly as
// they were.
func (g anchorGate) write(a *anchorEdit) (bool, error) {
	if !a.changed {
		return false, nil
	}
	fmt.Fprintf(g.w, "%s\n%s", a.path, lineDiff(string(a.old), string(a.out)))
	addLine := fmt.Sprintf("to let teammates use this installation without setup, add this line to %s: %s (every teammate's CLI and every CI job or pin that runs fugaro against the repository must be on this release before the line is merged: older versions refuse the key as unknown)\n", a.path, a.line())
	switch {
	case g.planOnly:
		fmt.Fprintln(g.w, "  (plan only: fugaro.yaml is not written)")
		return false, nil
	case g.managed && g.person:
		fmt.Fprintf(g.w, "  %s\n", initflow.OwnerProceeded())
	case g.yes:
		fmt.Fprintln(g.w, "  confirmed by this run's own answer")
	case !g.interactive:
		fmt.Fprint(g.w, addLine)
		return false, nil
	default:
		// A person at the terminal is asked nothing (T7): the y/N they used
		// to type is gone, --ask is the flag that puts the question back, and
		// the diff above is what they read.
		ok, err := g.confirm("write this to " + a.path + "?")
		if err != nil {
			return false, err
		}
		if !ok {
			fmt.Fprint(g.w, addLine)
			return false, nil
		}
	}
	if err := writeFileAtomic(a.path, a.out); err != nil {
		return false, err
	}
	fmt.Fprintf(g.w, "Updated %s with gcp_project. Review it with git diff and commit it like any change. Every teammate's CLI and every CI job or pin that runs fugaro against the repository must be on this release before you merge a change that adds gcp_project: older versions refuse the key as unknown.\n", a.path)
	return true, nil
}

// writeAnchor is anchorGate.write with this run's own facts: the arms every
// door of the edit shares, and the one thing a run adds to them — the marks
// (gateStandsIn) and the confirmation that refuses a coding agent's session
// (confirmNow).
func (r *initRun) writeAnchor(a *anchorEdit, env initflow.Env, planOnly bool) (bool, error) {
	return anchorGate{
		w:           r.w,
		planOnly:    planOnly,
		managed:     r.gateStandsIn(),
		person:      initflow.PersonAtTheTerminal(r.conditions()),
		yes:         env.Yes,
		interactive: env.Interactive,
		confirm:     r.confirmNow,
	}.write(a)
}

// fugaroYAMLWithoutRemovedMode is a checkout's fugaro.yaml with the word that
// was a budget mode spliced out of it, and whether the file said it. Nothing
// validates the file here — the word is read out of the bytes
// (localcfg.RemovedBudgetMode, F22) — and a splice the editor refuses leaves the
// bytes as they are and the word in the file, so the reader that asked judges
// them as they always were.
//
// The readers that take it are the update's own, and they take it because the
// update is the one command that has to load a file that still says the word:
// from this release the word is refused by the config's own validation (D3022),
// and a stage that stopped on the line would need a person to commit the
// removal and run `fugaro update` a second time, which the upgrade may never ask
// (CLAUDE.md's HARD RULE). Since U6a of docs/update-from-anywhere the update
// writes no removal: it reads through the word, and the line the repository
// still carries comes back as a notice the owner acts on (repo_notices.go).
// Every other reader of these bytes refuses the word, `fugaro validate` first
// among them, and a run in this repository still halts in its job on the file it
// checks out until the line is gone.
func fugaroYAMLWithoutRemovedMode(data []byte) ([]byte, bool) {
	if _, off := localcfg.RemovedBudgetMode(data); !off {
		return data, false
	}
	out, err := yamledit.RemoveKey(data, []string{"budget", "mode"})
	if err != nil {
		return data, false
	}
	return out, true
}

// updateRemovalKey is the context key theUpdateLeavesTheRemoval installs.
type updateRemovalKey struct{}

// theUpdateLeavesTheRemoval marks every read of a checkout's fugaro.yaml in
// this run as the update's own: the bytes with the dead word spliced out of them
// (fugaroYAMLWithoutRemovedMode). It is installed once, at the door (runInit),
// because the update is the one run that has to read a file that still says the
// word — it reads through it and answers it with a notice (repo_notices.go,
// U6a) — and because the readers of a checkout's file along its way are many
// (the repository and checkout stages, the image refresh, the image check, the
// image stage, the job resolution), so a flag each of them has to remember is a
// flag one of them is found without. Every other door reads the bytes as they
// are and refuses a file that still says the word (D3022): `fugaro validate`, a
// launch, doctor.
func theUpdateLeavesTheRemoval(ctx context.Context) context.Context {
	return context.WithValue(ctx, updateRemovalKey{}, true)
}

// updateLeavesTheRemoval reports whether ctx carries theUpdateLeavesTheRemoval.
func updateLeavesTheRemoval(ctx context.Context) bool {
	on, _ := ctx.Value(updateRemovalKey{}).(bool)
	return on
}

// baseRefReleaseRE is a release base image of one of config.Bases, on any
// host (an unset base is the release's own on ghcr.io, and --image-source
// names another): <host and path>/fugaro-<kind>:<X.Y.Z>, with an optional
// digest, as the whole string.
var baseRefReleaseRE = func() *regexp.Regexp {
	kinds := make([]string, len(config.Bases))
	for i, k := range config.Bases {
		kinds[i] = regexp.QuoteMeta(k)
	}
	return regexp.MustCompile(`\A[^\s@]+/fugaro-(` + strings.Join(kinds, "|") + `):v?([0-9]+\.[0-9]+\.[0-9]+)(?:@sha256:[0-9a-f]{64})?\z`)
}()
