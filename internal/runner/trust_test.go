package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// Commenters the trust tests add to alice and bob, whom the fixture lists.
const (
	miaID  = "3456781" // holds a Fugaro role
	rayID  = "3456782" // can write, by the host's word
	eveID  = "3456783" // nobody
	leftID = "3456784" // linked, and holds no role
)

const noAddressNote = "Fugaro roles were not checked: this job has no credentials service address."

// trustHarness is a follow-up through the backend, whose service and host know
// the people above. The file lists alice and bob.
func trustHarness(t *testing.T) (*fuHarness, *bk) {
	t.Helper()
	h, b := followUpBKWith(t, followUpGWConfigWith(t, "followup:\n  trusted: [\""+aliceID+"\", \""+bobID+"\"]\n"), "enforce")
	h.deps.RetryDelay = time.Millisecond
	b.trust = func(ids []string) anthropicfake.Reply {
		in := func(known ...string) []string {
			return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(known, id) })
		}
		return trustAnswer(t, creds.FollowUpTrustAnswer{Trusted: in(miaID), Linked: in(miaID, leftID, aliceID)})
	}
	h.editState(t, func(st *fake.State) {
		st.HostTrust.Reasons = map[string]string{rayID: gitprov.ReasonWriteAccess, miaID: gitprov.ReasonWriteAccess}
	})
	h.followUpMinted(t, b, followID, runID, "Tidy up.")
	return h, b
}

func trustAnswer(t *testing.T, ans creds.FollowUpTrustAnswer) anthropicfake.Reply {
	t.Helper()
	data, err := json.Marshal(ans)
	if err != nil {
		t.Fatal(err)
	}
	return anthropicfake.Reply{Status: http.StatusOK, Body: string(data)}
}

// commentAs is comment with the fields a person's own comment does not set.
func (h *fuHarness) commentAs(t *testing.T, c gitprov.Comment) {
	t.Helper()
	c.Kind, c.CreatedAt = gitprov.CommentGeneral, time.Now().UTC()
	h.editState(t, func(st *fake.State) { st.PRs[0].Foreign = append(st.PRs[0].Foreign, c) })
}

// followedUp runs the follow-up to its end and returns its follow_up.
func (h *fuHarness) followedUp(t *testing.T) *runstore.FollowUp {
	t.Helper()
	rec, err := h.run(t, implement("tidy"), review("ship", 0))
	mustReady(t, rec, err)
	return rec.FollowUp
}

// stops runs a follow-up that must end before its agent starts, and returns why.
func (h *fuHarness) stops(t *testing.T) string {
	t.Helper()
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || len(h.agent.calls) != 0 {
		t.Fatalf("rec = %+v, err = %v, %d agent calls; want the run stopped before its agent", rec, err, len(h.agent.calls))
	}
	if n := utf8.RuneCountInString(err.Error()); n > 140 || strings.Contains(err.Error(), "\n") {
		t.Errorf("the reason is %d characters: %q", n, err)
	}
	return rec.Reason
}

func (h *fuHarness) lastReport(t *testing.T) string {
	t.Helper()
	posted := h.posted(t)
	return posted[len(posted)-1]
}

func (h *fuHarness) snapshot(t *testing.T) followup.Snapshot {
	t.Helper()
	data, err := h.store.ReadFile(context.Background(), "comments.json")
	var s followup.Snapshot
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// wantNotes checks the notes in the record, comments.json, the report and logs.
func (h *fuHarness) wantNotes(t *testing.T, fu *runstore.FollowUp, logs string, want ...string) {
	t.Helper()
	if got := h.snapshot(t).TrustNotes; !slices.Equal(fu.TrustNotes, want) || !slices.Equal(got, want) {
		t.Errorf("the record's notes = %q, comments.json's = %q, want %q", fu.TrustNotes, got, want)
	}
	for _, note := range want {
		line := "- **Note:** " + note
		if !strings.Contains(h.lastReport(t), line+"\n") || utf8.RuneCountInString(line) > 140 {
			t.Errorf("the report lacks %q, or it is too long:\n%s", line, h.lastReport(t))
		}
		if !strings.Contains(logs, note) {
			t.Errorf("the log lacks %q", note)
		}
	}
}

func (h *fuHarness) logs() *lockedBuf {
	logs := &lockedBuf{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	return logs
}

// TestWhoCounts: the list, a Fugaro role and the host each make an author
// count, and the first that matches decides.
func TestWhoCounts(t *testing.T) {
	h, b := trustHarness(t)
	h.comment(t, "alice", aliceID, "From the list.")
	h.comment(t, "mia", miaID, "From the roster.") // the host vouches for her too
	// GitHub's association can miss a private member, and the host row does not need it.
	h.commentAs(t, gitprov.Comment{ID: "r1", Author: "ray", AuthorID: rayID, Body: "From the host."})
	h.comment(t, "eve", eveID, "From nobody.")
	fu := h.followedUp(t)
	want := map[string][]string{"alice": {"listed"}, "mia": {"fugaro_role"}, "ray": {"write_access"}}
	if !reflect.DeepEqual(fu.AuthorReasons, want) || fu.Comments != 3 || !slices.Equal(fu.UntrustedAuthors, []string{"eve"}) {
		t.Errorf("follow_up = %+v, want the reasons %v", fu, want)
	}
	p := h.agent.calls[0].Prompt
	for _, body := range []string{"From the list.", "From the roster.", "From the host."} {
		if !strings.Contains(p, body) {
			t.Errorf("the prompt lacks %q", body)
		}
	}
	if strings.Contains(p, "From nobody.") {
		t.Error("a stranger's comment reached the agent")
	}
	// The service is asked about those the list left who pass the association
	// check, the host about those the service left too; then the links of those
	// who count and were not asked about.
	if want := [][]string{{miaID, eveID}, {aliceID, rayID}}; !reflect.DeepEqual(b.trustAsks, want) {
		t.Errorf("the service was asked about %v, want %v", b.trustAsks, want)
	}
	if want := [][]string{{rayID, eveID}}; !reflect.DeepEqual(h.provider.HostTrustAsks, want) {
		t.Errorf("the host was asked about %v, want %v", h.provider.HostTrustAsks, want)
	}
	if len(fu.TrustNotes) != 0 {
		t.Errorf("everyone was asked about, yet the notes are %q", fu.TrustNotes)
	}
}

// TestNobodyIsAskedAboutTheAuthor: the pull request's author and Fugaro never
// count, and with no known author nobody does.
func TestNobodyIsAskedAboutTheAuthor(t *testing.T) {
	everyone := func(h *fuHarness, b *bk) {
		b.trust = func(ids []string) anthropicfake.Reply {
			return trustAnswer(t, creds.FollowUpTrustAnswer{Trusted: ids, Linked: ids})
		}
		h.editState(t, func(st *fake.State) {
			st.HostTrust.Reasons = map[string]string{miaID: gitprov.ReasonWriteAccess, fugaroSelf: gitprov.ReasonWriteAccess}
		})
	}
	h, b := trustHarness(t)
	everyone(h, b)
	h.editState(t, func(st *fake.State) { st.PRs[0].AuthorID = miaID })
	h.comment(t, "mia", miaID, "From the author.")
	h.commentAs(t, gitprov.Comment{ID: "s1", Author: "fugaro", AuthorID: fugaroSelf, Self: true, Collaborator: true, Body: "From Fugaro itself."})
	if fu := h.followedUp(t); fu.Comments != 0 || len(b.trustAsks)+len(h.provider.HostTrustAsks) != 0 {
		t.Errorf("used %d comments; asked the service about %v and the host about %v", fu.Comments, b.trustAsks, h.provider.HostTrustAsks)
	}

	h, b = trustHarness(t)
	everyone(h, b)
	h.provider.SelfID = ""
	h.comment(t, "mia", miaID, "From someone.")
	if fu := h.followedUp(t); fu.Comments != 0 || len(b.trustAsks)+len(h.provider.HostTrustAsks) != 0 || len(fu.TrustNotes) != 0 {
		t.Errorf("with no known author: follow_up %+v; asked %v and %v", fu, b.trustAsks, h.provider.HostTrustAsks)
	}
}

// TestNoTrustQuestionWithoutAnUndecidedAuthor: with everyone listed there is
// one question to the service, about links, and none to the host.
func TestNoTrustQuestionWithoutAnUndecidedAuthor(t *testing.T) {
	h, b := trustHarness(t)
	h.comment(t, "alice", aliceID, "Rename it.")
	h.comment(t, "alice", aliceID, "And test it.")
	fu := h.followedUp(t)
	if want := [][]string{{aliceID}}; !reflect.DeepEqual(b.trustAsks, want) || len(h.provider.HostTrustAsks) != 0 {
		t.Errorf("asked the service about %v, want %v, and the host about %v", b.trustAsks, want, h.provider.HostTrustAsks)
	}
	if fu.AuthorLinks["alice"] != runstore.LinkLinked {
		t.Errorf("links = %v", fu.AuthorLinks)
	}
}

// TestALinkStateDecidesNothing: linked or not, and answered or not, the same
// people count, and nothing but the record says which.
func TestALinkStateDecidesNothing(t *testing.T) {
	h, b := trustHarness(t)
	h.comment(t, "left", leftID, "Linked, with no role.")
	if fu := h.followedUp(t); fu.Comments != 0 || fu.AuthorLinks != nil || len(b.trustAsks) != 1 {
		t.Errorf("nobody counts, yet follow_up = %+v after %v", fu, b.trustAsks)
	}

	h, b = trustHarness(t)
	h.comment(t, "mia", miaID, "From the roster.")
	if fu := h.followedUp(t); !reflect.DeepEqual(fu.AuthorLinks, map[string]string{"mia": "linked"}) || len(b.trustAsks) != 1 {
		t.Errorf("links = %v after %v, want no second question", fu.AuthorLinks, b.trustAsks)
	}

	// Two accounts with one name show the worse state.
	h, _ = trustHarness(t)
	h.comment(t, "alice", aliceID, "One.")
	h.comment(t, "bob", bobID, "Two.")
	h.comment(t, "mia", miaID, "Three.")
	h.commentAs(t, gitprov.Comment{ID: "r1", Author: "mia", AuthorID: rayID, Body: "Four."})
	fu := h.followedUp(t)
	if want := map[string]string{"alice": "linked", "bob": "not_linked", "mia": "not_linked"}; !reflect.DeepEqual(fu.AuthorLinks, want) || fu.Comments != 4 {
		t.Errorf("follow_up = %+v, want the links %v", fu, want)
	}

	// The second question fails: one attempt, and no note.
	h, b = trustHarness(t)
	b.trust = func([]string) anthropicfake.Reply {
		return anthropicfake.Error(http.StatusServiceUnavailable, "down", "down")
	}
	h.comment(t, "alice", aliceID, "One.")
	fu = h.followedUp(t)
	if !reflect.DeepEqual(fu.AuthorLinks, map[string]string{"alice": "unknown"}) || fu.Comments != 1 || len(b.trustAsks) != 1 {
		t.Errorf("follow_up = %+v after %v", fu, b.trustAsks)
	}
	h.wantNotes(t, fu, "")
	if strings.Contains(h.lastReport(t), "**Note:**") {
		t.Errorf("the report has a note:\n%s", h.lastReport(t))
	}
}

// TestADeletedAuthorIsNotAsked: a comment with no account ID is asked about
// nowhere, alone or among others.
func TestADeletedAuthorIsNotAsked(t *testing.T) {
	h, b := trustHarness(t)
	h.commentAs(t, gitprov.Comment{ID: "g1", Author: "ghost", Collaborator: true, Body: "Anyone there?"})
	if fu := h.followedUp(t); fu.Comments != 0 || len(b.trustAsks)+len(h.provider.HostTrustAsks) != 0 {
		t.Errorf("follow_up = %+v; asked %v and %v", fu, b.trustAsks, h.provider.HostTrustAsks)
	}
	h, b = trustHarness(t)
	h.commentAs(t, gitprov.Comment{ID: "g1", Author: "ghost", Collaborator: true, Body: "Anyone there?"})
	h.comment(t, "eve", eveID, "Me.")
	h.comment(t, "eve", eveID, "Me again.")
	h.followedUp(t)
	if want := [][]string{{eveID}}; !reflect.DeepEqual(b.trustAsks, want) {
		t.Errorf("the service was asked about %v, want %v", b.trustAsks, want)
	}
	for _, id := range h.provider.HostTrustAsks[0] {
		if id != eveID {
			t.Errorf("the host was asked about %q", id)
		}
	}
}

// TestTheServiceIsAskedInBatches: strangers cannot crowd a person out.
func TestTheServiceIsAskedInBatches(t *testing.T) {
	h, b := trustHarness(t)
	h.editState(t, func(st *fake.State) {
		for i := range creds.MaxFollowUpTrustIDs + 1 {
			st.PRs[0].Foreign = append(st.PRs[0].Foreign, gitprov.Comment{ID: fmt.Sprint("x", i), Kind: gitprov.CommentGeneral,
				Author: fmt.Sprint("stranger", i), AuthorID: fmt.Sprint(5000000 + i), Collaborator: true, Body: "Hi.", CreatedAt: time.Now().UTC()})
		}
	})
	h.comment(t, "mia", miaID, "From the roster.")
	fu := h.followedUp(t)
	if len(b.trustAsks) != 2 || len(b.trustAsks[0]) != creds.MaxFollowUpTrustIDs || len(b.trustAsks[1]) != 2 {
		t.Errorf("the service was asked about %v", b.trustAsks)
	}
	if fu.Authors["mia"] != 1 {
		t.Errorf("follow_up = %+v", fu)
	}
}

// TestAHitCapIsReported: authors past the host's cap leave a line, and so does
// a refusal beside it.
func TestAHitCapIsReported(t *testing.T) {
	h, _ := trustHarness(t)
	logs := h.logs()
	h.editState(t, func(st *fake.State) {
		st.HostTrust.NotAsked, st.HostTrust.Refused = 3, "the host refused (HTTP 403)"
	})
	h.comment(t, "eve", eveID, "Hi.")
	h.wantNotes(t, h.followedUp(t), logs.String(),
		"Not every author was checked: the host refused (HTTP 403)",
		"Not checked: 3 more authors; a follow-up asks the host about a limited number.")
}

// rudeHost is a host whose answers quote what they should not.
type rudeHost struct {
	*fake.Provider
	asks    int
	err     error
	refused string
}

func (p *rudeHost) HostTrust(context.Context, []gitprov.Comment) (gitprov.HostTrust, error) {
	p.asks++
	return gitprov.HostTrust{Reasons: map[string]string{eveID: gitprov.ReasonWriteAccess}, Refused: p.refused}, p.err
}

// TestAHostThatFailsStopsTheRun: a failure that lasts is never "nobody", what
// came with it is not believed, and one that passes changes nothing.
func TestAHostThatFailsStopsTheRun(t *testing.T) {
	h, _ := trustHarness(t)
	host := &rudeHost{Provider: h.provider, err: errors.New("reading eve: HTTP 502: <html>\n\x1b[31m" + strings.Repeat("body ", 200))}
	h.deps.OpenProvider = gitprov.Static(host)
	h.comment(t, "eve", eveID, "Hi.")
	if why := h.stops(t); host.asks != runner.PRAttempts || !strings.Contains(why, "who counts on PR #1") || strings.Contains(why, "html") {
		t.Errorf("after %d asks the reason is %q", host.asks, why)
	}
	if data, err := h.store.ReadFile(context.Background(), "report.md"); err == nil && strings.Contains(string(data), "html") {
		t.Errorf("the host's answer is in the report:\n%s", data)
	}

	h, _ = trustHarness(t)
	h.provider.FailHostTrust = runner.PRAttempts - 1
	h.comment(t, "ray", rayID, "Rename it.")
	if fu := h.followedUp(t); fu.Comments != 1 || len(fu.TrustNotes) != 0 {
		t.Errorf("after a passing failure: %+v", fu)
	}
}

// TestARefusedHostCountsNobody: a definite refusal stops nothing, keeps the
// reasons found before it, and is asked once.
func TestARefusedHostCountsNobody(t *testing.T) {
	h, _ := trustHarness(t)
	h.editState(t, func(st *fake.State) { st.HostTrust.Refused = "the host refused (HTTP 403)" })
	h.comment(t, "ray", rayID, "Rename it.")
	h.comment(t, "eve", eveID, "Delete it.")
	logs := h.logs()
	fu := h.followedUp(t)
	if fu.Authors["ray"] != 1 || fu.Comments != 1 || len(h.provider.HostTrustAsks) != 1 {
		t.Errorf("follow_up = %+v after %v", fu, h.provider.HostTrustAsks)
	}
	h.wantNotes(t, fu, logs.String(), "Not every author was checked: the host refused (HTTP 403)")

	// Whatever the adapter says of it is one short line with no secret in it.
	h, _ = trustHarness(t)
	h.deps.OpenProvider = gitprov.Static(&rudeHost{Provider: h.provider,
		refused: "no:\n" + strings.Repeat("x", 70) + " " + plantedSecret + strings.Repeat(" y", 90)})
	h.comment(t, "bob", bobID, "Rename it.")
	h.comment(t, "mallory", "3456789", "Delete it.")
	fu = h.followedUp(t)
	report, snap := h.lastReport(t), h.snapshot(t)
	if len(fu.TrustNotes) != 1 || utf8.RuneCountInString(fu.TrustNotes[0]) > 128 || strings.ContainsAny(fu.TrustNotes[0], "\n") {
		t.Errorf("notes = %q", fu.TrustNotes)
	}
	for _, s := range []string{fmt.Sprint(fu.TrustNotes), fmt.Sprint(snap.TrustNotes), report} {
		if strings.Contains(s, plantedSecret[:12]) {
			t.Errorf("a secret got through: %s", s)
		}
	}
}

// TestAServiceWithoutTheRouteCountsNobody: a service a release behind, and a
// job with no service address, are definite answers; the host is still asked.
func TestAServiceWithoutTheRouteCountsNobody(t *testing.T) {
	h, b := trustHarness(t)
	b.trust = nil
	h.comment(t, "alice", aliceID, "One.")
	h.comment(t, "ray", rayID, "Two.")
	logs := h.logs()
	fu := h.followedUp(t)
	if !reflect.DeepEqual(fu.AuthorReasons, map[string][]string{"alice": {"listed"}, "ray": {"write_access"}}) || len(b.trustAsks) != 1 ||
		!reflect.DeepEqual(fu.AuthorLinks, map[string]string{"alice": "unknown", "ray": "unknown"}) {
		t.Errorf("follow_up = %+v after %v", fu, b.trustAsks)
	}
	h.wantNotes(t, fu, logs.String(), "Fugaro roles were not checked: the credentials service has no route for it; run fugaro update.")

	h = followUpHarness(t, "", nil)
	h.comment(t, "alice", aliceID, "One.")
	h.comment(t, "eve", eveID, "Two.")
	h.followUp(t, followID, runID, "")
	logs = h.logs()
	fu = h.followedUp(t)
	if fu.Comments != 1 || fu.AuthorLinks["alice"] != runstore.LinkUnknown {
		t.Errorf("follow_up = %+v", fu)
	}
	h.wantNotes(t, fu, logs.String(), noAddressNote)
}

// TestAServiceThatFailsStopsTheRun: as an unreadable comment list does.
func TestAServiceThatFailsStopsTheRun(t *testing.T) {
	h, b := trustHarness(t)
	b.trust = func([]string) anthropicfake.Reply {
		return anthropicfake.Error(http.StatusServiceUnavailable, "down", "down")
	}
	h.comment(t, "eve", eveID, "Hi.")
	if why := h.stops(t); len(b.trustAsks) != runner.PRAttempts || !strings.Contains(why, "who counts on PR #1") || !strings.Contains(why, "503") {
		t.Errorf("after %d asks the reason is %q", len(b.trustAsks), why)
	}
	if len(h.provider.HostTrustAsks) != 0 {
		t.Error("the host was asked after the service failed")
	}
}

// TestAFirstRunAsksNobody: only a follow-up reads comments.
func TestAFirstRunAsksNobody(t *testing.T) {
	h := followUpHarness(t, "", nil)
	if fu := h.first.FollowUp; fu != nil || len(h.provider.HostTrustAsks) != 0 {
		t.Errorf("follow_up = %+v, asked %v", fu, h.provider.HostTrustAsks)
	}
}
