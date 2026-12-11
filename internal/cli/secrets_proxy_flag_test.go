package cli

//fugaro:labels secrets

import "testing"

func TestSecretsHasNoProxyFlag(t *testing.T) {
	for _, name := range []string{"set", "allow"} {
		cmd := newSecretsCmd()
		sub, _, err := cmd.Find([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		if sub.Flags().Lookup("proxy") != nil {
			t.Errorf("secrets %s still takes --proxy", name)
		}
	}
}
