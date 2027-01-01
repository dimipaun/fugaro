package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// doctorMobileID is what a project that turns sync on stores in the identity project
// (plan task P6, D2796 — "admins are told clearly what is stored").
const doctorMobileID = "mobile-sync"

// doctorMobileAccessID is a phone-access switch the service does not match yet.
const doctorMobileAccessID = "mobile-access"

// doctorMobileChecks reports the project's phone access: a switch no update has
// applied, one no phone can be judged by, and, where it is on, what the project
// stores in the identity project (D2796), which an admin cannot see from the phone.
// That last line is a measurement: sync on is the default and asks for nothing.
// A project that has not turned phone access on hears nothing.
func doctorMobileChecks(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, p *projectpolicy.Policy) []doctorCheck {
	s, err := readMobileSwitch(ctx, db)
	if err != nil {
		return []doctorCheck{{ID: doctorMobileAccessID, Severity: "warning",
			Problem: fmt.Sprintf("the phone-access switch could not be read, so no new phone can join: %s", safetext.FieldErr(err)),
			Fix:     "fugaro settings set " + mobileEnabledKey + " true, or false"}}
	}
	if s.pending() {
		problem := "phone access is on, but its public mobile service is not running"
		if s.older {
			problem = "phone access is off, but the project's mobile service is an older one that does not read the switch"
		}
		return []doctorCheck{{ID: doctorMobileAccessID, Severity: "warning", Problem: problem, Fix: "run fugaro update"}}
	}
	if !s.on() {
		return nil
	}
	if !p.MobileSync() {
		return []doctorCheck{{ID: doctorMobileID, OK: true, Severity: "info",
			Problem: fmt.Sprintf("phone access is on for project %s and mobile.sync is off: the identity project stores no paired-project list, so a new device of the same person pairs again by reading a QR code", lc.Name),
			Fix:     "nothing to do. A paired phone removes its entry; one with another address or key stays until forgotten in the app. Its phone can re-save it"}}
	}
	return []doctorCheck{{ID: doctorMobileID, OK: true, Severity: "info",
		Problem: fmt.Sprintf("phone access is on for project %s and so is mobile.sync: the identity project stores each signed-in person's list of paired projects — the opaque project ids and endpoints, and which identity paired each one — encrypted with a Cloud KMS key that only that person's own function decrypts, with readable names and everything else staying on the phone", lc.Name),
		Fix:     "nothing to do: this is what lets a new device of the same person restore the list instead of pairing again by QR code. To store nothing, write mobile.sync: false in the published node by hand — 'fugaro project policy show' prints it, and this machine's config carries no mobile block, so a publish keeps the node's own"}}
}
