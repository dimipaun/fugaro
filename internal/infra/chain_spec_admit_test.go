package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/routing"
)

func TestChainSourceServesIgnoresAdmit(t *testing.T) {
	for _, s := range []routing.Source{
		{Kind: routing.KindAnthropic},
		{Kind: routing.KindProvider, Provider: "acme", Admit: []string{"github/acme/other"}},
		{Kind: routing.KindVertex, Admit: []string{}},
		{Kind: routing.KindPool, Pool: "team"},
	} {
		if !ChainSourceServes(s, "github/acme/widget") {
			t.Errorf("%s source does not serve a repository its admit list omits: allow_repos gates it in the service (D4209)", s.Kind)
		}
	}
}
