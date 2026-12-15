//go:build darwin || linux

package cli

//fugaro:labels project

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func TestPublishedProviderListIsStar(t *testing.T) {
	for _, allow := range [][]string{nil, {"acme/app"}} {
		lc := &localcfg.Config{Providers: map[string]config.ModelProvider{"p": {AllowDataTo: allow}}}
		got := policyProviders(lc)["p"].AllowDataTo
		if !slices.Equal(got, []string{"*"}) {
			t.Errorf("allow_data_to %v published as %v, want [*]", allow, got)
		}
	}
}
