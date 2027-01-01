package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobileauth"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ComputerDeployment is what `fugaro update` publishes for `fugaro login`. While a
// field is missing the computer routes answer 503; the phones' do not read it.
type ComputerDeployment struct {
	GCPProject string
	Region     string
	// Services are the private services a front-door token is minted for.
	Services []string
	// Config is the published project config, as YAML.
	Config string
}

func (d ComputerDeployment) complete() bool {
	return d.GCPProject != "" && d.Region != "" && d.Config != "" && len(d.Services) > 0 && !slices.Contains(d.Services, "")
}

// ComputersConfig is what the computer routes are built from. Every field but Log
// and Now is required, ImplicitAdmins may be empty.
type ComputersConfig struct {
	Project MobileProjectConfig
	// ChallengeKey is the restore route's: a value it stamps cannot pass for the
	// other route's, because an assertion here is bound to Binding of it.
	ChallengeKey []byte
	// Deployment is asked on every call, so a new config needs no restart.
	Deployment     func(context.Context) (ComputerDeployment, error)
	DB             creds.DB
	Verifier       mobilesession.Verifier
	GoogleKeys     KeySource
	Policy         PolicyReader
	Records        AccessRecords
	ImplicitAdmins []string
	Minter         mobilesession.Minter
	Tokens         PersonTokens
	Audit          *Auditor
	Log            *slog.Logger
	Now            func() time.Time
}

// Computers serves `fugaro login`'s routes. It never reads the phones' switch, and
// keeps its nodes, families and first-use identities apart from theirs.
type Computers struct {
	ComputersConfig
	audience string
	claims   mobilesession.ClaimStore
	invites  mobilesession.InviteStore
	members  mobilesession.MemberStore
	closures MobileRestoreClosures
	nodes    ComputerStore
	refresh  RTDBRefreshStore
}

// NewComputers builds the routes, refusing a configuration they could not serve.
func NewComputers(cfg ComputersConfig) (*Computers, error) {
	_, audience, ok := mobileOwnEndpoint(cfg.Project.Endpoint)
	switch {
	case !ok:
		return nil, errors.New("credsvc: the computer routes have no usable endpoint, so no assertion's audience could be derived")
	case cfg.Project.ProjectID == "" || cfg.Project.APIKey == "":
		return nil, errors.New("credsvc: the computer routes have no project id or no API key")
	case len(cfg.ChallengeKey) < mobileChallengeKeyBytes:
		return nil, fmt.Errorf("credsvc: the computer routes' challenge key is shorter than %d bytes", mobileChallengeKeyBytes)
	case cfg.Deployment == nil || cfg.DB == nil || cfg.Verifier == nil || cfg.GoogleKeys == nil || cfg.Policy == nil ||
		cfg.Records == nil || cfg.Minter == nil || cfg.Tokens == nil || cfg.Audit == nil:
		return nil, errors.New("credsvc: the computer routes are missing a dependency")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Computers{
		ComputersConfig: cfg,
		audience:        audience,
		claims:          RTDBClaimStore{DB: cfg.DB, Now: cfg.Now},
		invites:         rtdbInviteStore{db: cfg.DB, computer: true},
		members:         rtdbMemberStore{db: cfg.DB, now: cfg.Now, path: computersession.MemberPath},
		closures:        rtdbRestoreClosures{db: cfg.DB, path: computersession.ClosedPath},
		nodes:           ComputerStore{DB: cfg.DB},
		refresh:         RTDBRefreshStore{DB: cfg.DB, Now: cfg.Now, Root: computersession.RefreshRoot},
	}, nil
}

// ServeHTTP answers the four routes. The mount has checked the call's shape.
func (c *Computers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	dep, err := c.Deployment(r.Context())
	if err != nil {
		c.Log.Error("credsvc: the computer sign-in's deployment could not be read", "error", err)
		computerError(w, StatusUnavailable, "", computerFault)
		return
	}
	if !dep.complete() {
		computerError(w, StatusUnavailable, "", "this project does not take computer sign-ins yet: ask an admin to run fugaro update")
		return
	}
	switch r.URL.Path {
	case computersession.RouteChallenge:
		c.challenge(w)
	case computersession.RouteLogin:
		c.login(w, r, dep)
	case computersession.RouteRefresh:
		c.serveRefresh(w, r, dep)
	case computersession.RouteLogout:
		c.logout(w, r)
	}
}

func (c *Computers) challenge(w http.ResponseWriter) {
	nonce := make([]byte, mobileChallengeNonceBytes)
	if _, err := io.ReadFull(mobileRandom, nonce); err != nil {
		computerError(w, StatusUnavailable, "", computerFault)
		return
	}
	c.answer(w, computersession.ChallengeResponse{
		Challenge: mobileChallengeValue(c.ChallengeKey, nonce, c.Now()),
		ExpiresIn: int(mobilesession.ChallengeLifetime / time.Second),
	})
}

// computerAct is what one call's audit line says.
type computerAct struct {
	purpose, caller, device string
	role                    access.Role
}

// computerPerson is a caller the assertion verified, as the roster holds them.
type computerPerson struct {
	claims mobilesession.Claims
	// email is the assertion's own address and member the roster's spelling of it.
	email, member string
}

// login signs one computer in. The order of the checks is the security property:
// nothing is written before every one has passed, and a failure after the first
// write undoes them all.
func (c *Computers) login(w http.ResponseWriter, r *http.Request, dep ComputerDeployment) {
	ctx := r.Context()
	var req computersession.LoginRequest
	if !readComputerBody(w, r, &req) {
		return
	}
	if req.Assertion == "" || req.Challenge == "" || mobileDevicePublicKey(req.DevicePublicKey) != nil || !validComputerLabel(req.Label) {
		computerError(w, StatusRequestRefused, "", "this sign-in is missing a field, or carries one this project cannot read")
		return
	}
	issued, ours := mobileChallengeIssuedAt(c.ChallengeKey, req.Challenge)
	if !ours || c.Now().Sub(issued) > mobilesession.ChallengeLifetime {
		computerError(w, http.StatusForbidden, computersession.CodeSignInAgain, computerStale)
		return
	}
	claims, err := c.Verifier.Verify(ctx, req.Assertion, mobilesession.Binding{
		Audience: c.audience, Challenge: computersession.Binding(req.Challenge, req.DevicePublicKey),
	})
	if err != nil {
		// The cause names no part of the assertion (assertion.Refusal).
		c.Log.Warn("credsvc: a computer sign-in's assertion was not verified", "error", err)
		computerError(w, http.StatusForbidden, computersession.CodeSignInAgain, computerStale)
		return
	}

	// The caller is verified from here on, so every refusal leaves one audit line.
	act := computerAct{purpose: PurposeComputerLogin}
	email, err := mobileauth.NormalizeEmail(claims.Email)
	if err != nil {
		c.refuse(ctx, w, act, computersession.CodeNotAMember)
		return
	}
	act.caller = email
	first, err := c.claims.Claim(ctx, mobilesession.NamespaceChallenge, req.Challenge, mobilesession.ChallengeLifetime)
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	if !first {
		c.refuse(ctx, w, act, computersession.CodeSignInAgain)
		return
	}
	if claims.Provider != computersession.Provider || !validSlipOwner(claims.Subject) {
		c.refuse(ctx, w, act, computersession.CodeGoogleOnly)
		return
	}
	if !claims.EmailVerified {
		c.refuse(ctx, w, act, computersession.CodeNotAMember)
		return
	}
	member, role, code, err := c.roster(ctx, email)
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	if code != "" {
		c.refuse(ctx, w, act, code)
		return
	}
	act.role = role
	person := computerPerson{claims: claims, email: email, member: member}

	// Read before anything is written, so a disconnect during this sign-in shows.
	closedTag, closed, err := c.closures.Closed(ctx, member)
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	policy, err := c.policy(ctx)
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	if c.Now().Sub(time.Unix(claims.AuthTime, 0)) > policy.MobileMaxAuthAge() {
		c.refuse(ctx, w, act, computersession.CodeSignInAgain)
		return
	}
	invite, recorded, code, err := c.prove(ctx, r, req.Nonce, person, policy.MobileStrictNewDevice(), closed)
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	if code != "" {
		c.refuse(ctx, w, act, code)
		return
	}

	uid, err := mobileDeviceUID()
	if err != nil {
		c.fault(ctx, w, act, err)
		return
	}
	act.device = uid
	signedIn, code, err := c.admit(ctx, dep, req, person, &act, admission{
		invite: invite, recorded: recorded, closed: closed, closedTag: closedTag,
	})
	if err != nil {
		c.undo(ctx, uid, member, invite)
		c.fault(ctx, w, act, err)
		return
	}
	if code != "" {
		c.undo(ctx, uid, member, invite)
		c.refuse(ctx, w, act, code)
		return
	}
	if err := c.audit(ctx, act, StatusOK); err != nil {
		c.Log.Error("credsvc: a computer sign-in's audit line was not written", "error", err)
		c.undo(ctx, uid, member, invite)
		computerError(w, StatusUnavailable, "", computerFault)
		return
	}
	if closed {
		if err := c.closures.Open(ctx, member, closedTag); err != nil {
			// The computer is signed in either way, and staying closed is the safe side.
			c.Log.Error("credsvc: a person who signed in with a link is still marked disconnected", "error", err)
		}
	}
	c.answer(w, signedIn)
}

// prove finds the one proof this sign-in rests on beside the assertion: a link, a
// gcloud login of the same Google account, or an earlier sign-in. invite is set for
// a link and recorded for an earlier sign-in.
func (c *Computers) prove(ctx context.Context, r *http.Request, nonce string, p computerPerson, strict, closed bool) (invite *mobilesession.Invite, recorded bool, code computersession.Code, err error) {
	record, _, err := c.members.Member(ctx, c.Project.ProjectID, p.member)
	if err != nil {
		return nil, false, "", err
	}
	if record.Sub != "" && (record.Sub != p.claims.Subject || record.Provider != p.claims.Provider) {
		return nil, false, computersession.CodeNotAMember, nil
	}
	needsLink := computersession.CodeNeedsLink
	if strict {
		needsLink = computersession.CodeStrictNeedsLink
	}
	if nonce != "" {
		found, ok, err := c.invites.Find(ctx, c.Project.ProjectID, nonce)
		if err != nil {
			return nil, false, "", err
		}
		if code := c.judge(p.email)(found, ok); code != "" {
			return nil, false, computersession.Code(code), nil
		}
		// The other slot is the member's own code, which gcloud alone can issue.
		if (strict || closed) && found.Slot != mobilesession.InviteSlotAdmin {
			return nil, false, needsLink, nil
		}
		return &found, false, "", nil
	}
	if strict || closed {
		return nil, false, needsLink, nil
	}
	if record.Sub != "" {
		return nil, true, "", nil
	}
	if r.Header.Get(HeaderPersonIdentity) == "" {
		return nil, false, needsLink, nil
	}
	_, sub, err := mobileGooglePerson(ctx, c.GoogleKeys, r, c.Now())
	if err != nil && !errors.Is(err, ErrUnverifiedJob) {
		return nil, false, "", err
	}
	if err != nil || sub != p.claims.Subject {
		return nil, false, needsLink, nil
	}
	return nil, false, "", nil
}

// judge is the checks on an invitation, asked again of whatever the mark finds.
func (c *Computers) judge(email string) func(mobilesession.Invite, bool) mobilesession.Code {
	return func(invite mobilesession.Invite, found bool) mobilesession.Code {
		return judgeInvite(invite, found, email, invite.ComputerUsedBy, c.Now())
	}
}

// admission is what the checks before the first write found.
type admission struct {
	invite    *mobilesession.Invite
	recorded  bool
	closed    bool
	closedTag string
}

// admit writes the computer, asks again what may have changed meanwhile and mints
// the answer. The caller undoes it on a code or an error.
func (c *Computers) admit(ctx context.Context, dep ComputerDeployment, req computersession.LoginRequest, p computerPerson, act *computerAct, a admission) (computersession.LoginResponse, computersession.Code, error) {
	var none computersession.LoginResponse
	project, uid := c.Project.ProjectID, act.device
	if a.invite != nil {
		code, err := c.invites.Mark(ctx, project, *a.invite, uid, c.judge(p.email))
		if err != nil || code != "" {
			return none, computersession.Code(code), err
		}
	}
	if !a.recorded {
		err := c.members.Record(ctx, project, mobilesession.Member{Email: p.member, Provider: p.claims.Provider, Sub: p.claims.Subject})
		if errors.Is(err, errMobileReassigned) {
			return none, computersession.CodeNotAMember, nil
		}
		if err != nil {
			return none, "", err
		}
	}
	node := computersession.Computer{
		Email: p.member, Sub: p.claims.Subject, Role: string(act.role),
		PublicKey: req.DevicePublicKey, Label: req.Label, At: c.Now().UTC().Format(time.RFC3339),
	}
	if err := c.nodes.write(ctx, uid, node); err != nil {
		return none, "", err
	}
	grant, err := c.refresh.Issue(ctx, project, uid)
	if err != nil {
		return none, "", err
	}

	// A removal that has not listed the person's computers yet will find these two
	// nodes, and one that has already took the grant away. A changed role is written
	// and asked about once more, because that write could put back a deleted node.
	for {
		_, role, code, err := c.roster(ctx, p.email)
		if err != nil || code != "" {
			return none, code, err
		}
		if role == act.role {
			break
		}
		act.role, node.Role = role, string(role)
		if err := c.nodes.write(ctx, uid, node); err != nil {
			return none, "", err
		}
	}
	tag, closed, err := c.closures.Closed(ctx, p.member)
	if err != nil {
		return none, "", err
	}
	if closed && (!a.closed || tag != a.closedTag) {
		// Disconnected meanwhile, which deleted the record this sign-in may have rewritten.
		return none, computersession.CodeNeedsLink, c.members.Remove(ctx, project, p.member)
	}
	policy, err := c.policy(ctx)
	if err != nil {
		return none, "", err
	}
	if policy.MobileStrictNewDevice() && (a.invite == nil || a.invite.Slot != mobilesession.InviteSlotAdmin) {
		return none, computersession.CodeStrictNeedsLink, nil
	}

	tokens, err := c.lend(ctx, dep, uid, act.role, node)
	if err != nil {
		return none, "", err
	}
	tokens.RefreshToken = grant.Token
	return computersession.LoginResponse{
		Tokens: tokens, ProjectID: project, GCPProject: dep.GCPProject, Region: dep.Region,
		APIKey: c.Project.APIKey, Config: dep.Config,
	}, "", nil
}

// undo takes back a sign-in that was not delivered, on a context of its own so that
// a caller who hung up cannot stop it. Each step runs whatever this attempt heard,
// because a write whose answer was lost may have landed.
func (c *Computers) undo(ctx context.Context, uid, member string, invite *mobilesession.Invite) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mobileUndoTimeout)
	defer cancel()
	project := c.Project.ProjectID
	if err := c.end(ctx, uid); err != nil {
		c.Log.Error("credsvc: a failed sign-in's computer could not be removed", "device", uid, "error", err)
	}
	// A person still on the roster keeps the record: another computer may rely on it.
	_, _, code, err := c.roster(ctx, member)
	if err == nil && code != "" {
		err = c.members.Remove(ctx, project, member)
	}
	if err != nil {
		c.Log.Error("credsvc: a failed sign-in's member record could not be settled", "error", err)
	}
	if invite != nil {
		if err := c.invites.PutBack(ctx, project, *invite, uid); err != nil {
			c.Log.Error("credsvc: a failed sign-in's invitation could not be put back", "error", err)
		}
	}
}

// roster answers an address's project-wide role and the roster's spelling of it, or
// the code that says why there is none.
func (c *Computers) roster(ctx context.Context, address string) (member string, role access.Role, code computersession.Code, err error) {
	in, found, err := mobileRosterPlace(ctx, c.Records, c.ImplicitAdmins, address)
	if err != nil {
		return "", access.RoleNone, "", err
	}
	if role := access.EffectiveAtProject(in, found); role != access.RoleNone {
		return strings.TrimPrefix(found, "user:"), role, "", nil
	}
	if narrow, _ := access.Self(in, found); narrow != access.RoleNone {
		return "", access.RoleNone, computersession.CodeRepoRoleOnly, nil
	}
	return "", access.RoleNone, computersession.CodeNotAMember, nil
}

// policy is the published policy, which the phones' routes read too.
func (c *Computers) policy(ctx context.Context) (*projectpolicy.Policy, error) {
	policy, published, err := c.Policy.Shared(ctx)
	if err == nil && !published {
		err = errMobileUnpublished
	}
	return policy, err
}

// lend mints what a sign-in and a refresh answer beside the refresh token.
func (c *Computers) lend(ctx context.Context, dep ComputerDeployment, uid string, role access.Role, node computersession.Computer) (computersession.Tokens, error) {
	account, ok := computersession.AccountFor(role, dep.GCPProject)
	if !ok {
		return computersession.Tokens{}, fmt.Errorf("credsvc: no shared account serves the role %q", role)
	}
	lent, expires, frontDoor, err := c.Tokens.Lend(ctx, account, dep.Services)
	if err != nil {
		return computersession.Tokens{}, err
	}
	custom, err := c.Minter.Mint(ctx, mobilesession.MintRequest{UID: uid, Role: role})
	if err != nil {
		return computersession.Tokens{}, err
	}
	return computersession.Tokens{
		Role: role, Email: node.Email, Sub: node.Sub,
		AccessToken: lent, ExpiresAt: expires, FrontDoor: frontDoor, CustomToken: custom.Token,
	}, nil
}

func (c *Computers) audit(ctx context.Context, act computerAct, status string) error {
	return c.Audit.Write(ctx, AuditEvent{
		Caller: act.caller, Purpose: act.purpose, Status: status, Device: act.device, Role: string(act.role),
	})
}

// refuse answers a verified caller who is not admitted, with one audit line.
func (c *Computers) refuse(ctx context.Context, w http.ResponseWriter, act computerAct, code computersession.Code) {
	if err := c.audit(ctx, act, ReasonNotAdmitted); err != nil {
		c.Log.Error("credsvc: a refused computer call could not be audited", "error", err)
	}
	computerError(w, http.StatusForbidden, code, computerSentence(code))
}

// fault answers this service's own failure to a verified caller, with one audit line.
func (c *Computers) fault(ctx context.Context, w http.ResponseWriter, act computerAct, cause error) {
	c.Log.Error("credsvc: a computer call could not be served", "purpose", act.purpose, "error", cause)
	if err := c.audit(ctx, act, ErrorStateUnavailable); err != nil {
		c.Log.Error("credsvc: a failed computer call could not be audited", "error", err)
	}
	computerError(w, StatusUnavailable, "", computerFault)
}

func (c *Computers) answer(w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		computerError(w, StatusUnavailable, "", computerFault)
		return
	}
	writeSlipAnswer(w, body)
}

const (
	computerFault = "this project could not complete the call: try again, or ask an admin to read the service's log"
	computerStale = "this sign-in could not be verified or took too long: run fugaro login again"
)

// computerSentence is what the CLI prints for a code.
func computerSentence(code computersession.Code) string {
	switch code {
	case computersession.CodeRepoRoleOnly:
		return "your role covers only some repositories, and signing in needs a project-wide one: ask an admin"
	case computersession.CodeNeedsLink:
		return "this sign-in needs a link: ask an admin to run fugaro invite, then run fugaro login <link>"
	case computersession.CodeStrictNeedsLink:
		return "this project needs an admin's link for each computer: ask an admin to run fugaro invite"
	case computersession.CodeInviteVoid:
		return "this link no longer works: ask an admin for a new one"
	case computersession.CodeInviteUsed:
		return "this link has already signed in a computer: if that was not you, tell your admin"
	case computersession.CodeInviteExpired:
		return "this link has expired: ask an admin for a new one"
	case computersession.CodeInviteWrongAccount:
		return "this link is for another account: sign in with the invited one"
	case computersession.CodeSignInAgain:
		return "this computer is signed out: run fugaro login"
	case computersession.CodeGoogleOnly:
		return "signing in on a computer takes a Google account: run fugaro login and choose Google"
	default:
		return "this account is not one this project admits: sign in with the invited one, or ask an admin"
	}
}

func computerError(w http.ResponseWriter, status int, code computersession.Code, message string) {
	// Two strings always marshal.
	body, _ := json.Marshal(computersession.Error{Code: code, Message: message})
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// readComputerBody ignores a key it does not know, as the contract says: the CLI may
// be newer than this service.
func readComputerBody(w http.ResponseWriter, r *http.Request, req any) bool {
	raw, err := readMobileBody(r)
	if err == nil {
		err = json.Unmarshal(raw, req)
	}
	if err != nil {
		computerError(w, StatusRequestRefused, "", "the body is not one this route reads")
		return false
	}
	return true
}

func validComputerLabel(label string) bool {
	if len(label) > 64 || !utf8.ValidString(label) {
		return false
	}
	for _, r := range label {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
