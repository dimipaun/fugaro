// secrets_intake.go is the client half of the secrets intake (DS2.3): the
// `fugaro secrets user …` and `fugaro secrets shared …` families, which are
// what a person uses to put a credential of their own — or, as an admin, one
// the project shares — where the intake can serve it.
//
// WHY A SECOND FAMILY BESIDE `secrets set`. Today's `fugaro secrets set` writes
// one repository's or the project's Secret Manager container with the person's
// own project IAM (docs/project-secrets/spec.md), and it keeps that meaning
// and those flags. The intake is the other writer: it holds the write and the
// delete under the two name prefixes (fugaro_u_<sub>_<name>, fugaro_p_<name>)
// and nothing else, it derives the owner from the verified identity rather than
// from anything the request says (R3, R12), and it is what makes a per-user
// credential possible at all — a container whose owner is a <sub> is not
// something a person's project IAM can name. So the two families sit beside
// each other rather than one replacing the other, and the verbs that reach the
// intake say so in their own names.
//
// WHAT THIS FILE IS, AND WHAT IT IS NOT. It reads a value from stdin or a
// hidden prompt and posts it; it lists names and dates; it deletes by name. It
// never reads a value back — the intake has no route that answers one
// (intake.Routes) — it never mints anything itself (personIdentity runs the
// person's own gcloud), and it holds no credential of its own. Every refusal
// F9 and F12 ask for is made before anything is read and before the service is
// reached, in credsOwnerOnly's own order.
//
// WHERE THE INTAKE IS. The installation's intake is its own Cloud Run service,
// deployed by the installation module and served by this binary's hidden
// `intake serve` (intake_serve.go). `fugaro update` records its address in the
// project's own config (intake.url, D3770), and intakeURLOf reads that key
// first. A config an older release wrote has no such key, and the swap of the
// credentials service's own address is the fallback for it (one function,
// secretsIntakeServiceURL). An installation whose config records neither key is
// refused by name, with `fugaro update` as the step that writes them. A
// selection that fell back to the published shared config is not refused for
// it: selectProject fences the address instead (service_fence.go).

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// intakeServiceName is the Cloud Run service the intake is served from, as the
// installation module names it (DS2.2): the leading label of its own URL, and
// the whole of what secretsIntakeServiceURL's swap needs. It is named here
// rather than imported because internal/infra has no constant for it yet —
// DS2.2 owns that half, and the Terraform test that holds the module's service
// name to this one belongs with it.
const intakeServiceName = "fugaro-intake"

// The bounds of one call: a body the service would not read and an answer this
// client will not hold are both refused here, before anything is sent or
// decoded. maxIntakeAnswerBytes is the larger of the intake's two documents (a
// listing of one prefix) with room to spare.
//
// maxIntakeBodyBytes is the intake's own bound on a request's body
// (internal/intake's maxBodyBytes), written as the same arithmetic rather than
// as a round number: a value is Secret Manager's 64 KiB, base64d, inside the
// envelope the request adds around it, and a bound of this CLI's own that
// admitted a body the intake refuses would send a call only to have it
// rejected there. The envelope is the intake's own 1 KiB — the scope, the
// name at Secret Manager's longest, and the quoting around all three — and it
// is spelled here because that constant is the intake's own file's.
const (
	maxIntakeAnswerBytes = 512 << 10
	intakeEnvelopeBytes  = 1 << 10
	maxIntakeBodyBytes   = (maxSecretBytes+2)/3*4 + intakeEnvelopeBytes
)

// intakeTimeout bounds one call. The intake answers from Secret Manager and the
// admin list in a second when it answers at all.
const intakeTimeout = 60 * time.Second

// newSecretsUserCmd is `fugaro secrets user`: the credentials one person owns.
func newSecretsUserCmd() *cobra.Command {
	return newSecretsIntakeGroupCmd(intake.ScopeUser)
}

// newSecretsSharedCmd is `fugaro secrets shared`: the project's own prefix,
// which the intake serves to an admin alone (D1935, D1940).
func newSecretsSharedCmd() *cobra.Command {
	return newSecretsIntakeGroupCmd(intake.ScopeShared)
}

// newSecretsIntakeGroupCmd builds one of the two groups. The two are the same
// three verbs with the same flags, and the scope is the whole of what they
// differ in — which prefix, and therefore who may run it. It is a function of
// the scope rather than two spellings so that a verb added to one is added to
// the other, which is what the caller of a family whose halves are one API
// wants.
func newSecretsIntakeGroupCmd(scope intake.Scope) *cobra.Command {
	word := intakeScopeWord(scope)
	cmd := &cobra.Command{
		Use:   word,
		Short: intakeGroupShort(scope),
		// Set so cobra doesn't answer an unknown subcommand by quoting it:
		// `fugaro secrets user <value>` must not echo the value.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return userErr("unknown secrets %s subcommand; want set, ls or rm (see fugaro secrets %s --help)", word, word)
		},
	}
	// pflag quotes an unknown flag, and a value pasted in the wrong place could
	// be one (`-sk-ant-…`): these commands get their own fixed message, in the
	// shape the family's is (newSecretsCmd).
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return userErr("unknown or malformed flag; secrets %s commands take --json, --config, --project, --gcp-project and --region, and never the value", word)
	})
	cmd.AddCommand(newSecretsIntakeSetCmd(scope), newSecretsIntakeLsCmd(scope), newSecretsIntakeRmCmd(scope))
	return cmd
}

// intakeScopeWord is the scope's own word, which is what the verbs are spelled
// with: the intake's scope vocabulary is the constant, and a second spelling of
// "user" or "shared" in this package would be a second word for one thing.
func intakeScopeWord(scope intake.Scope) string { return string(scope) }

func intakeGroupShort(scope intake.Scope) string {
	if scope == intake.ScopeShared {
		return "Store, list and remove the secrets the project shares (an admin's)"
	}
	return "Store, list and remove the secrets you own"
}

// secretsIntakeOptions is the flags the six verbs share: the project selection
// every cloud command has, and --json on the answer.
type secretsIntakeOptions struct {
	cloud  cloudOptions
	asJSON bool
}

func (o *secretsIntakeOptions) addFlags(cmd *cobra.Command) {
	addCloudFlags(cmd, &o.cloud)
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print machine-readable output")
}

// newSecretsIntakeSetCmd is `fugaro secrets user set NAME` (and its shared
// twin). Like `fugaro secrets set` it has no flag or argument that takes the
// value (Global Constraint: a value comes from stdin or a hidden prompt only).
func newSecretsIntakeSetCmd(scope intake.Scope) *cobra.Command {
	var o secretsIntakeOptions
	word := intakeScopeWord(scope)
	cmd := &cobra.Command{
		Use:   "set NAME",
		Short: "Store a secret's value, read from stdin or a hidden prompt, through the intake",
		Long: `Store the value of NAME through the installation's secrets intake, as a new
version: the container is created if it doesn't exist, and a second call with
the same name rotates it.

The value is read only from stdin: pipe or redirect it in (fugaro secrets ` + word + ` set
github-token < token-file), or, when stdin is a terminal, paste it at a hidden
prompt. It is never taken from an argument, a flag or the environment, and
never printed. One trailing newline (\n or \r\n) is dropped, and the command
says so. A value is one line of 4 bytes to 64 KiB with no whitespace at either
end. The one value that spans lines is the GitHub App key's PEM, and it has no
business here: ` + "`fugaro creds set " + multilineSecret + "`" + ` is the command that stores
one, and the intake's two prefixes refuse that name (R7). Ctrl-C at the prompt
stores nothing and restores the terminal.

The value travels to the intake and is written there by the intake's own
account: this command sends it over the installation's own endpoint, with the
person's own Google ID token as the caller, and holds no write of its own in
Secret Manager.

` + intakeScopeNote(scope) + `

The installation's intake is deployed by ` + "`fugaro update`" + `: an installation whose
release predates it, or one whose deployment does not answer the intake's
routes, is refused with that command as the whole upgrade.`,
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return userErr("secrets %s set needs the secret's NAME", word)
			case len(args) > 1:
				return userErr("pass the value on stdin, never as an argument: arguments land in shell history and process lists")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return secretsIntakeSet(cmd, o, scope, args[0])
		},
	}
	o.addFlags(cmd)
	return cmd
}

// newSecretsIntakeLsCmd is `fugaro secrets user ls`: the names and the dates.
func newSecretsIntakeLsCmd(scope intake.Scope) *cobra.Command {
	var o secretsIntakeOptions
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the secrets under this prefix: names and dates, never values",
		Long: `List the installation's intake's containers under this prefix: the names and
the dates they were made, and no version's value. The intake has no route that
answers a value at all, so this command cannot print one whatever it is asked.

` + intakeScopeNote(scope),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return secretsIntakeLs(cmd, o, scope)
		},
	}
	o.addFlags(cmd)
	return cmd
}

// newSecretsIntakeRmCmd is `fugaro secrets user rm NAME`.
func newSecretsIntakeRmCmd(scope intake.Scope) *cobra.Command {
	var o secretsIntakeOptions
	word := intakeScopeWord(scope)
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a secret this prefix holds",
		Long: `Remove the container NAME through the installation's intake: the container and
every version in it, which is the only way back from a value stored under a
name that was meant for something else.

` + intakeScopeNote(scope),
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return userErr("secrets %s rm needs the secret's NAME", word)
			case len(args) > 1:
				return userErr("secrets %s rm takes one NAME", word)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return secretsIntakeRm(cmd, o, scope, args[0])
		},
	}
	o.addFlags(cmd)
	return cmd
}

// intakeScopeNote is the paragraph of a verb's help that says whose prefix the
// run is about, in the words the intake's own scope rules use.
func intakeScopeNote(scope intake.Scope) string {
	if scope == intake.ScopeShared {
		return `Scope: the project's own prefix, fugaro_p_<name>, which the intake serves
to an admin on the installation's derived admin list and to nobody else
(D1935, D1940). A caller who is not on it is refused by the intake, by name,
and nothing is written.`
	}
	return `Scope: your own prefix, fugaro_u_<your account id>_<name>. The owner is
taken from the identity token this command presents and never from anything
this command says about itself, so no caller can write under another person's
prefix (R3, R12).`
}

// secretsIntakeRefusal is the refusal every one of the six verbs makes, in
// credsOwnerOnly's order and for its reason (F9, F12): a coding agent's
// session, a run's own process, and the GODEBUG http2debug leak, all before
// anything is read and before the config is opened. did is what the refusal
// says was not done: "stored", "listed" or "removed".
//
// The agent check is a speed bump and not a boundary, exactly as it is for
// `fugaro creds`: an agent's session runs under the person's credentials and
// can unset its own marker. What it buys is that no agent goes through the
// program by accident, and that no run's process — whose environment the
// platform sets, not the agent — reaches the intake at all.
func secretsIntakeRefusal(getenv func(string) string, did string) error {
	if m := agentMarker(getenv, processTerminal()); m != "" {
		return userErr("nothing was %s: the secrets intake is called with your own Google ID token, which is the person's and not an agent's, so it is run by a person at their own terminal: %s", did, initflow.AgentRefusal(m))
	}
	if m := managedFlagRunMarker(getenv); m != "" {
		return userErr("nothing was %s: the secrets intake is called with the person's own Google ID token, and this process is a Fugaro run's (%s is set)", did, m)
	}
	return refuseHTTP2Debug(getenv)
}

// secretsIntakeStore is the one value-write of this family: the intake's create
// route, the caller's own ID token and an answer read strictly. The callers differ
// in the request they build and in nothing else. The intake never answers with a
// value; one that repeated it whole, plain or in a form redact.Exact knows, does
// not get it printed. A value it cut short or encoded another way is not caught,
// and a value that is an ordinary word is taken out of an error's advice too: no
// echo can be told from the word, and the value must win.
func secretsIntakeStore(ctx context.Context, serviceURL string, req intake.CreateRequest, what string) (intake.SecretAnswer, error) {
	var answer intake.SecretAnswer
	err := secretsIntakeDo(ctx, serviceURL, secretsIntakeCall{
		Path: intake.CreatePath,
		What: what,
		Body: req,
		Out:  &answer,
	})
	value, _ := base64.StdEncoding.DecodeString(req.Value)
	clean := redact.ExactFunc([]string{string(value), oneLine(string(value)), req.Value})
	// The container's own name is kept whole: a login's value is often a word of it.
	// Its owner is not ours to vouch for, so one that holds the value is an echo.
	if n, perr := secretname.Parse(answer.ID); perr != nil || n.Name != req.Name || clean(n.ID) != n.ID {
		answer.ID = clean(answer.ID)
	}
	answer.Version = clean(answer.Version)
	if err != nil {
		if msg := clean(err.Error()); msg != err.Error() {
			err = &intakeRedacted{msg, err}
		}
	}
	return answer, err
}

// intakeRedacted is a failure whose text repeated the value it was about: msg is
// what is printed, and err keeps its kind and exit code.
type intakeRedacted struct {
	msg string
	err error
}

func (e *intakeRedacted) Error() string { return e.msg }
func (e *intakeRedacted) Unwrap() error { return e.err }

// secretsIntakeSet stores one value through the intake. The order is the whole
// of its safety: the refusals, then the address (from local config, before a
// person is ever prompted for a credential), then the value, then the call.
func secretsIntakeSet(cmd *cobra.Command, o secretsIntakeOptions, scope intake.Scope, name string) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "stored"); err != nil {
		return err
	}
	lc, err := intakeConfigOf(ctx, o.cloud, "stored")
	if err != nil {
		return err
	}
	serviceURL, err := intakeURLOf(lc)
	if err != nil {
		return err
	}
	// Not the PEM read: `name == multilineSecret` is the old family's, and every
	// name this family writes is one line, because the only value that spans
	// lines belongs to a reserved platform name the intake refuses (R7) — the
	// grammar and this help say the same thing.
	value, err := readSecret(ctx, cmd.InOrStdin(), cmd.ErrOrStderr(), name, false)
	if err != nil {
		return err
	}
	answer, err := secretsIntakeStore(ctx, serviceURL,
		intake.CreateRequest{Scope: scope, Name: name, Value: base64.StdEncoding.EncodeToString(value)},
		"a secret of yours is stored")
	if err != nil {
		return err
	}
	intakeWriteWaitsForService(cmd, lc)
	if o.asJSON {
		return printIntakeAnswer(cmd, answer)
	}
	// The line names what was written and never a byte of it: the version and
	// the container are what the person who stored it needs to find it again in
	// Secret Manager, which is what `secrets set`'s own step line names.
	fmt.Fprintf(cmd.OutOrStdout(), "stored %s (version %s in %s)\n",
		pluginwire.Printable(name), dash(answer.Version), dash(answer.ID))
	return nil
}

// secretsIntakeLs asks the intake for a listing and prints it.
func secretsIntakeLs(cmd *cobra.Command, o secretsIntakeOptions, scope intake.Scope) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "listed"); err != nil {
		return err
	}
	serviceURL, err := secretsIntakeServiceURL(ctx, o.cloud, "listed")
	if err != nil {
		return err
	}
	var answer intake.ListAnswer
	if err := secretsIntakeDo(ctx, serviceURL, secretsIntakeCall{
		Path: intake.ListPath,
		What: "your secrets are listed",
		Body: intake.ListRequest{Scope: scope},
		Out:  &answer,
	}); err != nil {
		return err
	}
	if o.asJSON {
		return printIntakeAnswer(cmd, answer)
	}
	return printIntakeListing(cmd.OutOrStdout(), scope, answer)
}

// secretsIntakeRm removes one container by name.
func secretsIntakeRm(cmd *cobra.Command, o secretsIntakeOptions, scope intake.Scope, name string) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "removed"); err != nil {
		return err
	}
	serviceURL, err := secretsIntakeServiceURL(ctx, o.cloud, "removed")
	if err != nil {
		return err
	}
	var answer intake.DeleteAnswer
	if err := secretsIntakeDo(ctx, serviceURL, secretsIntakeCall{
		Path: intake.DeletePath,
		What: "a secret of yours is removed",
		Body: intake.DeleteRequest{Scope: scope, Name: name},
		Out:  &answer,
	}); err != nil {
		return err
	}
	if o.asJSON {
		return printIntakeAnswer(cmd, answer)
	}
	// A named delete that matches nothing is not an empty answer: the intake
	// refuses it by type (no_such_secret, a 404 this call turns into the user
	// error), and the only delete answered as done with nothing removed is the
	// admin's sweep by owner (DS2.4), which this verb does not make.
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", strings.Join(printableAll(answer.Deleted), ", "))
	return err
}

// printIntakeAnswer prints one of the intake's own answers as the document it
// is: the wire shape is the service's (internal/intake), so a reader of --json
// reads the same fields the service wrote, and this command adds none.
func printIntakeAnswer(cmd *cobra.Command, answer any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(answer)
}

// printIntakeListing prints a listing the way the rest of this family prints
// one: two columns, and no value anywhere.
func printIntakeListing(w io.Writer, scope intake.Scope, answer intake.ListAnswer) error {
	if len(answer.Secrets) == 0 {
		subject := "for you"
		if scope == intake.ScopeShared {
			subject = "for the project"
		}
		_, err := fmt.Fprintf(w, "no secrets stored %s\n", subject)
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCREATED")
	for _, s := range answer.Secrets {
		created := ""
		if !s.Created.IsZero() {
			created = s.Created.UTC().Format("2006-01-02 15:04")
		}
		fmt.Fprintln(tw, dash(s.Name)+"\t"+dash(created))
	}
	return tw.Flush()
}

// printableAll is pluginwire.Printable over a list: a name or an id that came
// back from another writer is text this process prints, and it is escaped the
// way every other name this family prints is.
func printableAll(ss []string) []string {
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, pluginwire.Printable(s))
	}
	return out
}

// secretsIntakeCall is one call: the route, the document to send, the document
// to read the answer into, and the work the caller's own identity is minted
// FOR (personIdentity's `what`, which is what a refusal of the mint reads as).
type secretsIntakeCall struct {
	Path string
	What string
	Body any
	Out  any
}

// secretsIntakeDo is the one seam every call goes through, and it is a package
// variable so that a test drives the verbs with no service and no credential
// (run.go's slipGrant is the same seam for the launch's own call).
var secretsIntakeDo = func(ctx context.Context, serviceURL string, c secretsIntakeCall) error {
	return secretsIntakeOver(ctx, serviceURL, c)
}

// secretsIntakeIdentity mints the caller's own Google ID token for serviceURL.
// It is personIdentity — the mint both other callers of the installation's
// services present — so there is one answer to "who is calling" on this side of
// the wire, and the intake verifies exactly that token (credsvc.VerifyLauncher,
// DS1.2). It is a package variable for the same reason every other seam here
// is: no test mints a real credential.
var secretsIntakeIdentity = func(ctx context.Context, serviceURL, what string) (personMint, error) {
	return personIdentity(ctx, serviceURL, what)
}

// intakeUnconfirmed is a call the intake may have done all the same: its answer
// never came, could not be read, or says the work could not be accounted for.
type intakeUnconfirmed struct{ error }

type intakeSignInKey struct{}

// withOneIntakeSignIn makes the calls under the context present one sign-in, so
// two stores that belong together are not a sign-in apart.
func withOneIntakeSignIn(ctx context.Context) context.Context {
	return context.WithValue(ctx, intakeSignInKey{}, new(personMint))
}

// intakeSignIn is the caller's identity for one call: the context's own sign-in
// while it is fresh, else a new one.
func intakeSignIn(ctx context.Context, serviceURL, what string) (personMint, error) {
	held, _ := ctx.Value(intakeSignInKey{}).(*personMint)
	if held != nil && held.Token != "" {
		if exp := personTokenExpiry(held.Token); exp.IsZero() || personMintNow().Before(exp.Add(-personMintRefreshSkew)) {
			return *held, nil
		}
	}
	m, err := secretsIntakeIdentity(ctx, serviceURL, what)
	if err != nil || held == nil {
		return m, err
	}
	if next := m.Gcloud; next != nil {
		// Asked for only once the service refused m, so later calls present this one.
		m.Gcloud = func(ctx context.Context) (string, error) {
			tok, err := next(ctx)
			if err == nil {
				*held = personMint{Token: tok}
			}
			return tok, err
		}
	}
	// Held with that Gcloud: a later call may be the first one refused.
	*held = m
	return m, nil
}

// secretsIntakeOver makes one call: the route the intake declares, the caller's
// own ID token as the bearer, a body the service reads strictly and an answer
// this client reads strictly (Convention 6 — a field neither release knows is
// refused rather than ignored, in both directions).
//
// Every failure names the field or the status and never a value: the request
// body carries the credential, so no sentence here may quote what it sent, and
// the answer never carries a value at all.
func secretsIntakeOver(ctx context.Context, serviceURL string, c secretsIntakeCall) error {
	// The route is appended to the address, and the check admits a trailing
	// slash (a scheme and a host is what it asks for), so the slash comes off
	// before it is: `https://host/` + `/v1/…` is a path the intake refuses.
	serviceURL = strings.TrimSuffix(serviceURL, "/")
	if err := checkIntakeServiceURL(serviceURL); err != nil {
		return err
	}
	payload, err := json.Marshal(c.Body)
	if err != nil {
		return remote(errors.New("the request this call is made of could not be written"))
	}
	if len(payload) > maxIntakeBodyBytes {
		// The name is what this can still be about: a value over Secret
		// Manager's 64 KiB is refused before this, by the read that took it.
		return userErr("this call's request is larger than the intake reads in one body: a value is Secret Manager's 64 KiB at most, and a name is at most 255 bytes")
	}
	identity, err := intakeSignIn(ctx, serviceURL, c.What)
	if err != nil {
		return err
	}
	resp, err := personMintDo(ctx, identity, func(ctx context.Context, token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, serviceURL+c.Path, bytes.NewReader(payload))
		if err != nil {
			return nil, userErr("the installation's intake address is not one a call can be made to")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		// A front end replaces Authorization; the person's own token also travels here.
		req.Header.Set(credsvc.HeaderPersonIdentity, token)
		return secretsIntakeClient().Do(req)
	})
	if err != nil {
		away := fmt.Errorf("the installation's intake could not be reached at %s: %v", safetext.Field(serviceURL), err)
		if dial := (*net.OpError)(nil); errors.As(err, &dial) && dial.Op == "dial" {
			return remote(away)
		}
		return remote(&intakeUnconfirmed{away})
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIntakeAnswerBytes+1))
	if err != nil {
		return remote(&intakeUnconfirmed{errors.New("the intake's answer could not be read")})
	}
	if len(data) > maxIntakeAnswerBytes {
		return remote(&intakeUnconfirmed{errors.New("the intake's answer is larger than this call's")})
	}
	if resp.StatusCode != http.StatusOK {
		return intakeRefusal(serviceURL, c.Path, resp.StatusCode, data)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c.Out); err != nil {
		return remote(&intakeUnconfirmed{errors.New("the intake's answer is not the document this call reads")})
	}
	// One document and nothing after it: the intake's own reader refuses a body
	// that carries more than one JSON value, and an answer carrying two would
	// be one this call read the half of.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return remote(&intakeUnconfirmed{errors.New("the intake's answer carries more than one document")})
	}
	return nil
}

// intakeRefusal turns a non-200 answer into this CLI's refusal. The intake's
// own answer is read first, and it is what the person reads: the service's
// typed body (credsvc.ReadWireError), whose sentences name the field and never
// a value — "you are not on the admin list" among them, which is a 403 the
// intake writes itself.
//
// A body that is not that contract's is the deployment's rather than the
// intake's, and the statuses that mean it are said in the words of the one
// command that fixes them: 404 and 405 are a service that does not serve these
// routes (an installation whose release predates the intake), and 403 with no
// typed body is IAM refusing the caller before the intake ever saw the call
// (Cloud Run invoker is per service, and DS2.2's deployment grants it to the
// launcher class). Every other status is passed through with its type.
func intakeRefusal(serviceURL, path string, status int, body []byte) error {
	if e, err := credsvc.ReadWireError(status, body); err == nil {
		msg := fmt.Sprintf("the installation's intake refused this call (%s, %d)", pluginwire.Printable(e.Error), status)
		if e.Message != "" {
			msg += ": " + oneLine(e.Message)
		}
		// The workspace's half of the launcher refusal (WC3): a workspace's
		// intake admits the people on the workspace's roster, and the service's
		// own sentence says only that the caller is not a launcher. This client
		// cannot tell a workspace's project from an ordinary installation's —
		// the key that says so (workspace_members) is the owner's own and is
		// stripped from every config another person receives — so the sentence
		// is a rule and its two readings, and never a diagnosis. The roster the
		// intake admits from is the one the workspace owner's `fugaro update`
		// publishes, which is why a person added since that update is the
		// second reading and waits for the next one (D2971).
		if e.Error == intake.ErrorUnverifiedLauncher {
			msg += "; the intake of a workspace's project admits the people on the workspace's roster, so a person refused here is either not on that roster yet or was added since the workspace's owner last ran `fugaro update`"
		}
		if e.Error == intake.ErrorStateUnavailable {
			// Also what an intake answers when its audit line fails after the write. It
			// answers a failure before the write alike, so "maybe" is all this can say.
			return remote(&intakeUnconfirmed{errors.New(msg)})
		}
		return userErr("%s", msg)
	}
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusForbidden:
		return userErr("the installation's intake does not answer %s at %s (%d): the routes are served by the installation's own intake service, deployed by `fugaro update`, which is the whole upgrade — run it and try again", path, safetext.Field(serviceURL), status)
	}
	err := fmt.Errorf("the installation's intake refused this call (%d) and its answer is not one this release reads", status)
	if status >= http.StatusInternalServerError {
		// A front end's own 502 or 504 says nothing of what the intake did.
		err = &intakeUnconfirmed{err}
	}
	return remote(err)
}

// secretsIntakeClient is the client a call is made with: it never follows a
// redirect, because the request carries the caller's own identity token and a
// followed 307 or 308 would carry it to whatever host the Location named
// (slipClient refuses them for the same reason), it keeps no cookie jar, and it
// does not wait on an answer forever.
func secretsIntakeClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	return &http.Client{
		Transport:     t,
		Timeout:       intakeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// checkIntakeServiceURL refuses an address this caller will not send its own
// identity token to: the token is a bearer credential, and over plain http it
// would travel in cleartext. The rule is checkSlipServiceURL's, respelled for
// this address: https, or http on a loopback address, which is a test's own
// service. The refusal carries the address's shape and never the address.
func checkIntakeServiceURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("the installation's intake address is not a scheme and a host")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if ip := net.ParseIP(u.Hostname()); (ip != nil && ip.IsLoopback()) || u.Hostname() == "localhost" {
			return nil
		}
	}
	return errors.New("the installation's intake address is not https")
}

// secretsIntakeServiceURL answers the installation's intake address from the
// selected project's own config file.
//
// WHERE THE ADDRESS COMES FROM, AND WHY IT IS THE PROJECT'S OWN. The address is
// intakeURLOf's: the key `fugaro update` recorded (intake.url, D3770), or the
// swap of the credentials service's own address for a config an older release
// wrote. Both are Cloud Run services of one installation, in one project and one
// region, so Cloud Run serves them on hosts that differ in the service name
// alone (fugaro-credentials-<hash>-<region>.a.run.app); the swap is exact, and
// its failure is loud: a config whose URL is not that shape is refused here, and
// an installation whose intake is not deployed (or is named something else)
// answers 404, which intakeRefusal names with the command that deploys it.
//
// WHERE A PUBLISHED ADDRESS IS TRUSTED. The address may come from the config
// published to the runs bucket (a teammate's machine has no local file for the
// project), and anyone who can write that bucket may edit it. That is what a
// fence keyed to the config's origin would stop, but origin is the wrong key:
// the shared config is how a teammate reaches the installation at all, and the
// command acts on the role the installation enforces, not on where the file
// came from. The fence is the address instead: when the selection fell back to
// the shared config, selectProject verifies the credentials service it names
// against the installation's own Cloud Run service (verifyInstallationServiceAddress,
// service_fence.go) before any token is minted — so a bucket writer cannot
// route the token, and a teammate is not refused for having no local file.
// For a workspace's project that file is the workspace's admins' — the person
// who runs the workspace's `fugaro update`.
//
// A test may reach this through the seam alone; the one place to change if the
// intake is ever given an address of its own elsewhere is intakeURLOf.
func secretsIntakeServiceURL(ctx context.Context, o cloudOptions, did string) (string, error) {
	lc, err := intakeConfigOf(ctx, o, did)
	if err != nil {
		return "", err
	}
	return intakeURLOf(lc)
}

// intakeConfigOf is the selected project's config, with the credentials service
// it names verified when the selection fell back to the published shared file
// (selectProject runs verifyInstallationServiceAddress before any token is
// minted). It hands the config itself on as well, so a writer reads once what
// it judges twice. did is the act a caller reports, kept so every caller reads
// the same call.
func intakeConfigOf(ctx context.Context, o cloudOptions, _ string) (*localcfg.Config, error) {
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return nil, err
	}
	return lc, nil
}

// intakeWriteWaitsForService says, after the intake stored a value, that
// nothing serves it yet: the intake holds the write, and the credentials
// service is what reads it back into a job (D3771, R10). One line on stderr, so
// --json's stdout stays the answer, and only where the local config carries no
// credentials service — the installation whose CredentialsInstallationFacts
// refuses. The refusal is that function's own, so the line stays right when
// what the service needs changes.
func intakeWriteWaitsForService(cmd *cobra.Command, lc *localcfg.Config) {
	if lc == nil || (lc.CredentialsService != nil && lc.CredentialsService.URL != "") {
		return
	}
	if err := infra.CredentialsInstallationFacts(lc); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "the value is served once the credentials service is deployed: %v\n", err)
	}
}

// intakeURLOf answers the installation's intake address, free of config reading
// so that it can be judged on its own: the recorded key first, then the swap of
// the credentials service's own address.
//
// THE RECORDED KEY IS WHAT `fugaro update` WRITES. The installation's intake is
// its own Cloud Run service and deploys on its own (docs/intake-standalone), so
// update records its address in the project's own config as intake.url (D3770),
// and that key is where this reads it. The published project document carries it
// too (D4484), held to the host shape fugaro-intake-<id>.run.app and not to this
// installation's own service (D4487); the legacy published file refuses it, and
// the swap below answers there.
//
// THE SWAP IS THE FALLBACK FOR A CONFIG WITHOUT THE KEY: an installation whose
// update predates the key still has its credentials service's address, and both
// services of one installation sit on Cloud Run's own hosts, which differ in the
// service name alone (fugaro-credentials-<hash>-<region>.a.run.app), so the
// intake's is the same host with the leading label replaced. A config with
// neither key records no address at all, and the refusal names the one command
// that writes them.
//
// A test may reach this through the seam alone; the one place to change if the
// intake is ever given an address of its own elsewhere is this function.
func intakeURLOf(lc *localcfg.Config) (string, error) {
	if lc != nil && lc.Intake != nil && lc.Intake.URL != "" {
		return lc.Intake.URL, nil
	}
	if lc == nil || lc.CredentialsService == nil || lc.CredentialsService.URL == "" {
		return "", userErr("this installation's config records no secrets intake address: run `fugaro update`, which writes it")
	}
	u, err := url.Parse(lc.CredentialsService.URL)
	if err != nil || u.Host == "" {
		return "", userErr("credentials_service.url in this installation's local config is not a URL this CLI can read the intake's address out of: run `fugaro update`, which writes it from the installation's own outputs")
	}
	host, ok := swapServiceLabel(u.Host)
	if !ok {
		return "", userErr("credentials_service.url in this installation's local config (%s) is not a Cloud Run address of the shape the intake's own address is read from (fugaro-credentials-<hash>-<region>.a.run.app): run `fugaro update` to converge the installation, or set the block to the URL the installation's own outputs carry", safetext.Field(u.Host))
	}
	return u.Scheme + "://" + host, nil
}

// swapServiceLabel replaces the credentials service's leading host label with
// the intake's. The host is Cloud Run's own, and the label before the project
// hash is the service's name, so the two services of one installation differ in
// exactly that label.
func swapServiceLabel(host string) (string, bool) {
	rest, ok := strings.CutPrefix(host, infra.CredentialsServiceName+"-")
	if !ok {
		return "", false
	}
	return intakeServiceName + "-" + rest, true
}

// The pool verbs below are `fugaro accounts pool contribute`, `withdraw` and
// `rm-member` (PL5, D3194, R9).
//
// WHY THEY ARE THE INTAKE'S CLIENT AND NOT THE POOL WRITER'S. A pool's members
// are the project's own containers, fugaro_p_<member>, and the shared prefix has
// one writer: the intake. So a contribution is a call to it and not an edit of
// the config file `accounts pool add` writes, and what an admin marks as taking
// contributions is a container rather than a config key. The withdrawal and the
// admin's removal are the SAME call, admitted to different people: the intake
// decides whose member it is holding, so the two verbs differ in their name and
// in nothing they send.

// accountsPoolContributeOptions are the flags `accounts pool contribute` takes.
type accountsPoolContributeOptions struct {
	cloud  cloudOptions
	asJSON bool
	// to is --to: the pool the token is contributed to. It is a flag rather
	// than the argument because the member follows it, and because the pool's
	// own member is written by naming no member at all.
	to string
	// member is --member: the member the token is stored under, which is the
	// pool's own when it is left out — the mark an admin writes, and the one
	// every later contribution is admitted against.
	member string
}

func (o *accountsPoolContributeOptions) addFlags(cmd *cobra.Command) {
	addCloudFlags(cmd, &o.cloud)
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print the intake's answer as JSON")
	cmd.Flags().StringVar(&o.to, "to", "", "the pool to contribute to")
	cmd.Flags().StringVar(&o.member, "member", "", "the member to contribute under (default: the pool itself, which is the mark that says the pool takes contributions, and only an admin may write it)")
}

// accountsPoolMemberOptions are the flags the two removal verbs take. The pool
// is their argument, because a removal names the pool it removes a member from.
type accountsPoolMemberOptions struct {
	cloud  cloudOptions
	asJSON bool
	member string
}

func (o *accountsPoolMemberOptions) addFlags(cmd *cobra.Command) {
	addCloudFlags(cmd, &o.cloud)
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print the intake's answer as JSON")
	cmd.Flags().StringVar(&o.member, "member", "", "the member to remove, which is the name the pool's container carries")
}

// newAccountsPoolContributeCmd is `fugaro accounts pool contribute --to POOL
// [--member NAME]`: the one command that writes a member of a project pool
// without being an admin (D3194, R9).
func newAccountsPoolContributeCmd() *cobra.Command {
	var o accountsPoolContributeOptions
	cmd := &cobra.Command{
		Use:   "contribute --to POOL [--member NAME]",
		Short: "Contribute your own token to a pool that takes contributions",
		Long: `Contribute YOUR OWN token to a project pool that takes contributions, as the
member --member names: it is stored as a member of that pool, and not as a
credential of your own.

The token is read from stdin (or a hidden prompt) exactly as fugaro secrets user
set reads one — never from an argument, a flag or the environment, and never
printed — and it is written with the account your identity token carries, so it
is yours to withdraw and an admin's to remove. Nobody contributes a token in
another person's name: the intake refuses a write into a member that is not the
caller's own (R9).

The pool must be one an admin has marked as taking contributions. An admin marks
it by running this command with no --member, which writes the pool's own member
and only an admin may write it; a contribution to a pool with no such mark is
refused. An admin removes any member with fugaro accounts pool rm-member.

The call is made with your own Google ID token, which the installation's intake
verifies, and against the address this project's own config file carries: it is
run by a person at their own terminal and never inside a coding agent's session
or a run's own process.`,
		// A token pasted where a positional argument goes is refused here, and
		// the sentence is `secrets set`'s own: cobra's own message would quote
		// the value back.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return userErr("pass the token on stdin, never as an argument: arguments land in shell history and process lists")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return accountsPoolContribute(cmd, o) },
	}
	o.addFlags(cmd)
	// pflag quotes an unknown shorthand cluster, and a token pasted in the wrong
	// place could be one (`-sk-ant-…`): this verb gets the family's own fixed
	// message (newSecretsIntakeGroupCmd).
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return userErr("unknown or malformed flag; accounts pool contribute takes --to, --member, --json, --config, --project, --gcp-project and --region, and never the token")
	})
	return cmd
}

// newAccountsPoolWithdrawCmd is `fugaro accounts pool withdraw POOL --member
// NAME`: the contributor's own way back from a token they contributed (R9).
func newAccountsPoolWithdrawCmd() *cobra.Command {
	var o accountsPoolMemberOptions
	cmd := &cobra.Command{
		Use:   "withdraw POOL --member NAME",
		Short: "Withdraw your own contribution from a pool",
		Long: `Remove the member NAME from the pool POOL: the container your own contribution
to that pool is stored in, and the token in it with it.

The intake decides whose member it is: a contributor withdraws their own and is
refused another's, and an admin removes any. fugaro accounts pool rm-member is
the same call under the admin's own name.

The call is made with your own Google ID token, which the installation's intake
verifies, and against the address this project's own config file carries: it is
run by a person at their own terminal and never inside a coding agent's session
or a run's own process.`,
		Args: accountsPoolMemberArgs(),
		RunE: func(cmd *cobra.Command, args []string) error {
			return accountsPoolMemberRemove(cmd, o, args[0], "withdrawn")
		},
	}
	o.addFlags(cmd)
	return cmd
}

// newAccountsPoolRmMemberCmd is `fugaro accounts pool rm-member POOL --member
// NAME`: an admin's removal of any member of a pool (R9).
func newAccountsPoolRmMemberCmd() *cobra.Command {
	var o accountsPoolMemberOptions
	cmd := &cobra.Command{
		Use:   "rm-member POOL --member NAME",
		Short: "Remove a member from a pool, as an admin",
		Long: `Remove the member NAME from the pool POOL, whoever contributed it: this is the
admin's half of R9, and the intake admits it to a caller on the installation's
derived admin list.

A contributor withdraws their own with fugaro accounts pool withdraw, which is
the same call admitted to a different person.

The call is made with your own Google ID token, which the installation's intake
verifies, and against the address this project's own config file carries: it is
run by a person at their own terminal and never inside a coding agent's session
or a run's own process.`,
		Args: accountsPoolMemberArgs(),
		RunE: func(cmd *cobra.Command, args []string) error {
			return accountsPoolMemberRemove(cmd, o, args[0], "removed")
		},
	}
	o.addFlags(cmd)
	return cmd
}

// accountsPoolMemberArgs is the argument rule the two removal verbs share: the
// pool, named once, and nothing else — a member is --member and never a second
// argument, so a name typed in the wrong place is refused rather than read as
// one.
func accountsPoolMemberArgs() cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		switch {
		case len(args) == 0:
			return userErr("this command needs the POOL to remove the member from")
		case len(args) > 1:
			return userErr("this command takes one POOL: name the member with --member")
		}
		return nil
	}
}

// accountsPoolContribute stores the caller's own token as a member of a pool.
// The order is secretsIntakeSet's: the refusals, then the two names, then the
// address (from local config, before a person is ever prompted for a token),
// then the value, then the call.
func accountsPoolContribute(cmd *cobra.Command, o accountsPoolContributeOptions) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "contributed"); err != nil {
		return err
	}
	// The pool is this verb's --to and never a positional argument: a positional
	// one is refused as a token pasted in the wrong place, so the argument form
	// the two removal verbs take does not exist here.
	if o.to == "" {
		return userErr("this command needs the pool: name it with --to")
	}
	pool, member, err := accountsPoolMemberNames(o.to, o.member)
	if err != nil {
		return err
	}
	lc, err := intakeConfigOf(ctx, o.cloud, "contributed")
	if err != nil {
		return err
	}
	serviceURL, err := intakeURLOf(lc)
	if err != nil {
		return err
	}
	value, err := readSecret(ctx, cmd.InOrStdin(), cmd.ErrOrStderr(), member, false)
	if err != nil {
		return err
	}
	answer, err := secretsIntakeStore(ctx, serviceURL, intake.CreateRequest{
		Scope: intake.ScopeShared,
		Name:  member,
		Pool:  pool,
		Value: base64.StdEncoding.EncodeToString(value),
	}, "your own token is contributed to a pool")
	if err != nil {
		return err
	}
	intakeWriteWaitsForService(cmd, lc)
	if o.asJSON {
		return printIntakeAnswer(cmd, answer)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "contributed %s to the pool %s (%s)\n",
		pluginwire.Printable(member), pluginwire.Printable(pool), dash(answer.ID))
	return nil
}

// accountsPoolMemberRemove removes one member of a pool, and it is the whole of
// both removal verbs: the intake admits the contributor to their own and an
// admin to any, so the call is one call and `did` is the only word that differs
// between them.
func accountsPoolMemberRemove(cmd *cobra.Command, o accountsPoolMemberOptions, pool, did string) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, did); err != nil {
		return err
	}
	// A removal names the member: the pool's own member is the mark an admin
	// writes, never a member a contributor withdraws, so an omitted --member is
	// refused rather than resolved to the pool.
	if o.member == "" {
		return userErr("this command needs --member: the pool's own member is the mark an admin writes, and a removal names the member it removes")
	}
	_, member, err := accountsPoolMemberNames(pool, o.member)
	if err != nil {
		return err
	}
	serviceURL, err := secretsIntakeServiceURL(ctx, o.cloud, did)
	if err != nil {
		return err
	}
	var answer intake.DeleteAnswer
	if err := secretsIntakeDo(ctx, serviceURL, secretsIntakeCall{
		Path: intake.DeletePath,
		What: "a member is removed from a pool",
		Body: intake.DeleteRequest{Scope: intake.ScopeShared, Name: member, Pool: pool},
		Out:  &answer,
	}); err != nil {
		return err
	}
	if o.asJSON {
		return printIntakeAnswer(cmd, answer)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed %s from the pool %s\n",
		pluginwire.Printable(member), pluginwire.Printable(pool))
	return err
}

// accountsPoolMemberNames holds the two names a pool's member is made of to
// their own grammars before anything is read or sent: the pool is a name the
// project's config resolves (config.ValidCredentialRef, the rule the credentials
// service's designation route holds a pool to), and the member is the name the
// pool's container carries (secretname). An omitted member is the pool's own,
// which is the mark an admin writes.
func accountsPoolMemberNames(pool, member string) (string, string, error) {
	if pool == "" {
		return "", "", userErr("this command needs the pool: name it as the argument")
	}
	if msg := config.ValidCredentialRef(pool); msg != "" {
		return "", "", userErr("the pool named is not one: %s", msg)
	}
	if member == "" {
		member = pool
	}
	if _, err := secretname.Project(member); err != nil {
		return "", "", userErr("the member named is not one a pool can hold: %v", err)
	}
	return pool, member, nil
}
