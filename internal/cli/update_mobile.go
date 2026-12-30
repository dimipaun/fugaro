package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"

	kms "cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// `fugaro update` converging an installation to identity pairing (D2795, UP1 of
// docs/mobile-identity-pairing): the public mobile service and its signer, the
// consumer's published key, and the MAC keys no phone uses any more.
//
// All three are tail steps: they run after every stage, each only warns, and
// the service has an apply of its own. An organisation policy that refuses a
// public service, or a container that never gets healthy, therefore costs that
// service and nothing else, in this update and in every later one: the other
// applies of the root keep what the state holds of it and try no more of it
// (infra.SettleMobileService). A run in flight calls none of it.

// mobileServiceByDefault is whether an update creates the service on an
// installation whose switch nobody has set (update_mobile_choice.go). It stays
// false: phone access is off until an admin turns it on (R18).
const mobileServiceByDefault = false

// The tail steps, by the names the run prints.
const (
	mobileServiceStep = "Deploying the mobile service"
	consumerKeyStep   = "Publishing the phones' reply key"
	macSweepStep      = "Retiring unused phone keys"
)

// The Firebase root's two resources of this service, which are its own step's
// to create.
const (
	mobileSignerAddress = "module.firebase.google_service_account.device_signer[0]"
	mobileGrantAddress  = "module.firebase.google_service_account_iam_member.mobile_token_minter[0]"
)

// mobileWanted reports whether this installation runs the service. One that does
// not hears nothing about it.
func (e *initEngine) mobileWanted() bool {
	doc, _, err := e.recordedCredentialsImage()
	if err != nil || doc == nil {
		return false
	}
	want, err := infra.MobileServiceWanted(doc, mobileServiceByDefault)
	return err == nil && want
}

// mobileUnread reports a service whose switch this run could not read.
func (e *initEngine) mobileUnread() bool {
	if e.r.mobileChoice.unread == nil {
		return false
	}
	doc, _, err := e.recordedCredentialsImage()
	if err != nil || doc == nil {
		return false
	}
	on, err := infra.MobileServiceSwitch(doc)
	return err == nil && on != nil
}

// deployMobileService is the service's own step: the deployment node its
// process starts from, then the switch and its apply, then the grant on its
// signer.
func (e *initEngine) deployMobileService(ctx context.Context) {
	r := e.r
	// A fresh setup's own copy never saw the database block a later stage wrote.
	if lc, err := localcfg.Load(e.path); err == nil && e.lc != nil && lc.Budget != nil {
		e.lc.Budget = lc.Budget
	}
	if e.mobileTailHeld() || releaseVersion() == "" || r.declined != "" {
		return
	}
	leftOff := func(why string) {
		r.warn(oneLineCLI("the mobile service was not deployed: " + why))
	}
	if err := e.setup(ctx); err != nil {
		leftOff(err.Error())
		return
	}
	outs, err := r.readOutputs(ctx, e.c, e.t, e.wd, e.lc, e.spec)
	if err != nil {
		leftOff("the installation's outputs could not be read: " + err.Error())
		return
	}
	st, err := e.t.ShowState(ctx)
	if err != nil {
		leftOff("the installation's state could not be read: " + err.Error())
		return
	}
	// Read again: another machine may have turned the service off since this run
	// began, and this is the one step that creates it.
	r.mobileChoice = mobileChoice{dropped: r.mobileChoice.dropped}
	if err := r.settleMobileChoice(ctx, e.wd, e.lc, infra.MobileServicePublic(st)); err != nil {
		leftOff(err.Error())
		return
	}
	if err := r.mobileChoice.unread; err != nil {
		r.warn(oneLineCLI("the mobile service was left as it is: its switch could not be read: " + err.Error()))
		return
	}
	if r.mobileChoice.off() {
		r.mobileChoice.late = true
		fmt.Fprintln(r.w, "phone access was turned off, so the mobile service was not deployed")
		return
	}
	if r.mobileChoice.wanted == nil && !mobileServiceByDefault {
		return
	}
	r.landMobileChoice(ctx, e.lc)
	if r.mobileChoice.publish {
		return
	}
	before, image, err := e.recordedCredentialsImage()
	if err != nil {
		leftOff(err.Error())
		return
	}
	if credentialsImageStale(releaseVersion(), image) {
		leftOff("the credentials service still runs an earlier release")
		return
	}
	if err := e.publishMobileDeployment(ctx, before); err != nil {
		leftOff("its deployment node was not published: " + err.Error())
		return
	}
	after, err := infra.SetMobileServiceOn(before)
	if err != nil {
		leftOff(err.Error())
		return
	}
	config, err := infra.MobileServiceConfigOf(before)
	if err != nil {
		leftOff(err.Error())
		return
	}
	after, ahead, err := keepNewerMobile(after, config)
	if err != nil {
		leftOff(err.Error())
		return
	}
	if ahead {
		fmt.Fprintln(r.w, "the mobile service runs a later release than this fugaro, so it stays there")
	}
	if !bytes.Equal(before, after) {
		if outs, err = e.applyMobileService(ctx, before, after); err != nil {
			var wrong *mailboxKeyWrong
			if errors.As(err, &wrong) {
				r.warn(oneLineCLI("mobile service not deployed: " + wrong.why))
				return
			}
			r.warn(oneLineCLI("the mobile service was not deployed, and the next update tries again: " + mobileCause(err)))
			return
		}
	}
	db, err := r.ownMobileDatabase(ctx, e.lc)
	if err == nil {
		err = setMobileServing(ctx, db, true)
	}
	if err != nil {
		r.warn(oneLineCLI("the mobile service runs, but that was not recorded until the next update: " + err.Error()))
	}
	if err := e.grantMobileSigner(ctx, outs); err != nil {
		r.warn(oneLineCLI("the mobile service cannot sign for phones yet: " + mobileCause(err)))
	}
}

// applyMobileService applies the installation root with after for its tfvars,
// and puts before back when that apply did not finish.
func (e *initEngine) applyMobileService(ctx context.Context, before, after []byte) (infra.InstallationOutputs, error) {
	r := e.r
	if err := e.wd.WriteVars(after); err != nil {
		return infra.InstallationOutputs{}, err
	}
	r.mobileStep, r.installLabel = true, " (the mobile service)"
	outs, stop, err := r.installRoot(ctx, e.c, e.t, e.wd, e.lc, e.spec)
	r.mobileStep = false
	if err == nil && (stop || !r.rootApplied && !r.rootPlanEmpty) {
		err = errors.New("its plan was not applied")
	}
	if err != nil {
		return outs, errors.Join(err, e.wd.WriteVars(before))
	}
	if r.rootApplied {
		fmt.Fprintf(r.w, "deployed the mobile service %s, a public address that pairs phones\n", tf.MobileServiceName)
	}
	return outs, nil
}

// mobileCause is the line of an apply's failure that says what went wrong:
// terraform's own error where there is one.
func mobileCause(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		if _, cause, ok := strings.Cut(l, "Error: "); ok {
			return cause
		}
	}
	return err.Error()
}

// grantMobileSigner applies the Firebase root where its state leaves out the
// service's signer or the one grant on it.
func (e *initEngine) grantMobileSigner(ctx context.Context, outs infra.InstallationOutputs) error {
	if outs.MobileServiceAccount == "" {
		return nil
	}
	changed, err := e.moveMobileSigner(ctx, outs, true)
	if changed {
		fmt.Fprintln(e.r.w, "granted the mobile service its signer")
	}
	return err
}

// revokeMobileSigner takes the grant back where the project turned the service
// off. The installation root has already removed the service and its database
// role; this is the rest of what its account could do.
func (e *initEngine) revokeMobileSigner(ctx context.Context) {
	r := e.r
	if !r.mobileChoice.off() || e.mobileTailHeld() || r.declined != "" || e.wd == nil {
		return
	}
	doc, err := e.wd.Vars()
	if err != nil {
		return
	}
	// No account, no grant: an installation that never ran the service reads
	// nothing more.
	if held, err := infra.MobileAccountHeld(doc); err != nil || !held {
		return
	}
	changed := false
	outs, err := r.readOutputs(ctx, e.c, e.t, e.wd, e.lc, e.spec)
	if err == nil {
		changed, err = e.moveMobileSigner(ctx, outs, false)
	}
	if err != nil {
		r.warn(oneLineCLI("the mobile service is off, but its account can still sign for phones until the next update: " + mobileCause(err)))
	} else if changed {
		fmt.Fprintln(r.w, "removed the mobile service's signer grant")
	}
}

// moveMobileSigner applies the Firebase root where its state's grant on the
// signer is not what on says, and reports whether it did.
func (e *initEngine) moveMobileSigner(ctx context.Context, outs infra.InstallationOutputs, on bool) (bool, error) {
	fp := cmp.Or(e.r.o.firebaseProject(), e.lc.Budget.FirebaseProject, e.lc.GCPProject)
	managed, ok := e.r.firebaseIndexesInState(ctx, e.c, e.bin, e.spec.StateBucket, fp)
	if !ok {
		return false, errors.New("the Firebase root's state could not be read")
	}
	if managed[mobileGrantAddress] == on {
		return false, nil
	}
	if may, err := infra.CanMakeIAMChanges(ctx, e.c, fp); err != nil {
		return false, err
	} else if !may {
		return false, errors.New("its grant takes an account that may change the IAM of project " + fp)
	}
	issuer := ""
	if outs.CredentialsService != nil {
		issuer = outs.CredentialsService.Account
	}
	if err := e.applyFirebaseAgain(ctx, firebaseRootInputs{fp: fp, outs: outs, issuer: issuer, mobile: on}); err != nil {
		return false, err
	}
	return true, nil
}

// mobileDeploymentFacts is the deployment node but for its challenge key, from
// what the installation already records.
func (e *initEngine) mobileDeploymentFacts(doc []byte) (mobileDeployment, error) {
	b := e.lc.Budget
	switch {
	case b == nil || b.RTDBURL == "" || b.FirebaseProject == "":
		return mobileDeployment{}, errors.New("the project config records no Firebase database")
	case b.FirebaseAPIKey == "":
		return mobileDeployment{}, errors.New("the project config records no budget.firebase_api_key")
	}
	url := ""
	if cs := e.lc.CredentialsService; cs != nil {
		url = cs.URL
	}
	if url == "" {
		// A machine whose config predates the block still has the address in the
		// root's own document.
		var err error
		if url, err = infra.CredentialsServiceURLOf(doc); err != nil {
			return mobileDeployment{}, err
		}
	}
	endpoint, err := pairMobileEndpoint(&localcfg.Config{CredentialsService: &localcfg.CredentialsService{URL: url}})
	if err != nil {
		return mobileDeployment{}, errors.New("the credentials service's address is not known")
	}
	return mobileDeployment{
		Endpoint:      endpoint,
		APIKey:        b.FirebaseAPIKey,
		SignerAccount: tf.DeviceSignerAccountID + "@" + b.FirebaseProject + ".iam.gserviceaccount.com",
	}, nil
}

// ownMobileDatabase is the installation's database, opened only when it is
// provably this installation's.
func (r *initRun) ownMobileDatabase(ctx context.Context, lc *localcfg.Config) (*rtdb.Client, error) {
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "nothing for phones is written there", r.o.doorProgram()); why != "" {
		return nil, errors.New(why)
	}
	return db, nil
}

// publishMobileDeployment writes the node the mobile service starts from. The
// challenge key is drawn once and kept: a new one would refuse every restore
// already under way. Keys this release does not know are kept too.
func (e *initEngine) publishMobileDeployment(ctx context.Context, doc []byte) error {
	facts, err := e.mobileDeploymentFacts(doc)
	if err != nil {
		return err
	}
	db, err := e.r.ownMobileDatabase(ctx, e.lc)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	etag, found, err := db.GetETag(ctx, mobileDeploymentPath, &raw)
	if err != nil {
		return err
	}
	node := map[string]any{"serving": false}
	if found {
		node = map[string]any{}
		if err := json.Unmarshal(raw, &node); err != nil {
			return fmt.Errorf("%s is not a document this release reads: %w", mobileDeploymentPath, err)
		}
	}
	next := maps.Clone(node)
	next["endpoint"], next["api_key"], next["signer_account"] = facts.Endpoint, facts.APIKey, facts.SignerAccount
	key, _ := node["challenge_key"].(string)
	if _, err := mobileChallengeKey(key); err != nil {
		b := make([]byte, mobileChallengeKeyBytes)
		if _, err := rand.Read(b); err != nil {
			return fmt.Errorf("drawing the challenge key: %w", err)
		}
		next["challenge_key"] = base64.RawURLEncoding.EncodeToString(b)
	}
	if reflect.DeepEqual(node, next) {
		return nil
	}
	return db.PutIfMatch(ctx, mobileDeploymentPath, etag, next)
}

// mobileTailHeld reports whether the tail steps stay out of this run: a plan,
// a run that stopped before it had a config, no database, or an agent's session on a project that is not managed.
func (e *initEngine) mobileTailHeld() bool {
	r := e.r
	return e.lc == nil || r.o.planOnly || rulesUnavailable(e.lc) != "" || r.ungatedAgent()
}

// consumerPublicKey reads the public half of the installation's consumer key
// out of Cloud KMS. A variable because no test reaches a real key ring.
var consumerPublicKey = func(ctx context.Context, lc *localcfg.Config) ([]byte, error) {
	client, err := kms.NewKeyManagementClient(ctx, mailboxKMSOptions(lc)...)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	res, err := client.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: mailbox.ConsumerCryptoKeyVersionPath(lc.GCPProject, lc.Region)})
	if err != nil {
		return nil, err
	}
	return consumerKeyFromPEM(res.GetPem())
}

// consumerKeyFromPEM is the raw Ed25519 key inside the PEM Cloud KMS answers.
func consumerKeyFromPEM(s string) ([]byte, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		return nil, errors.New("Cloud KMS answered no PEM public key")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("Cloud KMS's public key: %w", err)
	}
	key, ok := pub.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("Cloud KMS's public key is a %T, not Ed25519", pub)
	}
	return key, nil
}

// publishConsumerKey publishes the public half of the consumer's key, which an
// invitation's QR fingerprints and a pairing returns (O12, O16), for an
// installation whose mobile service is on.
func (e *initEngine) publishConsumerKey(ctx context.Context) {
	r := e.r
	if e.mobileTailHeld() || e.wd == nil {
		return
	}
	fail := func(err error) {
		r.warn(fmt.Sprintf("the phones' reply key was not published, so no phone can be invited: %s", safetext.FieldErr(err)))
	}
	doc, err := e.wd.Vars()
	if err != nil {
		fail(err)
		return
	}
	if on, err := infra.MobileServiceDeployed(doc); err != nil || !on {
		return
	}
	db, err := e.r.ownMobileDatabase(ctx, e.lc)
	if err != nil {
		fail(err)
		return
	}
	key, err := consumerPublicKey(ctx, e.lc)
	if err != nil {
		fail(err)
		return
	}
	want := mailbox.ConsumerKeyNode{V: mailbox.ConsumerKeyNodeVersion, PublicKey: mailbox.EncodeConsumerPublicKey(key)}
	var raw json.RawMessage
	etag, _, err := db.GetETag(ctx, mailbox.ConsumerKeyNodePath, &raw)
	if err != nil {
		fail(err)
		return
	}
	var have mailbox.ConsumerKeyNode
	if json.Unmarshal(raw, &have) == nil && have == want {
		return
	}
	if err := db.PutIfMatch(ctx, mailbox.ConsumerKeyNodePath, etag, want); err != nil {
		fail(err)
		return
	}
	fmt.Fprintln(r.w, "published the key phones check replies with")
}

// retireOrphanedMACKeys deletes the MAC keys of pairings no device node names
// (J5c). A phone that is still paired keeps its node, so it keeps its key.
func (e *initEngine) retireOrphanedMACKeys(ctx context.Context) {
	r := e.r
	// A key destroyed is gone for good, so only a person at their own terminal
	// has it done, on a managed project too (copiedModelSecrets' rule).
	if e.mobileTailHeld() || r.o.doorName() != updateDoor.name || !initflow.PersonAtTheTerminal(r.conditions()) {
		return
	}
	db, err := e.r.ownMobileDatabase(ctx, e.lc)
	if err != nil {
		r.warn(fmt.Sprintf("unused phone keys were not retired: %s", safetext.FieldErr(err)))
		return
	}
	ret, err := pairRetireOrphanedMACKeys(ctx, e.lc, db, e.path)
	if err != nil {
		r.warn(fmt.Sprintf("unused phone keys were not retired: %s", safetext.FieldErr(err)))
		return
	}
	for _, w := range ret.Warnings {
		r.warn(w)
	}
	if len(ret.Failed) > 0 {
		r.warn("some unused phone keys were not retired: " + strings.Join(ret.Failed, "; "))
	}
	if n := len(ret.UIDs); n > 0 {
		fmt.Fprintf(r.w, "retired the keys of %d unpaired phone(s)\n", n)
	}
}
