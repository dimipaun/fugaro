package cli

//fugaro:labels local

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/localrelay"
)

func TestRelayCommandIsHidden(t *testing.T) {
	cmd, _, err := NewRootCmd().Find([]string{"local", "relay"})
	if err != nil || cmd.Name() != "relay" || !cmd.Hidden || !cmd.Parent().Hidden {
		t.Fatalf("fugaro local relay: %v, hidden %v: %v", cmd.Name(), cmd.Hidden, err)
	}
	if f := cmd.Flags().Lookup("url"); f != nil {
		t.Error("the relay's service is its project config's, never a flag's")
	}
}

func TestRelayOptionsPerServiceAndPerson(t *testing.T) {
	token := func(email string) string {
		return "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"`+email+`"}`)) + ".s"
	}
	email := "a@example.com"
	saved := relayIdentity
	t.Cleanup(func() { relayIdentity = saved })
	relayIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: token(email)}, nil }
	lc := &localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: "https://svc.example.run.app"}}

	o, err := relayOptions(t.Context(), lc)
	if err != nil {
		t.Fatal(err)
	}
	if o.Service.String() != lc.CredentialsService.URL || o.Key != localrelay.Key(lc.CredentialsService.URL, email) {
		t.Errorf("service %s, key %s", o.Service, o.Key)
	}
	if tok, err := o.Token(t.Context()); err != nil || tok != token(email) {
		t.Errorf("token %q, %v", tok, err)
	}
	email = "b@example.com"
	other, err := relayOptions(t.Context(), lc)
	if err != nil || other.Key == o.Key {
		t.Errorf("another person shares the key %s: %v", other.Key, err)
	}

	relayIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: "opaque"}, nil }
	if _, err := relayOptions(t.Context(), lc); err == nil {
		t.Error("a token naming no person was accepted")
	}
	if _, err := relayOptions(t.Context(), &localcfg.Config{}); err == nil || !strings.Contains(err.Error(), "no credentials service") {
		t.Errorf("no service: %v", err)
	}
}
