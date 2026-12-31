package watch

import (
	"strings"
	"testing"
)

func TestScopeText(t *testing.T) {
	for _, c := range []struct {
		s    Scope
		want string
	}{
		{Scope{Mine: true, Keys: true, Others: 3}, "mine · e: everyone · 3 running by others"},
		{Scope{Mine: true, Keys: true}, "mine · e: everyone"},
		{Scope{Mine: true, Others: 3}, "mine · 3 running by others"},
		{Scope{Mine: true, Keys: true, Others: 3, LoginUnread: LoginRetry}, "mine · e: everyone · 3 running by others · reopen to retry: some may be hidden"},
		{Scope{Everyone: true, Keys: true, LoginUnread: LoginRetry}, "everyone · e: mine"},
		{Scope{Everyone: true, Keys: true}, "everyone · e: mine"},
		{Scope{Everyone: true, Keys: true, Loading: true}, "everyone · loading"},
		{Scope{Everyone: true}, "everyone"},
		{Scope{Unknown: true, Keys: true}, "everyone: cannot tell who you are, set user in the local config"},
		{Scope{}, ""},
	} {
		if got := ScopeText(c.s, " · "); got != c.want {
			t.Errorf("%+v: %q, want %q", c.s, got, c.want)
		}
	}
}

// TestLoginNoteOnANarrowScreen: the count and what to do about the login both
// survive the cut (#7592).
func TestLoginNoteOnANarrowScreen(t *testing.T) {
	for note, short := range map[string]string{
		LoginRetry: "reopen to retry", NoLogin: "no usable login", LoginExpired: "login expired", LoginRefused: "login refused",
		NoLoginEmail: "no login email", UnverifiedEmail: "unverified email",
	} {
		for width, want := range map[int]string{60: short, 80: note} {
			f := Render(View{}, RenderOptions{Width: width, Scope: Scope{Mine: true, Keys: true, Others: 3, LoginUnread: note}})
			if s := strings.Join(f.Lines, "\n"); !strings.Contains(s, "3 running by others · "+want) {
				t.Errorf("%d columns: %q is cut:\n%s", width, want, s)
			}
		}
	}
}

const twoPeople = `{"acme%2Fapp":{"m1":{"repo":"acme/app","title":"mine one","requestedBy":"sam@example.com"},` +
	`"o1":{"repo":"acme/app","title":"alex one","requestedBy":"alex@example.com"},` +
	`"o2":{"repo":"acme/app","title":"alex two","requestedBy":"alex@example.com"},` +
	`"o3":{"repo":"acme/app","title":"alex three","requestedBy":"alex@example.com"}}}`

// TestKeyEToggles: e shows everyone's running rows at once, says it is loading
// until the scan behind it has read everyone, and hides them again.
func TestKeyEToggles(t *testing.T) {
	x := newTM(t)
	x.m.o.Viewer = Viewer{Names: []string{"sam@example.com"}}
	loading, asked := false, []bool{}
	x.m.o.SetEveryone = func(on bool) { asked, loading = append(asked, on), on }
	x.m.o.Loading = func() bool { return loading }
	x.seed()
	x.upd(ev(SrcAgents, "/", twoPeople, x.now))
	if s := x.screen(); strings.Contains(s, "alex one") || !strings.Contains(s, "mine one") || !strings.Contains(s, "mine · e: everyone · 3 running by others") {
		t.Fatalf("the default is not the person's own work:\n%s", s)
	}
	x.key("e")
	if s := x.screen(); !strings.Contains(s, "alex one") || !strings.Contains(s, "everyone · loading") {
		t.Fatalf("e did not show everyone:\n%s", s)
	}
	loading = false
	x.m.Update(renderMsg{})
	if s := x.screen(); strings.Contains(s, "loading") || !strings.Contains(s, "everyone · e: mine") {
		t.Fatalf("the tick after the scan still says loading:\n%s", s)
	}
	x.key("e")
	if s := x.screen(); strings.Contains(s, "alex one") {
		t.Fatalf("e did not go back:\n%s", s)
	}
	if len(asked) != 2 || !asked[0] || asked[1] {
		t.Fatalf("the scan was asked %v", asked)
	}
}

func TestKeyEDoesNothingUnderLaunchedBy(t *testing.T) {
	x := newTM(t)
	x.m.o.Viewer = Viewer{Names: []string{"sam@example.com"}, ByFlag: true}
	x.m.o.RunFilter = RunFilter{Launchers: []string{"alex@example.com"}}
	x.seed()
	x.upd(ev(SrcAgents, "/", twoPeople, x.now))
	before := x.screen()
	x.key("e")
	if x.screen() != before || strings.Contains(before, "e: ") {
		t.Fatalf("e changed a view --launched-by chose, or is offered there:\n%s", x.screen())
	}
}

// TestKillPromptCountsHiddenRuns: K stops the whole project, so its prompt
// counts what the scope and --repo hide.
func TestKillPromptCountsHiddenRuns(t *testing.T) {
	x := newTM(t)
	x.m.o.Viewer = Viewer{Names: []string{"sam@example.com"}}
	x.m.o.RepoKey = "acme%2Flib"
	x.seed()
	x.upd(ev(SrcAgents, "/", twoPeople, x.now))
	x.key("K")
	if p := x.m.flow.Prompt(); !strings.Contains(p, "4 running, 3 by others") {
		t.Fatalf("prompt = %q", p)
	}
	x.key("esc")
	x.upd(ev(SrcAgents, "/", strings.ReplaceAll(twoPeople, "alex@", "sam@"), x.now))
	x.key("K")
	if p := x.m.flow.Prompt(); !strings.Contains(p, "4 running") || strings.Contains(p, "by others") {
		t.Fatalf("prompt = %q", p)
	}
}
