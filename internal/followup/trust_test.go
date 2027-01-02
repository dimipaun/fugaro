package followup

import (
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

const (
	listedID   = "1001"
	unlistedID = "2002"
	botID      = "9009" // Fugaro's identity: the PR's author
	bbID       = "557058:00000000-0000-0000-0000-000000000001"
)

func TestTrustAllowlist(t *testing.T) {
	cfg := config.Followup{Trusted: []string{listedID, bbID, botID}}
	pr := gitprov.PRInfo{Number: 7, AuthorID: botID}
	tr := NewTrust(cfg, pr)
	cases := []struct {
		name string
		c    gitprov.Comment
		want bool
	}{
		{"listed collaborator", gitprov.Comment{AuthorID: listedID, Collaborator: true}, true},
		{"unlisted collaborator", gitprov.Comment{AuthorID: unlistedID, Collaborator: true}, false},
		{"listed GitHub non-collaborator", gitprov.Comment{AuthorID: listedID, Collaborator: false}, false},
		{"listed Bitbucket author", gitprov.Comment{AuthorID: bbID, Collaborator: true}, true},
		{"PR author even when listed", gitprov.Comment{AuthorID: botID, Collaborator: true}, false},
		{"Fugaro's own identity", gitprov.Comment{AuthorID: listedID, Collaborator: true, Self: true, SelfKnown: true}, false},
		{"no author ID", gitprov.Comment{AuthorID: "", Collaborator: true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := tr.Allows(c.c); got != c.want {
				t.Fatalf("Allows = %v, want %v", got, c.want)
			}
		})
	}

	// A nil trusted list trusts nobody.
	none := NewTrust(config.Followup{}, gitprov.PRInfo{AuthorID: botID})
	if none.Allows(gitprov.Comment{AuthorID: listedID, Collaborator: true}) {
		t.Fatal("nil trusted list allowed a comment")
	}
}

func TestTrustUnknownPRAuthorTrustsNobody(t *testing.T) {
	// The PR's author is unknown and so is Fugaro's identity: the bot's own
	// ID, listed by mistake, must not steer the follow-up, so nobody does.
	tr := NewTrust(config.Followup{Trusted: []string{listedID, botID}}, gitprov.PRInfo{})
	for _, c := range []gitprov.Comment{
		{AuthorID: botID, Collaborator: true},
		{AuthorID: listedID, Collaborator: true},
		{Collaborator: true},
	} {
		if tr.Allows(c) {
			t.Fatalf("PR author unknown, yet %q is trusted", c.AuthorID)
		}
	}
	sel := Select([]gitprov.Comment{
		{ID: "1", Kind: gitprov.CommentGeneral, Author: "Alice", AuthorID: listedID, Collaborator: true, Body: "fix it", CreatedAt: t0.Add(time.Minute)},
	}, t0, tr, DefaultLimits, keep)
	if len(sel.Comments) != 0 || sel.Omitted["untrusted_author"] != 1 {
		t.Fatalf("kept %d, omitted %v", len(sel.Comments), sel.Omitted)
	}
}

func TestTrustSelfDropsPRAuthorUnmarked(t *testing.T) {
	// The identity lookup failed (no comment is SelfKnown), and the PR's
	// author posted an unmarked comment: it is Fugaro's own, dropped as self.
	tr := NewTrust(config.Followup{Trusted: []string{botID, listedID}}, gitprov.PRInfo{AuthorID: botID})
	all := []gitprov.Comment{
		{ID: "1", Kind: gitprov.CommentGeneral, AuthorID: botID, Author: "fugaro-bot", Collaborator: true, Body: "an unmarked note", CreatedAt: t0.Add(time.Hour)},
	}
	sel := Select(all, t0, tr, DefaultLimits, keep)
	if len(sel.Comments) != 0 || sel.Omitted["self"] != 1 {
		t.Fatalf("got %d comments, omitted %v; want the PR author's comment dropped as self", len(sel.Comments), sel.Omitted)
	}
}

func TestReasonOrder(t *testing.T) {
	all := Trust{
		IDs:        map[string]bool{"1": true},
		Roles:      map[string]bool{"1": true, "2": true},
		Host:       map[string]string{"1": "write_access", "2": "write_access", "3": "default_reviewer", botID: "write_access"},
		PRAuthorID: botID,
	}
	noAuthor := all
	noAuthor.PRAuthorID = ""
	for _, c := range []struct {
		name string
		t    Trust
		c    gitprov.Comment
		want string
	}{
		{"the list first", all, gitprov.Comment{AuthorID: "1", Collaborator: true}, "listed"},
		{"then a role", all, gitprov.Comment{AuthorID: "2", Collaborator: true}, "fugaro_role"},
		{"then the host", all, gitprov.Comment{AuthorID: "3", Collaborator: true}, "default_reviewer"},
		{"nobody", all, gitprov.Comment{AuthorID: "4", Collaborator: true}, ""},
		{"the PR's author", all, gitprov.Comment{AuthorID: botID, Collaborator: true}, ""},
		{"Fugaro's own", all, gitprov.Comment{AuthorID: "3", Collaborator: true, Self: true}, ""},
		{"no account ID", all, gitprov.Comment{Collaborator: true}, ""},
		{"an unknown PR author", noAuthor, gitprov.Comment{AuthorID: "3", Collaborator: true}, ""},
	} {
		if got := c.t.Reason(c.c); got != c.want || c.t.Allows(c.c) != (c.want != "") {
			t.Errorf("%s: Reason = %q, Allows = %v; want %q", c.name, got, c.t.Allows(c.c), c.want)
		}
	}
}

func TestHostNeedsNoAssociation(t *testing.T) {
	c := gitprov.Comment{AuthorID: "1"}
	for _, tc := range []struct {
		name string
		t    Trust
		want string
	}{
		{"listed", Trust{IDs: map[string]bool{"1": true}, PRAuthorID: botID}, ""},
		{"role", Trust{Roles: map[string]bool{"1": true}, PRAuthorID: botID}, ""},
		{"host", Trust{Host: map[string]string{"1": "write_access"}, PRAuthorID: botID}, "write_access"},
	} {
		if got := tc.t.Reason(c); got != tc.want {
			t.Errorf("%s, not a collaborator: Reason = %q, want %q", tc.name, got, tc.want)
		}
	}
}
