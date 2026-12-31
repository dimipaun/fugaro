package infra

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// The mobile service's keys in the installation root's tfvars. None is the
// spec's, so every rewrite of the document carries them (CarriedMobileService)
// and every plan settles them against the state first (SettleMobileService).
const (
	// MobileServiceKey carries the project's phone-access switch to the apply.
	MobileServiceKey    = "enable_mobile_service"
	mobileServiceHeld   = "mobile_service_held"
	mobileServiceConfig = "mobile_service_config"
)

var mobileServiceKeys = []string{MobileServiceKey, mobileServiceHeld, mobileServiceConfig}

// mobileParts are the names of var.mobile_service_held and the resource each
// one is.
var mobileParts = map[string]string{
	"account":  "module.installation.google_service_account.mobile[0]",
	"database": "module.installation.google_project_iam_member.mobile_database[0]",
	"service":  "module.installation.google_cloud_run_v2_service.mobile[0]",
	"public":   "module.installation.google_cloud_run_v2_service_iam_member.mobile_public[0]",
	"ring":     mailboxRingAddress,
	"key":      mailboxKeyAddress,
	"role":     "module.installation.google_project_iam_custom_role.mailbox_signer[0]",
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

// MobileServiceSwitch is the switch vars record, nil where they record none.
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

// SetMobileServiceSwitch returns vars with the switch at on, or with none where on
// is nil, and vars itself where it already is.
func SetMobileServiceSwitch(vars []byte, on *bool) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	have, recorded := doc[MobileServiceKey].(bool)
	switch {
	case on == nil && !recorded, on != nil && recorded && have == *on:
		return vars, nil
	case on == nil:
		delete(doc, MobileServiceKey)
	default:
		doc[MobileServiceKey] = *on
	}
	return sortedJSON(doc)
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

// MobileServiceWanted reports whether an installation with these vars runs the
// mobile service: the switch, which the update has set to the project's own, or,
// where nobody has chosen, a public service the state already holds. byDefault answers for an installation with neither.
func MobileServiceWanted(vars []byte, byDefault bool) (bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return false, err
	}
	if on, recorded := doc[MobileServiceKey].(bool); recorded {
		return on, nil
	}
	return byDefault || slices.Contains(mobileHeld(doc), "public"), nil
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

// MobileAccountHeld reports whether vars keep the runtime account of a service
// that is not whole.
func MobileAccountHeld(vars []byte) (bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return false, err
	}
	return slices.Contains(mobileHeld(doc), "account"), nil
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

// SetMobileServiceOn returns vars with the mobile service switched on, running
// what the credentials service's block now says.
func SetMobileServiceOn(vars []byte) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	cs, _ := doc["credentials_service"].(map[string]any)
	if cs == nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json carries no credentials service")
	}
	config := map[string]any{}
	for _, k := range []string{"image", "firebase_project", "rtdb_url", "url", "job_accounts", "implicit_admins"} {
		if v, ok := cs[k]; ok && v != nil {
			config[k] = v
		}
	}
	doc[MobileServiceKey], doc[mobileServiceConfig] = true, config
	delete(doc, mobileServiceHeld)
	return sortedJSON(doc)
}

// RunningMobileConfig is mobile_service_config as the state's own service has it,
// nil where the state holds none this release can read. The resource answers and
// not the root's output: an apply that failed still records the output.
func RunningMobileConfig(state *tf.State) json.RawMessage {
	first := func(v any) map[string]any {
		list, _ := v.([]any)
		if len(list) == 0 {
			return nil
		}
		m, _ := list[0].(map[string]any)
		return m
	}
	container := first(first(state.Attributes(mobileParts["service"])["template"])["containers"])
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
	b, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	return b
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
	// OrchestratorStays is a resident orchestrator that keeps the mailbox key.
	OrchestratorStays bool
	// Undecided is a project whose switch could not be read: this
	// machine's own off then removes nothing.
	Undecided bool
}

// SettleMobileService is what every apply but the mobile service's own plans
// with: the parts the state holds stay, running what they run, and none is
// created, so that service can never fail another step's apply or be moved by
// it. The switch is left as it was found. drops are the addresses such a plan
// deletes: a service whose create did not finish, which its next attempt makes
// again, and, where the service is off, the public service and its account's
// database role. The key and the account stay: the key refuses its own delete,
// and grants name the account.
func SettleMobileService(vars []byte, f MobileFacts) (next []byte, drops []string, err error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, nil, err
	}
	on, recorded := doc[MobileServiceKey].(bool)
	off := recorded && !on && !f.Undecided

	held := []string{}
	for part, addr := range mobileParts {
		if !slices.Contains(f.State, addr) {
			continue
		}
		serves := part == "service" || part == "public"
		if off && (serves || part == "database") || serves && slices.Contains(f.Tainted, mobileParts["service"]) {
			drops = append(drops, addr)
			continue
		}
		held = append(held, part)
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
	case off:
		delete(doc, mobileServiceConfig)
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
