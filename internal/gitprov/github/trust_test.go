package github

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

var _ gitprov.TrustReader = (*Provider)(nil)

// permissionAPI answers the permission read per login with answer, and
// returns the logins asked about, in order.
func permissionAPI(t *testing.T, answer func(w http.ResponseWriter, login string)) (*Provider, *[]string) {
	t.Helper()
	var asked []string
	p := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		login, ok := strings.CutPrefix(r.URL.Path, "/repos/acme/web/collaborators/")
		if !ok {
			return false
		}
		login, ok = strings.CutSuffix(login, "/permission")
		if !ok || r.Method != http.MethodGet {
			return false
		}
		asked = append(asked, login)
		answer(w, login)
		return true
	})
	return p, &asked
}

func permission(w http.ResponseWriter, level string, id int) {
	fmt.Fprintf(w, `{"permission":%q,"role_name":"custom","user":{"login":"x","id":%d}}`, level, id)
}

// said is a comment by login, minute minutes into the day.
func said(login, id string, minute int) gitprov.Comment {
	return gitprov.Comment{Author: login, AuthorID: id, CreatedAt: at("2026-09-20T10:00:00Z").Add(time.Duration(minute) * time.Minute)}
}

func TestHostTrustGitHub(t *testing.T) {
	p, asked := permissionAPI(t, func(w http.ResponseWriter, login string) {
		switch login {
		case "writer":
			permission(w, "write", 1001)
		case "admin":
			permission(w, "admin", 1002)
		case "reader":
			permission(w, "read", 1003)
		case "nobody":
			permission(w, "none", 1004)
		case "renamed": // the login is another account's by now
			permission(w, "admin", 9999)
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	})
	got, err := p.HostTrust(ctx, []gitprov.Comment{
		said("writer", "1001", 1), said("writer", "1001", 2), said("admin", "1002", 3), said("reader", "1003", 4),
		said("nobody", "1004", 5), said("renamed", "1005", 6), said("gone", "1006", 7), said("ghost", "", 8),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"1001": gitprov.ReasonWriteAccess, "1002": gitprov.ReasonWriteAccess}
	if !maps.Equal(got.Reasons, want) || got.Refused != "" || got.NotAsked != 0 {
		t.Errorf("got %+v, want reasons %v", got, want)
	}
	if want := []string{"gone", "renamed", "nobody", "reader", "admin", "writer"}; !slices.Equal(*asked, want) {
		t.Errorf("asked about %q, want each author once, newest first: %q", *asked, want)
	}
}

func TestHostTrustAsksNothingForNoAuthor(t *testing.T) {
	p, asked := permissionAPI(t, func(http.ResponseWriter, string) {})
	if got, err := p.HostTrust(ctx, nil); err != nil || len(got.Reasons) != 0 || len(*asked) != 0 {
		t.Fatalf("got %+v, %v; asked %q", got, err, *asked)
	}
}

func TestCollaboratorsAreAskedFirst(t *testing.T) {
	p, asked := permissionAPI(t, func(w http.ResponseWriter, login string) {
		id, _ := strconv.Atoi(strings.TrimPrefix(login, "u"))
		permission(w, "write", id)
	})
	old := said("u1", "1", 0)
	old.Collaborator = true
	comments := []gitprov.Comment{old}
	for i := 2; i <= 60; i++ {
		comments = append(comments, said(fmt.Sprintf("u%d", i), strconv.Itoa(i), i))
	}
	got, err := p.HostTrust(ctx, comments)
	if err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 50 || (*asked)[0] != "u1" || (*asked)[1] != "u60" || (*asked)[49] != "u12" {
		t.Errorf("asked about %q", *asked)
	}
	if got.NotAsked != 10 || len(got.Reasons) != 50 {
		t.Errorf("not asked = %d, reasons = %d; want 10 and 50", got.NotAsked, len(got.Reasons))
	}
}

func TestBotsAreNotAskedAbout(t *testing.T) {
	p, asked := permissionAPI(t, func(w http.ResponseWriter, _ string) { permission(w, "write", 2001) })
	bot := said("helper[bot]", "2001", 1)
	bot.Bot = true
	// The same account where the host did not say it is a bot.
	got, err := p.HostTrust(ctx, []gitprov.Comment{said("helper", "2001", 0), bot, said("helper", "2001", 2)})
	if err != nil || len(got.Reasons) != 0 || got.NotAsked != 0 || len(*asked) != 0 {
		t.Fatalf("got %+v, %v; asked %q", got, err, *asked)
	}
}

func TestARefusedPermissionReadKeepsWhatItFound(t *testing.T) {
	p, asked := permissionAPI(t, func(w http.ResponseWriter, login string) {
		if login == "first" {
			permission(w, "write", 1001)
			return
		}
		http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
	})
	got, err := p.HostTrust(ctx, []gitprov.Comment{said("third", "1003", 1), said("second", "1002", 2), said("first", "1001", 3)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Reasons["1001"] != gitprov.ReasonWriteAccess || len(got.Reasons) != 1 || len(*asked) != 2 {
		t.Errorf("got %+v, asked %q", got, *asked)
	}
	if got.Refused == "" || len(got.Refused) > 140 || strings.Contains(got.Refused, "integration") {
		t.Errorf("refused = %q, want one short line without GitHub's body", got.Refused)
	}
}

func TestARateLimitIsAPassingFailure(t *testing.T) {
	for name, answer := range map[string]func(w http.ResponseWriter){
		"rate limit": func(w http.ResponseWriter) {
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		},
		"retry after": func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, `{"message":"slow down"}`, http.StatusForbidden)
		},
		"401": func(w http.ResponseWriter) { http.Error(w, `{}`, http.StatusUnauthorized) },
		"408": func(w http.ResponseWriter) { http.Error(w, `{}`, http.StatusRequestTimeout) },
		"429": func(w http.ResponseWriter) { http.Error(w, `{}`, http.StatusTooManyRequests) },
		"502": func(w http.ResponseWriter) { http.Error(w, `{}`, http.StatusBadGateway) },
		"network": func(w http.ResponseWriter) { // dropped mid-answer: net/http itself resends one dropped before
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, `{"permission":`)
		},
		"no permission": func(w http.ResponseWriter) { fmt.Fprint(w, `{}`) },
	} {
		t.Run(name, func(t *testing.T) {
			p, asked := permissionAPI(t, func(w http.ResponseWriter, _ string) { answer(w) })
			got, err := p.HostTrust(ctx, []gitprov.Comment{said("ana", "1001", 1)})
			if err == nil {
				t.Fatalf("got %+v and no error", got)
			}
			if len(*asked) != 1 {
				t.Errorf("sent %d requests, want 1", len(*asked))
			}
		})
	}
}

// A refused token mint is no answer about a person.
func TestAFailedMintIsNotAnAnswer(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		p := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/app/installations/777/access_tokens" {
				return false
			}
			http.Error(w, `{"message":"no"}`, status)
			return true
		})
		if got, err := p.HostTrust(ctx, []gitprov.Comment{said("ana", "1001", 1)}); err == nil {
			t.Errorf("mint %d: got %+v and no error", status, got)
		}
	}
}
