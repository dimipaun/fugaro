package cli

//fugaro:labels update

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestUpdateRebuildsTheCatalogAfterTheCredentialsService: the rebuild's
// credential step calls the credentials service, which one release behind
// cannot read the policy this release published, so the rebuild runs after the
// service is moved onto this release and one update converges.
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
	service := strings.Index(out, "Updating the credentials service")
	rebuild := strings.Index(out, "rebuilt 1 catalog image(s)")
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
	for _, step := range []string{"Raising the required CLI version", "Migrating the repository settings", "Updating the checkout"} {
		if !strings.Contains(out, step) {
			t.Errorf("%q did not run after the failed rebuild:\n%s", step, out)
		}
	}
}
