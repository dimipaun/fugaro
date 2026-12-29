package cli

import (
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
	"os"
	"reflect"
	"strings"

	kms "cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// `fugaro update` converging an installation to identity pairing (D2795, UP1 of
// docs/mobile-identity-pairing): the public mobile service and its signer, the
// consumer's published key, and the MAC keys no phone uses any more.
//
// The order is the service's own: it reads its deployment node before it
// listens, so the node is published first and the switch written after, in the
// credentials-service stage's one apply. The Firebase root then grants the
// account that apply created (finishServices). A run in flight calls none of it.

// The two tail steps, by the names the run prints.
const (
	consumerKeyStep = "Publishing the phones' reply key"
	macSweepStep    = "Retiring unused phone keys"
)

// mobileVerdict is orchestratorVerdict for the mobile service: whether this run
// switches it on, and when it does not, why. A recorded switch, off included,
// is neither.
func (e *initEngine) mobileVerdict(doc []byte, image string) (write bool, why string) {
	if doc == nil {
		return false, ""
	}
	if recorded, err := infra.MobileServiceRecorded(doc); err != nil || recorded {
		return false, ""
	}
	if credentialsImageStale(releaseVersion(), image) {
		return false, "the credentials service still runs an earlier release"
	}
	if _, err := e.mobileDeploymentFacts(doc); err != nil {
		return false, oneLineCLI(err.Error())
	}
	return true, ""
}

// mobileLeftOff is what a skipped credentials-service stage adds to its line.
func (e *initEngine) mobileLeftOff(doc []byte, image string) string {
	if _, why := e.mobileVerdict(doc, image); why != "" {
		return "; the mobile service is left off: " + why
	}
	return ""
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

// ensureMobileService publishes the deployment node and switches the service on
// in the installation root's tfvars, for the apply that follows. It answers
// whether it wrote the switch, which mobileApplied settles after that apply.
func (e *initEngine) ensureMobileService(ctx context.Context) (bool, error) {
	doc, image, err := e.recordedCredentialsImage()
	if err != nil || doc == nil {
		return false, err
	}
	write, why := e.mobileVerdict(doc, image)
	if why != "" {
		fmt.Fprintf(e.r.w, "the mobile service is left off: %s\n", why)
	}
	on, err := infra.MobileServiceOn(doc)
	if err != nil {
		return false, userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if !write && !on {
		return false, nil
	}
	if !e.r.o.planOnly {
		if err := e.publishMobileDeployment(ctx, doc); err != nil {
			e.r.warn(fmt.Sprintf("the mobile service's deployment node was not published: %s", safetext.FieldErr(err)))
			return false, nil
		}
	}
	if on {
		return false, nil
	}
	if doc, err = infra.SetMobileServiceOn(doc); err != nil {
		return false, userErr("setting the mobile service in the installation's %s: %v", infra.VarsFile, err)
	}
	if err := e.wd.WriteVars(doc); err != nil {
		return false, userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	fmt.Fprintf(e.r.w, "adds the mobile service %s: a public address that pairs phones; it signs as %s only\n", tf.MobileServiceName, tf.DeviceSignerAccountID)
	return true, nil
}

// mobileApplied is orchestratorApplied for the switch: one no apply carried is
// taken back out, so the tfvars never claim a service nobody created.
func (e *initEngine) mobileApplied(wrote bool, runErr error) error {
	if !wrote || e.r.rootApplied || e.r.rootPlanEmpty {
		return runErr
	}
	undo := func() error {
		doc, err := e.wd.Vars()
		if err != nil || len(doc) == 0 {
			return err
		}
		if doc, err = infra.UnsetMobileService(doc); err != nil {
			return err
		}
		return e.wd.WriteVars(doc)
	}
	if err := undo(); err != nil {
		return errors.Join(runErr, userErr("removing the mobile service from the installation's %s: %v", infra.VarsFile, err))
	}
	return runErr
}

// ownMobileDatabase is the installation's database, opened only when it is
// provably this installation's.
func (e *initEngine) ownMobileDatabase(ctx context.Context) (*rtdb.Client, error) {
	lc, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return nil, err
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "nothing for phones is written there", e.r.o.doorProgram()); why != "" {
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
	db, err := e.ownMobileDatabase(ctx)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	etag, found, err := db.GetETag(ctx, mobileDeploymentPath, &raw)
	if err != nil {
		return err
	}
	node := map[string]any{}
	if found {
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

// mobileTailHeld reports whether the two tail steps stay out of this run: a
// setup, a plan, no database, or an agent's session, which destroys no key and
// deployed no service.
func (e *initEngine) mobileTailHeld() bool {
	r := e.r
	return r.o.doorName() != updateDoor.name || r.o.planOnly || rulesUnavailable(e.lc) != "" ||
		(agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway())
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
	if on, err := infra.MobileServiceOn(doc); err != nil || !on {
		return
	}
	db, err := e.ownMobileDatabase(ctx)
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
	if e.mobileTailHeld() {
		return
	}
	db, err := e.ownMobileDatabase(ctx)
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
