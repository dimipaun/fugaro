package cli

//fugaro:labels run

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

var pinnedInput = task.PublicationInput{Name: "lib", Version: "1.2.3-rc.1", Run: upID, Repo: "acme/lib", PR: 4}

// followUpInputs follows up PR 7, whose root run recorded bumped and whose
// newer run took pinnedInput and recorded nothing.
func followUpInputs(t *testing.T, bumped ...runstore.Bump) []task.PublicationInput {
	t.Helper()
	f := seedBumpedChain(t, pinnedInput, bumped...)
	if _, _, err := execute(t, followUpArgs...); err != nil {
		t.Fatal(err)
	}
	return readSpec(t, f, fuID).PublicationInputs
}

var followUpArgs = []string{"run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"}

// seedBumpedChain seeds that chain; laterInput is what the newer run took.
func seedBumpedChain(t *testing.T, laterInput task.PublicationInput, bumped ...runstore.Bump) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	const laterID = "20261018-130000-cdef"
	root := firstRunSpec(rootID)
	root.PublicationInputs = []task.PublicationInput{pinnedInput}
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	rec.Bumped = bumped
	writeRecord(t, f, rootID, rec)
	later := followUpSpec(laterID, rootID, rootID, 7)
	later.PublicationInputs = []task.PublicationInput{laterInput}
	later.Title = "Rename x"
	seedSpec(t, f, later, false)
	rec = prRecord(laterID, "", 7, 1)
	rec.Branch = "fugaro/" + rootID
	rec.StartedAt = time.Now().Add(-48 * time.Hour)
	writeRecord(t, f, laterID, rec)
	return f
}

func TestFollowUpTakesBumpedVersion(t *testing.T) {
	got := followUpInputs(t, runstore.Bump{Name: "lib", From: "1.2.3-rc.1", To: "1.2.3", By: runstore.BumpByReleased})
	if len(got) != 1 || got[0].Version != "1.2.3" {
		t.Fatalf("inputs = %v", got)
	}
}

func TestFollowUpDropsBumpedPR(t *testing.T) {
	got := followUpInputs(t, runstore.Bump{Name: "lib", From: "1.2.3-rc.1", By: runstore.BumpByAgent})
	want := pinnedInput
	want.PR = 0
	if !slices.Equal(got, []task.PublicationInput{want}) {
		t.Fatalf("inputs = %v", got)
	}
}

func TestFollowUpKeepsInputWithoutBump(t *testing.T) {
	got := followUpInputs(t, runstore.Bump{Name: "other", From: "1", To: "2", By: runstore.BumpByReleased})
	if !slices.Equal(got, []task.PublicationInput{pinnedInput}) {
		t.Fatalf("inputs = %v", got)
	}
}

func TestFollowUpKeepsNewerPinAfterBump(t *testing.T) {
	newer := pinnedInput
	newer.Version, newer.PR = "1.3.0-rc.1", 9
	f := seedBumpedChain(t, newer, runstore.Bump{Name: "lib", From: "1.2.3-rc.1", To: "1.2.3", By: runstore.BumpByReleased})
	if _, _, err := execute(t, followUpArgs...); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).PublicationInputs; !slices.Equal(got, []task.PublicationInput{newer}) {
		t.Fatalf("inputs = %v", got)
	}
}

func TestFollowUpIgnoresInvalidBumpTo(t *testing.T) {
	got := followUpInputs(t, runstore.Bump{Name: "lib", From: "1.2.3-rc.1", To: "not a version", By: runstore.BumpByReleased})
	want := pinnedInput
	want.PR = 0
	if !slices.Equal(got, []task.PublicationInput{want}) {
		t.Fatalf("inputs = %v", got)
	}
}

func TestFollowUpRefusesUnreadBumpRecord(t *testing.T) {
	seedBumpedChain(t, pinnedInput)
	old := readRunRecord
	readRunRecord = func(context.Context, *runstore.Store) (*runstore.Record, error) { return nil, errors.New("boom") }
	t.Cleanup(func() { readRunRecord = old })
	_, _, err := execute(t, followUpArgs...)
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "for its bumps") {
		t.Fatalf("err = %v", err)
	}
}
