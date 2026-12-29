package cli

//fugaro:labels unplaced

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The profile job every fixture's run is on: one profile per provider, and one
// catalog entry that is the default, so a repository maps to exactly one job.
const (
	pjGitHubProfile    = "standard"
	pjBitbucketProfile = "standard-bitbucket"
	pjEntry            = "app"
)

// pjProfileJob is the profile job a run of the canonical repository is on.
func pjProfileJob(canonical string) string {
	if strings.HasPrefix(canonical, "bitbucket/") {
		return gcp.ProfileJobName(pjBitbucketProfile, pjEntry)
	}
	return gcp.ProfileJobName(pjGitHubProfile, pjEntry)
}

// pjClaims are the run identity's fw, fpu and fpj claims, the claim set a
// profile job's run is served by.
func pjClaims(workflow, canonical string) map[string]any {
	return map[string]any{"fw": workflow, "fpu": string(identitywire.PurposeCode), "fpj": pjProfileJob(canonical)}
}

// pjPolicy is the published node a profile job's run is admitted by: the inner
// reader's node with one profile per provider over the repositories named and a
// catalog whose one entry is the default. A fixture whose node publishes none
// of this is the installation before a profile was declared, which no run is
// served on.
type pjPolicy struct {
	inner credsvc.PolicyReader
	repos []string
}

func (p pjPolicy) Shared(ctx context.Context) (*projectpolicy.Policy, bool, error) {
	doc := map[string]any{"version": projectpolicy.Version, "allow_repos": p.repos}
	if p.inner != nil {
		in, found, err := p.inner.Shared(ctx)
		if err != nil {
			return nil, false, err
		}
		if found {
			raw, err := json.Marshal(in)
			if err != nil {
				return nil, false, err
			}
			doc = nil
			if err := json.Unmarshal(raw, &doc); err != nil {
				return nil, false, err
			}
		}
	}
	byProvider := map[string][]string{}
	for _, r := range p.repos {
		prov, _, _ := strings.Cut(r, "/")
		byProvider[prov] = append(byProvider[prov], r)
	}
	profiles := map[string]any{}
	provs := make([]string, 0, len(byProvider))
	for prov := range byProvider {
		provs = append(provs, prov)
	}
	sort.Strings(provs)
	for _, prov := range provs {
		name := pjGitHubProfile
		if prov == "bitbucket" {
			name = pjBitbucketProfile
		}
		profiles[name] = map[string]any{"provider": prov, "cpu": 1, "memory": "2Gi", "timeout_class": "1h", "allow_repos": byProvider[prov]}
	}
	doc["job_shapes"] = profiles
	doc["image_catalog"] = map[string]any{"entries": []any{map[string]any{
		"name": pjEntry, "default": true,
		"source": map[string]any{"kind": "dockerfile", "repo": "acme/app", "path": ".fugaro/app.Dockerfile"},
	}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, false, err
	}
	return projectpolicy.Decode(raw)
}
