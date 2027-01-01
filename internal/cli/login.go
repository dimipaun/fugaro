package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/browserlogin"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// `fugaro login` signs this computer in to a project with a Google account, with
// no gcloud (docs/superpowers/specs/2026-12-31-login-without-gcloud-design.md).
// The session it keeps is internal/personsession's.

const (
	loginPage         = mobilesession.InviteLinkBase + "computer/"
	loginCallbackPath = "/done"
	// loginClosingPage says nothing of how it went: the terminal does.
	loginClosingPage = "<!doctype html><meta charset=\"utf-8\"><title>fugaro</title>" +
		"<p>Return to the terminal. You can close this window.</p>\n"
)

// Tests replace these.
var (
	loginOpenBrowser = browserlogin.Open
	loginWait        = 5 * time.Minute

	loginGoogleKeys credsvc.KeySource = credsvc.NewGoogleKeys(credsvc.WithKeysEndpoint(credsvc.GoogleOAuthCertsURL))
)

func newLoginCmd() *cobra.Command {
	o := &cloudOptions{}
	cmd := &cobra.Command{
		Use:   "login [LINK]",
		Short: "Sign this computer in to a project with your Google account",
		Long: `Sign this computer in to a project, in your browser. It needs no gcloud and no
Google Cloud access of your own.

The first time, pass the link an admin sent you (` + "`fugaro invite`" + ` prints it), in
quotes. With no link it signs in to the project your config names, and proves who
you are with your gcloud login if you have one.

It also installs the Claude Code plugin, which ` + "`fugaro update`" + ` keeps up to date.

The session is kept in the operating system's keychain and never in a file. On
Windows Fugaro has no keychain store yet: use a gcloud login there. The session
ends after 30 days without use, or with ` + "`fugaro logout`" + `.

An agent session is refused: a person runs it at their own terminal.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			link := ""
			if len(args) == 1 {
				link = args[0]
			}
			return runLogin(cmd, *o, link)
		},
	}
	addCloudFlags(cmd, o)
	return cmd
}

func newLogoutCmd() *cobra.Command {
	o := &cloudOptions{}
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "End this computer's sign-in to a project",
		Long: `End the session ` + "`fugaro login`" + ` started: remove it from the operating system's
keychain and end it at the project's service. The project's config stays:
` + "`fugaro project leave`" + ` takes that away too. A gcloud login is not touched.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runLogout(cmd, *o) },
	}
	addCloudFlags(cmd, o)
	return cmd
}

// loginTarget is where a sign-in goes and what proves the person there.
type loginTarget struct {
	endpoint, nonce, googleToken string
	// lc is the selected project, nil for a link, and written says its config is
	// already a file of this computer.
	lc      *localcfg.Config
	written bool
}

func runLogin(cmd *cobra.Command, o cloudOptions, link string) error {
	ctx := cmd.Context()
	terminal := stdinIsTerminal(cmd.InOrStdin())
	if m := agentMarker(os.Getenv, terminal); m != "" {
		return userErr("a person signs in, at their own terminal: run fugaro login there. %s", initflow.AgentRefusal(m))
	}
	if !terminal {
		return userErr("fugaro login needs a terminal and a browser: run it at your own computer")
	}
	target, err := loginTargetOf(ctx, o, link)
	if errors.Is(err, personsession.ErrSignInAgain) {
		// The ended session could not check the published address. Without it the
		// check is made, or noted, as for one who never signed in.
		return userErr("your last sign-in has ended: run fugaro logout, then fugaro login")
	}
	if err != nil {
		return err
	}
	if err := personsession.CheckKeychain(ctx); err != nil {
		return userErr("%w", err)
	}
	login, err := personsession.Begin(ctx, target.endpoint)
	if err != nil {
		return loginErr(err)
	}
	assertion, err := loginInBrowser(ctx, cmd, target.endpoint, login.Binding())
	if err != nil {
		return err
	}
	answer, err := login.Finish(ctx, assertion, target.nonce, target.googleToken, loginLabel())
	if err == nil {
		// The config goes first: with it on disk, a failure after it is retried by
		// a plain `fugaro login`, though the link is used.
		if err = loginConfig(ctx, target, answer); err == nil {
			err = login.Store(ctx, answer)
		}
	}
	if err != nil {
		_ = login.Abandon(ctx, answer)
		return loginErr(err)
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s (GCP project %s) as %s (%s)\n",
		safetext.Field(answer.ProjectID), safetext.Field(answer.GCPProject), safetext.Field(answer.Email), answer.Role); err != nil {
		return err
	}
	// The sign-in stands whatever becomes of the plugin.
	if err := installPluginFor(ctx, cmd, answer.ProjectID); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "the Claude Code plugin is not installed; `%s` installs it: %s\n", updateLineFor(answer.ProjectID), oneLine(err.Error()))
	}
	return nil
}

// loginErr is a person's to act on when the service refused, and a remote
// failure otherwise.
func loginErr(err error) error {
	if r := (*personsession.Refusal)(nil); errors.As(err, &r) {
		if r.Code == computersession.CodeSignInAgain {
			return userErr("the sign-in could not be verified or took too long: run fugaro login again")
		}
		return userErr("%w", err)
	}
	return remote(err)
}

func loginTargetOf(ctx context.Context, o cloudOptions, link string) (loginTarget, error) {
	if link != "" {
		if o.config != "" || o.project != "" || o.gcpProject != "" || o.region != "" {
			return loginTarget{}, userErr("a link names its own project: drop --config, --project, --gcp-project and --region")
		}
		invite, err := parseInviteLink(link)
		return loginTarget{endpoint: invite.Endpoint, nonce: invite.Nonce}, err
	}
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		if names, lerr := localcfg.Projects(os.Getenv); lerr == nil && len(names) == 0 && !errors.Is(err, personsession.ErrSignInAgain) {
			return loginTarget{}, userErr("this computer has no project yet: run fugaro login with the link an admin sent you")
		}
		return loginTarget{}, err
	}
	endpoint, err := pairMobileEndpoint(lc)
	if err != nil {
		return loginTarget{}, err
	}
	// Signing in makes a published config this computer's own, whose address is
	// asked about no more, so it is asked about here.
	service := configuredCredentialsServiceURL(lc)
	// A config already here needs no trust to sign in: personIdentity asks for it
	// before it sends a proof.
	if sel.Path == "" {
		if err := checkTokenProjects(); err != nil {
			return loginTarget{}, err
		}
	}
	if err := checkSharedAddress(ctx, service); err != nil {
		return loginTarget{}, err
	}
	if endpoint, err = loginEndpoint(endpoint); err != nil {
		return loginTarget{}, err
	}
	t := loginTarget{endpoint: endpoint, lc: lc, written: sel.Path != ""}
	// No gcloud login is not a refusal: the service knows a person who has signed
	// in before, and says so when it needs a link.
	if mint, err := personIdentity(ctx, service, "signing in proves who you are"); err == nil {
		t.googleToken = mint.Token
	}
	return t, nil
}

// parseInviteLink reads what an admin's link carries. It is unauthenticated text.
func parseInviteLink(raw string) (mobilesession.InviteLink, error) {
	var link mobilesession.InviteLink
	bad := userErr("that is not an invitation link: paste the whole link an admin sent you, in quotes")
	doc, ok := strings.CutPrefix(strings.TrimSpace(raw), mobilesession.InviteLinkBase+"#")
	if !ok {
		return link, bad
	}
	data, err := base64.RawURLEncoding.DecodeString(doc)
	if err != nil || json.Unmarshal(data, &link) != nil {
		return link, bad
	}
	if link.V > mobilesession.InviteLinkVersion {
		return link, userErr("a newer Fugaro made this link: upgrade this one, then run fugaro login again")
	}
	if link.V != mobilesession.InviteLinkVersion || link.Nonce == "" {
		return link, bad
	}
	link.Endpoint, err = loginEndpoint(link.Endpoint)
	return link, err
}

// loginEndpointRE admits the addresses a browser's URL and mobilesession.AudienceOf
// spell alike. A last label that starts with a digit is an IP address to a browser,
// and a path part that starts with a dot, escaped or not, may be one it resolves.
var loginEndpointRE = regexp.MustCompile(`^https://([a-z0-9-]+\.)*[a-z][a-z0-9-]*(:[1-9][0-9]{0,4})?(/([A-Za-z0-9_-]|%[013-9A-Fa-f][0-9A-Fa-f]|%2[0-9A-DFa-df])([A-Za-z0-9._~-]|%[0-9A-Fa-f]{2})*)*$`)

// loginEndpoint is the address in the form the assertion's audience has.
func loginEndpoint(raw string) (string, error) {
	endpoint, ok := mobilesession.AudienceOf(raw)
	if !ok || !loginEndpointRE.MatchString(endpoint) {
		return "", userErr("the sign-in service's address is not a plain https URL: ask an admin for a new link")
	}
	return endpoint, nil
}

// loginInBrowser sends the person to the sign-in page and waits for the
// assertion it hands back on a loopback address.
func loginInBrowser(ctx context.Context, cmd *cobra.Command, endpoint, challenge string) (string, error) {
	state, err := browserlogin.RandomState()
	if err != nil {
		return "", remote(err)
	}
	ln, err := browserlogin.Listen()
	if err != nil {
		return "", userErr("no loopback port could be opened for the sign-in: %v", err)
	}
	defer ln.Close()
	page, err := loginPageURL(endpoint, challenge, state, ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		return "", err
	}
	answer := browserlogin.Serve(ctx, ln, loginCallbackPath, state, loginClosingPage, loginAssertion)
	defer answer.Close()
	host := endpoint
	if u, err := url.Parse(endpoint); err == nil {
		host = u.Host
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Opening your browser to sign in at %s. If it does not open, use this address:\n%s\n", safetext.Field(host), page)
	_ = loginOpenBrowser(page)
	assertion, err := answer.Wait(loginWait)
	if errors.Is(err, browserlogin.ErrNoAnswer) {
		return "", userErr("nobody signed in within %s: run fugaro login again", loginWait)
	}
	return assertion, err
}

func loginPageURL(endpoint, challenge, state string, port int) (string, error) {
	doc, err := json.Marshal(struct {
		Endpoint  string `json:"endpoint"`
		Challenge string `json:"challenge"`
		Port      int    `json:"port"`
		State     string `json:"state"`
	}{endpoint, challenge, port, state})
	if err != nil {
		return "", err
	}
	return loginPage + "#" + base64.RawURLEncoding.EncodeToString(doc), nil
}

// loginReasonRE is a code such as INVALID_CONTINUE_URI: any page on this computer
// can send the answer, so nothing else is printed.
var loginReasonRE = regexp.MustCompile(`^[A-Za-z_]{3,60}$`)

func loginAssertion(q url.Values) (string, error) {
	switch q.Get("error") {
	case "":
	case "cancelled":
		return "", userErr("the sign-in was cancelled: run fugaro login to try again")
	case "refused":
		if why := q.Get("reason"); loginReasonRE.MatchString(why) {
			return "", userErr("Google refused the sign-in (%s): run fugaro login again", why)
		}
		return "", userErr("the sign-in page refused that account: run fugaro login again with your Google account")
	case "other_sign_in":
		return "", userErr("another Fugaro sign-in has this address: use another, or delete it and its project list (join.fugaro.dev/delete-account/) and be re-invited")
	case "unavailable":
		return "", remote(errors.New("signing in is not available right now: try again in a few minutes"))
	default:
		return "", remote(errors.New("the sign-in page reported a failure: run fugaro login again"))
	}
	if a := q.Get("assertion"); a != "" {
		return a, nil
	}
	return "", remote(errors.New("the sign-in page sent nothing back: run fugaro login again"))
}

// loginLabel is this computer's name for people, in the contract's bounds.
func loginLabel() string {
	host, _ := os.Hostname()
	host = strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return -1
		}
		return r
	}, host)
	return host[:min(len(host), 64)]
}

// loginConfig writes the project's config, or checks the one this computer has.
// The answer is only what the service says, so it never replaces a config and
// never claims a project another service or another name already has here.
func loginConfig(ctx context.Context, t loginTarget, a computersession.LoginResponse) error {
	if !config.ProjectNameRE.MatchString(a.ProjectID) || !config.GCPProjectRE.MatchString(a.GCPProject) {
		return remote(errors.New("the sign-in service names no usable project: ask an admin to run fugaro update"))
	}
	name, gcp := a.ProjectID, a.GCPProject
	if t.lc != nil && (t.lc.Name != name || t.lc.GCPProject != gcp) {
		return userErr("the service signed you in to %s (%s), not %s (%s): ask an admin for a link", name, gcp, t.lc.Name, t.lc.GCPProject)
	}
	if t.written {
		return nil
	}
	names, err := localcfg.Projects(os.Getenv)
	if err != nil {
		return userErr("reading this computer's project configs: %w", err)
	}
	joined, badJoins, err := localcfg.ReadJoined(os.Getenv)
	if err == nil {
		err = badJoins[name]
	}
	if err != nil {
		return userErr("reading the projects this computer joined: %w", err)
	}
	for n, g := range joined {
		if (n == name) != (g == gcp) {
			return userErr("this computer joined %s as %s, but the sign-in says %s is %s: if that is right, run `fugaro project leave %s` first", n, g, name, gcp, n)
		}
	}
	// The person typed a joined project's ID, and its daemon serves it with no key.
	isJoined := joined[name] == gcp
	anchor := SharedAnchor{Name: name, GCPProject: gcp, Bucket: "fugaro-runs-" + gcp}
	exists := false
	for _, n := range names {
		held, path, err := localcfg.LoadProject(os.Getenv, n)
		switch {
		case err != nil && n == name:
			return userErr("this computer's config of %s cannot be read: %w", n, err)
		case err != nil:
			continue
		case n == name && held.GCPProject != gcp:
			return userErr("%s here is GCP project %s, and the link's is %s: move %s away if the link is right", n, held.GCPProject, gcp, path)
		case n != name && held.GCPProject == gcp:
			return userErr("GCP project %s is %s on this computer, and the link calls it %s: ask an admin for a new link", gcp, n, name)
		case n == name:
			if own, err := pairMobileEndpoint(held); err == nil {
				if !sameHost(own, t.endpoint) {
					return userErr("%s here has another sign-in address than this link: ask an admin for a new link", n)
				}
				return markLinkedAgain(t, gcp, isJoined)
			}
			exists = true
		}
	}
	data, err := withoutDocumentLocalKeys([]byte(a.Config), nil)
	if err == nil {
		data, _, err = withoutTopLevel(data, retiredProjectKey)
	}
	var c *localcfg.Config
	if err == nil {
		c, err = parseProjectDoc(data, anchor)
	}
	if err != nil {
		return remote(fmt.Errorf("the project's config cannot be used: %w", err))
	}
	if err := loginProvesConfig(ctx, t.endpoint, c, a); err != nil {
		return err
	}
	if exists {
		return nil
	}
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		return userErr("%w", err)
	}
	// Before the config, which would otherwise count as the person's own word.
	if t.lc == nil && !isJoined {
		if err := localcfg.NoteLinkWritten(os.Getenv, gcp); err != nil {
			return userErr("recording that a link names GCP project %s: %w", gcp, err)
		}
	}
	if err := localcfg.NoteLoginWritten(os.Getenv, gcp); err != nil {
		return userErr("recording the sign-in to GCP project %s: %w", gcp, err)
	}
	// A project that was the only one here stays the one a bare command means.
	known, err := localcfg.KnownProjects(os.Getenv)
	if err != nil {
		return userErr("%w", err)
	}
	if err := keepDefault(known, name); err != nil {
		return userErr("saving the default project: %w", err)
	}
	if isJoined {
		data = append(data, "\norchestrator_daemon: true\n"...)
	}
	// A local half with no project file is another life of this project's.
	if err := backupStrayLocalHalf(path, time.Now()); err != nil {
		return userErr("backing up %s: %w", localcfg.LocalHalfPath(path), err)
	}
	if err := localcfg.WriteConfigFile(path, data); err != nil {
		return userErr("writing the project's config: %w", err)
	}
	return nil
}

// markLinkedAgain puts back the mark of a config that a sign-in wrote and a link
// names again, where the mark was deleted by hand. A person's own config gets none.
func markLinkedAgain(t loginTarget, gcp string, isJoined bool) error {
	if t.lc != nil || isJoined {
		return nil
	}
	wrote, err := localcfg.LoginWritten(os.Getenv, gcp)
	if err == nil && wrote {
		err = localcfg.NoteLinkWritten(os.Getenv, gcp)
	}
	if err != nil {
		return userErr("recording that a link names GCP project %s: %w", gcp, err)
	}
	return nil
}

// loginProvesConfig checks that the config came from the project it names. Only
// that project's service can lend its shared account's Google-signed token for its
// credentials service, and the sign-in address is that service's sibling.
func loginProvesConfig(ctx context.Context, endpoint string, c *localcfg.Config, a computersession.LoginResponse) error {
	service := strings.TrimSuffix(configuredCredentialsServiceURL(c), "/")
	if service == "" {
		return userErr("the project's config names no credentials service: ask an admin to run fugaro update")
	}
	own, err := pairMobileEndpoint(c)
	if err == nil {
		own, err = loginEndpoint(own)
	}
	if err != nil || own != endpoint {
		return userErr("the project's config does not name this sign-in address: ask an admin for a new link")
	}
	account, ok := computersession.AccountFor(a.Role, c.GCPProject)
	if !ok {
		return userErr("the sign-in service gave no role this release knows: ask an admin")
	}
	audience := service
	if _, ok := a.FrontDoor[audience]; !ok {
		audience += "/"
	}
	err = credsvc.VerifyServiceAccountToken(ctx, loginGoogleKeys, a.FrontDoor[audience], account, audience, time.Now())
	switch {
	case errors.Is(err, credsvc.ErrUnavailable):
		return remote(errors.New("Google's public keys could not be read, so the project is unproven: run fugaro login again"))
	case errors.Is(err, credsvc.ErrTokenTime):
		return userErr("the project's proof is not valid at this computer's time: check its clock, then run fugaro login again")
	case err != nil:
		return userErr("the sign-in service did not prove it is GCP project %s's: ask an admin before you try again", c.GCPProject)
	}
	return nil
}

func runLogout(cmd *cobra.Command, o cloudOptions) error {
	ctx := cmd.Context()
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return err
	}
	had, told, err := personsession.Logout(ctx, lc.GCPProject)
	name := safetext.Field(lc.Name)
	switch {
	case err != nil:
		return remote(fmt.Errorf("signing out of %s: %w", name, err))
	case !had:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "This computer is not signed in to %s\n", name)
		return err
	case told != nil:
		return remote(fmt.Errorf("signed out on this computer, but %s was not told: %w", name, told))
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed out of %s\n", name)
	return err
}
