package cli

//fugaro:labels update

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
)

// update_parallel_test.go is UP3's one conditional edge as the update door
// wires it (internal/initflow/graph_test.go holds the schedule itself, on
// stages that are not this door's): the images stage declares no need for the
// installation root when the fingerprint the last converged run stored covers
// the inputs this run would plan (D3464, installationRootCovered), so the
// builds it submits start while the root is being looked at, and it waits for
// the root otherwise.
//
// The two halves are one behavior of one door — the same run, one fact
// different — so they are the two cases of one test rather than two tests that
// could each pass while the pair was wrong: the stored record covers the run,
// and it does not. The verdict is the fingerprint, and not the mere presence of
// a budget database: a settled installation holds one and is covered, and a
// rig one release behind holds one too and is not.

// stageStepOrder is the order `fugaro update`'s own feed opened its stages in,
// read off the --events lines of a run with nothing left to apply: the loop
// opens a stage's step when it starts working on it and opens a wave in the
// order it runs it, so the feed's step lines are the run's execution order.
//
// --events needs --json, and --json runs no step that asks the terminal a
// question, so this is only the settled run: the other case is observed by what
// the run did (submitOrder below), not by what it said it was doing.
func stageStepOrder(t *testing.T, r *convergeRig) []string {
	t.Helper()
	out, errOut, err := executeStdin(t, "aurora\n", "update", "--json", "--events")
	if err != nil {
		t.Fatalf("the update was refused: %v\n%s\n%s", err, out, errOut)
	}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Type  string `json:"type"`
			Stage string `json:"stage"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("the feed's line %q does not decode: %v", line, err)
		}
		if ev.Type == setupEventStep {
			order = append(order, ev.Stage)
		}
	}
	if len(order) == 0 {
		t.Fatalf("the run's feed carries no step line:\n%s", out)
	}
	return order
}

// stageIndex is the position of name in order, or -1.
func stageIndex(order []string, name string) int {
	for i, s := range order {
		if s == name {
			return i
		}
	}
	return -1
}

// markImages appends one line to the rig's terraform log for the images
// stage's own work: the copier it builds (its entry into the registry) and
// every tag the destination registry takes (its submit). The file is the one
// the fake terraform writes its calls to, so submitOrder reads the two halves
// of the order against each other.
func (r *convergeRig) markImages(t *testing.T) {
	t.Helper()
	mark := func(what string) {
		f, err := os.OpenFile(r.log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		line, err := json.Marshal(map[string]string{"images": what})
		if err == nil {
			_, err = f.Write(append(line, '\n'))
		}
		if err != nil {
			t.Error(err)
		}
	}
	prevTag := r.dst.onTag
	r.dst.onTag = func(repo, tag string) {
		if prevTag != nil {
			prevTag(repo, tag)
		}
		mark("copy " + repo + ":" + tag)
	}
	// The rig's own newMirror is the images stage's copier (init_images.go is
	// its only caller), so its construction is where that stage starts.
	prevMirror := newMirror
	newMirror = func(ctx context.Context, lc *localcfg.Config, allow []string) (*mirror.Mirror, error) {
		mark("start")
		return prevMirror(ctx, lc, allow)
	}
	t.Cleanup(func() { newMirror = prevMirror })
}

// submitOrder is what the run did, in the order it did it: every plan the fake
// terraform ran ("plan <root>") and every piece of the images stage's own work
// ("images start", "images copy <repo>:<tag>"), interleaved as one file holds
// them.
func submitOrder(t *testing.T, r *convergeRig) []string {
	t.Helper()
	f, err := os.Open(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 1<<20), 1<<24)
	for s.Scan() {
		var c struct {
			Args   []string `json:"args"`
			Dir    string   `json:"dir"`
			Images string   `json:"images"`
		}
		if err := json.Unmarshal(s.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		switch {
		case c.Images != "":
			out = append(out, "images "+c.Images)
		case len(c.Args) > 0 && c.Args[0] == "plan":
			out = append(out, "plan "+resolvedPath(c.Dir))
		}
	}
	return out
}

// firstImage is the index of the images stage's first piece of work, or -1.
// The history image's early copy (copyHistoryFirst) is left out: it is a tag
// move, not a build, and it runs before the root is planned by design, so it
// is the pair "start" and "copy <history>" that does not count, nor is a start
// that copies nothing.
func firstImage(order []string) int {
	history := "images copy " + initProject + "/fugaro-base/history:"
	for i := 0; i < len(order); i++ {
		if order[i] == "images start" && i+1 < len(order) && strings.HasPrefix(order[i+1], history) {
			i++
			continue
		}
		// pinBaseFirst's read: a mirror opened to verify the base pin before
		// the first plan, with nothing copied or built (D4443).
		if order[i] == "images start" && (i+1 == len(order) || !strings.HasPrefix(order[i+1], "images ")) {
			continue
		}
		if strings.HasPrefix(order[i], "images ") {
			return i
		}
	}
	return -1
}

// index is the first event in order that has prefix, or -1.
func index(order []string, prefix string) int {
	for i, e := range order {
		if strings.HasPrefix(e, prefix) {
			return i
		}
	}
	return -1
}

func TestImagesSubmitFirst(t *testing.T) {
	// The case the whole edge is for: an installation the run before settled,
	// whose stored fingerprint covers exactly the inputs this run would plan,
	// so the builds read what the run already has and start before the
	// installation root is looked at. Nothing is left to apply, so the run
	// confirms nothing and its own feed is the execution order.
	t.Run("the stored fingerprint covers the run", func(t *testing.T) {
		r := newConvergeRig(t, currentNode())
		convergeOn(t, r, nil)
		settle(t, r)

		order := stageStepOrder(t, r)
		images, installation := stageIndex(order, initflow.Images), stageIndex(order, initflow.Installation)
		if images < 0 {
			t.Fatalf("the run opened no %s step: %v", initflow.Images, order)
		}
		if installation < 0 {
			t.Fatalf("the run opened no %s step: %v", initflow.Installation, order)
		}
		if images > installation {
			t.Errorf("the images stage ran at %d and the installation root at %d: a run whose stored fingerprint covers the root's inputs submits its builds before the root is planned\n%v",
				images, installation, order)
		}
	})

	// The other half of the same clause, and the reason the decision is the
	// fingerprint and not the mere record of a budget database: the same rig as
	// the case above, one release behind and never converged here, holds a
	// budget database too — and no stored fingerprint covers the root — so it
	// plans the root before it submits.
	t.Run("no stored fingerprint covers the run", func(t *testing.T) {
		r := newConvergeRig(t, currentNode())
		r.markImages(t)

		convergeOn(t, r, nil)

		order := submitOrder(t, r)
		images, planned := firstImage(order), index(order, "plan "+resolvedPath(r.initRig.root()))
		if images < 0 || planned < 0 {
			t.Fatalf("nothing was submitted (%d) or nothing was planned (%d): %v", images, planned, order)
		}
		if images < planned {
			t.Errorf("the images stage started at %d and the installation root planned at %d: a run whose stored record does not cover the root submits before the root said what its outputs are\n%v",
				images, planned, order)
		}
	})
}
