package cli

//fugaro:labels personid

import (
	"strings"
	"testing"
)

// The checkout names proj-1234 and nothing else does (#6691).
func TestACheckoutAloneSendsNoTokenToASecondProject(t *testing.T) {
	teammateRig(t, fenceOwnAddress, false)
	writeProject(t, "borealis", "other-proj")
	personADCDocumentStub(t, "")
	gcloud := (&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)
	mint := func() error {
		_, err := personIdentity(t.Context(), fenceOwnAddress, "a test asks")
		return err
	}
	list := func(args ...string) {
		t.Helper()
		if _, errOut, err := execute(t, append([]string{"runs", "ls"}, args...)...); err != nil {
			t.Fatalf("runs ls %v: %v\n%s", args, err, errOut)
		}
	}

	list()
	err := mint()
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro runs ls --gcp-project proj-1234") {
		t.Fatalf("err = %v, want a refusal naming the command that trusts the project", err)
	}
	if len(gcloud.args) != 0 {
		t.Errorf("gcloud was run before the refusal: %v", gcloud.args)
	}

	list("--gcp-project", "proj-1234")
	if err := mint(); err != nil {
		t.Errorf("the person named the project, and the mint was refused: %v", err)
	}
}

func TestATeammatesFirstProjectNeedsNoSetup(t *testing.T) {
	teammateRig(t, fenceOwnAddress, false)
	personADCDocumentStub(t, "")
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)
	if _, errOut, err := execute(t, "runs", "ls"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if _, err := personIdentity(t.Context(), fenceOwnAddress, "a test asks"); err != nil {
		t.Error(err)
	}
}
