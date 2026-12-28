package cli

import (
	"os"
	"sync"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// checkoutNamedProjects are the GCP projects this process selected on a
// checkout's gcp_project: alone. It is process-wide because a mint knows only a
// URL, and one that missed the mark would send the token.
var checkoutNamedProjects sync.Map

// noteSharedProject records who named the GCP project of a shared config: the
// person, with --gcp-project, or the checkout alone.
func noteSharedProject(flag, checkout string) error {
	if flag != "" {
		if err := localcfg.TrustTokenProject(os.Getenv, flag); err != nil {
			return userErr("recording GCP project %s: %v", flag, err)
		}
		return nil
	}
	if checkout != "" {
		checkoutNamedProjects.Store(checkout, true)
	}
	return nil
}

// checkTokenProjects refuses to send a token or a secret, or to write a local
// config, while the process acts on a project that only a checkout names and
// this machine has not used (#6691).
func checkTokenProjects() error {
	var refusal error
	checkoutNamedProjects.Range(func(k, _ any) bool {
		gcp := k.(string)
		switch ok, err := localcfg.TokenProjectTrusted(os.Getenv, gcp); {
		case err != nil:
			refusal = userErr("checking whether this machine has used GCP project %s: %v", gcp, err)
		case !ok:
			refusal = userErr("only this checkout names GCP project %s: to trust it, run `fugaro runs ls --gcp-project %s`", gcp, gcp)
		}
		return refusal == nil
	})
	return refusal
}
