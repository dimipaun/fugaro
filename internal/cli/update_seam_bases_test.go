package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestBulkEnrolmentRunsTheStagesOnTheJoinedFile: the stages' base is the file
// with its local half joined in.
func TestBulkEnrolmentRunsTheStagesOnTheJoinedFile(t *testing.T) {
	names := []string{"github/owner/repo-b", "github/owner/repo-c"}
	w := newBulkWorld(t, names...)
	addLocalKeys(t, w.cfg, "commit_name: Local Me\n")
	var got []byte
	was := bulkRunStages
	bulkRunStages = func(ctx context.Context, cmd *cobra.Command, run *stepRun, lc *localcfg.Config, path string, old, before []byte, noCheckout bool) (map[string]initflow.StageResult, error) {
		got = old
		return was(ctx, cmd, run, lc, path, old, before, noCheckout)
	}
	t.Cleanup(func() { bulkRunStages = was })
	if out, _, err := w.bulk(t, names...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := readJoined(t, w.cfg); !bytes.Contains(got, []byte("commit_name: Local Me")) || len(got) == 0 {
		t.Errorf("the stages' base lacks the local half:\n%s\nfile:\n%s", got, want)
	}
}
