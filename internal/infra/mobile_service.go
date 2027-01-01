package infra

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// The mobile service's keys in the installation root's tfvars. None is the
// spec's, so every rewrite of the document carries them (CarriedMobileService)
// and every plan settles them against the state first (SettleMobileService).
const (
	// MobileServiceKey is whether the service's own apply has run. An older release
	// kept the phone-access switch in it, so a false there is still read as one.
	MobileServiceKey    = "enable_mobile_service"
	mobileServiceHeld   = "mobile_service_held"
	mobileServiceConfig = "mobile_service_config"
	mobileDatabaseKept  = "mobile_database_kept"
	// mobileAttempt is the config's count of tries beyond the first, and the label of
	// the service's template that holds it. The blocks of attemptServices have the same.
	mobileAttempt      = "attempt"
	mobileAttemptLabel = "fugaro_attempt"
)

var mobileServiceKeys = []string{MobileServiceKey, mobileServiceHeld, mobileServiceConfig, mobileDatabaseKept}

// MobileDatabaseAddress is the database role an earlier release gave the public
// service's account. It bypasses the rules, so nothing creates it again.
const MobileDatabaseAddress = "module.installation.google_project_iam_member.mobile_database[0]"

const credentialsServiceAddress = "module.installation.google_cloud_run_v2_service.credentials[0]"

// mobileParts are the names of var.mobile_service_held and the resource each
// one is.
var mobileParts = map[string]string{
	"account": "module.installation.google_service_account.mobile[0]",
	"service": "module.installation.google_cloud_run_v2_service.mobile[0]",
	"public":  "module.installation.google_cloud_run_v2_service_iam_member.mobile_public[0]",
	"ring":    mailboxRingAddress,
	"key":     mailboxKeyAddress,
	"role":    "module.installation.google_project_iam_custom_role.mailbox_signer[0]",
}

// CarriedMobileService is CarriedVoiceService for the mobile service's keys:
// each is kept exactly as the previous document had it, present or absent, so
// an explicit false survives a run's rewrite.
func CarriedMobileService(vars, prev []byte) ([]byte, error) {
	if prev == nil {
		return vars, nil
	}
	previous, err := varsDoc(prev)
	if err != nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json is not readable: %w", err)
	}
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json is not readable: %w", err)
	}
	changed := false
	for _, k := range mobileServiceKeys {
		val, ok := previous[k]
		if _, stale := doc[k]; stale && !ok {
			delete(doc, k)
			changed = true
		}
		if ok {
			doc[k], changed = val, true
		}
	}
	if !changed {
		return vars, nil
	}
	return sortedJSON(doc)
}

// MobileServiceSwitch is what vars record at MobileServiceKey, nil for nothing.
func MobileServiceSwitch(vars []byte) (*bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	if on, recorded := doc[MobileServiceKey].(bool); recorded {
		return &on, nil
	}
	return nil, nil
}

// MobileServiceRecorded reports whether vars say anything of the service, which only
// the state can confirm.
func MobileServiceRecorded(vars []byte) (bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(mobileServiceKeys, func(k string) bool { return doc[k] != nil }), nil
}

// MobileServicePublic reports whether the state holds the service and its public
// access.
func MobileServicePublic(state *tf.State) bool {
	held := state.Addresses()
	return slices.Contains(held, mobileParts["service"]) && slices.Contains(held, mobileParts["public"])
}

// MobileServiceDeployed reports whether vars are those of a service whose own
// apply finished.
func MobileServiceDeployed(vars []byte) (bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return false, err
	}
	on, _ := doc[MobileServiceKey].(bool)
	_, held := doc[mobileServiceHeld]
	return on && !held, nil
}

func mobileHeld(doc map[string]any) []string {
	var out []string
	list, _ := doc[mobileServiceHeld].([]any)
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// WithoutMobilePublic is state's addresses less the service's public binding, for a
// binding the cloud no longer holds: a plan that kept it would create it again.
func WithoutMobilePublic(state []string) []string {
	return slices.DeleteFunc(slices.Clone(state), func(a string) bool { return a == mobileParts["public"] })
}

// SetMobileServiceOn returns vars with the mobile service switched on, running
// what the credentials service's block now says, at the attempt it is at. apiKey is
// the Firebase web API key it reaches the database with.
func SetMobileServiceOn(vars []byte, apiKey string) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	cs, _ := doc["credentials_service"].(map[string]any)
	if cs == nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json carries no credentials service")
	}
	config := map[string]any{"firebase_api_key": apiKey}
	for _, k := range []string{"image", "firebase_project", "rtdb_url", "url", "job_accounts", "implicit_admins"} {
		if v, ok := cs[k]; ok && v != nil {
			config[k] = v
		}
	}
	if was, _ := doc[mobileServiceConfig].(map[string]any); was[mobileAttempt] != nil {
		config[mobileAttempt] = was[mobileAttempt]
	}
	doc[MobileServiceKey], doc[mobileServiceConfig] = true, config
	delete(doc, mobileServiceHeld)
	return sortedJSON(doc)
}

// NextMobileAttempt returns vars with a try more at the same config, which makes
// Cloud Run start a new revision of it.
func NextMobileAttempt(vars []byte) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	config, _ := doc[mobileServiceConfig].(map[string]any)
	if config == nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json carries no %s", mobileServiceConfig)
	}
	tried, _ := config[mobileAttempt].(json.Number)
	n, _ := tried.Int64()
	config[mobileAttempt] = n + 1
	return sortedJSON(doc)
}

// runningTemplate is the template the state's Cloud Run service at addr has, and its
// container; both nil where the state holds none.
func runningTemplate(state *tf.State, addr string) (template, container map[string]any) {
	first := func(v any) map[string]any {
		list, _ := v.([]any)
		if len(list) == 0 {
			return nil
		}
		m, _ := list[0].(map[string]any)
		return m
	}
	template = first(state.Attributes(addr)["template"])
	return template, first(template["containers"])
}

// runningAttempt is the attempt template's label records, 0 for none.
func runningAttempt(template map[string]any) int64 {
	labels, _ := template["labels"].(map[string]any)
	label, _ := labels[mobileAttemptLabel].(string)
	n, _ := strconv.ParseInt(label, 10, 64)
	return n
}

// attemptServices are the variables of the services that record an attempt beside the
// image, each with the state's address of its service.
var attemptServices = map[string]string{
	"credentials_service": credentialsServiceAddress,
	"intake":              "module.installation.google_cloud_run_v2_service.intake[0]",
	"voice_service":       "module.installation.google_cloud_run_v2_service.voice[0]",
	OrchestratorKey:       "module.installation.google_cloud_run_v2_service.orchestrator[0]",
}

// SettleAttempts returns vars with each of attemptServices at the attempt the state's
// own service is at, so that no machine's older tfvars move its revision. again names
// those that get one try more, where the state already holds the image vars name: a
// plan is then empty though that image never started. Any other image makes a revision
// itself, and its service is in moved.
func SettleAttempts(vars []byte, state *tf.State, again []string) (next []byte, moved []string, err error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, nil, err
	}
	settled := false
	for key, addr := range attemptServices {
		svc, _ := doc[key].(map[string]any)
		template, container := runningTemplate(state, addr)
		if svc == nil || template == nil {
			continue
		}
		settled = true
		n := runningAttempt(template)
		if container["image"] != svc["image"] {
			moved = append(moved, key)
		} else if slices.Contains(again, key) {
			n++
		}
		delete(svc, mobileAttempt)
		if n > 0 {
			svc[mobileAttempt] = n
		}
	}
	if !settled {
		return vars, nil, nil
	}
	next, err = sortedJSON(doc)
	return next, moved, err
}

// RunningMobileConfig is mobile_service_config as the state's own service has it,
// nil where the state holds none this release can read. The resource answers and
// not the root's output: an apply that failed still records the output.
func RunningMobileConfig(state *tf.State) json.RawMessage {
	template, container := runningTemplate(state, mobileParts["service"])
	env := map[string]string{}
	list, _ := container["env"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		name, _ := m["name"].(string)
		env[name], _ = m["value"].(string)
	}
	config := map[string]any{"image": container["image"], "firebase_project": env["FUGARO_FIREBASE_PROJECT"],
		"rtdb_url": env["FUGARO_RTDB_URL"], "url": env["FUGARO_CREDENTIALS_SERVICE_URL"]}
	for _, v := range config {
		if s, _ := v.(string); s == "" {
			return nil
		}
	}
	var accounts []map[string]string
	if json.Unmarshal([]byte(env["FUGARO_JOB_ACCOUNTS"]), &accounts) != nil || accounts == nil {
		return nil
	}
	config["job_accounts"] = accounts
	if v := env["FUGARO_IMPLICIT_ADMINS"]; v != "" {
		var admins []string
		if json.Unmarshal([]byte(v), &admins) != nil {
			return nil
		}
		config["implicit_admins"] = admins
	}
	if v := env["FUGARO_FIREBASE_API_KEY"]; v != "" {
		config["firebase_api_key"] = v
	}
	if n := runningAttempt(template); n > 0 {
		config[mobileAttempt] = n
	}
	b, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	return b
}

// KeepMobileDatabase returns vars with the database role an earlier release gave
// the public service kept, or gone, with the address a plan of them deletes. It is
// kept only where the state holds both it and a service that may still need it.
func KeepMobileDatabase(vars []byte, state []string, proven bool) (next []byte, drops []string, err error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, nil, err
	}
	held := slices.Contains(state, MobileDatabaseAddress)
	kept := held && !proven && slices.Contains(state, mobileParts["service"])
	if held && !kept {
		drops = []string{MobileDatabaseAddress}
	}
	if was, _ := doc[mobileDatabaseKept].(bool); was == kept {
		return vars, drops, nil
	}
	delete(doc, mobileDatabaseKept)
	if kept {
		doc[mobileDatabaseKept] = true
	}
	next, err = sortedJSON(doc)
	return next, drops, err
}

// MobileAccountInState reports whether the state holds the service's account.
func MobileAccountInState(state *tf.State) bool {
	return slices.Contains(state.Addresses(), mobileParts["account"])
}

// MobileServiceConfigOf is the mobile_service_config vars record, nil for none.
func MobileServiceConfigOf(vars []byte) (json.RawMessage, error) {
	doc, err := varsDoc(vars)
	if err != nil || doc[mobileServiceConfig] == nil {
		return nil, err
	}
	return json.Marshal(doc[mobileServiceConfig])
}

// SetMobileServiceConfig returns vars with the service running config.
func SetMobileServiceConfig(vars []byte, config json.RawMessage) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	doc[mobileServiceConfig] = config
	return sortedJSON(doc)
}

// MobileConfigImage is the image a mobile_service_config runs, "" for none.
func MobileConfigImage(config json.RawMessage) string {
	var c struct {
		Image string `json:"image"`
	}
	_ = json.Unmarshal(config, &c)
	return c.Image
}

// MailboxKeyImports adopts the consumer's key ring and key, named by their Cloud
// KMS paths, "" for one the cloud does not hold. A retired orchestrator leaves
// both out of the state (OrchestratorRetireForget), and neither name can be used again.
func MailboxKeyImports(state *tf.State, ring, key string) []Import {
	var out []Import
	for addr, id := range map[string]string{mailboxRingAddress: ring, mailboxKeyAddress: key} {
		if id != "" && !slices.Contains(state.Addresses(), addr) {
			out = append(out, Import{To: addr, ID: id})
		}
	}
	return out
}

// MailboxSigners is every member the module lets sign with the consumer's key
// under vars: the resident orchestrator's account, which one that was retired or is
// not yet in vars may still hold, and mailbox_key.tf's mailbox_admin_signers.
func MailboxSigners(vars []byte, project string) ([]string, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	out := []string{"serviceAccount:" + OrchestratorAccountID + "@" + project + ".iam.gserviceaccount.com"}
	operators, _ := doc["operators"].([]any)
	for _, o := range operators {
		if m, _ := o.(string); strings.HasPrefix(m, "user:") || strings.HasPrefix(m, "group:") {
			out = append(out, m)
		}
	}
	return out, nil
}

// MailboxKeyInState reports whether the state holds the ring and the key.
func MailboxKeyInState(state *tf.State) bool {
	held := state.Addresses()
	return slices.Contains(held, mailboxRingAddress) && slices.Contains(held, mailboxKeyAddress)
}

// MobileFacts is what SettleMobileService decides by.
type MobileFacts struct {
	State, Tainted []string
	// Running is what the state's service runs (RunningMobileConfig).
	Running json.RawMessage
	Prior   InstallationOutputs
	// Account creates the service's account before the service, because its signer is
	// granted to it and the service needs that signer to start.
	Account bool
	// OrchestratorStays is a resident orchestrator that keeps the mailbox key.
	OrchestratorStays bool
}

// SettleMobileService is what every apply but the mobile service's own plans
// with: the parts the state holds stay, running what they run, and none but the
// account (MobileFacts.Account) is created, so that service can never fail another step's apply or be moved by
// it. drops are the addresses such a plan deletes: a service whose create did not
// finish, which its next attempt makes again. Nothing else removes the service, an
// off recorded by an older release included.
func SettleMobileService(vars []byte, f MobileFacts) (next []byte, drops []string, err error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, nil, err
	}
	on, recorded := doc[MobileServiceKey].(bool)

	held := []string{}
	for part, addr := range mobileParts {
		if !slices.Contains(f.State, addr) {
			continue
		}
		serves := part == "service" || part == "public"
		if serves && slices.Contains(f.Tainted, mobileParts["service"]) {
			drops = append(drops, addr)
			continue
		}
		held = append(held, part)
	}
	if f.Account && !slices.Contains(held, "account") {
		held = append(held, "account")
	}
	slices.Sort(held)
	slices.Sort(drops)
	whole := len(held) == len(mobileParts)
	if f.OrchestratorStays || !recorded && !MobileServiceInState(f.State) {
		// These three are the orchestrator's: its own block keeps them, or its
		// retirement takes them.
		held = slices.DeleteFunc(held, func(p string) bool { return p == "ring" || p == "key" || p == "role" })
	}

	if _, was := doc[mobileServiceHeld]; !recorded && !was && len(held) == 0 {
		return vars, drops, nil
	}
	delete(doc, mobileServiceHeld)
	if on && !whole || !on && len(held) > 0 {
		doc[mobileServiceHeld] = held
	}
	switch prev := bytes.TrimSpace(f.Prior.MobileServiceConfig); {
	case slices.Contains(held, "service") && f.Running != nil:
		doc[mobileServiceConfig] = f.Running
	case doc[mobileServiceConfig] == nil && len(prev) > 0 && !bytes.Equal(prev, []byte("null")):
		doc[mobileServiceConfig] = json.RawMessage(prev)
	}
	next, err = sortedJSON(doc)
	return next, drops, err
}

// MobileServiceInState reports whether the state holds anything only the mobile
// service has.
func MobileServiceInState(state []string) bool {
	return slices.ContainsFunc(state, func(a string) bool {
		return strings.HasPrefix(a, "module.installation.") && strings.Contains(a, ".mobile")
	})
}

// AllowDeletesAt names the deletes p makes at exactly addrs.
func AllowDeletesAt(p *tf.Plan, addrs []string) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if slices.Equal(rc.Change.Actions, []string{"delete"}) && slices.Contains(addrs, rc.Address) {
			out = append(out, rc.Address)
		}
	}
	return out
}
