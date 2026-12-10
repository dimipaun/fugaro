package credsvc

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// setPolicyReach publishes one member's policy the way the release AFTER this
// one writes it: every account's entry carries the account's own `allow_data_to`
// alone (D3800), the `allow_repos` mirror is gone, and no per-repository
// admission node exists at all (the children are deleted in that release, R1).
//
// It is a helper of its own beside setPolicyOn because the two are two
// releases' documents: setPolicyOn writes what this release's publish writes
// (the mirror, and one child per repository), and this one writes what no writer
// of this release produces and the reader has to answer anyway.
func (f *wsFixture) setPolicyReach(member string, allowDataTo []string, accounts ...string) {
	f.t.Helper()
	block := map[string]any{}
	for _, name := range accounts {
		block[name] = map[string]any{"allow_data_to": append([]string(nil), allowDataTo...)}
	}
	f.dbs[member].nodes[projectpolicy.PathShared()] = map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": append([]string(nil), allowDataTo...),
		"accounts":    block,
	}
	for _, repo := range []string{wsRepo, wsRepoOther} {
		delete(f.dbs[member].nodes, projectpolicy.PathRepo(mustSlug(repo)))
	}
}

// TestWorkspaceAdmitsByAccountReach is this task's red step: while the pool
// reads the member's per-repository child, a node that carries the account's own
// record and no child at all — the node release N+1 publishes, and the one
// docs/no-repo-credential-tie exists to make the only shape — serves the member
// NOTHING, because an absent child admits the credential to nobody. The
// account's own record is the whole of the member's repository leg, and the
// project's `allow_repos` is the other.
//
// The account's reach is asked through Account.Reach, and this pins it: the
// entry below states `allow_data_to` and no mirror, so a reader that asked
// AllowRepos directly would refuse a member whose own record admits the run's
// repository. The canonical name the record is asked by is the run identity's
// own claim (MemberCall.repo), so no slug is searched for in it and no child is
// read — which is what makes this node readable at all once the children are
// gone.
func TestWorkspaceAdmitsByAccountReach(t *testing.T) {
	ctx := context.Background()

	// The account's own record names the run's repository, and nothing else is
	// written: the pooled credential is served.
	f := newWSFixture(t)
	f.setPolicyReach(wsMemberA, []string{wsRepo}, wsShared)
	caller := f.verifyOK(wsMemberA, wsAccountA)
	got, err := f.ws.Shared(ctx, caller, f.offered(wsMemberA))
	if err != nil {
		t.Fatalf("Shared for an account whose own record names the run's repository: %v", err)
	}
	if len(got) != 1 || got[0].Name != wsShared || got[0].Tier != creds.TierA {
		t.Errorf("Shared = %v, want the credential the workspace offers and the account's own record admits", got)
	}
	if f.dbs[wsMemberA].read(projectpolicy.PathRepo(wsSlug)) {
		t.Error("the per-repository node was read: the account's own record is the member's whole repository leg, and no child is asked in either spelling")
	}
	if len(f.dbs[wsMemberB].paths) != 0 {
		t.Errorf("another member's database was read (%v): one member's call may not read another member's state", f.dbs[wsMemberB].paths)
	}

	// The account's own record names the SIBLING and not the run's repository:
	// the same deployment and the same caller, refused, which is the account's
	// leg deciding over the node above.
	f.setPolicyReach(wsMemberA, []string{wsRepoOther}, wsShared)
	got, err = f.ws.Shared(ctx, caller, f.offered(wsMemberA))
	if err != nil {
		t.Fatalf("Shared for an account whose own record does not name the run's repository: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Shared = %v, want none: the account's own record does not name the run's repository", got)
	}

	// The account's record names it and the PROJECT's list does not: the same
	// refusal from the leg that closes the `repos rm` gap, over the new field
	// too.
	f.setPolicyReach(wsMemberA, []string{wsRepo, wsRepoOther}, wsShared)
	f.setProjectAllow(wsMemberA, wsRepoOther)
	got, err = f.ws.Shared(ctx, caller, f.offered(wsMemberA))
	if err != nil {
		t.Fatalf("Shared for a repository the project's list does not name: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Shared = %v, want none: the project's own list does not name the run's repository", got)
	}

	// An entry that states BOTH spellings is read by the account's own word
	// alone (Reach): allow_data_to names the sibling while the mirror names the
	// run's repository, and the credential is not served — a reader that fell
	// back to the mirror would serve it.
	f.setProjectAllow(wsMemberA, wsRepo, wsRepoOther)
	block := f.dbs[wsMemberA].nodes[projectpolicy.PathShared()].(map[string]any)
	block["accounts"] = map[string]any{
		wsShared: map[string]any{
			"allow_data_to": []string{wsRepoOther},
			"allow_repos":   []string{wsRepo, wsRepoOther},
		},
	}
	got, err = f.ws.Shared(ctx, caller, f.offered(wsMemberA))
	if err != nil {
		t.Fatalf("Shared for an entry stating both spellings: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Shared = %v, want none: the account's own allow_data_to does not name the run's repository, and the mirror beside it does not decide", got)
	}
}
