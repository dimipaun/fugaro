package credsvc

import (
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ProfileJobsFor lets the external deployer-list test reach profileJobsFor;
// infra imports credsvc, so the test cannot live in package credsvc.
func ProfileJobsFor(p *projectpolicy.Policy, canonical string) []string {
	var out []string
	for _, j := range profileJobsFor(p, canonical) {
		out = append(out, gcp.ProfileJobName(j.Profile, j.Entry))
	}
	return out
}
