package credsvc

import (
	"net/http"
	"strings"
	"testing"
)

// A profile job holds no GitHub App ID, so the service resolves it from the
// project's table by repository; an ID the call names is still the one used.

func recordedApp(t *testing.T) func(*svc, *Config) {
	return func(_ *svc, cfg *Config) {
		cfg.RepoAppIDs = map[string]string{githubSlug(t, testRepoPath): testRecordedAppID}
	}
}

func TestMintWithNoAppIDUsesTheProjectsRecord(t *testing.T) {
	t.Run("an empty body is signed as the recorded App", func(t *testing.T) {
		s, gh := mintSvc(t, recordedApp(t))
		resp, body := s.mintCall(t, `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("a mint with no app_id was refused while the project records one: %d %s", resp.StatusCode, body)
		}
		if _, mint := gh.both(t); githubMintAppID(t, mint.auth) != testRecordedAppID {
			t.Errorf("the mint was not signed as the recorded App")
		}
	})
	t.Run("a named App is still the one signed as", func(t *testing.T) {
		s, gh := mintSvc(t, recordedApp(t))
		resp, body := s.mintCall(t, mintBody(testAppID))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
		if _, mint := gh.both(t); githubMintAppID(t, mint.auth) != testAppID {
			t.Errorf("a call that names an App was not signed as it")
		}
	})
	t.Run("neither is a short refusal naming the repository", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		resp, body := s.mintCall(t, `{}`)
		got := refusal(t, resp.StatusCode, body)
		if resp.StatusCode != StatusUnavailable || !strings.Contains(got.Message, testRepo) || len(got.Message) > 140 {
			t.Errorf("answer = %d %q, want a refusal under 140 characters naming %s", resp.StatusCode, got.Message, testRepo)
		}
		if gh.count() != 0 {
			t.Errorf("GitHub saw %d requests, want none", gh.count())
		}
	})
}

func TestWorkflowSecretsWithNoAppIDUseTheProjectsRecord(t *testing.T) {
	setup := func(t *testing.T, extra ...func(*svc, *Config)) *workflowFixture {
		f := newWorkflowSvc(t, extra...)
		f.files.unreachable = false
		f.files.yaml = map[string][]byte{testRepo: repoYAML(testWorkflow, testWorkflowEnv, testSharedName)}
		return f
	}
	t.Run("version 1 is read as the recorded App", func(t *testing.T) {
		f := setup(t, recordedApp(t))
		resp, body := f.fetchApp(t, testWorkflowEnv, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
		if len(f.files.reads) != 1 || f.files.reads[0].AppID != testRecordedAppID {
			t.Errorf("the read was %+v, want the recorded App %s", f.files.reads, testRecordedAppID)
		}
	})
	t.Run("version 1 with no record sends the reader no App ID", func(t *testing.T) {
		// The real reader refuses an empty ID (errRepoFileAppID); the fake does not.
		f := setup(t)
		f.fetchApp(t, testWorkflowEnv, "")
		if len(f.files.reads) != 1 || f.files.reads[0].AppID != "" {
			t.Errorf("the read was %+v, want one with no App ID", f.files.reads)
		}
	})
	t.Run("version 2 reads no file and resolves no App ID", func(t *testing.T) {
		f := setup(t, recordedApp(t))
		resp, body := f.fetchV2App(t, testSharedName, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
		if len(f.files.reads) != 0 {
			t.Errorf("version 2 read the repository's own file %+v; it gates on the record alone (R7)", f.files.reads)
		}
	})
}
