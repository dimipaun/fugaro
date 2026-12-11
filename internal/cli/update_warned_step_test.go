package cli

//fugaro:labels update

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/report"
)

// TestUpdateTailStepWarned: a tail step that recorded a warning is drawn with
// the warning mark and counted in the closing line; one that did not is not.
func TestUpdateTailStepWarned(t *testing.T) {
	var out bytes.Buffer
	r := &initRun{w: &out, o: &initOptions{door: updateDoor.name},
		rep: report.New(report.Options{Out: &out, Getenv: func(string) string { return "" }, NoColor: true})}
	e := &initEngine{r: r}
	e.tailStep("Warns", func() {
		r.res.Warnings = append(r.res.Warnings, "no write")
		fmt.Fprintln(r.w, "warning: no write")
	})
	e.tailStep("Quiet", func() {})
	o := r.rep.Summary()
	if o.Warned != 1 {
		t.Fatalf("Warned = %d, want 1", o.Warned)
	}
	got := out.String()
	for _, want := range []string{"⚠ Warns", "= Quiet", "1 warned"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}
