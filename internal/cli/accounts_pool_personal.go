// accounts_pool_personal.go is the default of `accounts add` and `accounts pool add` (PL9, D4761): the pools a person keeps for
// THEMSELVES in a project, and the token that goes into one.
//
// A personal pool is not a pool of the project's config: a member of the project
// cannot write its config or its policy (F61), and a person's own pool is not the
// project's to publish anyway — it is served to the runs that person launches and
// to nobody else (R26, D3181). So the pool's rule and its member NAMES are
// recorded at the installation's credentials service through a route keyed on the
// person's own verified subject (credsvc.PersonalPoolPath), and the token itself
// is stored in the project's per-user container for that person, through the
// intake that already writes one (D3179 as amended).
//
// These commands carry the half:
//
//   - `fugaro accounts pool add NAME [--rule R] [MEMBER...]` sends one edit
//     that adds the members and sets the rule (D5130), and
//     `fugaro accounts pool set NAME MEMBER...` replaces the list (D5111);
//   - `fugaro accounts add NAME [--pool POOL]` (POOL defaults to mine and is created when missing) stores the token you
//     paste in YOUR OWN container through the intake and adds it to the pool.
//
// Nothing either command prints or sends carries a value, and the service's
// answer carries names alone (F19): an agent's session and a run's process are
// refused before a byte is sent, and no command here asks a question.

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// personalPoolDefault is the pool `accounts add` fills when --pool is left out;
// no shared pool may take the name (D4761, R6).
const personalPoolDefault = "mine"

// sharedOnly is the refusal of a flag that only a shared declaration reads (R5).
func sharedOnly(flag string) error {
	return userErr("`%s` is for a shared pool: add `--shared`", flag)
}

func accountsAddSharedOnly(o accountsAddOptions) error {
	switch {
	case o.typ != "":
		return sharedOnly("--type")
	case o.ask:
		return sharedOnly("--ask")
	case o.yes:
		return sharedOnly("--yes")
	}
	return nil
}

func poolAddSharedOnly(o accountsPoolWriteOptions) error {
	switch {
	case o.owner != "":
		return sharedOnly("--owner")
	case len(o.allowUsers) > 0:
		return sharedOnly("--allow-user")
	case o.strategy != "":
		return sharedOnly("--strategy")
	case o.layer != "":
		return sharedOnly("--layer")
	case o.serviceAccount != "":
		return sharedOnly("--service-account")
	}
	return nil
}

// poolMineRefusal keeps the name of the personal default out of the config's
// pools: a shared pool called mine would hide a person's own (R6). The loader
// still loads one that is already there.
func poolMineRefusal(names ...string) error {
	for _, n := range names {
		if n == personalPoolDefault {
			return userErr("`%s` is the name of your own pool: give a shared pool another name", personalPoolDefault)
		}
	}
	return nil
}

// maxPersonalPoolAnswerBytes bounds the answer either route of this half is read
// into: one record, whose longest part is a member list.
const maxPersonalPoolAnswerBytes = 64 << 10

// personalPoolMemberName holds one member of a personal pool to the grammar a
// container's name carries, so a member that could never name one is refused
// where the person typed it rather than at the service. The service holds the
// same rule one step further: it builds the container from the subject it
// verified, so a member that is not this caller's own is refused there (R9).
func personalPoolMemberName(member string) string {
	if _, err := secretname.Project(member); err != nil {
		return "a member of a pool of your own is the name of a container of yours: " + err.Error()
	}
	return ""
}

// accountsPoolPersonalDo makes the declare call of this half. It is a package
// variable for the reason accountsPoolDesignateDo is: no test reaches a service
// or mints a token.
var accountsPoolPersonalDo = func(ctx context.Context, serviceURL string, req credsvc.PersonalPoolRequest) (credsvc.PersonalPoolRecord, error) {
	return personalPoolPost(ctx, serviceURL, credsvc.PersonalPoolPath, req, "recorded")
}

var accountsPoolPersonalEditDo = func(ctx context.Context, serviceURL string, req credsvc.PersonalPoolEditRequest) (credsvc.PersonalPoolEditAnswer, error) {
	var a credsvc.PersonalPoolEditAnswer
	err := personalPoolCall(ctx, serviceURL, credsvc.PersonalPoolEditPath, req, "edited", &a, "the edited pools")
	return a, err
}

// accountsPoolPersonalReadDo reads the caller's own pool back, and found is false
// where the service says the caller has no pool of that name: "not declared yet"
// and "the store could not be read" are two states one command apart, and a
// caller that read the second as the first would declare over a pool it could not
// see.
var accountsPoolPersonalReadDo = func(ctx context.Context, serviceURL, pool string) (credsvc.PersonalPoolRecord, bool, error) {
	rec, err := personalPoolPost(ctx, serviceURL, credsvc.PersonalPoolGetPath, credsvc.PersonalPoolGetRequest{Pool: pool}, "read")
	if err != nil {
		var refused *personalPoolRefused
		if errors.As(err, &refused) && strings.HasSuffix(refused.Said, credsvc.PersonalPoolNoSuchPoolRefusal) {
			return credsvc.PersonalPoolRecord{}, false, nil
		}
		return credsvc.PersonalPoolRecord{}, false, err
	}
	return rec, true, nil
}

// accountsPoolPersonalListDo and accountsPoolPersonalRmDo are the list and remove
// calls (D4767, D4768); package variables for the same reason.
var accountsPoolPersonalListDo = func(ctx context.Context, serviceURL string) ([]credsvc.PersonalPoolRecord, error) {
	var a credsvc.PersonalPoolListAnswer
	err := personalPoolCall(ctx, serviceURL, credsvc.PersonalPoolListPath, credsvc.PersonalPoolListRequest{}, "read", &a, "a list of personal pools")
	return a.Pools, err
}

var accountsPoolPersonalRmDo = func(ctx context.Context, serviceURL, pool string) (bool, error) {
	var a credsvc.PersonalPoolRmAnswer
	err := personalPoolCall(ctx, serviceURL, credsvc.PersonalPoolRmPath, credsvc.PersonalPoolRmRequest{Pool: pool}, "removed", &a, "a removal")
	return a.Removed, err
}

// personalPoolsRead is the caller's own pools for `ls`; why is the one line that
// says they were not read, and never a failure of the listing itself.
func personalPoolsRead(ctx context.Context, lc *localcfg.Config) (pools []credsvc.PersonalPoolRecord, why string) {
	if err := secretsIntakeRefusal(os.Getenv, "read"); err != nil {
		return nil, "run it at your own terminal"
	}
	url, err := personalPoolServiceURL(lc)
	if err != nil {
		return nil, "this installation has no credentials service"
	}
	pools, err = accountsPoolPersonalListDo(ctx, url)
	if err != nil {
		if why := oneLine(err.Error()); len(why) <= 100 {
			return nil, why
		}
		return nil, "the credentials service could not list them: try fugaro update"
	}
	return pools, ""
}

func writePersonalPoolsLs(w io.Writer, pools []credsvc.PersonalPoolRecord, why string) {
	fmt.Fprintln(w)
	if why != "" {
		fmt.Fprintf(w, "your own pools were not read: %s\n", why)
		return
	}
	if len(pools) == 0 {
		fmt.Fprintln(w, "you have no pool of your own: add a token with fugaro accounts add")
		return
	}
	fmt.Fprintln(w, "your own pools")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tRULE\tMEMBERS")
	for _, p := range pools {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", cellOneLine(p.Pool), personalPoolRuleWord(p.Rule), cellOneLine(personalPoolMembersText(p.Members)))
	}
	tw.Flush()
}

// runAccountsPoolRmPersonal removes the caller's own pool; the service drops a
// designation that named it in the same patch.
func runAccountsPoolRmPersonal(cmd *cobra.Command, name string) error {
	if secretsIntakeRefusal(os.Getenv, "removed") != nil {
		return userErr("nothing was removed: your own pools are changed by you at your own terminal, not in an agent session")
	}
	if msg := config.ValidCredentialRef(name); msg != "" {
		return userErr("accounts pool rm needs a pool's name: %s", msg)
	}
	lc, err := personalPoolConfig(cmd, "")
	if err != nil {
		return err
	}
	url, err := personalPoolServiceURL(lc)
	if err != nil {
		return err
	}
	removed, err := accountsPoolPersonalRmDo(cmd.Context(), url, name)
	if err != nil {
		return err
	}
	if !removed {
		return userErr("you have no pool %s: nothing was removed", pluginwire.Printable(name))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "removed your pool %s; the tokens in it stay\n", pluginwire.Printable(name))
	return nil
}

// accountsPoolPersonalIdentity mints the caller's own Google ID token, the one
// mint every caller of the installation's services presents (personIdentity):
// the service verifies that token and keys the record on the subject in it.
var accountsPoolPersonalIdentity = func(ctx context.Context, serviceURL, what string) (personMint, error) {
	return personIdentity(ctx, serviceURL, what)
}

// personalPoolPost is the call both routes go through: the address checked the
// intake's way, the caller's own ID token as the bearer, a body the service reads
// strictly and an answer this client reads strictly.
//
// Nothing here can put a credential into a sentence: the token is never formatted
// into one, the body is a pool's name and the names of containers, and a refusal
// is read for its status and its shape alone.
func personalPoolPost(ctx context.Context, serviceURL, path string, req any, did string) (credsvc.PersonalPoolRecord, error) {
	var rec credsvc.PersonalPoolRecord
	err := personalPoolCall(ctx, serviceURL, path, req, did, &rec, "a personal pool")
	return rec, err
}

// personalPoolCall is personalPoolPost for any answer shape: out is what the body is read into.
func personalPoolCall(ctx context.Context, serviceURL, path string, req any, did string, out any, what string) error {
	if err := checkDesignateServiceURL(serviceURL); err != nil {
		return err
	}
	identity, err := accountsPoolPersonalIdentity(ctx, serviceURL, "a pool of your own is "+did)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return errors.New("the personal-pool call's request could not be built")
	}
	resp, err := personMintDo(ctx, identity, func(ctx context.Context, token string) (*http.Response, error) {
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(serviceURL, "/")+path, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("the personal-pool call's request could not be built")
		}
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("Accept", "application/json")
		hreq.Header.Set("Authorization", "Bearer "+token)
		// A front end replaces Authorization; the person's own token also travels here.
		hreq.Header.Set(credsvc.HeaderPersonIdentity, token)
		return designateClient().Do(hreq)
	})
	if err != nil {
		return errors.New("the installation's credentials service could not be reached")
	}
	defer resp.Body.Close()
	// An older service answers this route a typed 404 listing every route it
	// does serve, so the status is judged before the body.
	if path == credsvc.PersonalPoolEditPath && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
		return userErr("the credentials service cannot edit a pool yet (%d): run `fugaro update`", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return personalPoolRefusal(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPersonalPoolAnswerBytes+1))
	if err != nil {
		return errors.New("the credentials service's answer could not be read")
	}
	if len(data) > maxPersonalPoolAnswerBytes {
		return errors.New("the credentials service's answer is larger than a personal pool's")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("the credentials service's answer is not " + what)
	}
	return nil
}

// personalPoolRefused is a refusal the service itself wrote, kept as a type so
// that a caller can tell one state from another by the sentence the service chose
// and never by reading prose twice. Said is the whole line this CLI prints.
type personalPoolRefused struct {
	Status int
	Said   string
}

func (e *personalPoolRefused) Error() string { return e.Said }

// personalPoolRefusal turns a non-200 answer into this CLI's refusal. The
// service's own typed body is read first and is what the person reads: its
// sentences name the field and never a value. A 404 or a 405 is a service that
// does not serve the route at all — an installation whose release predates it —
// and the fix is the one command that converges it.
func personalPoolRefusal(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxPersonalPoolAnswerBytes))
	if e, err := credsvc.ReadWireError(resp.StatusCode, data); err == nil {
		said := fmt.Sprintf("the installation's credentials service refused this call (%s, %d)", pluginwire.Printable(e.Error), resp.StatusCode)
		if e.Message != "" {
			said += ": " + oneLine(e.Message)
		}
		refused := &personalPoolRefused{Status: resp.StatusCode, Said: said}
		return &ExitError{Code: exitCodeFor(resp.StatusCode), Err: refused}
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return userErr("the installation's credentials service serves no personal pool (%d): that route ships with `fugaro update` — run it and try again", resp.StatusCode)
	}
	return remote(fmt.Errorf("the installation's credentials service refused this call (%d) and its answer is not one this release reads", resp.StatusCode))
}

// exitCodeFor is the exit a refusal of this half carries: a service that could
// not answer is a remote failure, and a request it refused is the user's.
func exitCodeFor(status int) int {
	if status >= http.StatusInternalServerError {
		return ExitRemoteError
	}
	return ExitUserError
}

// personalPoolConfig selects the project as `fugaro run` does: the checkout, then
// the config an operator published. selectProject fences a published address
// before a person's token is sent to it, but only where the caller can read the
// installation's own service: elsewhere it prints a note and goes on. Callers run
// their own refusals first and never select another way.
func personalPoolConfig(cmd *cobra.Command, project string) (*localcfg.Config, error) {
	_, lc, err := selectProject(cmd.Context(), cloudOptions{project: project, stderr: cmd.ErrOrStderr})
	return lc, err
}

// personalPoolServiceURL answers the credentials service's address out of the
// config the command in flight already selected (designateServiceURLOf reads the
// same key). The address is where the person's own Google ID token goes, so it is
// never a flag's.
func personalPoolServiceURL(lc *localcfg.Config) (string, error) {
	raw := configuredCredentialsServiceURL(lc)
	if raw == "" {
		return "", userErr("this installation has no credentials service: an operator runs `fugaro update` to deploy it")
	}
	return raw, nil
}

// personalPoolRuleRefusal refuses a rule this release does not serve by.
func personalPoolRuleRefusal(rule string) error {
	if routing.Rule(rule).Valid() {
		return nil
	}
	return userErr("--rule %s is not one this release serves pools by; want %s; nothing was recorded",
		pluginwire.Printable(rule), strings.Join(personalPoolRuleWords(), ", "))
}

// runAccountsPoolAddPersonal is `fugaro accounts pool add NAME` and, with
// o.replace, `pool set NAME`: the caller's own pool in this project, recorded at
// the installation's credentials service.
//
// The order is the designation command's: the refusals, the names, the address
// out of the selected project's config, and only then the call.
func runAccountsPoolAddPersonal(cmd *cobra.Command, name string, members []string, o accountsPoolWriteOptions) error {
	// An add is applied by the service to the pool as it stands (#6832); only
	// `set` sends a whole list.
	if !o.replace {
		return personalPoolEdit(cmd, credsvc.PersonalPoolEditRequest{Op: "add", Pool: name, Rule: o.rule, Members: members})
	}
	if err := secretsIntakeRefusal(os.Getenv, "recorded"); err != nil {
		return err
	}
	if msg := config.ValidCredentialRef(name); msg != "" {
		return userErr("%s needs a pool's name: %s", strings.TrimPrefix(cmd.CommandPath(), "fugaro "), msg)
	}
	if err := personalPoolRuleRefusal(o.rule); err != nil {
		return err
	}
	for _, m := range members {
		if msg := personalPoolMemberName(m); msg != "" {
			return userErr("%s", msg)
		}
	}
	lc, err := personalPoolConfig(cmd, "")
	if err != nil {
		return err
	}
	serviceURL, err := personalPoolServiceURL(lc)
	if err != nil {
		return err
	}
	// The service takes the whole record on this write, so the pool's own is
	// read first: a rule this command does not name is kept from it.
	rule := o.rule
	rec, found, err := accountsPoolPersonalReadDo(cmd.Context(), serviceURL, name)
	if err != nil {
		return err
	}
	if !found {
		return userErr("you have no pool %s: create it with `fugaro accounts pool add %s %s`; nothing was recorded",
			pluginwire.Printable(name), quoteWord(name), strings.Join(members, " "))
	}
	if rule == "" {
		rule = string(rec.Rule)
	}
	rec, err = accountsPoolPersonalDo(cmd.Context(), serviceURL, credsvc.PersonalPoolRequest{Pool: name, Rule: rule, Members: members})
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "recorded your pool %s (%s) walking %s: the runs you launch for this project may be served from it, and no other person's may\n",
		pluginwire.Printable(rec.Pool), personalPoolRuleWord(rec.Rule), personalPoolMembersText(rec.Members))
	return nil
}

// runAccountsAddPersonal is `fugaro accounts add NAME [--pool POOL]` (POOL defaults to mine and is created when missing):
// the token a person pastes goes into THEIR OWN container of this project through
// the intake, and one edit adds it to the pool.
//
// The value is stored first and the membership second, and the order is the safe
// one: a token in a container the pool does not walk yet is a token the person
// adds again, while a pool walking a container nothing wrote would serve a call
// from a member that is not there.
func runAccountsAddPersonal(cmd *cobra.Command, name string, o accountsAddOptions) error {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "stored"); err != nil {
		return err
	}
	if ps := config.ValidateClaudeAccounts(map[string]config.ClaudeAccount{name: {}}); len(ps) > 0 {
		return userErr("%s", ps[0].Message)
	}
	pool := o.pool
	if pool == "" {
		pool = personalPoolDefault
	}
	if msg := config.ValidCredentialRef(pool); msg != "" {
		return userErr("--pool needs a pool's name: %s", msg)
	}
	lc, err := personalPoolConfig(cmd, o.project)
	if err != nil {
		return err
	}
	serviceURL, err := personalPoolServiceURL(lc)
	if err != nil {
		return err
	}
	// The intake is the other service of the same installation, and its address
	// is read out of the same config the credentials service's was
	// (intakeURLOf): one selection, one document.
	intakeURL, err := intakeURLOf(lc)
	if err != nil {
		return err
	}
	// Read first, so a service or a record that cannot answer refuses before the
	// person pastes anything.
	if _, _, err := accountsPoolPersonalReadDo(ctx, serviceURL, pool); err != nil {
		return err
	}
	if o.claude {
		if err := runClaudeLogin(cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
			return err
		}
	}
	value, err := readSecret(ctx, cmd.InOrStdin(), cmd.ErrOrStderr(), name, false)
	if err != nil {
		return err
	}
	answer, err := secretsIntakeStore(ctx, intakeURL, intake.CreateRequest{
		Scope: intake.ScopeUser,
		Name:  name,
		Value: base64.StdEncoding.EncodeToString(value),
	}, "your own token is stored in your container for a pool of yours")
	if err != nil {
		return err
	}
	edited, err := accountsPoolPersonalEditDo(ctx, serviceURL, credsvc.PersonalPoolEditRequest{Op: "add", Pool: pool, Members: []string{name}})
	if err != nil {
		retry := fmt.Sprintf("fugaro accounts pool add %s %s", quoteWord(pool), quoteWord(name))
		// `pool add` takes no --project, so a named project's retry is `add` again.
		if o.project != "" {
			retry = "fugaro accounts add " + quoteWord(name)
			if o.pool != "" {
				retry += " --pool " + quoteWord(o.pool)
			}
			retry += projectArg(cmd)
		}
		return fmt.Errorf("%w; %s is stored, then `%s`", err, pluginwire.Printable(name), retry)
	}
	rec, ok := personalPoolNamed(edited.Pools, pool)
	if !ok {
		return remote(fmt.Errorf("the credentials service's answer does not name pool %s: check `fugaro accounts pool ls%s`", pluginwire.Printable(pool), projectArg(cmd)))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "stored %s in %s and added it to your pool %s, which walks %s\n",
		pluginwire.Printable(name), dash(answer.ID), pluginwire.Printable(pool), personalPoolMembersText(rec.Members))
	return nil
}

// personalPoolRuleWords is the rule vocabulary as a sentence, from routing's own
// list rather than from a second spelling of it.
func personalPoolRuleWords() []string {
	out := make([]string, 0, len(routing.Rules))
	for _, r := range routing.Rules {
		out = append(out, string(r))
	}
	return out
}

// personalPoolRuleWord is a record's rule as a person reads it: the rule the
// service resolved, and never an empty word (a record's rule is resolved where it
// is written).
func personalPoolRuleWord(rule routing.Rule) string {
	if rule == "" {
		return string(routing.RuleFailover)
	}
	return string(rule)
}

// personalPoolMembersText names a pool's members, bounded and escaped, because a
// name came from a person's terminal and this text goes back to one. A pool its
// owner has declared and not filled says so: that is a state, not a missing
// answer.
func personalPoolMembersText(members []string) string {
	if len(members) == 0 {
		return "no member yet"
	}
	return strings.Join(printableAll(members), ", ")
}
