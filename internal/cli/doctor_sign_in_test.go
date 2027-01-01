package cli

//fugaro:labels doctor,login

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

func noGoogleLoginHere(t *testing.T) {
	t.Helper()
	old := findGoogleLogin
	t.Cleanup(func() { findGoogleLogin = old })
	findGoogleLogin = func(context.Context) error { return errNoGoogleLogin }
}

func TestDoctorSignIn(t *testing.T) {
	for name, tc := range map[string]struct {
		signedIn, gcloud, refused, down, admin bool
		ok                                     bool
		problem, command                       string
	}{
		"signed in":                       {signedIn: true, ok: true, problem: "signed in to belong as ana@example.com (operator) with fugaro login"},
		"signed in, and gcloud":           {signedIn: true, gcloud: true, ok: true, problem: "signed in to belong as ana@example.com (operator) with fugaro login"},
		"the session is over":             {signedIn: true, refused: true, problem: "your sign-in to belong has ended", command: "run `fugaro login`"},
		"the service is not there":        {signedIn: true, down: true, problem: "your sign-in to belong could not be renewed"},
		"neither":                         {problem: "this computer is not signed in to belong", command: "run `fugaro login`"},
		"neither, on an admin's computer": {admin: true, problem: "this computer is not signed in to belong", command: "run `gcloud auth application-default login`"},
		"gcloud alone":                    {gcloud: true},
	} {
		t.Run(name, func(t *testing.T) {
			lc, svc, _ := seamWorld(t)
			noGoogleLoginHere(t)
			if tc.refused || tc.down {
				svc.lifetime = 0 // so the first call has to renew
			}
			if tc.signedIn {
				seamSignIn(t)
			}
			if tc.gcloud {
				seamGcloudLogin(t)
			}
			svc.refused = tc.refused
			ctx := t.Context()
			if tc.down {
				c, cancel := context.WithCancelCause(ctx)
				cancel(errors.New("down"))
				ctx = c
			}
			if tc.admin {
				lc.Terraform.StateBucket = "fugaro-tfstate-" + lc.GCPProject
			}
			registerSession(lc)
			c := doctorSignInCheck(ctx, lc)
			if tc.problem == "" {
				if c != nil {
					t.Fatalf("doctor reports a sign-in for a gcloud login: %+v", c)
				}
				return
			}
			if c == nil || c.OK != tc.ok || !strings.HasPrefix(c.Problem, tc.problem) || doctorShortFix(*c) != tc.command {
				t.Errorf("doctor says %+v with command %q", c, doctorShortFix(*c))
			}
			if tc.signedIn && strings.Contains(c.Problem+c.Fix, "gcloud") {
				t.Errorf("doctor asks for gcloud: %+v", c)
			}
			if got := doctorShortProblem(*c); got != firstSentence(c.Problem) {
				t.Errorf("the screen says %q", got)
			}
		})
	}
}

func TestDoctorStopsWithNoSignIn(t *testing.T) {
	seamWorld(t)
	noGoogleLoginHere(t)
	t.Chdir(t.TempDir())
	path, err := localcfg.ProjectPath(os.Getenv, "belong")
	if err != nil {
		t.Fatal(err)
	}
	doc := "version: 1\nname: belong\ngcp_project: " + seamProject + "\nregion: us-east5\nruns_bucket: fugaro-runs-" + seamProject + "\n" +
		"credentials_service: { url: " + pairInviteCredentialsURL + " }\n"
	if err := localcfg.WriteConfigFile(path, []byte(doc)); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "doctor", "--json")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("doctor with no sign-in ended with %v", err)
	}
	var o doctorOutput
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatal(err)
	}
	c, ok := doctorCheckByID(o.Checks, doctorSignInID)
	if !ok || c.OK || c.Command != "run `fugaro login`" || c.Audience != doctorAudienceEveryone || o.OK {
		t.Errorf("the finding is %+v", c)
	}
	if o.Project == nil || o.Project.GCPProject != seamProject {
		t.Errorf("the document names project %+v", o.Project)
	}
}
