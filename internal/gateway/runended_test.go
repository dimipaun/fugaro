package gateway_test

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
)

// The gateway cannot import the service, so what it spells is compared here.
func TestRunEndedCodeMirrored(t *testing.T) {
	if gateway.ErrorRunEnded != credsvc.ErrorRunEnded || credsvc.ErrorRunEnded != "run_ended" {
		t.Errorf("run_ended: gateway %q, service %q", gateway.ErrorRunEnded, credsvc.ErrorRunEnded)
	}
	if gateway.GitProxyPrefix != credsvc.BitbucketProxyPrefix {
		t.Errorf("proxy prefix: gateway %q, service %q", gateway.GitProxyPrefix, credsvc.BitbucketProxyPrefix)
	}
}
