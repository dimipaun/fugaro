package cli

//fugaro:labels init

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
)

// Readers older than the retired lists still gate a chain source by its admit,
// so the writer publishes the project's admission there.
func TestPublishedChainAdmitIsAllowRepos(t *testing.T) {
	lc := &localcfg.Config{ModelRouting: routing.Table{{Match: "m", Chain: []routing.Source{
		{Kind: routing.KindProvider, Provider: "p", Admit: []string{"github/x/y"}},
		{Kind: routing.KindAnthropic},
		{Kind: routing.KindVertex},
		{Kind: routing.KindPool, Pool: "q"},
		{Kind: routing.KindLauncherPool},
	}}}}
	allow := []string{"github/acme/*"}
	got := modelRoutingForPublish(lc, nil, []config.Pool{{Name: "q"}}, allow).Entries[0].Chain
	for i, s := range got {
		want := allow
		if s.Kind == routing.KindPool || s.Kind == routing.KindLauncherPool {
			want = nil
		}
		if !slices.Equal(s.Admit, want) {
			t.Errorf("source %d (%s) admits %v, want %v", i, s.Kind, s.Admit, want)
		}
	}
	if len(lc.ModelRouting[0].Chain[0].Admit) != 1 || lc.ModelRouting[0].Chain[0].Admit[0] != "github/x/y" {
		t.Error("the local config's table was rewritten")
	}
}
