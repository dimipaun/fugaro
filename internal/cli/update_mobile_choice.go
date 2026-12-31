package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/googleapis/gax-go/v2/apierror"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// Whether the project runs the public mobile service is its phone-access switch
// (mobile_switch.go). This machine's tfvars only carry what the switch says to the
// apply. Until 0.53.0 the choice was the tfvars', with a separate off in the
// published policy: the first update that finds no switch turns those into one.

// The two places an older release kept an off, deleted once the switch is written.
const (
	oldMobileWantedPath = "config/admin/mobile/service/wanted"
	oldMobilePolicyPath = "config/policy/shared/mobile/enabled"
)

// mobileChoice is a run's reading of the switch, made before its first plan and
// again before the service's own step.
type mobileChoice struct {
	settled bool
	// unread is why the switch could not be read: the run then neither creates
	// nor removes the service.
	unread error
	// wanted is nil where nobody has chosen.
	wanted *bool
	// publish is a wanted taken from an older release, which no switch holds yet.
	publish bool
	etag    string
	// dropped is a true in this machine's tfvars that the switch does not hold.
	dropped bool
	// local is what this machine's tfvars said before the run changed them.
	local *bool
	// running is a public service this run read in the state.
	running bool
	// late is an off that came after the shared plan, which removed nothing.
	late bool
}

// off reports a service the project is known to want off.
func (c mobileChoice) off() bool { return c.unread == nil && c.wanted != nil && !*c.wanted }

// importedMobileChoice is an older release's choice: any off anyone wrote wins, and
// an on counts only where the public service already runs, so an update never opens
// one that nobody chose with the switch.
func importedMobileChoice(running bool, choices ...*bool) *bool {
	for _, c := range choices {
		if c != nil && !*c {
			return c
		}
	}
	if running {
		return &running
	}
	return nil
}

// settleMobileChoice puts the switch in the root's tfvars before anything is
// planned from them. An installation with no database of its own has no switch and
// goes by its tfvars. running is a public service this run read in the state, and
// never what the tfvars say of one: anyone can write those.
func (r *initRun) settleMobileChoice(ctx context.Context, wd *infra.Workdir, lc *localcfg.Config, running bool) error {
	fail := func(err error) error {
		return userErr("settling the mobile service in the installation's %s: %v", infra.VarsFile, err)
	}
	doc, err := wd.Vars()
	if err != nil {
		return fail(err)
	}
	local, err := infra.MobileServiceSwitch(doc)
	if err != nil {
		return fail(err)
	}
	c := &r.mobileChoice
	if !c.settled {
		c.local = local
		if lc == nil || rulesUnavailable(lc) != "" {
			return nil
		}
		c.settled = true
		if c.unread = r.readMobileChoice(ctx, lc, local, running); c.unread != nil {
			return nil
		}
	}
	if c.unread != nil {
		return nil
	}
	next, err := infra.SetMobileServiceSwitch(doc, c.wanted)
	if err != nil || bytes.Equal(next, doc) {
		if err != nil {
			return fail(err)
		}
		return nil
	}
	if local != nil && *local {
		if c.wanted == nil {
			c.dropped = true
		} else {
			fmt.Fprintln(r.w, "phone access is off, so this update deletes the public mobile service")
		}
	}
	if err := wd.WriteVars(next); err != nil {
		return fail(err)
	}
	return nil
}

// readMobileChoice reads the switch, or what an older release left where the
// project has none. Any of it that cannot be read fails the whole reading: a missed
// off would leave the service running.
func (r *initRun) readMobileChoice(ctx context.Context, lc *localcfg.Config, local *bool, running bool) error {
	db, err := r.ownMobileDatabase(ctx, lc)
	if err != nil {
		return err
	}
	c := &r.mobileChoice
	s, err := readMobileSwitch(ctx, db)
	if err != nil {
		return err
	}
	c.etag, c.wanted = s.etag, s.chosen
	if c.wanted != nil {
		return nil
	}
	older := []*bool{local, nil, nil}
	for i, path := range []string{oldMobileWantedPath, oldMobilePolicyPath} {
		if _, err := db.Get(ctx, path, &older[i+1]); err != nil {
			return err
		}
	}
	c.wanted = importedMobileChoice(running, older...)
	c.publish = c.wanted != nil
	return nil
}

// landMobileChoice writes the switch an older release's choice became, before the
// apply that acts on it. A failure is a warning: the next update finds it again.
func (r *initRun) landMobileChoice(ctx context.Context, lc *localcfg.Config) {
	c := &r.mobileChoice
	if !c.publish || r.o.planOnly || r.ungatedAgent() {
		return
	}
	db, err := r.ownMobileDatabase(ctx, lc)
	if err == nil {
		err = db.PutIfMatch(ctx, mobilesession.EnabledPath, c.etag, *c.wanted)
	}
	if err != nil {
		r.warn(fmt.Sprintf("the project's phone-access switch was not written: %s", safetext.FieldErr(err)))
		return
	}
	c.publish = false
}

// mobileSwitchBeforeRules writes an on that no switch holds yet, before rules that
// admit a phone only under it. A public service whose switch this run has not read
// is read again here, and the steps after keep the first reading: what they planned
// went by it. A project with no such service is never held.
func (r *initRun) mobileSwitchBeforeRules(ctx context.Context, lc *localcfg.Config) error {
	c := &r.mobileChoice
	held := func(why string) error {
		return remote(errors.New("the security rules were not deployed: the phone-access switch could not be " + why + " first; run `fugaro update` again"))
	}
	if c.running && (!c.settled || c.unread != nil) {
		defer func(first mobileChoice) { r.mobileChoice = first }(*c)
		err := r.readMobileChoice(ctx, lc, c.local, true)
		if errors.Is(err, errMobileSwitchValue) {
			// Phones are refused under it already, and doctor names the repair.
			return nil
		}
		if err != nil {
			r.warn(oneLineCLI("the phone-access switch could not be read: " + err.Error()))
			return held("read")
		}
	}
	if !c.publish || !*c.wanted {
		return nil
	}
	// The installation's own apply may have been left for a later update, and the
	// write with it.
	if r.landMobileChoice(ctx, lc); c.publish {
		return held("written")
	}
	return nil
}

// finishMobileChoice deletes what older releases kept beside the switch, and
// records a service the update removed. It runs after the applies: a mobile service
// of 0.52.0 still obeys the policy's own off until it is gone.
func (e *initEngine) finishMobileChoice(ctx context.Context) {
	c := e.r.mobileChoice
	if e.mobileTailHeld() || e.r.declined != "" || !c.settled || c.unread != nil || c.publish {
		return
	}
	if c.dropped && c.wanted == nil {
		fmt.Fprintf(e.r.w, "%s no longer starts the mobile service: fugaro settings set %s true\n", infra.MobileServiceKey, mobileEnabledKey)
	}
	err := func() error {
		db, err := e.r.ownMobileDatabase(ctx, e.lc)
		if err != nil {
			return err
		}
		for _, path := range []string{oldMobileWantedPath, oldMobilePolicyPath} {
			var old json.RawMessage
			etag, found, err := db.GetETag(ctx, path, &old)
			if err == nil && found {
				err = db.PutIfMatch(ctx, path, etag, nil)
			}
			if err != nil {
				return err
			}
		}
		if !c.off() || c.late {
			return nil
		}
		return setMobileServing(ctx, db, false)
	}()
	if err != nil {
		e.r.warn(oneLineCLI("the records of an older phone-access choice were not deleted: " + err.Error()))
	}
}

// setMobileServing records on the deployment node whether the service runs, for a
// reader that compares it with the switch. An installation that never deployed it
// has no node, and gets none.
func setMobileServing(ctx context.Context, db *rtdb.Client, on bool) error {
	node := map[string]any{}
	etag, found, err := db.GetETag(ctx, mobileDeploymentPath, &node)
	if err != nil || !found || node["serving"] == on {
		return err
	}
	node["serving"] = on
	return db.PutIfMatch(ctx, mobileDeploymentPath, etag, node)
}

// ungatedAgent reports an agent's session on a project that is not managed.
func (r *initRun) ungatedAgent() bool {
	return agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway()
}

// keepNewerMobile returns the installation's tfvars doc with the service running
// config where that is a later release's than the one doc would deploy: a machine
// a release behind leaves the service where the newer one put it.
func keepNewerMobile(doc []byte, config json.RawMessage) ([]byte, bool, error) {
	mine, err := infra.MobileServiceConfigOf(doc)
	if err != nil {
		return nil, false, err
	}
	release := func(c json.RawMessage) string {
		return infra.CredentialsServiceImageRelease(infra.MobileConfigImage(c))
	}
	if release(config) == "" || !newer(release(config), release(mine)) {
		return doc, false, nil
	}
	next, err := infra.SetMobileServiceConfig(doc, config)
	return next, true, err
}

// cloudMailboxKey is what Cloud KMS holds of the consumer's key ring and key,
// their resource names "" where it holds none.
type cloudMailboxKey struct {
	ring, key string
	about     *kmspb.CryptoKey
	// version is the one the consumer signs with, nil where the key has none.
	version *kmspb.CryptoKeyVersion
	// lostVersion is a key with no version 1 and a later one: version 1 was
	// deleted, and Cloud KMS never gives its number again.
	lostVersion bool
	// grants are the ring's own and the key's: a ring's reach its keys.
	grants []mailboxGrant
}

type mailboxGrant struct {
	on, role, member string
	conditional      bool
}

// mailboxKeyInCloud reads the consumer's key ring and key, and who may use them.
// A variable because no test reaches a real key ring.
var mailboxKeyInCloud = func(ctx context.Context, lc *localcfg.Config) (cloudMailboxKey, error) {
	client, err := kms.NewKeyManagementClient(ctx, mailboxKMSOptions(lc)...)
	if err != nil {
		return cloudMailboxKey{}, err
	}
	defer client.Close()
	// A project whose Cloud KMS API is still off holds neither.
	absent := func(err error) bool {
		var api *apierror.APIError
		return status.Code(err) == codes.NotFound || errors.As(err, &api) && api.Reason() == "SERVICE_DISABLED"
	}
	var k cloudMailboxKey
	readGrants := func(on, path string) error {
		policy, err := client.ResourceIAM(path).V3().Policy(ctx)
		if err != nil {
			return fmt.Errorf("who may use %s: %w", on, err)
		}
		for _, b := range policy.Bindings {
			for _, m := range b.GetMembers() {
				k.grants = append(k.grants, mailboxGrant{on: on, role: b.GetRole(), member: m, conditional: b.GetCondition() != nil})
			}
		}
		return nil
	}
	path := mailbox.ConsumerKeyRingPath(lc.GCPProject, lc.Region)
	if _, err := client.GetKeyRing(ctx, &kmspb.GetKeyRingRequest{Name: path}); absent(err) {
		return cloudMailboxKey{}, nil
	} else if err != nil {
		return cloudMailboxKey{}, err
	}
	k.ring = path
	if err := readGrants("key ring "+mailbox.ConsumerKeyRingName, path); err != nil {
		return cloudMailboxKey{}, err
	}
	path = mailbox.ConsumerCryptoKeyPath(lc.GCPProject, lc.Region)
	if k.about, err = client.GetCryptoKey(ctx, &kmspb.GetCryptoKeyRequest{Name: path}); absent(err) {
		return k, nil
	} else if err != nil {
		return cloudMailboxKey{}, err
	}
	k.key = path
	if err := readGrants("key "+mailbox.ConsumerCryptoKeyName, path); err != nil {
		return cloudMailboxKey{}, err
	}
	k.version, err = client.GetCryptoKeyVersion(ctx, &kmspb.GetCryptoKeyVersionRequest{Name: mailbox.ConsumerCryptoKeyVersionPath(lc.GCPProject, lc.Region)})
	if absent(err) {
		k.version = nil
		k.lostVersion, err = hasKeyVersions(ctx, client, path)
	}
	if err != nil {
		return cloudMailboxKey{}, err
	}
	return k, nil
}

// hasKeyVersions is whether the key holds a version of any number.
func hasKeyVersions(ctx context.Context, client *kms.KeyManagementClient, key string) (bool, error) {
	_, err := client.ListCryptoKeyVersions(ctx, &kmspb.ListCryptoKeyVersionsRequest{Parent: key, PageSize: 1}).Next()
	if errors.Is(err, iterator.Done) {
		return false, nil
	}
	return err == nil, err
}

// mailboxKeyTimeout bounds that whole read: the library retries the two policy
// reads for as long as Cloud KMS is unavailable.
var mailboxKeyTimeout = time.Minute

// mailboxKeyWrong is a key that was read and is not the installation's to adopt,
// which trying again does not change.
type mailboxKeyWrong struct{ why string }

func (e *mailboxKeyWrong) Error() string { return e.why }

// adoptMailboxKey has the service's own apply import the consumer's key where the
// state does not hold it: a retired orchestrator left it out, an update was cut off
// after creating it, or the state was lost. Cloud KMS deletes neither the ring nor
// the key, so creating them again fails at every update.
func (r *initRun) adoptMailboxKey(ctx context.Context, st *tf.State, wd *infra.Workdir, lc *localcfg.Config, im *infra.Imports) error {
	if infra.MailboxKeyInState(st) {
		return nil
	}
	kctx, cancel := context.WithTimeout(ctx, mailboxKeyTimeout)
	defer cancel()
	k, err := mailboxKeyInCloud(kctx, lc)
	if err != nil {
		if errors.Is(kctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("Cloud KMS did not answer in %s", mailboxKeyTimeout)
		}
		// Never adopted unread: the state then holds the key, and no later update
		// looks at it again. Only the service's own step waits.
		return remote(fmt.Errorf("reading the phones' signing key: %w", err))
	}
	if why := r.mailboxKeyUnusable(k); why != "" {
		return &mailboxKeyWrong{why}
	}
	if err := r.checkMailboxGrants(ctx, wd, lc, k.grants); err != nil {
		return err
	}
	if k.key != "" {
		if err := r.checkMailboxRecord(ctx, lc); err != nil {
			return err
		}
	}
	im.List = append(im.List, infra.MailboxKeyImports(st, k.ring, k.key)...)
	return infra.WriteImports(wd.Root, *im)
}

// mailboxKeyUnusable is why the key can never be the consumer's, "" where it can.
// What cannot be changed on a key, whose name is not used again either, leaves one
// way out: to run without phones.
func (r *initRun) mailboxKeyUnusable(k cloudMailboxKey) string {
	if k.key == "" {
		return ""
	}
	const name = "key " + mailbox.ConsumerCryptoKeyName
	has := ""
	switch v := k.version; {
	case k.about.GetPurpose() != kmspb.CryptoKey_ASYMMETRIC_SIGN:
		has = "has purpose " + k.about.GetPurpose().String()
	case k.about.GetImportOnly() || v.GetImportJob() != "":
		// Whoever imported the private half may still hold it.
		has = "was imported"
	case k.lostVersion:
		has = "lost its version 1"
	case v == nil:
		return name + " has no version 1: create it in Cloud KMS as EC_SIGN_ED25519, then update"
	case v.GetState() == kmspb.CryptoKeyVersion_DESTROYED:
		has = "has a destroyed version 1"
	case v.GetState() == kmspb.CryptoKeyVersion_DESTROY_SCHEDULED:
		return name + "'s version 1 is scheduled for destruction: restore and enable it in Cloud KMS, then update"
	case v.GetState() == kmspb.CryptoKeyVersion_DISABLED:
		return name + "'s version 1 is disabled: enable it in Cloud KMS, then update"
	case v.GetAlgorithm() != kmspb.CryptoKeyVersion_EC_SIGN_ED25519:
		has = "has algorithm " + v.GetAlgorithm().String()
	case v.GetProtectionLevel() != kmspb.ProtectionLevel_SOFTWARE:
		has = "has protection level " + v.GetProtectionLevel().String()
	default:
		return ""
	}
	return fmt.Sprintf("%s %s: %s settings set %s false%s", name, has, selfCommand(), mobileEnabledKey, r.projectWords())
}

// checkMailboxGrants refuses a key that anyone but Fugaro's own signers may use. A
// signer whose removal is recorded is a row an update had not yet deleted: the state
// that named it is gone, so no later one will, and the owner is told.
func (r *initRun) checkMailboxGrants(ctx context.Context, wd *infra.Workdir, lc *localcfg.Config, grants []mailboxGrant) error {
	vars, err := wd.Vars()
	if err != nil {
		return err
	}
	signers, err := infra.MailboxSigners(vars, lc.GCPProject)
	if err != nil {
		return err
	}
	role := "projects/" + lc.GCPProject + "/roles/" + tf.MailboxSignerRole
	for _, g := range grants {
		// IAM renames the row of a deleted account to deleted:<member>?uid=<id>.
		member := g.member
		if m, ok := strings.CutPrefix(member, "deleted:"); ok {
			member, _, _ = strings.Cut(m, "?uid=")
		}
		ours := g.role == role && !g.conditional
		if ours && RemovalRecorded(signers, member) {
			continue
		}
		if ours && isUserMember(member) {
			removed, err := recordedRemovals(ctx, lc)
			if err != nil {
				return fmt.Errorf("%s holds %s, and the removal record is unreadable: %w", safetext.Field(member), g.on, err)
			}
			if RemovalRecorded(removed, member) {
				r.warn(fmt.Sprintf("%s was removed but may still sign answers to phones: remove them from %s in Cloud KMS", safetext.Field(member), g.on))
				continue
			}
		}
		return &mailboxKeyWrong{fmt.Sprintf("unexpected %s (%s) on KMS %s: remove it, then update",
			safetext.Field(g.member), safetext.Field(g.role[strings.LastIndex(g.role, "/")+1:]), g.on)}
	}
	return nil
}

// checkMailboxRecord refuses a key other than the one the installation published
// for its phones. No record is no fault: it is written after the apply that creates
// the key, and never for an orchestrator alone. One that cannot be read or compared
// costs a warning: the key is sound and nobody else may use it, so at worst phones
// pair again.
func (r *initRun) checkMailboxRecord(ctx context.Context, lc *localcfg.Config) error {
	have, found, err := func() (key []byte, found bool, err error) {
		db, err := r.ownMobileDatabase(ctx, lc)
		if err != nil {
			return nil, false, err
		}
		var raw json.RawMessage
		if _, found, err = db.GetETag(ctx, mailbox.ConsumerKeyNodePath, &raw); err != nil || !found {
			return nil, false, err
		}
		var node mailbox.ConsumerKeyNode
		if err := json.Unmarshal(raw, &node); err != nil {
			return nil, false, err
		}
		if node.V != mailbox.ConsumerKeyNodeVersion {
			return nil, false, fmt.Errorf("%s is version %d", mailbox.ConsumerKeyNodePath, node.V)
		}
		key, err = mailbox.DecodeConsumerPublicKey(node.PublicKey)
		return key, true, err
	}()
	if err == nil && !found {
		return nil
	}
	var key []byte
	if err == nil {
		key, err = consumerPublicKey(ctx, lc)
	}
	if err != nil {
		r.warn(oneLineCLI("the phones' signing key was not compared with its record: " + err.Error()))
		return nil
	}
	if !bytes.Equal(have, key) {
		return &mailboxKeyWrong{fmt.Sprintf("%s is not Cloud KMS's key: delete that record, update, pair phones again",
			mailbox.ConsumerKeyNodePath)}
	}
	return nil
}
