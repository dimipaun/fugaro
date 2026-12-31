package cli

import (
	"os"
	"sync"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// checkoutNamedProjects are the GCP projects this process selected on the word of
// a checkout's gcp_project: or of a sign-in link's config, with who named them. It is process-wide because a mint knows only a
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
		checkoutNamedProjects.Store(checkout, "this checkout")
	}
	return nil
}

// trustNamedLink records that the person named, with --gcp-project, a project whose
// config a sign-in link wrote.
func trustNamedLink(flag string) error {
	linked, err := localcfg.LinkWritten(os.Getenv, flag)
	if err == nil && linked {
		err = localcfg.TrustTokenProject(os.Getenv, flag)
	}
	if err != nil {
		return userErr("recording GCP project %s: %v", flag, err)
	}
	return nil
}

// noteLinkedProject marks a selected project whose config a sign-in link wrote.
func noteLinkedProject(lc *localcfg.Config) {
	if lc == nil {
		return
	}
	// A record that cannot be read is marked too: checkTokenProjects refuses it.
	if linked, err := localcfg.LinkWritten(os.Getenv, lc.GCPProject); err != nil || linked {
		checkoutNamedProjects.Store(lc.GCPProject, "a sign-in link")
	}
}

// checkLinkedProject refuses to act with a person's gcloud login on a project only
// a sign-in link names.
func checkLinkedProject(lc *localcfg.Config) error {
	linked, err := localcfg.LinkWritten(os.Getenv, lc.GCPProject)
	if err == nil && !linked {
		return nil
	}
	return checkTokenProject(lc.GCPProject, "a sign-in link")
}

// checkTokenProjects refuses to send a token or a secret, or to write a local
// config, while the process acts on a project that only a checkout names and
// this machine has not used (#6691). A sign-in link's project is held to the same.
// It is about gcloud's login: a `fugaro login` session's own tokens need no trust.
func checkTokenProjects() error {
	var refusal error
	checkoutNamedProjects.Range(func(k, who any) bool {
		refusal = checkTokenProject(k.(string), who.(string))
		return refusal == nil
	})
	return refusal
}

func checkTokenProject(gcp, who string) error {
	switch ok, err := localcfg.TokenProjectTrusted(os.Getenv, gcp); {
	case err != nil:
		return userErr("checking whether this machine has used GCP project %s: %v", gcp, err)
	case !ok:
		return userErr("only %s names GCP project %s: to trust it, run `fugaro runs ls --gcp-project %s`", who, gcp, gcp)
	}
	return nil
}
