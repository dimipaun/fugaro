package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/localrelay"
)

// relayIdentity is the person's own mint for the relay, a variable so that no
// test mints a real credential.
var relayIdentity = func(ctx context.Context, serviceURL string) (personMint, error) {
	return personIdentity(ctx, serviceURL, "a local run's calls are forwarded")
}

func newLocalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "local",
		Short:  "Local runs' own processes (internal)",
		Hidden: true,
		Args:   cobra.NoArgs,
	}
	cmd.AddCommand(newLocalRelayCmd())
	return cmd
}

// newLocalRelayCmd takes a project and never a URL: the person's token goes
// only to the service that project's config names.
func newLocalRelayCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:    "relay",
		Short:  "Forward local runs' calls to the credentials service (internal)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			_, lc, err := selectProject(ctx, o)
			if err != nil {
				return err
			}
			opts, err := relayOptions(ctx, lc)
			if err != nil {
				return err
			}
			return localrelay.Serve(ctx, opts)
		},
	}
	addCloudFlags(cmd, &o)
	return cmd
}

// relayOptions is the relay of this project's service and this person: what the
// relay serves with, and what a launch names to localrelay.Ensure.
func relayOptions(ctx context.Context, lc *localcfg.Config) (localrelay.Options, error) {
	var none localrelay.Options
	raw := configuredCredentialsServiceURL(lc)
	if raw == "" {
		return none, userErr("this project has no credentials service: local runs need one")
	}
	if err := checkSlipServiceURL(raw); err != nil {
		return none, userErr("%w", err)
	}
	service, err := url.Parse(raw)
	if err != nil {
		return none, userErr("the credentials service URL cannot be read")
	}
	present, alternate := personMintTokens(func(ctx context.Context) (personMint, error) { return relayIdentity(ctx, raw) })
	token, err := present(ctx)
	if err != nil {
		return none, err
	}
	person := personEmailOf(raw, token)
	if person == "" {
		return none, userErr("your Google ID token names no account: run gcloud auth application-default login")
	}
	state, err := localcfg.CheckoutsPath(os.Getenv)
	if err != nil {
		return none, userErr("%w", err)
	}
	return localrelay.Options{
		Dir: filepath.Dir(state), Key: localrelay.Key(raw, person),
		Service: service, Token: present, Alternate: alternate,
	}, nil
}

// personTokenEmail reads whose token this machine holds. The signature is the
// service's to check.
func personTokenEmail(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Email
}
