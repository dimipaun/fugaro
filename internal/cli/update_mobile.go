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
	"net/http"
	"reflect"
	"slices"
	"strings"

	kms "cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"google.golang.org/api/googleapi"
	runapi "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

// The tail steps, by the names the run prints.
const (
	mobileServiceStep = "Deploying the mobile service"
	consumerKeyStep   = "Publishing the phones' reply key"
	macSweepStep      = "Retiring unused phone keys"
)

// The Firebase root's two resources an earlier release made for this service, which
// its own step deletes.
const (
	mobileSignerAddress = "module.firebase.google_service_account.device_signer[0]"
	mobileGrantAddress  = "module.firebase.google_service_account_iam_member.mobile_token_minter[0]"
)

// mobileWanted reports whether this installation runs the service: wherever it runs
// the credentials service, whose people sign in through it. The phone-access switch
// is not asked.
func (e *initEngine) mobileWanted() bool {
	doc, _, err := e.recordedCredentialsImage()
	return err == nil && doc != nil
}

// deployMobileService is the service's own step: the deployment node its
// process starts from, its account, then the switch and its apply, and last the
// database role and the signing right an earlier release gave the account.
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
	// Read again: a fresh setup had no database at the first reading.
	r.mobileChoice = mobileChoice{}
	if err := r.settleMobileChoice(ctx, e.wd, e.lc, infra.MobileServicePublic(st)); err != nil {
		leftOff(err.Error())
		return
	}
	// A value that is not true or false admits no phone, so only a failed read waits.
	if err := r.mobileChoice.unread; err != nil && !errors.Is(err, errMobileSwitchValue) {
		r.warn(oneLineCLI("the mobile service was left as it is: the phone-access switch could not be read: " + err.Error()))
		return
	} else if err == nil && r.mobileChoice.wanted == nil {
		// Written before the service exists: an update reads a running service with
		// no switch as one an older release's admin turned on.
		r.mobileChoice.wanted, r.mobileChoice.publish = new(bool), true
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
	db, err := r.ownMobileDatabase(ctx, e.lc)
	if err != nil {
		leftOff(err.Error())
		return
	}
	// A revision of this release starts only under the rules that know its identity.
	var generation int
	if _, err := db.Get(ctx, projectpolicy.PathRulesMarker(), &generation); err != nil || generation < projectpolicy.RulesVersion {
		leftOff("the database's rules are not this release's")
		return
	}
	if !infra.MobileAccountInState(st) {
		r.mobileAccount = true
		outs, err = e.applyMobileAside(ctx, " (the mobile service's account)")
		r.mobileAccount = false
		if err == nil {
			before, _, err = e.recordedCredentialsImage()
		}
		if err != nil {
			leftOff("its account was not created: " + mobileCause(err))
			return
		}
	}
	after, err := infra.SetMobileServiceOn(before, e.lc.Budget.FirebaseAPIKey)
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
	planned, err := infra.MobileServiceConfigOf(after)
	if err != nil {
		leftOff(err.Error())
		return
	}
	// The state already holds this image, so a plan could be empty. What cannot be
	// read moves nothing, and is said below.
	if earlier, _ := e.mobileStarted(ctx, after); earlier && infra.MobileConfigImage(config) == infra.MobileConfigImage(planned) {
		if after, err = infra.NextMobileAttempt(after); err != nil {
			leftOff(err.Error())
			return
		}
	}
	if !bytes.Equal(before, after) {
		if err = e.applyMobileService(ctx, before, after); err != nil {
			var wrong *mailboxKeyWrong
			if errors.As(err, &wrong) {
				r.warn(oneLineCLI("mobile service not deployed: " + wrong.why))
				return
			}
			if public, readErr := mobileServicePublic(ctx, e.lc); readErr == nil && !public {
				_ = setMobileServing(ctx, db, false)
			}
			e.dropMobileDatabaseRole(ctx, db, after)
			e.dropMobileSigner(ctx, db, after, outs)
			if publicRefused(err) {
				r.warn("your organisation's policy refuses the public sign-in service: people keep using gcloud, and no phone can join")
				return
			}
			r.warn(oneLineCLI("mobile service not deployed: " + mobileCause(err)))
			return
		}
	}
	e.dropMobileDatabaseRole(ctx, db, after)
	e.dropMobileSigner(ctx, db, after, outs)
	if err := setMobileServing(ctx, db, true); err != nil {
		r.warn(oneLineCLI("the mobile service runs, but that was not recorded: " + err.Error()))
		return
	}
	if _, err := e.mobileStarted(ctx, after); err != nil {
		r.warn(oneLineCLI("fugaro login may not work yet: " + err.Error()))
		return
	}
	if err := e.publishComputerDeployment(ctx, db); err != nil {
		r.warn(oneLineCLI("fugaro login may not work yet: " + err.Error()))
	}
}

// mobileServes is an error unless the service's traffic is on the image vars names.
// Terraform cannot say so: its state holds the new image of a revision that never
// started, and its next plan is empty while the old one still serves. earlier is that
// one image, read for certain.
func (e *initEngine) mobileServes(ctx context.Context, vars []byte) (earlier bool, err error) {
	config, err := infra.MobileServiceConfigOf(vars)
	if err != nil {
		return false, err
	}
	return e.serviceServes(ctx, tf.MobileServiceName, "public service", infra.MobileConfigImage(config))
}

// errNoService is serviceServes' answer for a service Cloud Run does not hold.
var errNoService = errors.New("Cloud Run has no service")

// serviceServes is mobileServes for the named service, what in words, and its image.
func (e *initEngine) serviceServes(ctx context.Context, service, what, image string) (earlier bool, err error) {
	live, deployed, why := e.liveImage(ctx, service)
	switch {
	case why != "":
		return false, errors.New(why)
	case !deployed:
		return false, fmt.Errorf("%w %s", errNoService, service)
	}
	// Cloud Run names a revision's image by its digest alone.
	_, serving, _ := strings.Cut(live, "@")
	if _, want, _ := strings.Cut(image, "@"); want == "" || serving != want {
		return want != "" && serving != "", fmt.Errorf("the %s still runs its earlier image, the new one did not start", what)
	}
	return false, nil
}

// dropMobileDatabaseRole takes away the database role an earlier release gave the
// public service's account, once every revision that serves runs this release's
// image and has reached the database with its own token. Until then the role stays.
func (e *initEngine) dropMobileDatabaseRole(ctx context.Context, db *rtdb.Client, vars []byte) {
	r := e.r
	st, err := e.t.ShowState(ctx)
	if err == nil && !slices.Contains(st.Addresses(), infra.MobileDatabaseAddress) {
		return
	}
	if err == nil {
		_, err = e.mobileServes(ctx, vars)
	}
	if err == nil {
		err = mobileReached(ctx, e.lc, db)
	}
	if err == nil {
		r.mobileReached = true
		_, err = e.applyMobileAside(ctx, " (the mobile service's database role)")
		r.mobileReached = false
		if err == nil && !r.rootApplied {
			err = errors.New("the plan that takes it away was empty")
		}
	}
	if err != nil {
		r.warn(oneLineCLI("the public service keeps its database role: " + mobileCause(err)))
		return
	}
	fmt.Fprintln(r.w, "took the database role away from the mobile service")
}

// dropMobileSigner takes away the signing right an earlier release gave the public
// service, with the account it signed as: whoever broke into the service could sign
// as a run. A revision of this release starts only once the credentials service has
// signed for it, so the proof is the database role's own.
func (e *initEngine) dropMobileSigner(ctx context.Context, db *rtdb.Client, vars []byte, outs infra.InstallationOutputs) {
	r := e.r
	fp := cmp.Or(r.o.firebaseProject(), e.lc.Budget.FirebaseProject, e.lc.GCPProject)
	held := func() (bool, error) {
		managed, ok := r.firebaseIndexesInState(ctx, e.c, e.bin, e.spec.StateBucket, fp)
		if !ok {
			return false, errors.New("the Firebase root's state could not be read")
		}
		return managed[mobileGrantAddress] || managed[mobileSignerAddress], nil
	}
	still, err := held()
	if err == nil && !still {
		return
	}
	if err == nil {
		_, err = e.mobileServes(ctx, vars)
	}
	if err == nil {
		err = mobileReached(ctx, e.lc, db)
	}
	if err == nil {
		var may bool
		if may, err = infra.CanMakeIAMChanges(ctx, e.c, fp); err == nil && !may {
			err = errors.New("removing it takes an account that may change the IAM of project " + fp)
		}
	}
	if err == nil {
		issuer := ""
		if outs.CredentialsService != nil {
			issuer = outs.CredentialsService.Account
		}
		err = e.applyFirebaseAgain(ctx, firebaseRootInputs{fp: fp, outs: outs, issuer: issuer, mobileProven: true})
	}
	if err == nil {
		if still, err = held(); err == nil && still {
			err = errors.New("the plan that takes it away was not applied")
		}
	}
	if err != nil {
		r.warn(oneLineCLI("the public service keeps its signing right: " + mobileCause(err)))
		return
	}
	fmt.Fprintln(r.w, "took the signing right away from the mobile service")
}

// mobileStarted is mobileServes, and an error too where the newest revision never
// started: one that changed only settings has the image that still serves.
func (e *initEngine) mobileStarted(ctx context.Context, vars []byte) (earlier bool, err error) {
	if earlier, err = e.mobileServes(ctx, vars); err != nil {
		return earlier, err
	}
	_, s, _, _, why := servingService(ctx, e.lc, tf.MobileServiceName)
	if why != "" {
		return false, errors.New(why)
	}
	// Reconciling is a roll-out still under way, which may yet start.
	if s != nil && !s.Reconciling && s.LatestCreatedRevision != "" && s.LatestCreatedRevision != s.LatestReadyRevision {
		return true, errors.New("the public service still runs its earlier settings, the new ones did not start")
	}
	return false, nil
}

// mobileReached is an error unless every revision that serves the public service has
// left its mark (credsvc.RTDBClaimStore.RecordReach).
func mobileReached(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) error {
	_, _, revs, _, why := servingService(ctx, lc, tf.MobileServiceName)
	if why == "" && len(revs) == 0 {
		why = "no revision of it serves"
	}
	if why != "" {
		return errors.New(why)
	}
	for _, rev := range revs {
		if found, err := db.Get(ctx, credsvc.MobileReachPath(revisionShort(rev)), nil); err != nil {
			return err
		} else if !found {
			return errors.New("revision " + safetext.Field(revisionShort(rev)) + " has not reached the database with its own token")
		}
	}
	return nil
}

// applyMobileAside applies the installation root as every other step does, the
// service left as it is, for one grant or account beside it.
func (e *initEngine) applyMobileAside(ctx context.Context, label string) (infra.InstallationOutputs, error) {
	r := e.r
	r.installLabel = label
	outs, stop, err := r.installRoot(ctx, e.c, e.t, e.wd, e.lc, e.spec)
	if err == nil && (stop || !r.rootApplied && !r.rootPlanEmpty) {
		err = errors.New("its plan was not applied")
	}
	return outs, err
}

// applyMobileService applies the installation root with after for its tfvars,
// and puts before back when that apply did not finish.
func (e *initEngine) applyMobileService(ctx context.Context, before, after []byte) error {
	r := e.r
	if err := e.wd.WriteVars(after); err != nil {
		return err
	}
	r.mobileStep, r.installLabel = true, " (the mobile service)"
	_, stop, err := r.installRoot(ctx, e.c, e.t, e.wd, e.lc, e.spec)
	r.mobileStep = false
	if err == nil && (stop || !r.rootApplied && !r.rootPlanEmpty) {
		err = errors.New("its plan was not applied")
	}
	if err != nil {
		return errors.Join(err, e.wd.WriteVars(before))
	}
	if r.rootApplied {
		fmt.Fprintf(r.w, "deployed the mobile service %s, a public address people sign in to\n", tf.MobileServiceName)
	}
	return nil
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

// publicRefused reports Google's refusal of an allUsers binding by a policy of the
// organisation (constraints/iam.allowedPolicyMemberDomains, and
// iam.managed.allowedPolicyMembers after it), which terraform may wrap over several
// lines. Another constraint's refusal is not one.
func publicRefused(err error) bool {
	c := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "│", " ")), " "))
	return strings.Contains(c, "permitted customer") || strings.Contains(c, "allowedpolicymember")
}

// signInWorks reports whether `fugaro login` can sign a person in now: anyone may call
// the service, and an update completed its deployment. An error is no answer.
func signInWorks(ctx context.Context, lc *localcfg.Config) (bool, error) {
	if public, err := mobileServicePublic(ctx, lc); err != nil || !public {
		return false, err
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return false, err
	}
	s, err := readMobileSwitch(ctx, db)
	if err != nil && !errors.Is(err, errMobileSwitchValue) {
		return false, err
	}
	return s.serving && s.signIn, nil
}

// mobileServicePublic reports whether anyone may call the public service now, as
// Cloud Run's own policy says. An error is no answer, and never a refusal.
func mobileServicePublic(ctx context.Context, lc *localcfg.Config) (bool, error) {
	if lc.Endpoints.NoAuth && lc.Endpoints.Run == "" {
		return false, errors.New("this configuration names no Cloud Run endpoint")
	}
	svc, err := runapi.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Run)...)
	if err != nil {
		return false, err
	}
	name := fmt.Sprintf("projects/%s/locations/%s/services/%s", lc.GCPProject, lc.Region, tf.MobileServiceName)
	pol, err := svc.Projects.Locations.Services.GetIamPolicy(name).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	public, _ := invokerGranted(bindingsOf(pol.Bindings, runBindingFields), "allUsers")
	return public, nil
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

// computerDeployment puts in node what a computer's sign-in reads: the published
// project config and the private services it names. `fugaro login` checks its tokens
// against the addresses in that config, so both come from the one document.
func (e *initEngine) computerDeployment(ctx context.Context, node map[string]any) error {
	pub, _, config, found, err := readAgentView(ctx, e.lc)
	if err != nil {
		return fmt.Errorf("the published project config could not be read: %w", err)
	}
	if !found {
		return errors.New("the project config is not published")
	}
	if named, err := pairMobileEndpoint(pub); err != nil || named != node["endpoint"] {
		return errors.New("the published project config does not name this installation's credentials service")
	}
	services := []any{pub.CredentialsService.URL}
	if pub.Intake != nil && pub.Intake.URL != "" {
		services = append(services, pub.Intake.URL)
	}
	node["services"], node["config"] = services, string(config)
	return nil
}

// publishComputerDeployment completes the node for `fugaro login`, which only a
// service that runs and can sign may have: an operator nobody granted anything relies
// on it (signInServes). A document that cannot be used leaves the pair already there.
func (e *initEngine) publishComputerDeployment(ctx context.Context, db *rtdb.Client) error {
	node := map[string]any{}
	etag, _, err := db.GetETag(ctx, mobileDeploymentPath, &node)
	if err != nil {
		return err
	}
	next := maps.Clone(node)
	delete(next, mobileSignerUnproven)
	if err := e.computerDeployment(ctx, next); err != nil || reflect.DeepEqual(node, next) {
		return err
	}
	return db.PutIfMatch(ctx, mobileDeploymentPath, etag, next)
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
	next["gcp_project"], next["region"] = e.lc.GCPProject, e.lc.Region
	if node["endpoint"] != facts.Endpoint {
		// They name the address that was.
		delete(next, "services")
		delete(next, "config")
	}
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
