package cli

//fugaro:labels update

import (
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestUpdateAskShowsTheDiffBeforeTheQuestion: a stage prints its diff to the
// run's writer, which keeps a plain line off the screen, and --ask then puts the
// question through the command; the diff must be on the screen before it.
func TestUpdateAskShowsTheDiffBeforeTheQuestion(t *testing.T) {
	fakeTerminal(t)
	e, out, _ := screenRun(t)
	r := e.r
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().Bool("ask", false, "")
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("non-interactive", false, "")
	if err := cmd.Flags().Set("ask", "true"); err != nil {
		t.Fatal(err)
	}
	cmd.SetIn(strings.NewReader("y\n"))
	cmd.SetOut(out)
	r.cmd = cmd
	lc := &localcfg.Config{Name: "aurora"}
	err := r.asking(func() error {
		fmt.Fprint(r.w, "  alice/app: published\n")
		c := r.conditions()
		c.Ask, c.Terminal = true, true
		return confirmStageWrite(r.cmd, lc, c, false, false, "this publishes the records")
	})
	if err != nil {
		t.Fatalf("the confirmation failed: %v\n%s", err, out)
	}
	got := out.String()
	diff, confirm := strings.Index(got, "alice/app: published"), strings.Index(got, "CONFIRM")
	if diff < 0 || confirm < 0 || diff > confirm {
		t.Errorf("the diff is not on the screen before the question (diff at %d, CONFIRM at %d):\n%s", diff, confirm, got)
	}
	if strings.Count(got, "alice/app: published") != 1 {
		t.Errorf("the diff is shown more than once:\n%s", got)
	}
}
