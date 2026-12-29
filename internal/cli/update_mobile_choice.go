package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/googleapis/gax-go/v2/apierror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// Whether the project runs the public mobile service is one fact of the project,
// and an owner records it in one machine's tfvars. It is shared as a bool in the
// installation's database, which every updater already reads and writes, so an
// off holds on every machine. This machine also keeps the value it last agreed
// on, beside its tfvars: a switch that differs from it is one its owner edited
// since, and one that does not is only a copy.

// mobileWantedPath is the project's shared record: true, false, or absent for
// nobody having chosen. No client reads config/admin; an updater does by IAM.
const mobileWantedPath = "config/admin/mobile/service/wanted"

// mobileAgreedFile is this machine's last agreed value, in the installation's
// workdir and so exactly as old as the tfvars it is compared with.
const mobileAgreedFile = "mobile-service-agreed.json"

// mobileChoice is a run's reading of the record, made before its first plan and
// again before the service's own step.
type mobileChoice struct {
	settled bool
	// unread is why the record could not be read: the run then neither creates
	// nor removes the service.
	unread error
	// wanted is nil where nobody has chosen.
	wanted *bool
	// publish is a choice of this machine's owner the record does not hold yet.
	publish bool
	etag    string
}

// off reports a service the project is known to want off.
func (c mobileChoice) off() bool { return c.unread == nil && c.wanted != nil && !*c.wanted }

func (c mobileChoice) word() string {
	if *c.wanted {
		return "on"
	}
	return "off"
}

// decideMobileChoice is the one rule: an edit since the last agreement wins, then
// the shared record, then what this machine alone records.
func decideMobileChoice(local, agreed, shared *bool) (wanted *bool, publish bool) {
	edited := local != nil && agreed != nil && *local != *agreed
	firstWord := local != nil && agreed == nil && shared == nil
	if edited || firstWord {
		return local, shared == nil || *shared != *local
	}
	if shared != nil {
		return shared, false
	}
	return local, false
}

// settleMobileChoice puts the project's choice in the root's tfvars before
// anything is planned from them. An installation with no database of its own has
// nowhere to share one and goes by its tfvars.
func (r *initRun) settleMobileChoice(ctx context.Context, wd *infra.Workdir, lc *localcfg.Config) error {
	fail := func(err error) error {
		return userErr("settling the mobile service in the installation's %s: %v", infra.VarsFile, err)
	}
	doc, err := wd.Vars()
	if err != nil {
		return fail(err)
	}
	c := &r.mobileChoice
	agreedPath := filepath.Join(wd.Dir, mobileAgreedFile)
	if !c.settled {
		if lc == nil || rulesUnavailable(lc) != "" {
			return nil
		}
		local, err := infra.MobileServiceSwitch(doc)
		if err != nil {
			return fail(err)
		}
		c.settled = true
		shared, etag, err := r.sharedMobileChoice(ctx, lc)
		if err != nil {
			c.unread = err
			return nil
		}
		agreed := readMobileAgreed(agreedPath)
		c.etag = etag
		c.wanted, c.publish = decideMobileChoice(local, agreed, shared)
		if agreed == nil && local != nil && *local != *c.wanted {
			r.warn(fmt.Sprintf("the project's mobile service is %s, so this machine's %s: %t was replaced; set it again to change it for all",
				c.word(), infra.MobileServiceKey, *local))
		}
	}
	if c.wanted == nil {
		return nil
	}
	next, err := infra.SetMobileServiceSwitch(doc, *c.wanted)
	if err != nil {
		return fail(err)
	}
	if !bytes.Equal(next, doc) {
		if err := wd.WriteVars(next); err != nil {
			return fail(err)
		}
	}
	// A choice still to publish is agreed on once it is.
	if !c.publish {
		if err := writeMobileAgreed(agreedPath, *c.wanted); err != nil {
			return fail(err)
		}
	}
	return nil
}

// sharedMobileChoice reads the project's record, nil for none.
func (r *initRun) sharedMobileChoice(ctx context.Context, lc *localcfg.Config) (*bool, string, error) {
	db, err := r.ownMobileDatabase(ctx, lc)
	if err != nil {
		return nil, "", err
	}
	var raw json.RawMessage
	etag, found, err := db.GetETag(ctx, mobileWantedPath, &raw)
	if err != nil || !found {
		return nil, etag, err
	}
	var on *bool
	if err := json.Unmarshal(raw, &on); err != nil {
		return nil, "", fmt.Errorf("%s is not true or false", mobileWantedPath)
	}
	return on, etag, nil
}

// landMobileChoice publishes this machine's own choice, before the apply that
// acts on it so that no other machine undoes that apply meanwhile. A failure is a
// warning: the next update finds the same edit.
func (r *initRun) landMobileChoice(ctx context.Context, wd *infra.Workdir, lc *localcfg.Config) {
	c := &r.mobileChoice
	if !c.publish || r.o.planOnly || r.ungatedAgent() {
		return
	}
	c.publish = false
	db, err := r.ownMobileDatabase(ctx, lc)
	if err == nil {
		err = db.PutIfMatch(ctx, mobileWantedPath, c.etag, *c.wanted)
	}
	if err == nil {
		err = writeMobileAgreed(filepath.Join(wd.Dir, mobileAgreedFile), *c.wanted)
	}
	if err != nil {
		r.warn(fmt.Sprintf("turning the mobile service %s was not shared with other machines; the next update tries again: %s", c.word(), safetext.FieldErr(err)))
	}
}

// ungatedAgent reports an agent's session on a project that is not managed.
func (r *initRun) ungatedAgent() bool {
	return agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway()
}

// readMobileAgreed is the value at path, nil for none: a file nobody can read is
// a machine that has agreed on nothing yet.
func readMobileAgreed(path string) *bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var on *bool
	if json.Unmarshal(b, &on) != nil {
		return nil
	}
	return on
}

func writeMobileAgreed(path string, on bool) error {
	if have := readMobileAgreed(path); have != nil && *have == on {
		return nil
	}
	return writeFileAtomic(path, fmt.Appendln(nil, on))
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

// mailboxKeyInCloud reads which of the consumer's key ring and key Cloud KMS
// already holds, as their resource names, "" for one it does not. A variable
// because no test reaches a real key ring.
var mailboxKeyInCloud = func(ctx context.Context, lc *localcfg.Config) (ring, key string, err error) {
	client, err := kms.NewKeyManagementClient(ctx, mailboxKMSOptions(lc)...)
	if err != nil {
		return "", "", err
	}
	defer client.Close()
	// A project whose Cloud KMS API is still off holds neither.
	absent := func(err error) bool {
		var api *apierror.APIError
		return status.Code(err) == codes.NotFound || errors.As(err, &api) && api.Reason() == "SERVICE_DISABLED"
	}
	path := mailbox.ConsumerKeyRingPath(lc.GCPProject, lc.Region)
	if _, err := client.GetKeyRing(ctx, &kmspb.GetKeyRingRequest{Name: path}); absent(err) {
		return "", "", nil
	} else if err != nil {
		return "", "", err
	}
	ring, path = path, mailbox.ConsumerCryptoKeyPath(lc.GCPProject, lc.Region)
	if _, err := client.GetCryptoKey(ctx, &kmspb.GetCryptoKeyRequest{Name: path}); absent(err) {
		return ring, "", nil
	} else if err != nil {
		return "", "", err
	}
	return ring, path, nil
}

// adoptMailboxKey has the service's own apply import the consumer's key where a
// retired orchestrator left it out of the state: Cloud KMS deletes neither the
// ring nor the key, so creating them again fails at every update.
func (r *initRun) adoptMailboxKey(ctx context.Context, st *tf.State, wd *infra.Workdir, lc *localcfg.Config, im *infra.Imports) error {
	if infra.MailboxKeyInState(st) {
		return nil
	}
	ring, key, err := mailboxKeyInCloud(ctx, lc)
	if err != nil {
		return remote(fmt.Errorf("reading the phones' signing key: %w", err))
	}
	im.List = append(im.List, infra.MailboxKeyImports(st, ring, key)...)
	return infra.WriteImports(wd.Root, *im)
}
