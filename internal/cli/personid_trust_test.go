package cli

//fugaro:labels personid

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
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

	i := &launchIssuer{service: fenceOwnAddress, now: time.Now(), identity: func(context.Context, string) (personMint, error) {
		t.Error("the launch minted an identity")
		return personMint{}, os.ErrPermission
	}}
	if _, err := i.askRetry(t.Context(), identitywire.TicketRequest{}); err == nil || ExitCode(err) != ExitUserError {
		t.Errorf("a launch: %v, want the refusal at once", err)
	}
	if _, _, err := executeStdin(t, "a-fixture-value\n", "creds", "set", "anthropic-api-key"); err == nil || !strings.Contains(err.Error(), "only this checkout names GCP project proj-1234") {
		t.Errorf("creds set: %v, want the refusal", err)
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

// A local config makes a project a known one, so update writes none for a
// second project on a checkout's word.
func TestUpdateTakesNoSecondProjectFromACheckout(t *testing.T) {
	firstRunEnv(t)
	t.Cleanup(checkoutNamedProjects.Clear)
	writeProject(t, "borealis", "other-proj")
	testutil.IsolateGit(t)
	testutil.Git(t, ".", "init", "-q")
	if err := os.WriteFile("fugaro.yaml", []byte("version: 2\nproject: aurora\ngcp_project: aurora-gcp-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noTerminal(t)
	oldFetch, oldOwned := sharedFetch, ownedInstallationName
	t.Cleanup(func() { sharedFetch, ownedInstallationName = oldFetch, oldOwned })
	sharedFetch = func(_ context.Context, _ func(string) string, _ time.Time, name, gcp string) (*localcfg.Config, string, error) {
		return &localcfg.Config{Name: name, GCPProject: gcp, Region: "europe-west4"}, "", nil
	}
	ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return "aurora", nil }
	gather := func(o initOptions) error {
		o.door = updateDoor.name
		r := &initRun{o: &o, w: io.Discard, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		return r.gatherInputs(t.Context())
	}
	if err := gather(initOptions{}); err == nil || !strings.Contains(err.Error(), "only this checkout names GCP project aurora-gcp-1") {
		t.Errorf("err = %v, want the refusal", err)
	}
	if err := gather(initOptions{cloud: cloudOptions{gcpProject: "aurora-gcp-1"}}); err != nil {
		t.Errorf("the person named the project: %v", err)
	}
}

// A --config selection is remembered, so a later checkout-named project is not
// this machine's first (#7291).
func TestAConfigFlagProjectIsRecorded(t *testing.T) {
	teammateRig(t, fenceOwnAddress, false)
	path := filepath.Join(t.TempDir(), "mine.yaml")
	if err := os.WriteFile(path, []byte("version: 2\nname: aurora\ngcp_project: other-proj\nregion: europe-west4\nruns_bucket: fugaro-runs-x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := selectWith(t.Context(), cloudOptions{config: path}, nil, false, ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := localcfg.TokenProjectTrusted(os.Getenv, "proj-1234"); err != nil || ok {
		t.Errorf("a second project: trusted = %v, %v; want false", ok, err)
	}
}
