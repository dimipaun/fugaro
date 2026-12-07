package credsvc

// T12's end-to-end test: one repository's identity, from the launcher's ask to
// every reader that resolves it. The plan's reconciliation tests each piece
// where it lives — the workspace fence (R7), the table fallback (R1), the
// per-call re-check (R3, D3741) and the form-and-hash rule (D3740,
// ValidateRepoClaim) — and this file drives the same repository through the
// whole way once, so a break in the seam between two of them fails here rather
// than falling between two green tests.
//
// The pieces, and the route each is read at:
//
//   - a workspace member's claim outside its owner's declared list is refused
//     at the gate (R7, server.go's ResolveRepo behind reposAreAFence);
//   - a repository only a published allow-list GLOB covers is served through
//     the ticket route with the launcher's own name, against a table with no
//     row for it (T7, D3740, R1);
//   - a run identity carrying NO claim is served from the table (R1);
//   - a repository removed from the published list is refused on every family
//     that acts on it — a run route, the storage token, the workflow secrets,
//     a body route and the build class (R3, D3741);
//   - a name that is malformed, or canonical but not hashing to its slug, is
//     refused at the ticket and on the read (D3740).
//
// Everything is hermetic (Convention 9), and every value that stands for a
// secret is drawn at run time (Convention 2): the tickets and tokens here are
// ones the service under test drew or the fixture signed.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

func TestIdentityRepoEndToEnd(t *testing.T) {
	slug := testSlug(t, testRepoPath)
	claim := func(c map[string]any) { c["frp"] = testRepo }

	// R7: a workspace member's table is its owner's FENCE and not a lookup, so
	// a run whose signed claim names a repository the owner never declared is
	// refused — the claim does not widen the declaration. The other row under
	// this slug is what makes the refusal the fence's own and not a missing row.
	t.Run("a workspace claim outside the owner's list is refused", func(t *testing.T) {
		s := newSvcWith(t, nil)
		s.server.resolver = fenceResolver{
			inner: installationResolver{s: s.server},
			repos: map[string]string{slug: testOtherRepo},
		}
		resp, body := s.callTokens(t, callBody("fence-foreign"), s.runToken(claim), s.jobToken(), s.job)
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("the call answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		// One line, and it names no repository the caller asked for: the line's
		// repository is the run's own slug, which the service verified, and the
		// claim it refused is never repeated (audit.go).
		line := s.onlyAuditLine(t)
		if got := auditField(line, "status"); got != ErrorUnverifiedRunIdentity {
			t.Errorf("the line's status is %q, want %q", got, ErrorUnverifiedRunIdentity)
		}
	})

	// T7/D3740 against R1: the installation's table has no row for the ask's
	// slug, and the ask carries the run's canonical name itself, which the
	// project's published allow-list admits through a GLOB. The name the
	// launcher signed is the one the record's claims carry, so a reader resolves
	// the run's repository from its identity once the table is gone.
	t.Run("a repository only a glob covers is served through the ticket route with the launcher's name and an empty table", func(t *testing.T) {
		f := newTickets(t, func(s *svc, cfg *Config) {
			cfg.Repos = map[string]string{}
			s.policy.shared.AllowRepos = []string{"github/acme/*"}
		})
		ask := f.goodAsk()
		ask.Repo = testRepo
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.issued(t, rec, body)
		if got := f.record(t, f.slug, f.run).Claims.Repo; got != testRepo {
			t.Errorf("the record's claims carry repository %q, want the name the ask carried, %q: the table has no row and the glob admitted it (T7)", got, testRepo)
		}
		// An issue is a credential and not a refusal, so it writes no audit line
		// (audit.go): a StatusOK line requires a credential this route does not
		// hand out.
		f.noLines(t)
	})

	// R1: a run whose identity carries no claim is resolved from the calling
	// job's table, which is the state every launcher of the release behind is
	// in. The mint is the run's git credential and it is served.
	t.Run("an identity without the claim is served from the table", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("a run with no repository claim was refused: HTTP %d %s", resp.StatusCode, body)
		}
		lookup, _ := gh.both(t)
		if want := "/repos/" + testRepoPath + "/installation"; lookup.path != want {
			t.Errorf("the installation lookup was %s, want %s: the table's name was resolved and served", lookup.path, want)
		}
	})

	// R3/D3741: a repository the project's published allow_repos no longer
	// admits is refused on every family that acts on it, even where the
	// installation's table still holds it. The table was the whole gate before
	// this, so a repository an operator removed went on being served until the
	// run's identity expired.
	t.Run("a removed repository is refused on every route that acts on it", func(t *testing.T) {
		t.Run("a run route", func(t *testing.T) {
			s, gh := mintSvc(t, func(s *svc, _ *Config) {
				s.policy.shared.AllowRepos = []string{testOtherRepo}
			})
			resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(claim), s.jobToken(), s.job)
			if resp.StatusCode != StatusUnverified {
				t.Fatalf("the mint answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
			}
			if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
				t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("the GitHub API saw %d calls, want none: the admission is checked before the bundle is read", n)
			}
		})

		t.Run("the storage token", func(t *testing.T) {
			sts := &stsFake{status: http.StatusOK, token: fakeCred(t, "downscoped"), expiresIn: 3600}
			s := storageSvc(t, fakeCred(t, "root"), sts)
			s.policy.shared.AllowRepos = []string{testOtherRepo}
			rec, body := storageCall(t, s, sts, func(r *http.Request) {
				r.Header.Set(HeaderRunIdentity, s.runToken(claim))
			})
			if rec.Code != StatusUnverified {
				t.Fatalf("the storage token route answered %d, want %d: %s", rec.Code, StatusUnverified, body)
			}
			if e := refusal(t, rec.Code, body); e.Error != ErrorUnverifiedRunIdentity {
				t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
			}
			if made := storageExchanges(sts); made != 0 {
				t.Errorf("the service minted %d tokens for a repository the project does not admit", made)
			}
		})

		t.Run("the workflow secrets", func(t *testing.T) {
			f := newWorkflowSvc(t, func(s *svc, _ *Config) {
				s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(
					`["`+testOtherRepo+`"]`,
					`"default": {"allow_repos": ["`+testOtherRepo+`"]}, "`+testAccount+`": {"allow_repos": ["`+testOtherRepo+`"]}`))
			})
			resp, body := f.fetch(t, testWorkflowEnv)
			if resp.StatusCode != StatusUnverified {
				t.Fatalf("the workflow-secrets route answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
			}
			if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
				t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
			}
		})

		t.Run("a body route", func(t *testing.T) {
			s, gh := githubReadSvcWith(t, func(s *svc, _ *Config) {
				s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc("github/acme/elsewhere"))
			}, testPersonAccount)
			resp, body := s.readGitHub(t, testRepoPath, testAppID, testPersonAccount)
			if resp.StatusCode != StatusRequestRefused {
				t.Fatalf("the read answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
			}
			if e := refusal(t, resp.StatusCode, body); !strings.Contains(e.Message, ErrGitHubReadUnknownRepository.Error()) {
				t.Errorf("the refusal is %q, want it to name the class it refused (%s)", e.Message, ErrGitHubReadUnknownRepository.Error())
			}
			if n := gh.count(); n != 0 {
				t.Errorf("the service reached GitHub %d times, want none: a refusal mints nothing", n)
			}
		})

		t.Run("the build class", func(t *testing.T) {
			s, gh := buildSvc(t, func(s *svc, _ *Config) {
				s.policy.shared.AllowRepos = []string{testOtherRepo}
			})
			resp, body := s.buildCall(t, buildBody(t, buildRequestBody{
				Entry: buildEntry, BuildID: buildBuildID, Provider: gitprov.KindGitHub,
				Repositories: []string{testRepoPath}, TTLSeconds: 600, AppID: testAppID,
			}), s.buildToken())
			if resp.StatusCode == http.StatusOK {
				t.Fatalf("a repository the published allow_repos no longer admits was served because the table held it: %s", body)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("the fake GitHub saw %d requests, want none: a refusal mints nothing", n)
			}
		})
	})

	// D3740's form and hash rule, at both ends: the ticket route refuses a name
	// the ask carries that is not canonical or does not hash to the slug, and a
	// run identity whose signed claim carries such a name is refused when it is
	// read.
	t.Run("a malformed or non-hashing name is refused at the ticket and on read", func(t *testing.T) {
		t.Run("at the ticket", func(t *testing.T) {
			for _, name := range []string{testOtherRepo, "github/acme/*", "acme/aurora"} {
				f := newTickets(t)
				ask := f.goodAsk()
				ask.Repo = name
				rec, body := f.ask(t, f.person(testLauncherAccount), ask)
				f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
				f.nothingWritten(t)
			}
		})

		t.Run("on read", func(t *testing.T) {
			for _, name := range []string{testOtherRepo, "github/acme/*", "acme/aurora"} {
				s, _ := mintSvc(t, nil)
				resp, body := s.mintTokens(t, mintBody(testAppID), s.runToken(func(c map[string]any) { c["frp"] = name }), s.jobToken(), s.job)
				if resp.StatusCode != StatusUnverified {
					t.Fatalf("%q: the call answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
				}
				if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedRunIdentity {
					t.Errorf("%q: the refusal is %q, want %q", name, e.Error, ErrorUnverifiedRunIdentity)
				}
			}
		})
	})
}
