package cli

//fugaro:labels run,repos

import (
	"slices"
	"strings"
	"testing"
)

func fanOutView(names ...string) *reposView {
	v := &reposView{}
	for _, n := range names {
		v.Repos = append(v.Repos, reposViewRepo{Canonical: n})
	}
	return v
}

func TestFanOutSelectUnionSortedDeduped(t *testing.T) {
	v := fanOutView("github/x/b", "github/x/a", "github/y/c", "github/x/d")
	got, err := selectFanOut(v, []string{"y/c", "github/x/a", "Y/C.git"}, []string{"x/*", "x/b"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"github/x/a", "github/x/b", "github/x/d", "github/y/c"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFanOutSelectRefusals(t *testing.T) {
	v := fanOutView("github/x/a", "bitbucket/x/a", "github/y/c")
	for name, tc := range map[string]struct {
		repos, globs []string
		want         string
	}{
		"glob matches nothing":  {nil, []string{"z/*"}, "z/*"},
		"unknown repository":    {[]string{"y/nope"}, nil, "y/nope"},
		"nothing given":         {nil, nil, "needs repositories"},
		"ambiguous provider":    {[]string{"x/a"}, nil, "provider"},
		"unknown provider form": {[]string{"gitlab/y/c"}, nil, "gitlab/y/c"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := selectFanOut(v, tc.repos, tc.globs)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, %v; want an error naming %q", got, err, tc.want)
			}
		})
	}
}

func TestFanOutSelectEmptyView(t *testing.T) {
	if got, err := selectFanOut(fanOutView(), nil, []string{"*/*"}); err == nil {
		t.Fatalf("got %v, want a refusal", got)
	}
}

func TestFanOutSelectGlobCase(t *testing.T) {
	v := fanOutView("github/x/a", "github/xk/b")
	got, err := selectFanOut(v, nil, []string{"X/*"})
	if err != nil || !slices.Equal(got, []string{"github/x/a"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	// The Kelvin sign must not fold to "k": a look-alike name is not the repository.
	if got, err := selectFanOut(v, nil, []string{"xK/*"}); err == nil {
		t.Fatalf("look-alike glob matched %v", got)
	}
}
