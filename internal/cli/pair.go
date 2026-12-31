package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	// rsc.io/qr is the one module this work adds to go.mod, and the owner
	// approved it by name with T4's brief. renderPairQR's comment records it.
	"rsc.io/qr"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mobileauth"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// fugaro pair (plan §4.1, §7.1): pair a phone with this installation. This is
// the command's surface, its one-shot pairing token, the QR's payload, the
// wait for the phone's key, the comparison of the typed code, the device node
// and the delivery the phone stores; `pair ls` and `pair revoke` are T4's, and
// the command is not yet on the root (T4 wires it).

// pairNow is the command's clock. It is a variable for the same reason
// budgetNow is: a test pins the stream's timestamps and the token's exp.
var pairNow = time.Now

// pairMeLookup is who the command thinks it is, in the "user:<address>" form the
// grants are written in: access.Caller, which reads the credential the pairing
// will be made with. It is the credential, and never the local config's `user:`
// key nor git config user.email — text a person or a coding agent can set (F21)
// — and the role a device inherits is read from the grants beside it, so both
// halves of "who is this and what do they hold" are the cloud's answer.
//
// It is a variable because a test's own function stands here, so no test reaches
// Google's userinfo endpoint, and because an identity that cannot be read has a
// refusal of its own — and a class of its own, exit 2 when the failure is remote
// — rather than the "you hold no role to inherit" one a dropped error would
// produce.
var pairMeLookup = func(ctx context.Context) (string, error) { return accesslib.Caller(ctx) }

// pairKeychain is the OS keychain this pairing's MAC key is stored in (M5,
// D113b, D171): the key never reaches a file, and the local config holds the
// item's name and never its value. It is a variable because every test in this
// repository holds keychain.Fake, and no test touches a real keychain.
var pairKeychain = keychain.System

// pairPollInterval is how often the wait re-reads the phone's request node.
// The wait is a person scanning a code and typing eight characters, so a poll
// this coarse costs nothing and keeps the loop a plain read with database
// admin: no subscription and no connection held open for the whole --timeout.
var pairPollInterval = 200 * time.Millisecond

const (
	// pairDefaultTimeout is how long a pairing waits for the phone's key and
	// the typed code. It leaves room for a slow scan without approaching
	// either the token's ceiling or the exchange's slack.
	pairDefaultTimeout = 2 * time.Minute
	// pairMaxTimeout is the ceiling on --timeout: the pairing token's lifetime
	// less the exchange's slack, so the phone's exchange still lands before
	// the credential it holds dies (§4.1).
	pairMaxTimeout = token.PairingMaxLifetime - token.PairingSlack
)

type pairOptions struct {
	cloudOptions
	name, email, role string
	timeout           time.Duration
	asJSON            bool
}

func newPairCmd() *cobra.Command {
	o := &pairOptions{}
	cmd := &cobra.Command{
		Use:   "pair",
		Short: "Pair a phone with this installation",
		Long: "Show a one-time code for your own phone: scan it in the mobile app, signed\n" +
			"in with the same address. Any member of the project can, with no database\n" +
			"access. An admin turns phone access on first, with\n" +
			"`fugaro settings set mobile.enabled true` and then `fugaro update`.\n" +
			"\n" +
			"--email naming your own address pairs at the terminal instead, for a mobile\n" +
			"app older than this release: the operator shows a QR code, the phone scans\n" +
			"it, writes its public key and shows a code derived from that key, and the\n" +
			"operator types the code back to bind the two.\n" +
			"\n" +
			"Pairing at the terminal is an admin act, and it needs both of the installation's two role\n" +
			"sets: the signer account's fugaroTokenMinter role to mint the pairing\n" +
			"token and the device token, and roles/firebasedatabase.admin to write the\n" +
			"device node and the delivery node.\n" +
			"\n" +
			"Pairing is discovery, not identity: scanning the code tells the phone which\n" +
			"project and database to connect to and grants it no access by itself.\n" +
			"\n" +
			"The code carries no key. The final credentials — the device token, the\n" +
			"per-pairing MAC key and the configuration the app stores — go to the phone\n" +
			"encrypted to the key it generated, and the MAC key never leaves this\n" +
			"laptop's OS keychain in clear, is never printed, and is not in the code.\n" +
			"\n" +
			"The typed code is the binding: nothing is written to the project before the\n" +
			"code the operator types matches the key the phone wrote, so a refused\n" +
			"pairing leaves the project exactly as it was.\n" +
			"\n" +
			"--email naming somebody other than you is an INVITATION rather than a\n" +
			"pairing: an admin's 10-minute code for a person on the roster, at the role\n" +
			"the roster gives them (`fugaro invite` sends a link, and can add them). It\n" +
			"writes the invite their phone presents and the member record, and\n" +
			"draws a code carrying the project's mobile endpoint, that address, a\n" +
			"one-time nonce and the fingerprint of the consumer key the phone pins. An\n" +
			"invitation carries no credential and writes no device node: it waits for\n" +
			"nothing, asks nothing and ignores --timeout, and the person it names pairs\n" +
			"when they sign in. --name is a device's, so an invitation refuses a value\n" +
			"for it.\n" +
			"\n" +
			"The code is drawn in a terminal wide enough for it. The payload is over a\n" +
			"kilobyte, so its code is over a hundred columns wide, and a narrower\n" +
			"terminal gets the payload line instead of a drawing that would wrap and\n" +
			"stop being a QR code; --json carries that same payload for a console.\n" +
			"\n" +
			"Its own state is the local config: the project, its database URL and\n" +
			"Identity Toolkit API key, and the signer account. --json streams the\n" +
			"pairing as one JSON object per line on stdout for a console to read;\n" +
			"the console has asked the operator for the code itself, and the command\n" +
			"takes the code back as one line on stdin.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runPair(cmd, o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.name, "name", "", "the device's name, for pair ls and the device node's own field (refused when --email invites somebody else: the phone's node is written when it pairs)")
	f.StringVar(&o.email, "email", "", "your own verified address pairs at the terminal (default: a code from the mobile service); somebody else's address is an invitation")
	f.StringVar(&o.role, "role", "", "the device's role: viewer, operator or admin (default for your own address: the role the allowlist resolves, or your own when it names none; an invitation always carries the role the roster gives that address; --role may only lower your own)")
	f.DurationVar(&o.timeout, "timeout", pairDefaultTimeout, "how long to wait for the phone's key and the typed code (refused above "+pairMaxTimeout.String()+")")
	f.BoolVar(&o.asJSON, "json", false, "stream the pairing as newline-delimited JSON events on stdout")
	addCloudFlags(cmd, &o.cloudOptions)
	cmd.AddCommand(newPairLsCmd(), newPairRevokeCmd())
	return cmd
}

func runPair(cmd *cobra.Command, o *pairOptions) error {
	ctx := cmd.Context()
	now := pairNow()
	ev := &pairEventWriter{w: cmd.OutOrStdout(), now: pairNow}

	if reason := pairTimeoutRefusal(o.timeout); reason != "" {
		code := pairRefusedTimeout
		if o.timeout <= 0 {
			code = pairRefusedTimeoutNotPositive
		}
		return pairRefuse(ev, o, code, errors.New(reason))
	}

	// The project is selected before the database is opened, not through
	// openBudget, because a refusal below carries the project's name and
	// openBudget answers no config when the database cannot be reached.
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return pairRefuse(ev, o, pairRefusedEnv, err)
	}
	_, lc, err := selectProject(ctx, o.cloudOptions)
	if err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedProject), err)
	}
	ev.project = lc.Name
	if pairSelfCodesOpen && o.email == "" {
		return pairRunSelfCode(ctx, cmd, o, ev, lc)
	}
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedBudget), err)
	}
	// The probe comes before the ownership question rather than after it:
	// both refuse the same pairing, and a credential that the database will
	// not let read the device node at all has to keep the message and the
	// code that say so (the console switches on them) instead of being told
	// the database is somebody else's. The probe is a read, so nothing is
	// written before the ownership question is answered.
	if err := pairDatabaseAdminProbe(ctx, db, lc); err != nil {
		if errors.Is(err, rtdb.ErrPermission) {
			return pairRefuse(ev, o, pairRefusedDatabaseAdmin, err)
		}
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedUnreachable), err)
	}
	// The one ownership question every writer into the database asks, before
	// the name check: a pairing writes the device node the rules admit a phone
	// by, so it asks whether the database is this installation's at all.
	if err := requireOwnBudgetDB(ctx, lc, db, "nothing was paired"); err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedMismatch), err)
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedMismatch), err)
	}

	me, err := pairMeLookup(ctx)
	if err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedIdentity), err)
	}
	// The grants are what place the caller: the node is the installation's
	// roles, and the two IAM lists are only what `fugaro update` migrated into
	// it (RS3). The read is the same database admin the probe above proved, and
	// it is a read, so a refusal here is still before any side effect.
	grantsNode, err := accesslib.Read(ctx, db)
	switch {
	case errors.Is(err, rtdb.ErrPermission):
		return pairRefuse(ev, o, pairRefusedDatabaseAdmin,
			fmt.Errorf("%s refused the read: pairing needs roles/firebasedatabase.admin on project %s's Firebase project: %w", accesslib.PathNode, lc.Name, err))
	case err != nil:
		failed := dbErr(lc, err, false)
		return pairRefuse(ev, o, pairRefusalCode(failed, pairRefusedUnplaced), failed)
	}
	ownRole := pairInheritedRole(grantsNode.Grants, me)
	if ownRole == mobileauth.RoleNone {
		if !grantsNode.Found {
			return pairRefuse(ev, o, pairRefusedUnplaced,
				fmt.Errorf("%s has no grants node yet (%s is absent), so a device would inherit no role: run '%s update' to write it",
					lc.Name, accesslib.PathNode, selfCommand()))
		}
		return pairRefuse(ev, o, pairRefusedUnplaced,
			fmt.Errorf("%s holds no role at project scope in %s, so a device would inherit none: ask an admin of %s to run '%s update --operator %s' (name every operator)",
				me, lc.Name, lc.Name, selfCommand(), me))
	}
	// The device's role, and the two writers that meet here. `ownRole` is the
	// pairing operator's own project-scope role, which is the ceiling whatever
	// is written stays under (RS8: a device may not be more than the person
	// pairing it), and it is also what D224's resolver answers with for an
	// address no entry names. --role, when the operator gives it, is checked
	// against it here and against the resolver's answer below: the flag lowers
	// the role the node carries, and never raises it.
	var wantRole mobileauth.Role
	if o.role != "" {
		switch want, known := mobileauth.ParseRole(o.role); {
		case !known:
			return pairRefuse(ev, o, pairRefusedInvalidRole,
				fmt.Errorf("--role %s is not a role: this installation's roles are %s", o.role, pairRoleNames()))
		case !ownRole.AtLeast(want):
			return pairRefuse(ev, o, pairRefusedRoleAbove,
				fmt.Errorf("--role %s is above your own role (%s): --role may only lower it", want, ownRole))
		default:
			wantRole = want
		}
	}

	// §7.1 step 2, D226 as amended by D2799: the address a device is paired
	// under is normally the pairing operator's own verified one, read by the
	// check init_members.go's userEmail already performs for the CLI. An address
	// that is not the operator's own is no longer refused outright — an admin may
	// name another member's email (D2799) — but it is not a device pairing
	// either: it is an INVITATION, which writes the invite the pairing endpoint
	// reads and no device node at all. The two paths part here, and everything
	// below this point is the bootstrap pairing's.
	own, err := authenticatedUser(ctx, lc)
	if err != nil {
		// The check reads the address from the identity endpoint, so it can
		// fail remote as well as by answering "not verified": §4.6 puts an
		// endpoint that could not be reached in the exit-2 row, and an
		// operator told their address is unverified when the network was the
		// answer would go and fix the wrong thing.
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedEmail), err)
	}
	email, mine, err := pairAdministeredEmail(own, o.email)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedEmail, err)
	}
	if !mine {
		return pairRunInvite(ctx, cmd, o, ev, lc, db, pairInviteRequest{
			own:     own,
			ownRole: ownRole,
			grants:  grantsNode.Grants,
			email:   email,
			want:    wantRole,
		}, now)
	}

	// The bootstrap code carries budget.firebase_api_key, and a code without one
	// scans into a phone that cannot sign in, so the pairing refuses here rather
	// than printing it. The config repos validates the key only when it is set,
	// so an installation that never ran `fugaro update --firebase-project` would
	// otherwise print a code whose api_key is empty. The check sits below the path
	// decision because it is the BOOTSTRAP code that carries the key: an
	// invitation's code carries no credential at all, and the phone gets the
	// database URL and the API key from the service on success, so an installation
	// whose config has no key can still invite (D2799, F4).
	if strings.TrimSpace(lc.Budget.FirebaseAPIKey) == "" {
		return pairRefuse(ev, o, pairRefusedAPIKey, fmt.Errorf("project %s has no budget.firebase_api_key, so the phone cannot sign in: run 'fugaro update --firebase-project %s'", lc.Name, lc.GCPProject))
	}

	// D224, and this is the place the resolution runs: once, in the CLI, at the
	// write, for the address the entry is about to carry. `pair ls` and the
	// console then read the role off the node and re-resolve nothing, which is
	// what makes an entry's role a fact rather than a function of the allowlist
	// it was read beside. The read is one like the probe above, so every
	// refusal below still lands before anything is minted or written.
	//
	// It runs whether or not --role was given, because the flag is a bound on
	// this answer and not a way around it: an operator may not name a role
	// above their own grant, and may not name one the allowlist does not grant
	// for their address either — v1's readers (the CLI and the console, D225;
	// never the rules) report the node's role as the person's authority, and a
	// node holding a role the allowlist does not would be a grant nobody made.
	role, err := pairResolveEntryRole(ctx, lc, db, email, ownRole, wantRole)
	switch {
	case err == nil:
	case errors.Is(err, errPairResolvedAbove):
		return pairRefuse(ev, o, pairRefusedRoleAbove, err)
	case errors.Is(err, errPairRoleDisagrees):
		return pairRefuse(ev, o, pairRefusedRoleDisagrees, err)
	case errors.Is(err, mobileauth.ErrAmbiguous):
		return pairRefuse(ev, o, pairRefusedAllowlistAmbiguous, err)
	default:
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedAllowlistUnreadable), err)
	}

	// The one-shot pairing token comes from the installation's credentials
	// service and nowhere else: LM18 removed the local mint R7 bridged to, so
	// an installation whose service does not answer this command mints nothing
	// and the refusal names the fix (pairIssuerAbsentRefusal).
	issuer := newPairIssuer(lc, now, o.timeout)
	minted, err := issuer.Pairing(ctx)
	if err != nil {
		return pairRefuse(ev, o, pairIssuerCode(err), err)
	}
	pairingToken, uid := minted.Token, minted.UID
	expiresAt := minted.ExpiresAt.UTC().Format(time.RFC3339)

	payload, err := json.Marshal(pairQR{
		V:           pairBootstrapQRVersion,
		Project:     lc.Name,
		GCPProject:  lc.GCPProject,
		DatabaseURL: lc.Budget.RTDBURL,
		APIKey:      lc.Budget.FirebaseAPIKey,
		Token:       pairingToken,
		UID:         uid,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		return userErr("building the QR payload: %v", err)
	}

	out := cmd.OutOrStdout()
	if o.asJSON {
		if err := ev.emit(pairEvent{Event: pairEventQR, Payload: string(payload), UID: uid, ExpiresAt: expiresAt}); err != nil {
			return err
		}
		if err := ev.emit(pairEvent{Event: pairEventWaiting, TimeoutMS: o.timeout.Milliseconds(), ExpiresAt: expiresAt}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "device %s: role %s, administered email %s\n", pairName(o.name), role, email)
		if err := renderPairQR(out, string(payload)); err != nil {
			return err
		}
		fmt.Fprintf(out, "waiting up to %s for the phone's key at %s\n", o.timeout, pairPathRequest(uid))
	}

	// §7.1 steps 4 and 5 share the one --timeout the operator gave, and the
	// deadline behind it is real time: a wait is what the clock does, and the
	// command's own pairNow is pinned by tests to stamp the stream.
	waitCtx, stopWait := context.WithTimeout(ctx, o.timeout)
	defer stopWait()

	var request pairRequestNode
	if request, err = pairWaitForKey(waitCtx, lc, db, uid, o.timeout); err != nil {
		switch {
		case errors.Is(err, errPairNoKey):
			return pairRefuse(ev, o, pairRefusedNoKey, err)
		case errors.Is(err, errPairInterrupted):
			return pairRefuse(ev, o, pairRefusedInterrupted, err)
		case errors.Is(err, errPairRequestMalformed):
			// The node answered and the answer is not a reply this build can
			// read, so the database is not the thing that is wrong: §4.6's
			// exit-2 row is for a database that could not be reached, and an
			// operator sent after an outage when a client wrote the wrong shape
			// would be sent to fix the wrong thing.
			return pairRefuse(ev, o, pairRefusedRequestMalformed, err)
		default:
			return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedUnreachable), err)
		}
	}
	// The fingerprint comes from the bytes the phone's key decodes to, never
	// from the text the phone spelled them with (M3, §2 (e)): the rules admit
	// several spellings of one key, and a code derived from the spelling would
	// be a code per spelling.
	key, err := token.DecodeDeviceKey(request.Key)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedRequestKey,
			fmt.Errorf("the key written at %s is not the one spelling this build reads: %v", pairPathRequest(uid), err))
	}
	fingerprint := token.Fingerprint(key)

	if o.asJSON {
		if err := ev.emit(pairEvent{Event: pairEventCode, UID: uid}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "the phone shows %s\n", fingerprint)
	}
	typed, err := pairReadCode(waitCtx, cmd, o.asJSON)
	if err != nil {
		if errors.Is(err, errPairInterrupted) {
			return pairRefuse(ev, o, pairRefusedInterrupted, err)
		}
		return pairRefuse(ev, o, pairRefusedCodeMissing, err)
	}
	if !token.CompareFingerprint(typed, fingerprint) {
		return pairRefuse(ev, o, pairRefusedCodeMismatch,
			fmt.Errorf("the code typed does not match the key written at %s (a photographed QR?): nothing was written to %s; run fugaro pair again", pairPathRequest(uid), lc.Name))
	}

	// §7.1 steps 6 and 7, M4: the device token is minted and then the node
	// exists before anything is delivered, so no token exists that the rules
	// do not yet admit.
	device, err := issuer.Device(ctx)
	if err != nil {
		return pairRefuse(ev, o, pairIssuerCode(err), err)
	}
	node := pairDeviceNode{Name: o.name, Email: email, Role: string(role), At: now.UTC().Format(time.RFC3339)}
	if err := db.Patch(ctx, rules.PathDevices, map[string]any{device.UID: node}); err != nil {
		if errors.Is(err, rtdb.ErrPermission) {
			return pairRefuse(ev, o, pairRefusedDatabaseAdmin,
				fmt.Errorf("the write to %s was refused: pairing needs roles/firebasedatabase.admin on project %s's Firebase project: %w",
					rules.PathDevices, lc.Name, err))
		}
		return pairRefuse(ev, o, pairRefusedUnreachable, dbErr(lc, err, true))
	}

	// §7.1 steps 6, 8 and 9. The keychain write sits after the node write
	// rather than at step 6's place before it, and the reason is the undo: the
	// node is what the device is, so every failure below rolls the pairing back
	// to nothing — a keychain that cannot be written removes the node again, a
	// delivery that cannot be written removes the item and the node — and
	// writing the key first would leave an item to remove when the node write
	// is the one that fails, for a step whose position §7.3 does not make
	// load-bearing. M4's ordering is untouched: the node exists before anything
	// reaches the phone, and nothing does until the delivery node exists.
	item, err := keychain.ParseItem(pairItemName(lc.Name, device.UID), lc.Name)
	if err != nil {
		// The name is built here out of the project's own name and a uid this
		// build drew, so this is a project name that cannot appear in a
		// keychain item — a refusal with nothing written yet, and not a
		// keychain failure: no keychain has been asked anything.
		return pairRefuse(ev, o, pairRefusedKeychain,
			fmt.Errorf("the keychain item name %s is not valid: %v; the project's name cannot be paired on this machine", pairItemName(lc.Name, device.UID), err))
	}
	macKey, err := pairStoreMACKey(ctx, pairKeychain(), item)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedKeychain, pairRemoveDeviceNode(ctx, db, lc, device.UID, fmt.Errorf("the MAC key could not be stored in the OS keychain at %s: %w; the device node was removed, nothing was paired", item.Name(), err)))
	}

	// §4.2 and P5.1e: the same key goes into the installation's own copy, which
	// is the third one — the design of record's section 4.2, the copy its
	// section 4.7 step 2b exists to revoke — because the resident orchestrator
	// verifies this phone's messages with the same symmetric tag the laptop
	// does. It is written here, beside the item and before the delivery, so the
	// undo below covers it as it covers the other two: a pairing the cloud
	// consumer cannot verify is refused where the operator can still fix it,
	// rather than discovered at the first message the cloud refuses.
	copied, err := pairWriteCloudCopy(ctx, lc, device.UID, macKey)
	if err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedCloudKey),
			pairUndoItemAndNode(ctx, db, lc, device.UID, item, fmt.Errorf("the MAC key could not be copied to the cloud container %s: %w; the node and keychain item were removed, nothing was paired", infra.OrchestratorPairingSecretID, err)))
	}

	// §7.1 step 8 and §4.4: the one payload the phone stores — D199's
	// configuration, the device token and the MAC key — sealed to the key the
	// phone wrote, and written where its own pairing token is the only reader.
	// **It is a capability and not a boundary** (§8): it removes the value of a
	// photographed QR or a copied node, and it removes no reach — whoever holds
	// database admin reads this node as this process would.
	// D199: the delivery's copy of the configuration is the record the app
	// stores, and the QR's is the bootstrap it needed in order to get here, so
	// the two are the same four values by construction — a disagreement is what
	// the phone refuses the whole payload over (§4.4).
	delivery := token.Delivery{
		Config: token.DeliveryConfig{
			Project:     lc.Name,
			GCPProject:  lc.GCPProject,
			DatabaseURL: lc.Budget.RTDBURL,
			APIKey:      lc.Budget.FirebaseAPIKey,
		},
		Device: device,
		MACKey: macKey,
	}
	sealedPayload, err := delivery.MarshalPayload()
	if err != nil {
		return pairRefuse(ev, o, pairRefusedDelivery, pairUndoPairing(ctx, db, lc, device.UID, item, fmt.Errorf("building the delivery payload: %v", err)))
	}
	sealed, err := token.SealDelivery(key, uid, sealedPayload)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedDelivery, pairUndoPairing(ctx, db, lc, device.UID, item, fmt.Errorf("sealing the delivery to the key written at %s: %v", pairPathRequest(uid), err)))
	}
	if err := db.Patch(ctx, pairPath(uid), map[string]any{"delivery": pairDeliveryNode{V: token.DeliveryEnvelopeVersion, Sealed: token.EncodeKey(sealed)}}); err != nil {
		if errors.Is(err, rtdb.ErrPermission) {
			return pairRefuse(ev, o, pairRefusedDatabaseAdmin,
				pairUndoPairing(ctx, db, lc, device.UID, item, fmt.Errorf("the write to %s was refused: pairing needs roles/firebasedatabase.admin on project %s's Firebase project: %w", pairPathDelivery(uid), lc.Name, err)))
		}
		// The wire code is read off the classified error and not off what rtdb
		// returned: §4.6's rows are dbErr's classes, so a database that did not
		// answer is database_unreachable (exit 2) and never
		// delivery_write_failed, which names a local write the operator would
		// look for a fix in while the database was simply not there.
		cause := dbErr(lc, err, true)
		return pairRefuse(ev, o, pairRefusalCode(cause, pairRefusedDelivery),
			pairUndoPairing(ctx, db, lc, device.UID, item, cause))
	}

	// §7.1 step 9, decision 2: the whole subtree goes, so the payload does not
	// sit readable for the hour the p~ ID token lives. It is the node alone —
	// the Auth user needs roles/firebaseauth.admin, which no Terraform grant
	// gives an operator, and decision 1 hands it to the history sweep.
	if err := db.Patch(ctx, "pairing", map[string]any{uid: nil}); err != nil {
		if errors.Is(err, rtdb.ErrPermission) {
			return pairRefuse(ev, o, pairRefusedDatabaseAdmin,
				fmt.Errorf("the deletion of %s was refused: the device is paired, but the pairing node needs roles/firebasedatabase.admin on project %s's Firebase project to be removed: %w", pairPath(uid), lc.Name, err))
		}
		cause := dbErr(lc, err, true)
		return pairRefuse(ev, o, pairRefusalCode(cause, pairRefusedDelivery),
			fmt.Errorf("%w; the device is paired (MAC key in keychain item %s), but %s could not be removed: the history sweep deletes it with the %s Auth user", cause, item.Name(), pairPath(uid), uid))
	}

	if o.asJSON {
		return ev.emit(pairEvent{Event: pairEventDone, UID: uid, Document: &pairDocument{
			Project:      lc.Name,
			At:           now.UTC().Format(time.RFC3339),
			Pairing:      pairPairing{UID: uid, State: pairStateCompleted, ExpiresAt: expiresAt},
			Request:      pairRequest{KeyFingerprint: fingerprint, At: pairRequestAt(request.At)},
			Device:       pairDevice{UID: device.UID, Name: o.name, Email: email, Role: string(role)},
			KeychainItem: item.Name(),
			Wrote:        pairWrote(uid, device.UID, lc, copied),
			Refused:      []string{},
			Warnings:     []string{},
		}})
	}
	fmt.Fprintf(out, "paired %s: device %s, role %s, administered email %s, code %s\n", pairName(o.name), device.UID, role, email, fingerprint)
	fmt.Fprintf(out, "wrote %s and %s, and deleted %s\n", rules.PathDevices+"/"+device.UID, pairPathDelivery(uid), pairPath(uid))
	fmt.Fprintf(out, "the phone's MAC key is in the OS keychain item %s; record it in the local config's mailbox block as mailbox.keychain_item[%s]\n", item.Name(), device.UID)
	fmt.Fprintf(out, "the %s Auth user is not deleted here — this credential cannot delete one — and the history sweep removes it once the pairing is over\n", uid)
	return nil
}

// pairDeliveryNode is what §7.1 step 8 writes at the delivery node: the
// envelope token.SealDelivery returned, in EncodeKey's one spelling, under a
// version of its own. The node has no `.validate` and no `$other` (§2 (a) 4,
// M14), so nothing but this struct says what its shape is, and the phone
// (P6.8) refuses the whole payload unless the version is one it reads — which
// it can do before decoding anything, since a node written by another build is
// the one case where the bytes are not worth looking at.
type pairDeliveryNode struct {
	V      byte   `json:"v"`
	Sealed string `json:"sealed"`
}

// pairItemName is the keychain item this pairing's MAC key lives at (decision
// 9): one item per pairing, and the name is derivable from the device uid —
// which is what lets `pair revoke <uid>` find the item it must delete without
// a second record of it. The project's own name is in it, so a config naming
// the item cannot reach another project's key, and every character is one
// keychain.ParseItem admits: the uid's body is unpadded base64url, whose two
// punctuation characters are both in M5's alphabet, and a local config's
// project name is 1 to 40 characters of a-z, 0-9 and '-'.
//
// **The name is the project and the uid and nothing else, and the arithmetic
// is why**: ParseItem's ceiling is 64 characters, the body of a device uid is
// 22 of them, and a project name may be 40 — so a project and one separator
// leave exactly one character of slack, and a fixed prefix of any length
// ("fugaro-mailbox-") is a name that cannot be built for the longest project
// names localcfg accepts. A pairing that cannot name its item is a pairing
// that cannot store a key, so the prefix is what gives way.
func pairItemName(project, deviceUID string) string {
	return project + "-" + strings.TrimPrefix(deviceUID, pairDeviceUIDPrefix)
}

// pairStoreMACKey draws this pairing's MAC key (D171) and stores it at item,
// returning the key for the delivery that carries it to the phone.
//
// The value stored is EncodeKey's spelling and not the key's raw bytes: a
// keychain holds a string, and the delivery carries that same spelling, so the
// bytes this laptop signs with (the item's value, read back by the consumer)
// and the bytes the phone signs with (mac_key, decoded from the payload) are
// one value and not two encodings of it. A draw that fails is the same refusal
// as a store that fails — either way this pairing has no key — and neither is
// ever a fallback to a shorter or a guessable one.
func pairStoreMACKey(ctx context.Context, store keychain.Store, item keychain.Item) ([]byte, error) {
	key, err := token.NewMACKey()
	if err != nil {
		return nil, err
	}
	if err := store.Put(ctx, item, keychain.NewKey([]byte(token.EncodeKey(key)))); err != nil {
		return nil, err
	}
	return key, nil
}

// pairCloud is this command's reach on the installation's copy of every
// pairing's MAC key — the third copy (mobile plan task P5.1e; the design's
// section 4.2, and its section 4.7 step 2b which is the step that revokes it).
// The container is Terraform's and its ID is internal/infra's one literal, so
// nothing here computes a name; the client is the operator's own credential,
// which is the credential the pairing itself runs on. No grant is owed to that
// credential beyond the ones it already has: an installation's owners and
// editors read and write every container of the project's (their basic roles
// carry secretmanager.versions.add and versions.access, the credentials-service
// reconciliation's F3), and the module grants the READ to the orch account and
// nothing at all to a person.
//
// A client that cannot be built is remote (exit 2): it is credentials or the
// API, and no message about a container is the operator's to act on.
func pairCloud(ctx context.Context, lc *localcfg.Config) (*keychain.Cloud, error) {
	svc, err := gcp.NewSecretManager(ctx, gcpOptions(lc))
	if err != nil {
		return nil, remote(err)
	}
	return keychain.NewCloud(svc, lc.GCPProject, infra.OrchestratorPairingSecretID), nil
}

// pairCloudCopyName is the installation's copy as this command names it in a
// document and in a refusal: the container's own resource name, which is what
// an operator can look up. Never a version number — Secret Manager assigns
// those, the command does not hold on to one, and the container is what a
// reader has to open either way.
func pairCloudCopyName(lc *localcfg.Config) string {
	return "projects/" + lc.GCPProject + "/secrets/" + infra.OrchestratorPairingSecretID
}

// pairWriteCloudCopy puts this pairing's key in that container, as the version
// the resident orchestrator reads, and answers whether it wrote one.
//
// The value is EncodeKey's spelling of the same key the OS keychain item holds,
// which is pairStoreMACKey's own reason: the phone, this laptop's item and the
// cloud copy have to be one value and not three encodings of it, since a
// disagreement is a message that verifies on one side of the tag and not the
// other.
//
// **An installation with no container is not an error.** keychain.ErrNoCloud —
// the 404 of a project where no orchestrator was ever opted into, which is every
// installation until someone asks for one — answers "nothing to do": there is no
// cloud consumer, so there is no third copy, and D111's two places stand for it
// exactly as they did before this task. Every other failure is the pairing's and
// is refused by the caller: a phone the installation's own consumer could never
// verify is a half-paired device, and that is worth stopping at the pairing
// rather than at the first message the cloud refuses.
func pairWriteCloudCopy(ctx context.Context, lc *localcfg.Config, deviceUID string, key []byte) (bool, error) {
	cloud, err := pairCloud(ctx, lc)
	if err != nil {
		return false, err
	}
	err = cloud.Put(ctx, deviceUID, keychain.NewKey([]byte(token.EncodeKey(key))))
	switch {
	case errors.Is(err, keychain.ErrNoCloud):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// pairDeleteCloudCopy destroys the installation's copy of a pairing's key and
// answers how many versions it destroyed — one for a pairing, zero for an
// installation with no container and for a pairing that never wrote one, which
// are the same no-op the keychain's own Delete makes of an absent item.
//
// It is the design's revocation step 2b, and the reason revocation is not a hole
// in phase 2: step 3 deletes this laptop's item and reaches the cloud's copy not
// at all, and the laptop's item and the copy are two copies of one key, so
// deleting either alone leaves the other verifying perfectly.
//
// The destroy is the version, and the design's own sentence is why it is not
// something else: "Rotating the value is not enough unless the old version is
// destroyed; disabling the version is not enough if the service is granted
// versions.access on the parent" (keychain.Cloud's Delete makes the same call
// for the same reason).
func pairDeleteCloudCopy(ctx context.Context, lc *localcfg.Config, deviceUID string) (int, error) {
	cloud, err := pairCloud(ctx, lc)
	if err != nil {
		return 0, err
	}
	return cloud.Delete(ctx, deviceUID)
}

// pairRemoveCloudCopy is the cloud copy's half of the undo, and it has the
// shape and the reason of pairRemoveItem's: the copy is written before the
// delivery, so a delivery that could not be written leaves a version behind
// that nothing will ever read — the device node goes too, so `fugaro pair
// revoke` can no longer name the pairing whose version it is. An installation
// with no container, or one holding no version for this uid, is a no-op rather
// than a failure, and the removal is best-effort: the operator is owed the
// reason the pairing stopped and not a second message about the cleanup.
func pairRemoveCloudCopy(ctx context.Context, lc *localcfg.Config, deviceUID string, cause error) error {
	cloud, err := pairCloud(ctx, lc)
	if err != nil {
		return fmt.Errorf("%w; the installation's cloud copy of the pairing's key could not be checked either (%v), so it may still be readable there: %s", cause, oneLine(err.Error()), pairCloudCopyName(lc))
	}
	if _, err := cloud.Delete(ctx, deviceUID); err != nil {
		return fmt.Errorf("%w; the cloud copy of the key (%s) could not be removed either (%v): destroy its version by hand (destroy, not disable)", cause, pairCloudCopyName(lc), oneLine(err.Error()))
	}
	return cause
}

// pairRemoveDeviceNode undoes the device node a failed step below left behind,
// and returns cause either way: the removal is best-effort, because the
// refusal the operator needs is the one that says why the pairing stopped, and
// a second failure here would replace it with a message about the cleanup. The
// node is what a phone is admitted by, so a node with no delivery behind it is
// a device that fails USER on every request.
func pairRemoveDeviceNode(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, deviceUID string, cause error) error {
	if err := db.Patch(ctx, rules.PathDevices, map[string]any{deviceUID: nil}); err != nil {
		return fmt.Errorf("%w; the device node %s could not be removed either (%v): run `fugaro pair revoke %s`", cause, deviceUID, oneLine(err.Error()), deviceUID)
	}
	return cause
}

// pairRemoveItem is that same undo for the keychain item, and it has the same
// shape and the same reason: the keychain write is the step before the
// delivery, so a delivery that could not be written leaves a key at an item
// nothing will ever read, and the item's absence is not an error.
func pairRemoveItem(ctx context.Context, store keychain.Store, item keychain.Item, cause error) error {
	if err := store.Delete(ctx, item); err != nil {
		return fmt.Errorf("%w; the MAC key stored at %s could not be removed either (%v), so it is there with no delivery behind it: delete it by hand", cause, item.Name(), oneLine(err.Error()))
	}
	return cause
}

// pairUndoPairing is the undo for every failure between the cloud copy and the
// delivery node: all three of the things the pairing has written by then — the
// installation's cloud copy of the key, the item and the device node — go back,
// because a pairing that delivered nothing is one the phone never completed, and
// `pairRemoveDeviceNode`'s own reason applies to it in full: a node with no
// delivery behind it is a device that fails USER on every request, on the
// allowlist, until someone removes it. The key's two copies go first, since they
// are the ones written second and the ones that hold key material, and the
// node's removal is what the operator is told about if it fails, because that is
// the one they cannot do themselves by hand.
func pairUndoPairing(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, deviceUID string, item keychain.Item, cause error) error {
	return pairRemoveDeviceNode(ctx, db, lc, deviceUID,
		pairRemoveItem(ctx, pairKeychain(), item, pairRemoveCloudCopy(ctx, lc, deviceUID, cause)))
}

// pairUndoItemAndNode is the undo for the failure the cloud copy itself meets:
// the write that stopped the pairing is the copy's, so there is nothing in the
// container to remove, and the two things the pairing did write are the ones
// that go back.
func pairUndoItemAndNode(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, deviceUID string, item keychain.Item, cause error) error {
	return pairRemoveDeviceNode(ctx, db, lc, deviceUID, pairRemoveItem(ctx, pairKeychain(), item, cause))
}

// pairMACRetirement is what the retirement sweep took away: the pairings whose
// MAC key no device node names any more, the homes each one was removed from,
// and what did not land.
type pairMACRetirement struct {
	// UIDs are the pairings that were retired, sorted: the uids this machine's
	// config named and no device node does, plus the uids the installation's
	// container held a version for and no device node does.
	UIDs []string
	// Items are this laptop's keychain items the sweep deleted; Cloud is how
	// many versions of the installation's own container it destroyed; Config is
	// the file whose mailbox block it edited, empty when there was nothing to
	// edit.
	Items  []string
	Cloud  int
	Config string
	// Wrote is every path deleted, in the order it was deleted, for the
	// document.
	Wrote []string
	// Warnings are leftovers the operator has to act on and that are not a
	// failure of the sweep: the shared config's entries, which this machine may
	// not write.
	Warnings []string
	// Failed is one line per step that did not land. A caller refuses on it: a
	// key the operator believes is gone and is not is the one outcome here that
	// looks like success.
	Failed []string
}

// pairRetireOrphanedMACKeys deletes the MAC key of every pairing this
// installation no longer holds, from all three homes the key was ever written
// to (J5c): this laptop's OS keychain, the installation's own container in
// Secret Manager, and the project config's mailbox block.
//
// **A uid with no device node is the whole test.** The node's existence is what
// admits a phone (D166, rules.PathDevices), so a uid the node tree does not
// carry is one no phone is admitted by: its MAC key is key material nothing
// verifies with, and the consumer would go on signing and verifying with it for
// ever. A uid the nodes DO carry is left alone, whichever home holds a copy.
//
// It is what retires the keys of the pairings that were revoked before this
// release, and it runs from two places: `fugaro pair revoke`, whose own uid is
// orphaned by the act — so a revoke is also what takes away a config entry and
// a container version an earlier revoke left — and `fugaro update`, which is
// the pass that retires what no command named.
//
// **A key is destroyed only after a read of its own node, made after the key was
// found.** A pairing writes the node first and the key's copies after it, so a
// key this sweep has found belongs to a node that was already there: a phone
// that pairs while the sweep runs is one the second read finds.
//
// **The device set is read first, and a read that fails refuses the sweep.** An
// empty device tree is a real answer — an installation with no phone is one
// whose every key is an orphan — but a read that did not happen is not, and
// sweeping against a set that is empty because the database refused would
// destroy the keys of every live pairing at once.
func pairRetireOrphanedMACKeys(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, configPath string) (pairMACRetirement, error) {
	ret := pairMACRetirement{}
	rows, err := pairListDevices(ctx, lc, db)
	if err != nil {
		return ret, err
	}
	live := make(map[string]bool, len(rows))
	for _, r := range rows {
		live[r.UID] = true
	}
	stillPaired := func(uid string) (bool, error) {
		if live[uid] {
			return true, nil
		}
		var raw json.RawMessage
		found, err := db.Get(ctx, rules.PathDevices+"/"+uid, &raw)
		return found, err
	}

	// This laptop's home: the config's own keys are the only index of the items
	// this machine holds, since an item's name is derived from a uid and the
	// keychain cannot be listed by it. The name deleted is the one the config
	// records and not the one this build derives — the recorded name is what the
	// consumer reads the key from (mailboxKeyring), so a config that names
	// another item is a config whose item is the one to delete.
	var configured map[string]string
	if lc.Mailbox != nil {
		configured = lc.Mailbox.KeychainItem
	}
	orphans := make([]string, 0, len(configured))
	for uid := range configured {
		if !live[uid] {
			orphans = append(orphans, uid)
		}
	}
	sort.Strings(orphans)

	var removed []string
	for _, uid := range orphans {
		if paired, err := stillPaired(uid); err != nil {
			ret.Failed = append(ret.Failed, fmt.Sprintf("the device node of %s could not be read, so its key is kept: %s", uid, oneLine(err.Error())))
			continue
		} else if paired {
			continue
		}
		item, err := keychain.ParseItem(configured[uid], lc.Name)
		if err != nil {
			ret.Failed = append(ret.Failed, fmt.Sprintf("mailbox.keychain_item.%s names %s, which is not a name a key is stored under: %v", uid, configured[uid], oneLine(err.Error())))
			continue
		}
		if err := pairKeychain().Delete(ctx, item); err != nil {
			ret.Failed = append(ret.Failed, fmt.Sprintf("this laptop's MAC key at %s could not be deleted: %s", item.Name(), oneLine(err.Error())))
			continue
		}
		ret.UIDs = append(ret.UIDs, uid)
		ret.Items = append(ret.Items, item.Name())
		ret.Wrote = append(ret.Wrote, item.Name())
		removed = append(removed, uid)
	}
	if len(removed) > 0 {
		// The entry goes with the item it names, and only when the file may be
		// written: the shared config is published to the runs bucket and no
		// command writes it, so its entries are left where they are and reported.
		// An entry that outlives its item is not a failure — the consumer reads
		// it as a pairing with no key and serves the others — but it is a line an
		// operator asked for the sweep is owed.
		if configPath == "" {
			ret.Warnings = append(ret.Warnings, fmt.Sprintf("the mailbox.keychain_item entr(y|ies) %s are in the shared config, which this machine does not write: delete them where it is published", strings.Join(removed, ", ")))
		} else if err := pairRemoveConfigItems(configPath, removed); err != nil {
			ret.Failed = append(ret.Failed, err.Error())
		} else {
			ret.Config = configPath
			ret.Wrote = append(ret.Wrote, configPath)
		}
	}

	// The installation's home: the container is the one place the whole set of
	// copies is written down, so it is read and every version held against the
	// live set. A version for a uid the config never named — another laptop's
	// pairing, an item nobody recorded — is destroyed here or nowhere.
	cloud, err := pairCloud(ctx, lc)
	if err != nil {
		return ret, err
	}
	destroyed, err := cloud.Sweep(ctx, func(uid string) bool {
		paired, err := stillPaired(uid)
		if err != nil {
			ret.Failed = append(ret.Failed, fmt.Sprintf("the device node of %s could not be read, so its key is kept: %s", uid, oneLine(err.Error())))
		}
		return paired || err != nil
	})
	if err != nil {
		ret.Failed = append(ret.Failed, fmt.Sprintf("the installation's own cloud copy of a retired pairing's key could not be destroyed: %s", oneLine(err.Error())))
	} else if len(destroyed) > 0 {
		ret.UIDs = append(ret.UIDs, destroyed...)
		ret.Cloud = len(destroyed)
		ret.Wrote = append(ret.Wrote, pairCloudCopyName(lc))
	}
	sort.Strings(ret.UIDs)
	ret.UIDs = slices.Compact(ret.UIDs)
	return ret, nil
}

// pairRemoveConfigItems takes the retired pairings' entries out of the config
// document at path, leaving every other byte of it as it was.
//
// It writes only when the edit changed the document, and it writes atomically
// (writeFileAtomic): the file is the owner's own, read and edited by hand
// between commands, and a half-written config is one every later command
// refuses.
func pairRemoveConfigItems(path string, uids []string) error {
	doc, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return fmt.Errorf("the mailbox.keychain_item entries for %s are in %s, which could not be read (%v): delete them by hand", strings.Join(uids, ", "), path, oneLine(err.Error()))
	}
	next, err := localcfg.RemoveMailboxKeychainItems(doc, uids)
	if err != nil {
		return fmt.Errorf("%s could not be edited (%v): delete the mailbox.keychain_item entries for %s by hand", path, oneLine(err.Error()), strings.Join(uids, ", "))
	}
	if !yamledit.Changed(doc, next) {
		return nil
	}
	if err := localcfg.WriteConfigFile(path, next); err != nil {
		return fmt.Errorf("%s could not be written (%v): delete the mailbox.keychain_item entries for %s by hand", path, oneLine(err.Error()), strings.Join(uids, ", "))
	}
	return nil
}

// pairWrote is the completed pairing's `wrote` list (§4.5's document): the two
// nodes the pairing holds, and the installation's cloud copy of the key where
// there is one. It is built from what the pairing actually wrote rather than
// from the design's list, because the copy is the one write an installation
// without a resident orchestrator does not get — and a document naming a copy
// that is not in the container would report custody the installation does not
// have.
func pairWrote(uid, deviceUID string, lc *localcfg.Config, copied bool) []string {
	wrote := []string{rules.PathDevices + "/" + deviceUID, pairPathDelivery(uid)}
	if copied {
		wrote = append(wrote, pairCloudCopyName(lc))
	}
	return wrote
}

// pairPathRequest is the phone's half of the pairing session (§4.4): one node
// per pairing uid, under the root-level pairing tree, where the phone writes
// its X25519 public key once. The template carries `.read: false` on it, so
// the CLI reads it with database admin and no token — the pairing token
// included — can read the key at all.
func pairPathRequest(uid string) string { return pairPath(uid) + "/request" }

// pairPath is the pairing session's own node, the one §7.1 step 9 deletes whole
// once the delivery is written. pairPathDelivery is the child the phone reads
// its payload from; the two are named here rather than spelled out at each call
// site so that the deletion cannot come to name a different node than the write.
func pairPath(uid string) string { return "pairing/" + uid }

func pairPathDelivery(uid string) string { return pairPath(uid) + "/delivery" }

// pairRequestNode is what the phone writes at that node (§4.4): the key in the
// one spelling §2 (e) pins and when it wrote it, as the epoch-millisecond
// instant the rules' TIMESTAMP macro validates. The template's `$other`
// refuses any third field, so these two are all there is to read.
type pairRequestNode struct {
	Key string      `json:"key"`
	At  json.Number `json:"at"`
}

// pairDeviceNode is what §7.1 step 7 writes at config/admin/devices/$uid. M13's
// rule is this struct's shape and nobody else's: the node holds the name, the
// administered email (D226), the role (D225) and the pairing time, and no
// token, no key and no fingerprint — the deployed document has no `$other` here
// and nothing in the rules would stop a secret being written, so a field added
// to this struct is a field a reviewer can see.
type pairDeviceNode struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
	At    string `json:"at"`
}

// pairStateCompleted is the pairing's state in §4.5's document.
const pairStateCompleted = "completed"

// errPairNoKey is the wait's own failure — the phone wrote no key before the
// deadline — told apart from a database error by errors.Is, because the two
// carry different wire codes.
var errPairNoKey = errors.New("pairing: the phone wrote no key")

// errPairInterrupted is the operator's own ending: cmd/fugaro/main.go cancels
// the root context on the first signal and the wait stops where it stood. It
// is not the phone's failure and not an outage, and a console told either
// would send its operator to fix something nobody did.
var errPairInterrupted = errors.New("pairing: interrupted")

// pairWaitForKey waits for the phone's request node (§7.1 step 4). The node is
// read with database admin, because the template denies every client token the
// read, and the loop re-reads rather than subscribing: the wait is bounded by
// --timeout and answered once. A node the phone has created but not filled is
// not a request yet — the rules require `key` and `at` together — and an
// absent node and an empty one are the same wait.
func pairWaitForKey(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, uid string, timeout time.Duration) (pairRequestNode, error) {
	path := pairPathRequest(uid)
	tick := time.NewTicker(pairPollInterval)
	defer tick.Stop()
	for {
		var raw json.RawMessage
		found, err := db.Get(ctx, path, &raw)
		switch {
		case err != nil && ctx.Err() != nil:
			// The deadline this wait was given can cancel a read already in
			// flight, and the client answers with the context's error; dbErr
			// reads that as an outage, which would tell a console the phone's
			// silence was the database's (exit 2, the one path the phone
			// never scanning takes).
			return pairRequestNode{}, pairWaitEnded(ctx, path, lc, timeout)
		case err != nil:
			return pairRequestNode{}, dbErr(lc, err, false)
		case found:
			// The node is read as raw JSON and decoded here rather than
			// straight into the struct, because the client cannot tell a
			// node it could not decode from a database it could not reach:
			// both come back as an error dbErr classes as an outage, and an
			// operator sent to check the network for a reply that was
			// malformed finds nothing wrong there.
			request, err := pairDecodeRequest(raw)
			switch {
			case err != nil:
				return pairRequestNode{}, err
			case request.Key != "":
				return request, nil
			}
		}
		select {
		case <-ctx.Done():
			return pairRequestNode{}, pairWaitEnded(ctx, path, lc, timeout)
		case <-tick.C:
		}
	}
}

// pairWaitEnded is the wait ending on its own terms rather than the phone's:
// ctx's deadline is the --timeout running out, and any other cancellation is
// the operator's interrupt. WithTimeout keeps the two apart, so the reason
// says which one it was.
func pairWaitEnded(ctx context.Context, path string, lc *localcfg.Config, timeout time.Duration) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w at %s within %s: nothing was written to %s, and the pairing token the phone was given dies with the wait; run fugaro pair again", errPairNoKey, path, timeout, lc.Name)
	}
	return fmt.Errorf("%w while waiting for the phone's key at %s; run fugaro pair again", errPairInterrupted, path)
}

// errPairNoCode is the read's own failure: no line arrived before the wait ran
// out, or the line was empty.
var errPairNoCode = errors.New("pairing: no typed code")

// pairReadCode reads the operator's code as exactly one value (§7.1 step 5):
// one value, read once, and never a second prompt or a retry — a code that did
// not match is a refused pairing, not a typo to try again.
//
// The two doors read it differently, and §4.1 is why. --json hands the caller
// the events and takes the code back as one stdin line: a console has asked the
// operator itself and has no terminal to lend this command, so what arrives is
// data a caller delivered. The interactive command reads the same value at the
// operator's own terminal through the one value-entry helper (readValue,
// D1540), where the phone's screen can be read beside it, and a run with no
// terminal there is refused at once naming what it needs instead of waiting for
// a line nobody can type.
//
// The read races the wait's deadline because --timeout bounds steps 4 and 5
// together, and a reader that has not answered by then is refused like an EOF:
// an operator who walked away. The goroutine is left behind when a terminal
// never answers — there is no way to cancel a blocked read of a terminal, and
// the command is about to exit with its refusal.
func pairReadCode(ctx context.Context, cmd *cobra.Command, asJSON bool) (string, error) {
	type line struct {
		text string
		err  error
	}
	where := "at the terminal"
	if asJSON {
		where = "on stdin"
	}
	read := make(chan line, 1)
	go func() {
		if asJSON {
			text, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			read <- line{text: text, err: err}
			return
		}
		b, err := readValue(cmd, valueSpec{what: "the code the phone shows"})
		read <- line{text: string(b), err: err}
	}()
	select {
	case <-ctx.Done():
		// The same two endings the wait has: the deadline is an operator who
		// walked away from the prompt, an interrupt is one who stopped it.
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%w while the code was being typed; run fugaro pair again", errPairInterrupted)
		}
		return "", fmt.Errorf("%w: the code the phone shows is read as one line %s, and no line arrived before the wait ran out", errPairNoCode, where)
	case got := <-read:
		if got.err != nil && !errors.Is(got.err, io.EOF) {
			if !asJSON {
				// The value entry's own refusal (no terminal to read a value
				// at) is the operator's to fix and it says how, so it is
				// carried as it is rather than folded into the missing-code
				// sentence.
				return "", got.err
			}
			return "", fmt.Errorf("reading the typed code: %v", got.err)
		}
		// Whitespace around the line is the terminal's, not the operator's,
		// and an empty line — with the input ending on it or not — is no code.
		code := strings.TrimSpace(got.text)
		if code == "" {
			return "", fmt.Errorf("%w: the code the phone shows is read as one line %s, and the line was empty", errPairNoCode, where)
		}
		return code, nil
	}
}

// errPairRequestMalformed is the phone's reply being something this build
// cannot read: the node holds `key` and `at` (the template's `$other` refuses
// any third field) and the rules validate `at` as an integer count of
// epoch-milliseconds, so a reply carrying anything else there was written by
// something that is not the phone this command is pairing. It is told apart
// from a database that could not be reached because the two are different
// sentences to the operator: one says rescan, the other says the network.
var errPairRequestMalformed = errors.New("pairing: the reply at the request node is not the shape this build reads")

// pairDecodeRequest reads the phone's reply. `at` must be an integer literal:
// a quoted string, an object, a fraction and an absent field are each a reply
// no phone of this build writes, and each is refused where it is read rather
// than carried into the document as an empty instant.
func pairDecodeRequest(raw json.RawMessage) (pairRequestNode, error) {
	var wire struct {
		Key string          `json:"key"`
		At  json.RawMessage `json:"at"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return pairRequestNode{}, fmt.Errorf("%w: %v", errPairRequestMalformed, err)
	}
	if wire.Key == "" {
		// A node the phone has created but not filled is not a request yet:
		// the rules require `key` and `at` together, so a node with no key and
		// an absent node are the same wait.
		return pairRequestNode{}, nil
	}
	malformed := fmt.Errorf("%w: the `at` it wrote is not the epoch-millisecond number the pairing rules admit, so nothing here can be dated or confirmed", errPairRequestMalformed)
	// A json.Number takes the *string* "123" as readily as the number 123 —
	// encoding/json accepts a quoted literal that spells a number — and the
	// rules admit the number alone, so the literal itself is checked before it
	// is read.
	if len(wire.At) == 0 || (wire.At[0] != '-' && (wire.At[0] < '0' || wire.At[0] > '9')) {
		return pairRequestNode{}, malformed
	}
	var at json.Number
	if err := json.Unmarshal(wire.At, &at); err != nil {
		return pairRequestNode{}, malformed
	}
	if _, err := at.Int64(); err != nil {
		return pairRequestNode{}, malformed
	}
	return pairRequestNode{Key: wire.Key, At: at}, nil
}

// pairRequestAt renders the epoch-millisecond instant the phone wrote as the
// document's RFC3339, and "" when the node carries no instant this build can
// read: the request's children are validated for the phone's own write, and a
// node that reached the database another way must not stop a pairing the
// operator has already confirmed.
func pairRequestAt(at json.Number) string {
	ms, err := at.Int64()
	if err != nil || ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// pairQR is what the QR carries (§4.4): the bootstrap configuration the phone
// needs in order to exchange a custom token at all — the project, the database
// URL and the Identity Toolkit API key — and the one-shot pairing token. It
// carries no key, no identity and no code: the MAC key is D171's and never
// leaves this laptop, the administered email, the name and the role belong to
// the delivery, and the typed code is derived by both ends and written
// nowhere (M3).
type pairQR struct {
	V           int    `json:"v"`
	Project     string `json:"project"`
	GCPProject  string `json:"gcp_project"`
	DatabaseURL string `json:"database_url"`
	APIKey      string `json:"api_key"`
	Token       string `json:"token"`
	UID         string `json:"uid"`
	ExpiresAt   string `json:"expires_at"`
}

// pairTimeoutRefusal is the --timeout refusal's reason, or "" when the wait is
// one the pairing token can cover.
func pairTimeoutRefusal(timeout time.Duration) string {
	switch {
	case timeout <= 0:
		return fmt.Sprintf("--timeout %s is not a wait: it must be positive and at most %s", timeout, pairMaxTimeout)
	case timeout > pairMaxTimeout:
		return fmt.Sprintf("--timeout %s is above %s: a longer wait would outlive the phone's token; use %s or less",
			timeout, pairMaxTimeout, pairMaxTimeout)
	}
	return ""
}

// pairInheritedRole is the role a paired device inherits (RS8, D1588): the
// pairing user's own role AT PROJECT SCOPE, read from the grants node.
//
// The scope is the whole of it. A device node records a role and no scope, so
// the role it carries has to be one that means the same thing in every
// repository of the project; a caller whose grants all carry a repository (or
// all-repos) scope holds nothing a device could hold, so that caller is refused
// rather than paired with a role nobody bounded. The device word is the same
// word the grants use, and a project-scope admin's device is an admin: --role
// may only lower it.
//
// The implicit project admins (the GCP project's owners and editors, and the
// budget admins, F17.3/F22) are not read here, and the pairing path passes
// none: pairing holds no CRM client — it reaches the database and the signer
// and nothing else — so an owner who holds no stored grant is refused rather
// than admitted. That is the direction this command already fails in (a caller
// the two IAM lists do not name cannot pair either), and it is the safe one: a
// device node has no scope, so admitting a caller the grants do not place would
// put authority on a phone that no grant record bounds. An owner who wants a
// device is one `fugaro update --operator` away from holding the grant, and that
// flag names the whole project-scope operator list — so the operators who must
// keep the role are named beside them, and naming one member alone takes the
// role from every other.
func pairInheritedRole(grants []accesslib.Grant, me string) mobileauth.Role {
	return accesslib.EffectiveAtProject(accesslib.Input{Grants: grants}, me)
}

// pairAdministeredEmail is the address the entry is written with (§7.1 step 2,
// D226 as amended by D2799): the operator's own verified one, canonicalised by
// the same rule P1 reads entries with, or the address --email names when it is
// somebody else's — in which case the answer says so, and the caller takes the
// invitation path instead of pairing a device.
//
// Both sides go through NormalizeEmail, and that is the whole reason this is a
// function rather than two lines at the call site: the value written has to be
// one this build's own reader can read back. userEmail's checks are its own and
// none of them promises that — the address is verified, it is no service
// account, it carries no separator — while NormalizeEmail refuses a non-ASCII
// byte, a missing or doubled "@", a domain literal, a single-label domain and a
// dotted-atom violation. An entry whose administered email cannot be
// canonicalised is exactly what P1 refuses the WHOLE resolution over, so a
// pairing that wrote one would refuse every later pairing in the installation,
// and the node it wrote would be the reason. The refusal is therefore here,
// before anything is written, and it names the address rather than the entry it
// would have made.
//
// The comparison is on canonical forms and folds case the way userEmail does:
// own comes back trimmed and lower-cased from it, and the typed value is
// trimmed and folded the same way before NormalizeEmail folds the domain,
// because the provider an address of this shape belongs to resolves the local
// part case-insensitively — the operator who capitalised a letter of their own
// address typed their own address, and refusing that would send them to change
// an account rather than a keystroke.
//
// The second answer, mine, is the path decision and not a refusal: D226 refused
// an address that was not the operator's own outright, and D2799 turns that
// refusal into an invitation. An address that is not the operator's own is
// therefore returned rather than rejected, and it is the caller — which holds
// the grants and the role --role named — that decides whether an invitation may
// be written for it.
func pairAdministeredEmail(own, typed string) (address string, mine bool, err error) {
	ownCanonical, err := mobileauth.NormalizeEmail(strings.ToLower(strings.TrimSpace(own)))
	if err != nil {
		return "", false, fmt.Errorf("your verified address %q is not one the allowlist can carry (%v): nothing was written", own, err)
	}
	if strings.TrimSpace(typed) == "" {
		return ownCanonical, true, nil
	}
	want, err := mobileauth.NormalizeEmail(strings.ToLower(strings.TrimSpace(typed)))
	if err != nil {
		return "", false, err
	}
	return want, want == ownCanonical, nil
}

// errPairResolvedAbove is D224's own refusal: the role the allowlist resolves
// for this pairing's entry is above the one the pairing operator holds, so
// writing it would put authority on a device that nobody bounded (RS8). It is
// a sentinel because the caller tells it from "the allowlist cannot be read":
// the two are different sentences to an operator — one names a role to ask
// about, the other names a node to fix — and they carry different wire codes.
var errPairResolvedAbove = errors.New("pairing: the resolved entry is above the pairing operator's own role")

// errPairRoleDisagrees refuses a --role that would leave one address with two
// entries that disagree about the role — the entry the address already has in
// one role, this device in another.
//
// It is a refusal and not a permission because of what the resolver does with
// such a state: P1 answers an address whose two entries disagree with
// ErrAmbiguous, deliberately, since picking a winner between two roles for one
// key is a rule nobody wrote. So a pairing that wrote the disagreeing entry
// would not merely record a second opinion — it would leave every LATER pairing
// of that address unresolvable, and the only writer that could undo it is
// `pair revoke`, which deletes a device. Refusing the write that would create
// the state costs the operator one sentence and one alternative (pair this
// device as the entry's role, or revoke the device carrying it first), which is
// what the message names.
//
// The limitation it exposes is the plan's own shape and not this command's: an
// entry is a DEVICE node (D222), so one person pairing two phones makes two
// entries, while D224's resolution is a question about an ADDRESS — and P1 can
// answer it only while those entries agree. One address therefore carries one
// role, and a second device of the same address carries it too.
var errPairRoleDisagrees = errors.New("pairing: this device's role would disagree with the entry the address already has")

// pairResolveEntryRole is D224 at the write: the role the entry `fugaro pair` is
// about to write carries, resolved ONCE, here, from the allowlist's own device
// nodes — so no reader resolves a role, and `pair ls` prints what the node
// holds rather than what the allowlist would say about it today.
//
// own is the pairing operator's own project-scope role and want is --role
// (RoleNone when the operator gave none). The three answers, and why each is
// the one written:
//
//   - An entry already names the address. P1's resolver answers, so an exact
//     entry overrides its domain's (the spec's own rule) and the domain rule
//     lands on the node at the write (D223) instead of at a read. --role may
//     agree with that answer or say nothing; it may not raise it (a role above
//     own is refused rather than clamped — own is what bounds a device, RS8,
//     and a silent clamp would record a role the allowlist does not carry) and
//     it may not lower it (errPairRoleDisagrees: a second entry carrying
//     another role for the same address is a state no reader can resolve).
//   - No entry names the address. The person is not on the allowlist yet and
//     this pairing is what puts them there, so the role is --role when the
//     operator gave one (already checked against own) and the caller's own
//     project-scope role otherwise — Phase 6's rule, and the only admission a
//     project whose allowlist is still empty has (D230: the first entry is the
//     first pairing's, and the creator who runs it holds an admin).
//   - The allowlist cannot be read, or an address's entries disagree. Refused,
//     by the node that carries the value and never by the value itself. P1
//     refuses a whole resolution over one entry it cannot read, and this command
//     must not paper over that: an entry nobody can identify might be the
//     narrower one for this address, so falling through to the caller's own role
//     would write a wider role where the node's writer meant something narrower.
//     An address whose entries disagree (P1's ErrAmbiguous) is refused too, and
//     the caller tells it from the two refusals above by its sentinel, because
//     it is a state to repair (`pair ls` prints the entries, `pair revoke`
//     deletes one) and not a role to ask about.
func pairResolveEntryRole(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, address string, own, want mobileauth.Role) (mobileauth.Role, error) {
	exact, domains, unreadable, err := pairAllowlistEntries(ctx, lc, db)
	if err != nil {
		return mobileauth.RoleNone, err
	}
	if len(unreadable) > 0 {
		return mobileauth.RoleNone, fmt.Errorf("%s carries %d device node(s) whose %s is unreadable (%s): an admin fixes them or runs 'fugaro pair revoke'; 'fugaro pair ls' prints the uids",
			rules.PathDevices, len(unreadable), mobileauth.NodeFieldEmail, strings.Join(unreadable, ", "))
	}
	if !pairAllowlistNames(exact, domains, address) {
		if want != mobileauth.RoleNone {
			return want, nil
		}
		return own, nil
	}
	role, err := mobileauth.Resolve(exact, domains, address)
	if err != nil {
		return mobileauth.RoleNone, fmt.Errorf("the allowlist cannot resolve a role for %s: %w; repair the entries (`fugaro pair ls` prints them, `fugaro pair revoke` deletes one)", address, err)
	}
	if !own.AtLeast(role) {
		return mobileauth.RoleNone, fmt.Errorf("%w: %s's entry resolves to %s, above your own role (%s); ask an admin who holds %s to pair it",
			errPairResolvedAbove, address, role, own, role)
	}
	switch {
	case want == mobileauth.RoleNone || want == role:
		return role, nil
	case role.AtLeast(want):
		return mobileauth.RoleNone, fmt.Errorf("%w: %s is already an entry with role %s, and this device would carry %s; pair it as %s, or first run `fugaro pair revoke` on the other (see `fugaro pair ls`)",
			errPairRoleDisagrees, address, role, want, role)
	default:
		return mobileauth.RoleNone, fmt.Errorf("%w: --role %s is above the %s %s's entry already resolves to; --role cannot raise it",
			errPairResolvedAbove, want, role, address)
	}
}

// pairAllowlistEntries reads the allowlist's device nodes as the entries the
// resolver reads, in the two lists it takes (D222: the entry is the node — the
// administered email is the address and the role is what the node was written
// with). It answers with the nodes whose email it could not read at all, by uid,
// so the refusal can name a node an admin can find rather than a value nobody
// may echo.
//
// A node with no `email` child names nobody and is skipped rather than refused:
// that is what keeps a node written before the fields existed harmless (P2),
// where a child that is present and unreadable is exactly what P1 refuses the
// whole resolution over. The kind is the address's own shape — an "@" makes an
// exact entry, its absence a domain entry — and the value is held to that kind's
// own normaliser here, so an entry in the wrong kind is refused rather than
// reinterpreted. Neither At nor By is filled: the node holds
// a pairing instant and no author, the resolver reads neither field, and
// inventing them here would be this command writing a record it does not have.
func pairAllowlistEntries(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) (exact, domains []mobileauth.Entry, unreadable []string, err error) {
	var tree map[string]json.RawMessage
	if _, err := db.Get(ctx, rules.PathDevices, &tree); err != nil {
		return nil, nil, nil, dbErr(lc, err, false)
	}
	// Sorted, so an entry's position in either list is a property of the
	// database rather than of map iteration: a duplicate-entry refusal and a
	// domain/address precedence both read the lists in this order.
	uids := make([]string, 0, len(tree))
	for uid := range tree {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	for _, uid := range uids {
		var node map[string]json.RawMessage
		if json.Unmarshal(tree[uid], &node) != nil {
			continue
		}
		raw, ok := node[mobileauth.NodeFieldEmail]
		if !ok {
			continue
		}
		var email string
		if json.Unmarshal(raw, &email) != nil {
			unreadable = append(unreadable, uid)
			continue
		}
		var role string
		_ = json.Unmarshal(node[mobileauth.NodeFieldRole], &role)
		entry := mobileauth.Entry{Address: email, Role: mobileauth.Role(role)}
		// The kind is the value's own shape, and the value is then held to that
		// kind's own normaliser — the same one Resolve judges the list with. A
		// value neither reads is the entry P1 refuses a whole resolution over,
		// and it is refused here, where the node that carries it can be named.
		// A value that reads but is not the canonical form is NOT this case: it
		// is an entry that names somebody and cannot be used, which is Resolve's
		// to refuse (so a spelling nobody wrote can never fall through to a
		// wider domain's role).
		if strings.Contains(email, "@") {
			if _, err := mobileauth.NormalizeEmail(email); err != nil {
				unreadable = append(unreadable, uid)
				continue
			}
			exact = append(exact, entry)
			continue
		}
		if _, err := mobileauth.NormalizeDomain(email); err != nil {
			unreadable = append(unreadable, uid)
			continue
		}
		domains = append(domains, entry)
	}
	return exact, domains, unreadable, nil
}

// pairAllowlistNames reports whether the allowlist NAMES the address at all —
// whether any entry of either kind is the address's own. It answers a presence
// question and never a role: the role comes from P1's Resolve alone, and this
// exists because "the address is not on the allowlist yet" (write the caller's
// own role) and "the address is on it and its entry cannot be used" (refuse) are
// the same error out of Resolve, and only the entries can tell them apart.
//
// The comparison is on canonical forms, so an entry written in another spelling
// of the same address still counts as naming it: that entry is then Resolve's to
// refuse, which is what stops a hand-edited exact entry from falling through to
// a wider domain's role. An address this build cannot canonicalise is the one
// value that cannot be compared at all, and it is answered "named" rather than
// "absent": "absent" is the branch that writes the caller's own role, and the
// function that refuses an address it cannot canonicalise is Resolve, which
// canonicalises first and answers ErrNotAllowed. So the fail-closed answer here
// is to send it there. (The caller's own address cannot be one of these:
// pairAdministeredEmail wrote it with NormalizeEmail.)
func pairAllowlistNames(exact, domains []mobileauth.Entry, address string) bool {
	want, err := mobileauth.NormalizeEmail(address)
	if err != nil {
		return true
	}
	for _, e := range exact {
		if normal, err := mobileauth.NormalizeEmail(e.Address); err == nil && normal == want {
			return true
		}
	}
	domain, ok := mobileauth.DomainOf(want)
	if !ok {
		return false
	}
	for _, e := range domains {
		if normal, err := mobileauth.NormalizeDomain(e.Address); err == nil && normal == domain {
			return true
		}
	}
	return false
}

// pairDatabaseAdminProbe refuses a credential the database will not let at the
// device node, before the token is minted and before anything is shown (§4.6,
// §6): the node is written, the delivery node is written and the pairing node
// is deleted with roles/firebasedatabase.admin.
func pairDatabaseAdminProbe(ctx context.Context, db *rtdb.Client, lc *localcfg.Config) error {
	var raw json.RawMessage
	if _, err := db.Get(ctx, rules.PathDevices, &raw); err != nil {
		if errors.Is(err, rtdb.ErrPermission) {
			// %w keeps the sentinel in the chain: the call site tells this
			// refusal from an unreachable database by errors.Is, and the code it
			// emits is the one a console switches on.
			return &ExitError{Code: ExitUserError, Err: fmt.Errorf("%s refused the read: pairing needs roles/firebasedatabase.admin on project %s's Firebase project: %w", rules.PathDevices, lc.Name, err)}
		}
		return dbErr(lc, err, false)
	}
	return nil
}

// pairQRQuiet is the quiet zone around the drawing, in modules. The code's own
// spec asks for four; two are what a terminal needs, because the screen's
// background is already around the code and every extra module is a column a
// narrow terminal would wrap — and a wrapped QR code is not a QR code.
const pairQRQuiet = 2

// pairQRMaxColumns is the width a drawing is held to when stdout is not a
// terminal whose width can be asked, because 80 is what a terminal is by
// default. A drawing wider than the terminal wraps, and a wrapped QR code is
// not a QR code (pairQRQuiet). The payload is a bootstrap configuration and a
// JWT, so it is over a kilobyte and its code is over a hundred columns wide:
// held to the real terminal's width (pairTerminalColumns), a terminal widened
// for it gets the drawing, and a narrower one gets the payload line and the
// width the code needs, so the operator can widen it or carry the payload.
const pairQRMaxColumns = 80

// pairTerminalColumns is the width the QR drawing is held to: stdout's own
// when it is a terminal, pairQRMaxColumns otherwise. A variable so a test can
// stand in for a wide terminal.
var pairTerminalColumns = func(w io.Writer) int {
	if f, ok := outputFile(w); ok && term.IsTerminal(int(f.Fd())) {
		if cols, _, err := term.GetSize(int(f.Fd())); err == nil && cols > 0 {
			return cols
		}
	}
	return pairQRMaxColumns
}

// renderPairQR draws the payload as the QR the phone scans (§4.1, §4.4): the
// code the operator's screen shows, from rsc.io/qr's encoder, so what is on
// the screen is the code and not a description of it.
//
// The encoder is rsc.io/qr, the one module this work adds to go.mod. The build
// before this one printed the payload and said the drawing was missing,
// because "go.mod may not gain one before the owner approves it"; the approval
// is T4's brief, which names rsc.io/qr. The plan's own "it adds no dependency"
// (§17, bullet 6) is T3's crypto work, which adds none.
//
// It is drawn as half blocks — one text row carries two module rows, with
// U+2580, U+2584 and U+2588 for the two, the top and the bottom one — because
// a terminal cell is about twice as tall as it is wide, so one module per cell
// would draw a code stretched to half its width. A block is a dark module and a
// space is a light one, which is the ordinary dark-on-light QR: on the dark
// background a terminal usually has, that is a light-on-dark code, and every
// phone camera of the last decade reads either.
//
// The level is L, the least redundant: the payload carries a JWT and a
// configuration, so it is over a kilobyte, and a lower level is a smaller
// version — fewer modules, a narrower drawing and a code easier to scan off a
// screen. Nothing here is a screenshot a test compares: what a test holds this
// to is the encoder's own module grid, which is what a phone reads.
func renderPairQR(w io.Writer, payload string) error {
	code, err := qr.Encode(payload, qr.L)
	if err != nil {
		return userErr("encoding the QR code: %v", err)
	}
	if columns, width := code.Size+2*pairQRQuiet, pairTerminalColumns(w); columns > width {
		return writePairQRPayload(w, payload, columns, width)
	}
	size := code.Size + 2*pairQRQuiet
	var b strings.Builder
	for y := -pairQRQuiet; y < size-pairQRQuiet; y += 2 {
		b.Reset()
		for x := -pairQRQuiet; x < size-pairQRQuiet; x++ {
			top, bottom := code.Black(x, y), code.Black(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		if _, err := fmt.Fprintln(w, b.String()); err != nil {
			return userErr("writing the QR code: %v", err)
		}
	}
	return nil
}

// writePairQRPayload is what a payload whose code is too wide to draw falls
// back to: the payload line itself, and the width the code needs, so the
// operator can widen the terminal rather than read a wrapped code. The line is
// what --json's qr event carries too, so a console can draw the code where
// there is room for it.
func writePairQRPayload(w io.Writer, payload string, columns, width int) error {
	_, err := fmt.Fprintf(w, "the pairing payload's QR code is %d columns wide, past the terminal's %d, "+
		"and a wrapped QR code is not a QR code: widen the terminal to %d columns to scan the code, "+
		"or carry this payload line, which --json's qr event carries too\n", columns, width, columns)
	if err != nil {
		return userErr("writing the QR payload: %v", err)
	}
	if _, err := fmt.Fprintln(w, payload); err != nil {
		return userErr("writing the QR payload: %v", err)
	}
	return nil
}

// pairRefuse is the command's one way out. Under --json it writes the refused
// event first, so the stream says what happened before the exit code does, and
// either way it exits with §4.6's class for that refusal.
func pairRefuse(ev *pairEventWriter, o *pairOptions, code string, err error) error {
	return pairRefuseIn(ev, o.asJSON, code, err)
}

func pairRefuseIn(ev *pairEventWriter, asJSON bool, code string, err error) error {
	reason := oneLine(err.Error())
	if asJSON {
		if err := ev.emit(pairEvent{Event: pairEventRefused, Code: code, Reason: reason}); err != nil {
			return err
		}
	}
	return &ExitError{Code: ExitCode(err), Err: errors.New(reason)}
}

// pairOpen is what the three subcommands share before they act: the project is
// selected, the budget backend is reached, the database is this project's and
// the credential holds database admin on it — the role every one of them reads
// or writes the device node with, and the one §4.6 refuses separately from the
// minter's. The device node is the whole of what the rules admit a device by
// (D166), so a command that could not read it must say so rather than report
// that no device is paired.
func pairOpen(cmd *cobra.Command, o cloudOptions, ev *pairEventWriter, asJSON bool, local string) (localcfg.Selection, *localcfg.Config, *rtdb.Client, error) {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return localcfg.Selection{}, nil, nil, pairRefuseIn(ev, asJSON, pairRefusedEnv, err)
	}
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return localcfg.Selection{}, nil, nil, pairRefuseIn(ev, asJSON, pairRefusalCode(err, pairRefusedProject), err)
	}
	ev.project = lc.Name
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return sel, nil, nil, pairRefuseIn(ev, asJSON, pairRefusalCode(err, pairRefusedBudget), err)
	}
	// The probe first, as in the pairing itself: it is the credential's own
	// refusal and keeps its message and code.
	if err := pairDatabaseAdminProbe(ctx, db, lc); err != nil {
		return sel, nil, nil, pairRefuseIn(ev, asJSON, pairRefusalCode(err, local), err)
	}
	// The same one ownership question the pairing itself asks: `ls` reads the
	// device nodes and `revoke` deletes one, and neither is this installation's
	// to do anywhere but in its own database.
	if err := requireOwnBudgetDB(ctx, lc, db, "nothing was done there"); err != nil {
		return sel, nil, nil, pairRefuseIn(ev, asJSON, pairRefusalCode(err, pairRefusedMismatch), err)
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return sel, nil, nil, pairRefuseIn(ev, asJSON, pairRefusalCode(err, pairRefusedMismatch), err)
	}
	// The selection travels with the config because the retirement sweep
	// rewrites the config document itself (J5c), and it has to be the file that
	// was read: `Path` is empty for the shared config, which nothing may write.
	return sel, lc, db, nil
}

type pairLsOptions struct {
	cloudOptions
	asJSON bool
}

func newPairLsCmd() *cobra.Command {
	o := &pairLsOptions{}
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the devices paired with this installation",
		Long: "List the devices paired with this installation: one row per device node\n" +
			"under config/admin/devices, with the uid (a key, and therefore printable),\n" +
			"the name, the administered email, the role and the pairing time. The\n" +
			"computers signed in with `fugaro login` follow, in the same columns.\n" +
			"\n" +
			"It reads with roles/firebasedatabase.admin, and it prints no token, no key\n" +
			"and no keychain item's value: the node holds none of them, and the item's\n" +
			"name is not in the node either, so there is nothing else to print.\n" +
			"\n" +
			"It does not report whether a device's Auth user still exists. The Auth user\n" +
			"is not in the database, so database admin does not reach it, and the node's\n" +
			"existence is the whole of what the rules read (D166): an orphaned Auth user\n" +
			"whose node is gone is the history sweep's business and is invisible to the\n" +
			"rules by construction.\n" +
			"\n" +
			"Its own state is the local config, as it is for the rest of the command.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runPairLs(cmd, o) },
	}
	f := cmd.Flags()
	f.BoolVar(&o.asJSON, "json", false, "print the pairings as one JSON event on stdout")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

func runPairLs(cmd *cobra.Command, o *pairLsOptions) error {
	ev := &pairEventWriter{w: cmd.OutOrStdout(), now: pairNow}
	_, lc, db, err := pairOpen(cmd, o.cloudOptions, ev, o.asJSON, pairRefusedDatabaseAdmin)
	if err != nil {
		return err
	}
	rows, err := pairListDevices(cmd.Context(), lc, db)
	if err != nil {
		return pairRefuseIn(ev, o.asJSON, pairRefusalCode(err, pairRefusedUnreachable), err)
	}
	computers, err := pairListComputers(cmd.Context(), lc, db)
	if err != nil {
		return pairRefuseIn(ev, o.asJSON, pairRefusalCode(err, pairRefusedUnreachable), err)
	}
	if o.asJSON {
		return ev.emit(pairEvent{Event: pairEventListed, List: &pairListDocument{
			Project: lc.Name, At: pairNow().UTC().Format(time.RFC3339),
			Devices: rows, Computers: computers, Warnings: []string{},
		}})
	}
	out := cmd.OutOrStdout()
	rows = append(rows, computers...)
	if len(rows) == 0 {
		_, err := fmt.Fprintf(out, "no device is paired with %s\n", lc.Name)
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "DEVICE\tNAME\tEMAIL\tROLE\tPAIRED"); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
			pairCell(r.UID), pairCell(r.Name), pairCell(r.Email), pairCell(r.Role), pairCell(r.At)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// pairCell is a node's field as a table cell. Nothing here assumes the node
// holds what `fugaro pair` writes: its children are unconstrained (the
// deployed document declares no `.validate` and no `$other` under
// config/admin/devices), so a hand-written entry may hold anything, and a
// control character or a tab in one would otherwise escape the cell or open
// the next column. Both printers of a node go through it — `ls` as a cell and
// `revoke` naming the device it revoked — so one hostile name has one spelling
// and not two.
func pairCell(s string) string {
	return strings.ReplaceAll(pluginwire.Printable(strings.TrimSpace(s)), "\t", `\u0009`)
}

// pairCells is pairCell over a list, for a sentence that names several of one
// kind: every name sanitised the same way, since a keychain item's name is a
// config value and a config value is a person's own text.
func pairCells(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, pairCell(n))
	}
	return strings.Join(out, ", ")
}

// pairListDevices reads the device allowlist: one row per child, sorted by uid
// so two listings of one database are one listing. A child whose fields cannot
// be read is its uid alone — §4.2's rule for a node with no readable children,
// which an older or a hand-written entry may be.
func pairListDevices(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) ([]pairDeviceRow, error) {
	var tree map[string]json.RawMessage
	if _, err := db.Get(ctx, rules.PathDevices, &tree); err != nil {
		return nil, dbErr(lc, err, false)
	}
	rows := make([]pairDeviceRow, 0, len(tree))
	for uid, raw := range tree {
		rows = append(rows, pairDeviceRowFrom(uid, raw))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].UID < rows[j].UID })
	return rows, nil
}

// pairListComputers is pairListDevices for the computers signed in with `fugaro login`.
func pairListComputers(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) ([]pairDeviceRow, error) {
	var tree map[string]json.RawMessage
	if _, err := db.Get(ctx, computersession.ComputersRoot, &tree); err != nil {
		return nil, dbErr(lc, err, false)
	}
	rows := make([]pairDeviceRow, 0, len(tree))
	for uid, raw := range tree {
		// One field of another type fails the decode, and the row keeps the rest.
		var c computersession.Computer
		_ = json.Unmarshal(raw, &c)
		rows = append(rows, pairDeviceRow{UID: uid, Name: c.Label, Email: c.Email, Role: c.Role, At: c.At})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].UID < rows[j].UID })
	return rows, nil
}

// pairDeviceRowFrom reads one device node's fields one at a time, and leaves a
// field empty rather than refusing the row: a node whose `at` is a number and
// whose name is fine is still a device an operator must see, and a listing that
// dropped it would hide a phone that is on the allowlist.
func pairDeviceRowFrom(uid string, raw json.RawMessage) pairDeviceRow {
	row := pairDeviceRow{UID: uid}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return row
	}
	get := func(k string, v *string) { _ = json.Unmarshal(m[k], v) }
	get("name", &row.Name)
	// The two the resolver and the console both read are named by
	// internal/mobileauth's own constants, which is the one spelling the writer
	// and every reader share (P2's PathDevices comment); pairDeviceNode's tags
	// are held to the same two by TestPairDeviceNodeNamesMatchMobileauth,
	// because a Go struct tag is a literal and cannot hold a constant.
	get(mobileauth.NodeFieldEmail, &row.Email)
	get(mobileauth.NodeFieldRole, &row.Role)
	get("at", &row.At)
	return row
}

// pairPushRoot is the push node's parent (§3.4 of docs/mobile/design/
// push-notifications.md): one child per paired account, holding the one
// registration this installation made for it — the token, the platform, the
// preferences and the sender's ledger. It is a SIBLING of the device node and
// never a child of it, which is the design's whole reason for the shape: the
// device node's existence IS the allowlist (rules.PathDevices, D166), and the
// registration principal writes with database admin, so a node under
// devices/** would let a registration that landed after a revoke re-admit the
// device it was meant to have lost (§3.5 (b)).
//
// The path is spelled here rather than beside rules.PathDevices because no rule
// names it: the deployed document denies config/admin to every client token,
// and this node is written and deleted by database admin alone. There it would
// read as a node the rules read, which is exactly what it is not.
const pairPushRoot = "config/admin/push"

// pairPushPath is one account's push node, the sibling `fugaro pair revoke`
// deletes in the same act as config/admin/devices/$uid. The uid is the
// DEVICE's, which is what makes the two nodes one account's: a pairing mints
// it, the device node is keyed by it, and the registration principal writes
// its token beside the same key.
func pairPushPath(deviceUID string) string { return pairPushRoot + "/" + deviceUID }

// pairPushLeftover is the clause a refusal carries when the push node's own
// deletion failed as well as the thing that refusal is about. It is empty when
// that deletion landed, which is the ordinary case. It exists because the
// leftovers are deleted by different means — the keychain item by hand, the push
// node by hand or by the sender's reaping, and the cloud copy by hand in the
// project's Secret Manager — and a refusal that named one of them and not the
// others would leave a node or a key nobody was told about.
func pairPushLeftover(err error, deviceUID string) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("; the push node %s could not be deleted either (%v): delete it by hand", pairPushPath(deviceUID), oneLine(err.Error()))
}

// pairCloudLeftover is pairPushLeftover's sibling for the third copy, carried by
// the refusals that are about something else: a refusal that named one leftover
// and not the other would leave a key nobody was told about, and this is the one
// that keeps a revoked pairing's messages verifying in the cloud. It names the
// container, because that is what the operator has to open, and it says destroy
// rather than disable — the design's step 2b, and the one mistake here that
// looks like success.
func pairCloudLeftover(err error, lc *localcfg.Config) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("; the cloud copy of the key (%s) could not be destroyed either (%v): destroy it by hand (destroy, not disable)", pairCloudCopyName(lc), oneLine(err.Error()))
}

// pairRefusalCode is the wire code for a refusal at a call site that can fail
// both ways: the site's own code when the operator can fix it there, and the
// unreachable one when the failure is remote — so a console is never told the
// project is unselectable when the answer was the network.
func pairRefusalCode(err error, local string) string {
	if ExitCode(err) == ExitRemoteError {
		return pairRefusedUnreachable
	}
	return local
}

func pairRoleNames() string {
	names := make([]string, 0, len(mobileauth.Roles()))
	for _, r := range mobileauth.Roles() {
		names = append(names, string(r))
	}
	return strings.Join(names, ", ")
}

func pairName(name string) string {
	if name == "" {
		return "(unnamed)"
	}
	return name
}
