package cli

//fugaro:labels update

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// TestUpdateRebuildsTheCatalogAfterTheCredentialsService: a rebuild the run
// did not submit early (this rig's service has no address) runs after the
// credentials service is moved onto this release, because its credential step
// calls that service and one a release behind cannot read the policy.
func TestUpdateRebuildsTheCatalogAfterTheCredentialsService(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update failed (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Fatalf("rebuilt %q, want server", got)
	}
	// A step that changed nothing is on the screen only as the log's line.
	logged := out[strings.Index(out, "\nLog: "):]
	service := strings.Index(logged, " credentials-service")
	rebuild := strings.LastIndex(logged, "rebuilt 1 catalog image(s)")
	if service < 0 || rebuild < 0 || rebuild < service {
		t.Errorf("the catalog was rebuilt before the credentials service step (service at %d, rebuild at %d):\n%s", service, rebuild, out)
	}
}

// TestUpdateRunsTheOtherStepsWhenTheCatalogRebuildFails: a rebuild that fails
// ends the update as a failed step, after every step that does not need it ran.
func TestUpdateRunsTheOtherStepsWhenTheCatalogRebuildFails(t *testing.T) {
	catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	catalogRebuild = func(*cobra.Command, string, imageBuildOptions) error { return errors.New("build refused") }

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a failed rebuild ended the update clean:\n%s", out)
	}
	if !strings.Contains(out+errOut, "run "+selfCommand()+" update again") {
		t.Errorf("the failure names no command to rerun:\n%s\n%s", out, errOut)
	}
	// A step that changed nothing is the log's line, under its ID.
	for _, step := range []string{initflow.VersionStamp, initflow.Lift, initflow.Checkout} {
		if !strings.Contains(out, step) {
			t.Errorf("%q did not run after the failed rebuild:\n%s", step, out)
		}
	}
}
