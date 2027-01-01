package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mobileauth"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// `fugaro invite` (docs/mobile-identity-pairing/pairing-rules.md): an admin adds
// a person and gets a link to send them. It writes with the admin's own database
// rights, as `fugaro user grant` does, so no server can add a person or a role.
// The link carries the nonce, so it goes to stdout once and nowhere else.

type inviteOptions struct {
	cloudOptions
	role   string
	asJSON bool
}

// inviteDocument is `fugaro invite --json`. Link is the one field that carries
// the invitation itself.
type inviteDocument struct {
	Version   int            `json:"version"`
	Project   string         `json:"project"`
	Email     string         `json:"email"`
	Role      accesslib.Role `json:"role"`
	Link      string         `json:"link"`
	ExpiresAt time.Time      `json:"expires_at"`
	// Replaced is whether an earlier invitation of theirs stopped working, and
	// Added whether this command put the person on the project.
	Replaced bool `json:"replaced"`
	Added    bool `json:"added"`
	// GitAccounts is the person's row in the map of git accounts, if any. It is
	// absent where linking failed or the map could not be read.
	GitAccounts []accesslib.Account `json:"git_accounts,omitzero"`
}

type inviteListDocument struct {
	Version     int         `json:"version"`
	Project     string      `json:"project"`
	Invitations []inviteRow `json:"invitations"`
}

type inviteRow struct {
	Email     string         `json:"email"`
	Role      accesslib.Role `json:"role"`
	ExpiresAt time.Time      `json:"expires_at"`
	IssuedBy  string         `json:"issued_by"`
}

func newInviteCmd() *cobra.Command {
	o := &inviteOptions{}
	cmd := &cobra.Command{
		Use:   "invite EMAIL",
		Short: "Invite a person to the project",
		Long: `Add a person to the project and print a link to send them. It signs in one
computer, with ` + "`fugaro login`" + `, and pairs one phone where phone access is on. It
works for that address only, for 7 days. It is printed once: Fugaro keeps only a
hash of it and sends no mail.

--role is required for a person who is not on the project yet. A person who is
keeps their role unless --role names another. The change is the one
` + "`fugaro user grant`" + ` makes at project scope, with the same checks.

--github and --bitbucket also link them to their git account, by ID, handle or
display name, and --ask picks it from a list, as ` + "`fugaro user link`" + ` does.

Inviting again replaces the link, and the old one stops working.
` + "`fugaro invite ls`" + ` lists the open invitations and ` + "`fugaro invite cancel`" + ` voids one.

It needs an admin with roles/firebasedatabase.admin, and an agent session is
refused: a person runs it at their own terminal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runInvite(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, &o.cloudOptions)
	cmd.Flags().StringVar(&o.role, "role", "", "their role at project scope: viewer, operator or admin (required for a new person)")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print the invitation as JSON; its link field carries the link")
	addAccountFlags(cmd)
	cmd.AddCommand(newInviteLsCmd(), newInviteCancelCmd())
	return cmd
}

func newInviteLsCmd() *cobra.Command {
	o := &inviteOptions{}
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the open invitations",
		Long: `List the invitations an admin issued that still admit a phone or a computer and
have not expired: the address, their role now, the expiry and who issued it. A link is
never shown again: invite the person again for a new one.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runInviteLs(cmd, o) },
	}
	addCloudFlags(cmd, &o.cloudOptions)
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print the list as JSON")
	return cmd
}

func newInviteCancelCmd() *cobra.Command {
	o := &inviteOptions{}
	cmd := &cobra.Command{
		Use:   "cancel EMAIL",
		Short: "Void a person's invitation",
		Long: `Void the invitation an admin issued to a person, or what is left of it once their
phone or their computer has used it. It also takes their role at
project scope away if the invitation is what added them and no phone or computer
of theirs has ever joined. To remove a person who has, run ` + "`fugaro user revoke`" + `.

An agent session is refused: a person runs it at their own terminal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runInviteCancel(cmd, o, args[0]) },
	}
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

// inviteAgentRefusal is `user grant`'s fence: who may do what is changed by a
// person at their own terminal.
func inviteAgentRefusal(cmd *cobra.Command, o *inviteOptions, verb, email string) error {
	m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))
	if m == "" {
		return nil
	}
	line := selfCommand() + " " + verb + " " + shellword.Quote(email)
	if o.role != "" {
		line += " --role " + shellword.Quote(o.role)
	}
	line += accountWords(cmd)
	if o.project != "" {
		line += " --project " + shellword.Quote(o.project)
	}
	return userErr("nothing was written: a person changes who is on the project, at their own terminal. Run: %s. %s", line, initflow.AgentRefusal(m))
}

// inviteAddress is the typed address in lower case, which is how a new person is
// added, and the roster member it makes.
func inviteAddress(typed string) (email string, err error) {
	email, err = mobileauth.NormalizeEmail(strings.ToLower(strings.TrimSpace(typed)))
	if err != nil {
		return "", userErr("nothing was written: %v", err)
	}
	// The roster refuses a few addresses the mobile side takes.
	if _, err := accesslib.Member(email); err != nil {
		return "", userErr("nothing was written: %v", err)
	}
	return email, nil
}

// inviteOpen opens the project's database as `pair ls` does, with its ownership
// and database-admin checks.
func inviteOpen(cmd *cobra.Command, o *inviteOptions) (localcfg.Selection, *localcfg.Config, *rtdb.Client, error) {
	return pairOpen(cmd, o.cloudOptions, &pairEventWriter{w: io.Discard, now: pairNow}, false, pairRefusedDatabaseAdmin)
}

// inviteMobileOn refuses while no phone could join: a link to a service that is off,
// not running yet or without a policy to judge by would look like a broken invitation.
func inviteMobileOn(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) error {
	s, err := readMobileSwitch(ctx, db)
	if err != nil {
		return dbErr(lc, err, false)
	}
	if !s.on() {
		return errMobileOff(lc)
	}
	return inviteServed(ctx, lc, db, s)
}

// inviteServed refuses while the service is not running or has no policy to judge by.
func inviteServed(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, s mobileSwitch) error {
	if !s.serving {
		return errMobileNotRunning(lc)
	}
	_, published, _, err := readPolicyNode(ctx, db, lc)
	if err == nil && !published {
		err = userErr("%s has no published policy, so nobody can join: run `fugaro project policy publish`", safetext.Field(lc.Name))
	}
	return err
}

// inviteAdmitsBoth is inviteAdmits' answer where phones are on.
const inviteAdmitsBoth = "one computer and one phone"

// inviteAdmits refuses while the link would admit neither a phone nor a computer, and
// says which it admits.
func inviteAdmits(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) (admits string, err error) {
	s, err := readMobileSwitch(ctx, db)
	if err != nil {
		return "", dbErr(lc, err, false)
	}
	switch {
	case s.on() && s.signIn:
		admits = inviteAdmitsBoth
	case s.on():
		// A service no update has published for computers yet.
		admits = "one phone"
	case s.signIn:
		admits = "one computer (phone access is off)"
	default:
		return "", errMobileNotRunning(lc)
	}
	return admits, inviteServed(ctx, lc, db, s)
}

func errMobileNotRunning(lc *localcfg.Config) error {
	return userErr("the mobile service of %s is not running yet: run `fugaro update`", safetext.Field(lc.Name))
}

func errMobileOff(lc *localcfg.Config) error {
	return userErr("phone access is off for %s: run `fugaro settings set %s true`", safetext.Field(lc.Name), mobileEnabledKey)
}

// inviteCaller is who is running this and the roster they are judged against.
// A caller neither the roster nor this machine's budget admins place is let
// through, as `user grant` does: their database write is the answer.
func inviteCaller(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) (caller string, grants []accesslib.Grant, err error) {
	caller, err = callerOf(ctx, lc, userCallerLookup)
	if err != nil {
		return "", nil, userErr("nothing was written: the credential does not say who you are: %v. Run gcloud auth application-default login", err)
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return "", nil, dbErr(lc, err, false)
	}
	spelled, err := rosterMember(node.Grants, caller)
	if err != nil {
		return "", nil, err
	}
	held := userGrantsOf(node.Grants, spelled)
	implicit := slices.ContainsFunc(userImplicitAdmins(lc), func(m string) bool { return accesslib.SameAddress(m, caller) })
	if len(held) > 0 && !userMayAdmin(held, implicit, accesslib.Scope{Kind: accesslib.ScopeProject}) {
		return "", nil, userErr("nothing was written: only an admin of the project can do this, and you hold %s", userHeldText(held))
	}
	return caller, node.Grants, nil
}

// inviteRosterPerson is a person as the roster spells them, which keys every node
// of theirs, and their role at project scope. known is false for a person it does
// not name, who keeps the spelling given.
func inviteRosterPerson(grants []accesslib.Grant, email string) (spelled string, role accesslib.Role, known bool, err error) {
	in := accesslib.Input{Grants: grants}
	found, err := accesslib.FindMember(in, "user:"+email)
	if err != nil {
		return email, accesslib.RoleNone, false, userErr("nothing was written for %s: %w", email, err)
	}
	if found == "" {
		return email, accesslib.RoleNone, false, nil
	}
	return strings.TrimPrefix(found, "user:"), accesslib.EffectiveAtProject(in, found), true, nil
}

func runInvite(cmd *cobra.Command, o *inviteOptions, typed string) error {
	if err := inviteAgentRefusal(cmd, o, "invite", typed); err != nil {
		return err
	}
	if err := accountFlagsRefusal(cmd); err != nil {
		return err
	}
	var (
		lc   *localcfg.Config
		db   *rtdb.Client
		pick accountPick
	)
	made, admits, err := makeInvite(cmd, o, typed, func(sel localcfg.Selection, project *localcfg.Config, client *rtdb.Client, member string) (err error) {
		lc, db = project, client
		if !accountsNamed(cmd) {
			return nil
		}
		if err := userLocalConfig(sel, lc); err != nil {
			return err
		}
		if pick, err = pickAccounts(cmd, o.cloudOptions, lc, member); err != nil || !pick.any() {
			return err
		}
		return checkLink(cmd.Context(), lc, db, pick.Account)
	})
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if o.asJSON {
		linked, linkErr := inviteLink(cmd, o, cmd.ErrOrStderr(), lc, db, pick, made.Email)
		made.GitAccounts = linked
		// The link is shown only now, so it is printed whatever linking did.
		return cmp.Or(json.NewEncoder(out).Encode(made), linkErr)
	}
	fmt.Fprintf(out, "invited %s as %s, until %s\n", made.Email, made.Role, made.ExpiresAt.Format(time.RFC3339))
	if made.Replaced {
		fmt.Fprintln(out, inviteReplacedText)
	}
	if _, err := fmt.Fprintf(out, "send them this link, shown only now; it signs in %s as %s:\n%s\n", admits, made.Email, made.Link); err != nil {
		return err
	}
	_, err = inviteLink(cmd, o, out, lc, db, pick, made.Email)
	return err
}

// inviteLink links an invited person to the accounts that were picked, and
// answers their row in the map: empty for none, nil where it is not known.
func inviteLink(cmd *cobra.Command, o *inviteOptions, notes io.Writer, lc *localcfg.Config, db *rtdb.Client, pick accountPick, email string) ([]accesslib.Account, error) {
	if pick.any() {
		now, err := linkAccounts(cmd.Context(), notes, lc, db, pick)
		if err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), oneLineCLI(err.Error()))
			return nil, &ExitError{Code: ExitCode(err), Err: fmt.Errorf("invited, but not linked to a git account: run %s user link %s%s%s",
				selfCommand(), shellword.Quote(pick.User), pick.words(), selectionArg(cmd, o.cloudOptions))}
		}
		return []accesslib.Account{now}, nil
	}
	accounts, err := accesslib.ReadAccounts(cmd.Context(), db)
	if err != nil {
		fmt.Fprintln(notes, "Whether they are linked to a git account could not be read.")
		return nil, nil
	}
	rows := slices.DeleteFunc(accounts.List, func(a accesslib.Account) bool {
		return !accesslib.SameAddress(a.User, "user:"+email) || a.GitHub == "" && a.Bitbucket == ""
	})
	if len(rows) == 0 {
		fmt.Fprintf(notes, "Not linked to a git account: %s user accounts\n", selfCommand())
	}
	return append([]accesslib.Account{}, rows...), nil
}

// makeInvite writes an invitation and answers it with what its link admits. Its
// caller has refused an agent's session, and is the only one to print the link.
// settle, if any, is the last thing that may refuse before the first write.
func makeInvite(cmd *cobra.Command, o *inviteOptions, typed string, settle func(sel localcfg.Selection, lc *localcfg.Config, db *rtdb.Client, member string) error) (made inviteDocument, admits string, err error) {
	ctx := cmd.Context()
	email, err := inviteAddress(typed)
	if err != nil {
		return made, "", err
	}
	var want accesslib.Role
	if cmd.Flags().Changed("role") {
		if want, err = userPairRole(o.role); err != nil {
			return made, "", err
		}
	}
	sel, lc, db, err := inviteOpen(cmd, o)
	if err != nil {
		return made, "", err
	}

	// Everything the link needs comes before the first write, so a project that
	// cannot be paired with adds nobody.
	admits, err = inviteAdmits(ctx, lc, db)
	if err != nil {
		return made, "", err
	}
	endpoint, err := pairMobileEndpoint(lc)
	if err != nil {
		return made, "", err
	}
	consumerKey, err := pairConsumerKey(ctx, lc, db)
	if err != nil {
		return made, "", err
	}
	caller, grants, err := inviteCaller(ctx, lc, db)
	if err != nil {
		return made, "", err
	}
	email, role, known, err := inviteRosterPerson(grants, email)
	if err != nil {
		return made, "", err
	}
	key, err := pairAddressNodeKey(email)
	if err != nil {
		return made, "", err
	}
	nonce, err := pairInviteNonce()
	if err != nil {
		return made, "", err
	}
	link, err := mobilesession.InviteLink{
		ProjectID: lc.Name, Endpoint: endpoint, Email: email, Nonce: nonce,
		ConsumerKeyFingerprint: pairConsumerKeyFingerprint(consumerKey),
	}.URL()
	if err != nil {
		return made, "", err
	}
	if want == accesslib.RoleNone && role == accesslib.RoleNone {
		return made, "", userErr("nothing was written: %s has no role at project scope: add --role viewer, operator or admin", email)
	}
	added, changed := false, want != accesslib.RoleNone && want != role
	if changed {
		// The two questions `user grant` asks before it writes: whether this
		// machine can tell an unmigrated roster, and whether a workspace owns it.
		if err := userLocalConfig(sel, lc); err != nil {
			return made, "", err
		}
		if err := installationMemberRefusal(ctx, lc, "written", installationMemberDoor("grant")); err != nil {
			return made, "", err
		}
	}
	if settle != nil {
		if err := settle(sel, lc, db, "user:"+email); err != nil {
			return made, "", err
		}
	}
	if changed {
		notes := cmd.OutOrStdout()
		if o.asJSON {
			notes = cmd.ErrOrStderr()
		}
		if err := userPairWrite(ctx, notes, lc, db, "user:"+email, want, accesslib.Scope{Kind: accesslib.ScopeProject}, true, selectionArg(cmd, o.cloudOptions), true); err != nil {
			return made, "", err
		}
		added = !known
		role = want
	}

	now := pairNow()
	expires := now.Add(mobilesession.InviteLinkLifetime).UTC().Truncate(time.Second)
	replaced, err := inviteIssue(ctx, db, key, mobilesession.Invite{
		V: mobilesession.InviteVersion, Email: email, NonceHash: mobilesession.InviteNonceHash(nonce),
		ExpiresAt: expires, IssuedBy: strings.TrimPrefix(caller, "user:"), Added: added,
	}, now)
	if err != nil {
		again := fmt.Sprintf("`%s invite %s`", selfCommand(), shellword.Quote(email))
		if !changed {
			return made, "", remote(fmt.Errorf("no invitation was written for %s: %w; run %s again", email, err, again))
		}
		undo := ""
		if added {
			undo = fmt.Sprintf(", or %s to undo it", inviteRevokeLine("user:"+email, role))
		}
		return made, "", remote(fmt.Errorf("%s is on the project as %s but has no invitation: %w; run %s again%s", email, role, err, again, undo))
	}

	return inviteDocument{
		Version: 1, Project: lc.Name, Email: email, Role: role, Link: link,
		ExpiresAt: expires, Replaced: replaced, Added: added,
	}, admits, nil
}

const inviteReplacedText = "their earlier invitation no longer works"

func inviteRevokeLine(member string, role accesslib.Role) string {
	return fmt.Sprintf("`%s user revoke %s --role %s --scope project`", selfCommand(), shellword.Quote(member), role)
}

// inviteIssue writes the member record if there is none, then the admin's slot,
// and reports whether an open invitation was replaced. The person's own code is
// in the other slot and is not touched. The write is conditional because a
// replacement keeps the record that inviting added the person, and a phone may
// be marking the invitation used at the same moment.
func inviteIssue(ctx context.Context, db *rtdb.Client, key string, invite mobilesession.Invite, now time.Time) (replaced bool, err error) {
	if err := pairWriteMemberRecord(ctx, db, key, invite.Email, now.UTC().Format(time.RFC3339)); err != nil {
		return false, err
	}
	path := mobilesession.InvitePath(key, mobilesession.InviteSlotAdmin)
	for range userPairAttempts {
		held, etag, err := inviteRead(ctx, db, path)
		if err != nil {
			return false, err
		}
		next := invite
		// A used invitation is the proof that the person has joined, and it goes with
		// this write, so what it would have undone goes too.
		next.Added = invite.Added || held.Added && !inviteUsed(held)
		err = db.PutIfMatch(ctx, path, etag, next)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		return inviteIsOpen(held, now), err
	}
	return false, fmt.Errorf("%s changed under every one of %d attempts", path, userPairAttempts)
}

// inviteRead reads one slot. A node this release does not read is no invitation
// to the service either, so it reads as an empty one and is written over.
func inviteRead(ctx context.Context, db *rtdb.Client, path string) (mobilesession.Invite, string, error) {
	var raw json.RawMessage
	etag, _, err := db.GetETag(ctx, path, &raw)
	return inviteDecode(raw), etag, err
}

func inviteDecode(raw json.RawMessage) mobilesession.Invite {
	var held mobilesession.Invite
	if json.Unmarshal(raw, &held) != nil || held.V != mobilesession.InviteVersion {
		return mobilesession.Invite{}
	}
	return held
}

// inviteUsed is an invitation a phone or a computer of the person has used.
func inviteUsed(i mobilesession.Invite) bool { return i.UsedBy != "" || i.ComputerUsedBy != "" }

// inviteSpent is an invitation that admits nothing more: it takes one phone and one
// computer.
func inviteSpent(i mobilesession.Invite) bool { return i.UsedBy != "" && i.ComputerUsedBy != "" }

func inviteIsOpen(i mobilesession.Invite, now time.Time) bool {
	return i.V == mobilesession.InviteVersion && !inviteSpent(i) && now.Before(i.ExpiresAt)
}

func runInviteLs(cmd *cobra.Command, o *inviteOptions) error {
	ctx := cmd.Context()
	_, lc, db, err := inviteOpen(cmd, o)
	if err != nil {
		return err
	}
	var tree map[string]json.RawMessage
	if _, err := db.Get(ctx, mobilesession.InviteRoot, &tree); err != nil {
		return dbErr(lc, err, false)
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return dbErr(lc, err, false)
	}
	now := pairNow()
	rows := []inviteRow{}
	for _, raw := range tree {
		// A person's node in a shape this release does not read holds no
		// invitation the service would honour.
		var slots map[mobilesession.InviteSlot]json.RawMessage
		if json.Unmarshal(raw, &slots) != nil {
			continue
		}
		held := inviteDecode(slots[mobilesession.InviteSlotAdmin])
		if !inviteIsOpen(held, now) {
			continue
		}
		// A person the roster names twice, or not at all, has no role to show.
		_, role, _, _ := inviteRosterPerson(node.Grants, held.Email)
		rows = append(rows, inviteRow{Email: held.Email, Role: role, ExpiresAt: held.ExpiresAt.UTC(), IssuedBy: held.IssuedBy})
	}
	slices.SortFunc(rows, func(a, b inviteRow) int { return strings.Compare(a.Email, b.Email) })
	out := cmd.OutOrStdout()
	if o.asJSON {
		return json.NewEncoder(out).Encode(inviteListDocument{Version: 1, Project: lc.Name, Invitations: rows})
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintf(out, "no open invitation in %s\n", safetext.Field(lc.Name))
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "EMAIL\tROLE\tEXPIRES\tISSUED BY")
	for _, r := range rows {
		role := string(r.Role)
		if r.Role == accesslib.RoleNone {
			role = "none"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", pairCell(r.Email), role, r.ExpiresAt.Format(time.RFC3339), pairCell(r.IssuedBy))
	}
	return tw.Flush()
}

func runInviteCancel(cmd *cobra.Command, o *inviteOptions, typed string) error {
	ctx := cmd.Context()
	if err := inviteAgentRefusal(cmd, o, "invite cancel", typed); err != nil {
		return err
	}
	email, err := inviteAddress(typed)
	if err != nil {
		return err
	}
	_, lc, db, err := inviteOpen(cmd, o)
	if err != nil {
		return err
	}
	_, grants, err := inviteCaller(ctx, lc, db)
	if err != nil {
		return err
	}
	email, role, _, err := inviteRosterPerson(grants, email)
	if err != nil {
		return err
	}
	key, err := pairAddressNodeKey(email)
	if err != nil {
		return err
	}
	held, err := inviteVoid(ctx, lc, db, key, email, role)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "the invitation of %s no longer works\n", email)
	if !held.Added {
		return nil
	}

	// The link is void before anybody asks whether the person has joined, so nothing
	// can join with it after the answer.
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return inviteStays(email, role, dbErr(lc, err, false))
	}
	was := role
	if email, role, _, err = inviteRosterPerson(node.Grants, email); err != nil {
		return inviteStays(email, was, err)
	}
	if role == accesslib.RoleNone {
		return nil
	}
	joined := inviteUsed(held)
	if !joined {
		if joined, err = inviteEverPaired(ctx, lc, db, key, email); err != nil {
			return inviteStays(email, role, err)
		}
	}
	if joined {
		_, err := fmt.Fprintf(out, "%s may have joined already, so they stay on the project%s\n", email, inviteRemove(email, role))
		return err
	}
	if err := installationMemberRefusal(ctx, lc, "removed", installationMemberDoor("revoke")); err != nil {
		return inviteStays(email, accesslib.RoleNone, err)
	}
	if err := userPairWrite(ctx, out, lc, db, "user:"+email, role, accesslib.Scope{Kind: accesslib.ScopeProject}, false, "", false); err != nil {
		remove := inviteRemove(email, role)
		if strings.HasSuffix(err.Error(), userMobileRevokeAgain) {
			// They are off the roster, so a revoke would find nothing to take away.
			remove = ""
		}
		return &ExitError{Code: ExitCode(err), Err: fmt.Errorf("the invitation is void, but removing %s did not finish: %w%s", email, err, remove)}
	}
	return nil
}

// inviteStays is a cancel that voided the link and removed nobody. No role is for an
// error that already names the command.
func inviteStays(email string, role accesslib.Role, err error) error {
	return &ExitError{Code: ExitCode(err), Err: fmt.Errorf("the invitation is void, but %s is still on the project: %w%s", email, err, inviteRemove(email, role))}
}

// inviteRemove names the command that takes away the role alone: offboarding takes
// every grant and the secrets they stored.
func inviteRemove(email string, role accesslib.Role) string {
	if role == accesslib.RoleNone {
		return ""
	}
	return "; " + inviteRevokeLine("user:"+email, role) + " removes them"
}

// inviteVoid deletes the admin's slot and answers what it held.
func inviteVoid(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, key, email string, role accesslib.Role) (mobilesession.Invite, error) {
	path := mobilesession.InvitePath(key, mobilesession.InviteSlotAdmin)
	for range userPairAttempts {
		held, etag, err := inviteRead(ctx, db, path)
		switch {
		case err != nil:
			return held, dbErr(lc, err, false)
		case held.V == 0:
			return held, userErr("nothing was cancelled: %s has no invitation; `%s invite ls` lists the open ones", email, selfCommand())
		case inviteSpent(held):
			return held, userErr("nothing was cancelled: a phone and a computer of %s have already used it%s", email, inviteRemove(email, role))
		}
		err = db.PutIfMatch(ctx, path, etag, nil)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		if err != nil {
			return held, dbErr(lc, err, true)
		}
		return held, nil
	}
	return mobilesession.Invite{}, userErr("nothing was cancelled: the invitation of %s kept changing; run this again", email)
}

// inviteEverPaired reports whether a phone or a computer of this person has joined,
// from their devices and computers, the mark on their own code, the sign-in on their
// member records and an admin's disconnect; the admin's slot was judged when it was
// voided. A record outlives a phone that was disconnected and a code that was
// replaced. A pairing that failed can leave it too,
// and that person stays. Anything unreadable counts as paired, because the answer
// decides whether the person is removed.
func inviteEverPaired(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, key, email string) (bool, error) {
	var self json.RawMessage
	found, err := db.Get(ctx, mobilesession.InvitePath(key, mobilesession.InviteSlotSelf), &self)
	if err != nil {
		return false, dbErr(lc, err, false)
	}
	if own := inviteDecode(self); found && (own.V == 0 || inviteUsed(own)) {
		return true, nil
	}
	var record struct{ Provider, Sub string }
	if _, err := db.Get(ctx, pairMemberRoot+"/"+key, &record); err != nil {
		return false, dbErr(lc, err, false)
	}
	if record.Provider != "" || record.Sub != "" {
		return true, nil
	}
	for _, pathOf := range []func(string) (string, error){computersession.MemberPath, computersession.ClosedPath, mobilesession.RestoreClosedPath} {
		path, err := pathOf(email)
		if err != nil {
			return false, err
		}
		var node json.RawMessage
		if found, err := db.Get(ctx, path, &node); err != nil {
			return false, dbErr(lc, err, false)
		} else if found {
			return true, nil
		}
	}
	rows, err := pairListDevices(ctx, lc, db)
	if err != nil {
		return false, err
	}
	computers, err := pairListComputers(ctx, lc, db)
	if err != nil {
		return false, err
	}
	rows = append(rows, computers...)
	return slices.ContainsFunc(rows, func(r pairDeviceRow) bool {
		address, err := mobileauth.NormalizeEmail(r.Email)
		return err != nil || accesslib.SameAddress(address, email)
	}), nil
}
