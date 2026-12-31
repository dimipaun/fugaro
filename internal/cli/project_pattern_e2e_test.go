package cli

//fugaro:labels project

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// projectDocs is bitbucket.org's repository document: every repository is in
// this one project.
type projectDocs struct{ key, uuid string }

func (p projectDocs) RoundTrip(*http.Request) (*http.Response, error) {
	body, _ := json.Marshal(map[string]any{"project": map[string]any{"key": p.key, "uuid": p.uuid}})
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

// newProjectE2EServer is the shipped service over db, reading bitbucket.org
// through bb.
func newProjectE2EServer(t *testing.T, auth *credsvc.Authenticator, db *rtdb.Client, bb projectDocs, now time.Time) *credsvc.Server {
	t.Helper()
	client := &http.Client{Transport: bb}
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth:     auth,
		Bundles:  &credsvc.BundleLoader{Source: e2eBundle{[]byte(config.BitbucketSecret + ": " + e2eValue(t, "bitbucket") + "\n")}},
		Policy:   credsvc.RTDBPolicy{DB: db},
		Selector: credsvc.NewBitbucketTokenStore(&creds.RTDBStore{DB: db}, client),
		State:    &creds.RTDBStore{DB: db},
		Kills:    credsvc.RTDBKills{DB: db},
		Holds:    credsvc.RTDBHolds{DB: db},
		DB:       db, Probes: db, Client: client,
		Slips:    &creds.RTDBStore{DB: db},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		AuditLog: slog.NewTextHandler(io.Discard, nil),
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// The shipped service over one published node, asked by the CLI's launch check
// and by a run's client: bitbucket/<ws>/core/* admits a repository of project
// core and refuses one of project archive, or of a new project under the old
// key. The runner's own decision over the run route's answer is pinned in
// internal/runner (TestRunnerAdmitsByProject, TestChoiceHoldsPins).
func TestProjectPatternEndToEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		bb projectDocs
		ok bool
	}{
		"project core":    {projectDocs{"CORE", "{p1}"}, true},
		"project archive": {projectDocs{"ARCHIVE", "{p9}"}, false},
		"the key reused":  {projectDocs{"CORE", "{p9}"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			lb := newLaunchBudget(t, "enforce")
			publishPolicy(t, lb, `{"version":16,"allow_repos":["bitbucket/workspace-a/core/*"],
				"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/*"]},
				"bitbucket_project_pins":{"workspace-a%2Fcore":"{p1}"}}`)
			db, err := rtdb.New(lb.db.URL, rtdb.Auth{IDToken: func() string { return "" }})
			if err != nil {
				t.Fatal(err)
			}
			service := newE2EService(t, "the installation's credentials service", newE2ESide(t, "the installation's"))
			google, now := newE2EGoogle(t), time.Now()
			auth, err := credsvc.NewAuthenticator(credsvc.AuthConfig{
				Project: keyE2EProject, FirebaseProject: keyE2EFirebase, GCPProject: keyE2EFirebase,
				Audience: service.address(), Keys: google.runs, JobKeys: google.jobs,
				PersonAccounts: []string{accessOperator}, Outcomes: credsvc.RTDBOutcomes{DB: db},
				Now: func() time.Time { return now },
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := newProjectE2EServer(t, auth, db, tc.bb, now)
			service.answers(srv)
			google2 := func(k *e2eKey, claims map[string]any) string {
				maps.Copy(claims, map[string]any{"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix()})
				return k.sign(t, claims)
			}
			idToken := func(email string) func(context.Context) (string, error) {
				tok := google2(google.jobs, map[string]any{"iss": "https://accounts.google.com", "aud": service.address(),
					"sub": email, "email": email, "email_verified": true})
				return func(context.Context) (string, error) { return tok, nil }
			}

			was := personProjects
			personProjects = func(*localcfg.Config) (creds.PersonProjectsClient, error) {
				return &creds.ServicePersonProjects{URL: service.address(), IDToken: idToken(accessOperator)}, nil
			}
			t.Cleanup(func() { personProjects = was })
			var warn bytes.Buffer
			_, spec := proxiedLaunchSpec()
			slug := mustSlug("bitbucket", proxiedRepo)
			err = launchPolicyGates(context.Background(), fileEnv(t, lb.cloudFixture), slug, spec, "app", false, false, &warn)
			// A note would mean the check was left to the service, not made.
			if (err == nil) != tc.ok || warn.Len() != 0 {
				t.Errorf("the launch check = %v, %q; want admitted %v", err, warn.String(), tc.ok)
			}

			uid := "r~" + slug + "~" + keyE2ERun
			claims := map[string]any{"aud": keyE2EFirebase, "iss": "https://securetoken.google.com/" + keyE2EFirebase,
				"sub": uid, "user_id": uid, "fs": slug, "fr": keyE2ERun, "frp": projectCanon, "fp": keyE2EProject,
				"fb": "fugaro/" + keyE2ERun, "fx": now.Add(time.Hour).UnixMilli()}
			maps.Copy(claims, pjClaims("web", projectCanon))
			run := google2(google.runs, claims)
			ans, err := (&creds.ServiceRunProjects{URL: service.address(), Job: keyE2EJobName,
				IDToken: idToken(credsvc.ProfileJobAccount(keyE2EFirebase)), RunIDToken: func() string { return run }}).RunProjects(context.Background())
			want := creds.RepositoryProject{Repository: projectCanon, Key: tc.bb.key, UUID: tc.bb.uuid}
			if err != nil || len(ans.Repositories) != 1 || ans.Repositories[0] != want {
				t.Errorf("the run route = %+v, %v; want %+v", ans, err, want)
			}
		})
	}
}
