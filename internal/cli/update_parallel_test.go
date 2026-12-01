package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
)

// update_parallel_test.go is UP3's one conditional edge as the update door
// wires it (internal/initflow/graph_test.go holds the schedule itself, on
// stages that are not this door's): the images stage declares no need for the
// installation root when the run already holds that root's outputs, so the
// builds it submits start while the root is being looked at, and it waits for
// the root when it does not.
//
// The two halves are one behavior of one door — the same run, one fact
// different — so they are the two cases of one test rather than two tests that
// could each pass while the pair was wrong.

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
func firstImage(order []string) int {
	for i, e := range order {
		if strings.HasPrefix(e, "images ") {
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
	// The case the whole edge is for: a converged installation, whose config
	// carries the root's outputs (its runs bucket, its registry host, its
	// database), so the builds read what the run already has and wait for
	// nothing the installation stage would say.
	t.Run("outputs already held", func(t *testing.T) {
		r := newConvergeRig(t, currentNode())
		r.markImages(t)

		convergeOn(t, r, nil)

		order := submitOrder(t, r)
		images, planned := firstImage(order), index(order, "plan "+resolvedPath(r.initRig.root()))
		if images < 0 {
			t.Fatalf("the images stage did nothing: %v", order)
		}
		if planned < 0 {
			t.Fatalf("the installation root was never planned: %v", order)
		}
		if images > planned {
			t.Errorf("the images stage started at %d and the installation root planned at %d: a converged run waits for a root whose outputs it already holds\n%v",
				images, planned, order)
		}
	})

	// The other half of the same clause: a machine whose config was never
	// written holds none of those outputs, so the builds have nothing to read
	// and the root goes first.
	t.Run("outputs not held yet", func(t *testing.T) {
		r := ownEarlierRig(t)
		r.markImages(t)

		convergeOn(t, r, nil)

		order := submitOrder(t, r)
		images, planned := firstImage(order), index(order, "plan "+resolvedPath(r.initRig.root()))
		if images < 0 || planned < 0 {
			t.Fatalf("nothing was submitted (%d) or nothing was planned (%d): %v", images, planned, order)
		}
		if images < planned {
			t.Errorf("the images stage started at %d and the installation root planned at %d: a run that does not hold the root's outputs submits before the root said what they are\n%v",
				images, planned, order)
		}
	})
}
