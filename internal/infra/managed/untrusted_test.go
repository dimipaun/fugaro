package managed

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
	storage "google.golang.org/api/storage/v1"
)

// The two boundaries this file is about are the reads (IsManaged,
// ReadBudgetAnswer) and the writes (WriteMarker, WriteFlag) of this package:
// each answers with a sentence a caller prints and with an
// error, and both carry text that is not this program's — a project name out of
// a configuration, a bucket name, the content of the object, and an API's own
// words about a request that failed (a 5xx body, a proxy's page). Every one of
// them is bounded at the boundary (safetext.Field, safetext.FieldErr) so that
// no caller has to remember, and this file feeds each boundary the four classes
// of hostile text and reads the answer back.
//
// The values are the same four internal/managed's refusals are tested with: an
// escape sequence, a bidi override that rewrites what the line says, a newline
// that would forge a line of this program's output, and ten thousand characters
// that push the sentence off the screen.

func hostileValues() map[string]string {
	return map[string]string{
		"C1 CSI":        string(rune(0x9b)) + "31mred",
		"bidi override": "a" + string(rune(0x202e)) + "gnp.exe",
		"newline":       "backend error\n  and a forged line",
		"10k":           strings.Repeat("x", 10000),
	}
}

// bounded fails when s carries a C1 control, a bidi override, a C0 control but
// a newline, more than lines lines, or the 10k value unbounded.
func bounded(t *testing.T, what, s string, lines int) {
	t.Helper()
	for _, r := range s {
		if (r >= 0x80 && r <= 0x9f) || r == 0x202e || (r < 0x20 && r != '\n') {
			t.Errorf("%s carries %U:\n%q", what, r, s)
		}
	}
	if n := strings.Count(s, "\n") + 1; n > lines {
		t.Errorf("%s is %d lines, want at most %d:\n%q", what, n, lines, s)
	}
	if strings.Contains(s, strings.Repeat("x", 600)) {
		t.Errorf("%s carries the 10k value unbounded (%d bytes)", what, len(s))
	}
}

// hostileMarkerRead is a managed world whose marker read fails with a body that
// is not one line: the one place a control character really arrives here (a 5xx
// body, or a proxy's), and the row the bound is proved on.
func hostileMarkerRead(t *testing.T, body string) (*storage.Service, *crm.Service) {
	t.Helper()
	s, f, c, _ := managedWorld(t)
	f.Put(testBucket, MarkerObject, []byte(markerJSON))
	f.RefusePath(MarkerObject, http.StatusInternalServerError, "INTERNAL", "", body)
	return s, c
}

// TestTheReadsReasonAndItsErrorAreBounded: the reason a caller prints and the
// error beside it, from both reads of the same fact.
func TestTheReadsReasonAndItsErrorAreBounded(t *testing.T) {
	ctx := context.Background()
	for name, v := range hostileValues() {
		t.Run(name, func(t *testing.T) {
			s, c := hostileMarkerRead(t, "backend error"+v)
			ok, reason, err := IsManaged(ctx, s, c, testFugaroProject, testProject)
			if ok {
				t.Fatal("a marker that reads as managed turns the confirmations off")
			}
			if err == nil {
				t.Fatal("the API did not answer, and the caller was not told the read failed")
			}
			bounded(t, name+" in IsManaged's reason", reason, 1)
			bounded(t, name+" in IsManaged's error", err.Error(), 1)
			// The chain survives the bound: a caller that reads the API's own
			// error out of it (the status, the reason) still can.
			var ge *googleapi.Error
			if !errors.As(err, &ge) || ge.Code != http.StatusInternalServerError {
				t.Errorf("the API's error is no longer readable through the bound: %v", err)
			}

			s, c = hostileMarkerRead(t, "backend error"+v)
			a, err := ReadBudgetAnswer(ctx, s, c, testFugaroProject, testProject)
			if err == nil {
				t.Fatal("the API did not answer, and the budget read was not told")
			}
			bounded(t, name+" in ReadBudgetAnswer's reason", a.Reason, 1)
			bounded(t, name+" in ReadBudgetAnswer's error", err.Error(), 1)
		})
	}
}

// TestTheWritesRefusalIsBounded: the marker write's own refusal, which names
// the project it was asked to mark and the project the run created — both out
// of the caller's configuration, and one of them is repeated.
func TestTheWritesRefusalIsBounded(t *testing.T) {
	for name, v := range hostileValues() {
		t.Run(name, func(t *testing.T) {
			s, _, _, _ := managedWorld(t)
			err := WriteMarker(context.Background(), s, testBucket, v, testFugaroProject, testProjectNumber, nil)
			if err == nil {
				t.Fatal("a marker for a project this run did not create was written")
			}
			bounded(t, name+" in WriteMarker's refusal", err.Error(), 1)
		})
	}
	// And the caller's own name in the bucket mismatch, which the write reads
	// out of the cloud before it refuses.
	s, f, _, _ := managedWorld(t)
	f.AddBucket(testBucket, testProjectNumber+1, testManaged)
	err := WriteMarker(context.Background(), s, testBucket, testFugaroProject, testFugaroProject, testProjectNumber, nil)
	if err == nil {
		t.Fatal("a bucket that is not the project's own was believed")
	}
	bounded(t, "the bucket mismatch's refusal", err.Error(), 1)
}

// TestTheFlagsWriteErrorIsBounded: WriteFlag is the owner-run flag's writer
// (Task 6.1), and like WriteMarker its error carries the bucket's name, the
// project and an API's own words about a read that failed — the marker read it
// makes before it writes — all of which `fugaro managed flag` prints. The bound
// is on the message alone: ErrRefused is still matched through it.
func TestTheFlagsWriteErrorIsBounded(t *testing.T) {
	ctx := context.Background()
	budget := Budget{Amount: 50, Currency: "USD"}
	for name, v := range hostileValues() {
		t.Run(name+" in the read's error", func(t *testing.T) {
			s, f := newStorage(t)
			f.AddBucket(testBucket, testProjectNumber, testManaged)
			f.RefusePath(MarkerObject, http.StatusInternalServerError, "INTERNAL", "", "backend error"+v)
			_, err := WriteFlag(ctx, s, testBucket, testProject, testProjectNumber, budget)
			if err == nil {
				t.Fatal("the marker read failed, and the flag was written anyway")
			}
			bounded(t, name+" in WriteFlag's error", err.Error(), 1)
		})
		t.Run(name+" in the project", func(t *testing.T) {
			_, err := WriteFlag(ctx, nil, testBucket, v, testProjectNumber, budget)
			if err == nil {
				t.Fatal("a flag with no storage client was written")
			}
			if !errors.Is(err, ErrRefused) {
				t.Errorf("the bound hid the refusal's identity: %v", err)
			}
			bounded(t, name+" in WriteFlag's refusal", err.Error(), 1)
		})
	}
}

// TestTheLabelsWritersErrorsAreBounded: WriteManagedLabel (the creating run,
// Task 3.0) and WriteManagedLabelForFlag (the owner's flag, Task 6.1) are the
// two hands a project's label is written by, and both end in the same write
// WriteMarker's does. Their errors carry text that is not this program's — the
// project name out of a configuration and the words of a Resource Manager
// answer about a request that failed — and the caller prints them: `fugaro
// update` puts the warning in its output and in res.Warnings on exactly the
// branch where the label write failed, and `fugaro managed flag` prints its
// own. So both are bounded like every sibling writer, and the bound is on the
// message alone.
func TestTheLabelsWritersErrorsAreBounded(t *testing.T) {
	ctx := context.Background()
	for name, v := range hostileValues() {
		t.Run(name+" in the creation write's refusal", func(t *testing.T) {
			// The refusal names the project it was asked to label and the one
			// the run created; the first is the caller's own value.
			err := WriteManagedLabel(ctx, nil, testFugaroProject, v+"\n  and a forged line")
			if err == nil {
				t.Fatal("a label for a project this run did not create was written")
			}
			bounded(t, name+" in WriteManagedLabel's refusal", err.Error(), 1)
		})
		t.Run(name+" in the flag's write error", func(t *testing.T) {
			// The flag's gate is the command's, so this is reached with the
			// operator's value as the project: the read names it and the API's
			// 5xx body is what arrives in the error.
			c, cf := newCRM(t)
			cf.AddProject(testProject, testProjectNumber)
			cf.FailGet(testProject, http.StatusInternalServerError, "INTERNAL", "backend error"+v)
			err := WriteManagedLabelForFlag(ctx, c, testProject)
			if err == nil {
				t.Fatal("the project read failed, and the label was written anyway")
			}
			bounded(t, name+" in WriteManagedLabelForFlag's error", err.Error(), 1)
		})
		t.Run(name+" in the label write's project", func(t *testing.T) {
			// The same write with no client at all: the sentence names the
			// project before anything is read, and that name is the caller's.
			err := WriteManagedLabel(ctx, nil, v, v)
			if err == nil {
				t.Fatal("a label with no Resource Manager client was written")
			}
			bounded(t, name+" in WriteManagedLabel's refusal", err.Error(), 1)
		})
	}
	// And the API's own words are what reaches the sentence, not the caller's:
	// the failing read above carries the hostile value in its body too.
	c, cf := newCRM(t)
	cf.AddProject(testProject, testProjectNumber)
	cf.FailGet(testProject, http.StatusInternalServerError, "INTERNAL", "backend error\n  and a forged line")
	err := WriteManagedLabel(ctx, c, testProject, testProject)
	if err == nil {
		t.Fatal("the project read failed, and the label was written anyway")
	}
	bounded(t, "the API's body in WriteManagedLabel's error", err.Error(), 1)
	// The bound is on the message: the typed error inside it is still reachable.
	var ge *googleapi.Error
	if !errors.As(err, &ge) {
		t.Errorf("the bound hid the API error: %v", err)
	}
}
