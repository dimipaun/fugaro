package cli

//fugaro:labels user

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// linkWorld is the service a deployment builds over the database the commands
// write, and a run on github/acme/app that asks it.
type linkWorld struct {
	*rsE2EWorld
	ask *creds.ServiceFollowUpTrust
}

// standLinkWorld takes the configuration from credentialsServiceConfig and
// replaces only what would reach Google or a code host, so a reader that
// function stops wiring fails these tests.
func standLinkWorld(t *testing.T, db *gcpfake.RTDB, people ...string) *linkWorld {
	t.Helper()
	var node any
	if err := json.Unmarshal([]byte(rsE2EPolicyNode()), &node); err != nil {
		t.Fatal(err)
	}
	db.Set(projectpolicy.PathShared(), node)
	client, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	fakeCredentialsService(t)
	credentialsTest.database = func(context.Context, string, oauth2.TokenSource) (*rtdb.Client, error) { return client, nil }
	cfg, err := credentialsServiceConfig(t.Context(), func(name string) string {
		if name == envGitHubAppIDs {
			return `[{"repo":"` + rsE2EAppRepo + `","app_id":"4242"}]`
		}
		return credentialsServeEnv[name]
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	w := &linkWorld{rsE2EWorld: &rsE2EWorld{t: t, db: client, google: newE2EGoogle(t), now: time.Now(), side: newE2ESide(t, "installation")}}
	cfg.Auth, err = credsvc.NewAuthenticator(credsvc.AuthConfig{
		Project: "aurora", FirebaseProject: "proj-1234", GCPProject: "proj-1234", Audience: w.svcAddress(),
		PersonAccounts: people, Keys: w.google.runs, JobKeys: w.google.jobs, Outcomes: credsvc.RTDBOutcomes{DB: client},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Bundles = &credsvc.BundleLoader{Source: e2eBundle{doc: w.side.bundle()}}
	cfg.Client = w.side.outside.client()
	cfg.AuditLog, cfg.Log = slog.NewTextHandler(io.Discard, nil), slog.New(slog.DiscardHandler)
	srv, err := credsvc.NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.answers(srv)

	run := rsE2ERun{slug: w.appSlug(), repo: w.appCanonical(), run: computeRunID(time.Now(), "aa11"),
		claims: rsE2ECodeClaims(rsE2EWorkflow, gcp.ProfileJobName(rsE2EAppProfile, rsE2EEntry))}
	w.ask = &creds.ServiceFollowUpTrust{
		URL: w.svcAddress(), Job: rsE2EJobName, HTTP: w.svc.srv.Client(),
		IDToken:    func(context.Context) (string, error) { return w.jobToken(), nil },
		RunIDToken: func() string { return w.runToken(run) },
	}
	return w
}

// wantCounts asks as a run does about 1001, and about 1009, which nobody links.
func (w *linkWorld) wantCounts(t *testing.T, when string, isLinked, counts bool) {
	t.Helper()
	ans, err := w.ask.FollowUpTrust(t.Context(), []string{"1009", "1001"})
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	only := func(is bool) []string {
		if is {
			return []string{"1001"}
		}
		return nil
	}
	if !slices.Equal(ans.Linked, only(isLinked)) || !slices.Equal(ans.Trusted, only(counts)) {
		t.Errorf("%s: linked %v and trusted %v, want 1001 linked %v, trusted %v", when, ans.Linked, ans.Trusted, isLinked, counts)
	}
}

func TestALinkCountsAndARevokeEndsIt(t *testing.T) {
	must := func(t *testing.T, args ...string) {
		t.Helper()
		if out, errOut, err := userCommand(t, args...); err != nil {
			t.Fatalf("user %v: %v\n%s%s", args, err, out, errOut)
		}
	}

	t.Run("installation", func(t *testing.T) {
		db := linkRig(t, nil)
		w := standLinkWorld(t, db)
		w.wantCounts(t, "before anything", false, false)
		must(t, "link", linkAna, "--github", "1001")
		w.wantCounts(t, "linked, with no role", true, false)
		must(t, "grant", linkAna, "--role", "operator", "--scope", pickApp)
		w.wantCounts(t, "linked and granted", true, true)
		must(t, "revoke", linkAna, "--role", "operator", "--scope", pickApp)
		w.wantCounts(t, "revoked", true, false)
	})

	// The workspace's commands reach the member's own database through its state.
	t.Run("linked project", func(t *testing.T) {
		stubSelfCommand(t)
		r, db := userPairRig(t, userPairLists{}, userStored(t, linkAdmin, accesslib.RoleAdmin, "project"))
		r.appendConfig(t, wu18Pin("workspace-alpha", "ws-project-alpha"))
		userPairAs(t, linkAdmin)
		var mirror any
		if err := json.Unmarshal(wu4Mirror(t, workspace.MirrorEntry{Address: strings.TrimPrefix(linkAna, "user:"), Kind: workspace.KindHuman}), &mirror); err != nil {
			t.Fatal(err)
		}
		db.Set(workspace.PathMemberMirror, mirror)
		ops := linkMemberOps(t, db)
		w := standLinkWorld(t, db)

		must(t, "link", linkAna, "--github", "1001")
		w.wantCounts(t, "linked, with no role", true, false)
		pair := []string{strings.TrimPrefix(linkAna, "user:"), initProject, "operator", "--scope", pickApp}
		if out, errOut, err := userCommandOn(t, newWorkspaceUserGrantCmd(ops), pair...); err != nil {
			t.Fatalf("workspace user grant: %v\n%s%s", err, out, errOut)
		}
		w.wantCounts(t, "linked and granted", true, true)
		if out, errOut, err := userCommandOn(t, newWorkspaceUserRevokeCmd(ops), pair...); err != nil {
			t.Fatalf("workspace user revoke: %v\n%s%s", err, out, errOut)
		}
		w.wantCounts(t, "revoked", true, false)
	})
}

// linkMemberOps is the workspace's real member writer, over the state of a
// member whose database is db.
func linkMemberOps(t *testing.T, db *gcpfake.RTDB) *workspaceMemberOps {
	t.Helper()
	gcs, projects := gcpfake.NewGCS(t), gcpfake.NewCRM(t)
	gcs.AddProject(initProject, 42)
	gcs.AddBucket(managedmode.InstallationsStateBucket(initProject), 42, nil)
	projects.AddProject(initProject, 42)
	state, err := json.Marshal(map[string]any{
		"version": 4, "terraform_version": "1.9.8", "serial": 1, "lineage": "link",
		"outputs": wu4StateOutputs(wu4FirebaseOutputs(initProject, db.URL)), "resources": []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	gcs.Put(managedmode.InstallationsStateBucket(initProject), infra.StatePrefixFirebase+"/default.tfstate", state)
	return &workspaceMemberOps{WorkspaceMemberOps: &WorkspaceMemberOps{
		workspaceIAM: wu4WorkspaceIAM,
		loopback:     true,
		cloud: func(context.Context) (*infra.Clients, error) {
			return &infra.Clients{Storage: managedStorage(t, gcs), CRM: managedCRM(t, projects), NoAuth: true}, nil
		},
	}}
}

func TestAnInvitedPersonIsPickedByName(t *testing.T) {
	f := inviteRig(t)
	stubSelfCommand(t)
	w := standLinkWorld(t, f.db, pairMe)
	w.side.outside.answer(e2eGitHubHost, func(r *http.Request, _ []byte) e2eAnswer {
		header := http.Header{"Content-Type": {"application/json"}}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/app/installation":
			return e2eAnswer{header: header, body: []byte(`{"id":11}`)}
		case "POST /app/installations/11/access_tokens":
			return e2eAnswer{status: http.StatusCreated, header: header, body: []byte(`{"token":"` + w.side.installationToken +
				`","expires_at":"` + w.now.UTC().Add(time.Hour).Format(time.RFC3339) + `"}`)}
		case "GET /repos/acme/app/collaborators":
			return e2eAnswer{header: header, body: []byte(`[{"id":1002,"login":"bob","type":"User"},{"id":1001,"login":"ana","type":"User"}]`)}
		}
		return e2eAnswer{status: http.StatusNotFound, body: []byte(`{}`)}
	})
	was := appPersonCheck
	t.Cleanup(func() { appPersonCheck = was })
	appPersonCheck = func(*localcfg.Config) (*creds.ServicePersonCheck, error) {
		return &creds.ServicePersonCheck{URL: w.svcAddress(), HTTP: w.svc.srv.Client(), IDToken: func(context.Context) (string, error) {
			return w.google.jobs.sign(t, map[string]any{
				"iss": "https://accounts.google.com", "aud": w.svcAddress(), "sub": "1234567890", "email": pairMe, "email_verified": true,
				"iat": w.now.Unix(), "exp": w.now.Add(time.Hour).Unix(),
			}), nil
		}}, nil
	}

	w.wantCounts(t, "before the invitation", false, false)
	out := inviteMust(t, inviteNew, "--role", "operator", "--github", "Ana")
	inviteLinkIn(t, out)
	wantLinked(t, f.db, accesslib.Account{User: "user:" + inviteNew, GitHub: "1001"})
	w.wantCounts(t, "invited as an operator", true, true)
}
