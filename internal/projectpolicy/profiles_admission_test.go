package projectpolicy

import (
	"slices"
	"testing"
)

// admissionPolicy is a project enrolling a workspace by pattern, with a
// profile that still writes the narrow list the release behind wrote.
func admissionPolicy(t *testing.T, profile string) *Policy {
	t.Helper()
	p, err := decodeProfiles(t, `{"standard":{"provider":"github","cpu":1,"memory":"1Gi","timeout_class":"1h"},"backends":`+profile+`}`)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowRepos = []string{"github/acme/*"}
	return p
}

func TestAdmitsIgnoresProfileAllowRepos(t *testing.T) {
	for name, profile := range map[string]string{
		"a written list": `{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/one"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := admissionPolicy(t, profile)
			if ok, err := p.Admits("backends", "github/acme/three"); err != nil || !ok {
				t.Errorf("Admits = %v, %v; want true from the project's list alone", ok, err)
			}
			if msg, err := p.AdmissionRefusal("backends", "github/acme/three"); err != nil || msg != "" {
				t.Errorf("AdmissionRefusal = %q, %v; want none", msg, err)
			}
			if got, err := p.ProfileAllowRepos("backends"); err != nil || !slices.Equal(got, p.AllowRepos) {
				t.Errorf("ProfileAllowRepos = %v, %v; want the project's list", got, err)
			}
		})
	}
}

func TestAdmitsStillGatesProviderAndProjectList(t *testing.T) {
	p := admissionPolicy(t, `{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/one"]}`)
	for _, repo := range []string{"bitbucket/acme/one", "github/other/one"} {
		if ok, err := p.Admits("backends", repo); err != nil || ok {
			t.Errorf("Admits(%s) = %v, %v; want a refusal", repo, ok, err)
		}
		if msg, err := p.AdmissionRefusal("backends", repo); err != nil || msg == "" {
			t.Errorf("AdmissionRefusal(%s) = %q, %v; want a sentence", repo, msg, err)
		}
	}
}
