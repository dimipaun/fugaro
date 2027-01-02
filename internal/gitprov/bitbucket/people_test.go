package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// peopleServer serves pages of path, endlessly repeating the last when endless.
func peopleServer(t *testing.T, path string, endless bool, pages ...string) (ListOptions, *[]url.Values) {
	t.Helper()
	var asked []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repositories/acme/app":
			io.WriteString(w, `{"is_private":false}`)
		case path:
			page := pages[min(len(asked), len(pages)-1)]
			asked = append(asked, r.URL.Query())
			next := ""
			if endless || len(asked) < len(pages) {
				next = fmt.Sprintf(`,"next":"http://%s%s?page=%d"`, r.Host, path, len(asked)+1)
			}
			io.WriteString(w, `{"values":[`+page+`]`+next+`}`)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	return ListOptions{Workspace: "acme", Token: "t", BaseURL: srv.URL}, &asked
}

func TestPeople(t *testing.T) {
	ctx := context.Background()
	const ana, ben = `{"type":"user","account_id":"b:1","nickname":"ana","display_name":"Ana"}`, `{"type":"user","account_id":"b:2","nickname":"ben"}`
	const bot, gone = `{"type":"app_user","account_id":"b:9","nickname":"ci"}`, `{"type":"user","nickname":"gone"}`
	want := []Person{{ID: "b:1", Handle: "ana", Name: "Ana"}, {ID: "b:2", Handle: "ben"}}

	t.Run("members", func(t *testing.T) {
		const path = "/workspaces/acme/members"
		o, _ := peopleServer(t, path, false, `{"user":`+ana+`},{"user":`+bot+`}`, `{"user":`+gone+`},{"user":`+ben+`}`)
		if got, err := WorkspaceMembers(ctx, o); err != nil || !slices.Equal(got, want) {
			t.Errorf("WorkspaceMembers = %v, %v, want %v", got, err, want)
		}
		o, _ = peopleServer(t, path, true, `{"user":`+ana+`}`)
		if _, err := WorkspaceMembers(ctx, o); !errors.Is(err, ErrListTooLong) {
			t.Errorf("an endless listing = %v", err)
		}
		o, _ = peopleServer(t, "/none", false)
		var se *httpjson.StatusError
		if _, err := WorkspaceMembers(ctx, o); !errors.As(err, &se) || se.Status != http.StatusForbidden {
			t.Errorf("a refused listing = %v", err)
		}
	})

	t.Run("pull requests", func(t *testing.T) {
		const path = "/repositories/acme/app/pullrequests"
		o, asked := peopleServer(t, path, true,
			`{"author":`+ana+`,"reviewers":[`+bot+`],"participants":[{"user":`+ana+`}]},{"author":null}`,
			`{"author":`+gone+`,"reviewers":[`+ben+`]}`)
		got, public, err := PullRequestPeople(ctx, o, "app")
		if err != nil || !public || !slices.Equal(got, want) {
			t.Errorf("PullRequestPeople = %v, %v, %v, want %v", got, public, err, want)
		}
		if len(*asked) != maxPeoplePages {
			t.Errorf("%d pages were read, want %d", len(*asked), maxPeoplePages)
		}
		if q := (*asked)[0]; !reflect.DeepEqual(q["state"], []string{"OPEN", "MERGED", "DECLINED"}) || q.Get("pagelen") != "50" ||
			q.Get("sort") != "-created_on" || q.Get("fields") != "+values.participants,+values.reviewers" {
			t.Errorf("the listing was asked with %v", q)
		}
	})
}
