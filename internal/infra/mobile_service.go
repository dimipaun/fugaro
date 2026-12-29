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
	// MobileServiceKey is the switch, the owner's: no run changes a recorded one.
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

// MobileServiceWanted reports whether an installation with these vars runs the
// mobile service: the recorded switch, or, where none is recorded here, a public
// service the state already holds, which another machine switched on. byDefault
// answers for an installation with neither.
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
	for _, k := range []string{"image", "firebase_project", "rtdb_url", "url", "job_accounts"} {
		if v, ok := cs[k]; ok && v != nil {
			config[k] = v
		}
	}
	doc[MobileServiceKey], doc[mobileServiceConfig] = true, config
	delete(doc, mobileServiceHeld)
	return sortedJSON(doc)
}

// SettleMobileService is what every apply but the mobile service's own plans
// with: the parts the state holds stay, and none is created, so that service
// can never fail another step's apply. The switch is left as it was found. drops
// are the addresses such a plan deletes: a service whose create did not finish,
// which its next attempt makes again, and the public service of an owner who
// recorded it off. The key and the account of that owner stay: the key refuses
// its own delete.
func SettleMobileService(vars []byte, state, tainted []string, prior InstallationOutputs, orchestratorStays bool) (next []byte, drops []string, err error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, nil, err
	}
	on, recorded := doc[MobileServiceKey].(bool)
	off := recorded && !on

	held := []string{}
	for part, addr := range mobileParts {
		if !slices.Contains(state, addr) {
			continue
		}
		if (part == "service" || part == "public") && (off || slices.Contains(tainted, mobileParts["service"])) {
			drops = append(drops, addr)
			continue
		}
		held = append(held, part)
	}
	slices.Sort(held)
	slices.Sort(drops)
	whole := len(held) == len(mobileParts)
	if orchestratorStays || !recorded && !MobileServiceInState(state) {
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
	if prev := bytes.TrimSpace(prior.MobileServiceConfig); doc[mobileServiceConfig] == nil && len(prev) > 0 && !bytes.Equal(prev, []byte("null")) {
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
