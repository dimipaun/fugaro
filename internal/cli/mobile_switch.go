package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The project's one switch for phone access (docs/mobile-identity-pairing/
// pairing-rules.md, R18). `fugaro settings set` writes it, the mobile service obeys
// it on every call. The service itself runs whatever it says, for `fugaro login`.

const mobileEnabledKey = "mobile.enabled"

// mobileUpdatePending is what a reader is told while the service does not obey it yet.
const mobileUpdatePending = "run `fugaro update` to apply it"

// errMobileSwitchValue is a node nobody can judge by, which setting it repairs.
var errMobileSwitchValue = errors.New(mobilesession.EnabledPath + " is not true or false")

// mobileSwitch is the switch, and what the last update left running.
type mobileSwitch struct {
	// chosen is nil where nobody has chosen, which is off.
	chosen  *bool
	etag    string
	serving bool
	// older is a service that does not read the switch.
	older bool
	// signIn is a deployment an update completed for computers too, and everywhere one
	// whose update knows phones and computers apart.
	signIn, everywhere bool
}

func (s mobileSwitch) on() bool { return s.chosen != nil && *s.chosen }

// pending reports a choice no update has applied yet.
func (s mobileSwitch) pending() bool {
	return s.chosen != nil && (*s.chosen && !s.serving || !*s.chosen && s.older)
}

func readMobileSwitch(ctx context.Context, db *rtdb.Client) (mobileSwitch, error) {
	var s mobileSwitch
	// A node an earlier release wrote has no such member, and that release wrote the
	// node only where it deployed the service.
	node := struct {
		Serving    *bool    `json:"serving"`
		Config     string   `json:"config"`
		Services   []string `json:"services"`
		GCPProject string   `json:"gcp_project"`
		Unproven   bool     `json:"signer_unproven"`
	}{}
	found, err := db.Get(ctx, mobileDeploymentPath, &node)
	if err != nil {
		return s, err
	}
	s.older = found && node.Serving == nil
	s.serving = s.older || found && *node.Serving
	s.signIn = node.Config != "" && len(node.Services) > 0 && !node.Unproven
	s.everywhere = node.GCPProject != ""
	var raw json.RawMessage
	if s.etag, found, err = db.GetETag(ctx, mobilesession.EnabledPath, &raw); err != nil || !found {
		return s, err
	}
	var chosen *bool
	if json.Unmarshal(raw, &chosen) != nil {
		return s, errMobileSwitchValue
	}
	s.chosen = chosen
	return s, nil
}

// runSetMobileEnabled is `fugaro settings set mobile.enabled true|false`: one write
// to the project's database, so it holds for every machine. Turning it on admits
// phones, so it is the owner's own step.
func runSetMobileEnabled(cmd *cobra.Command, o settingsWriteOptions, values []string) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	if o.layer != "" || o.repo != "" || o.add != "" || o.remove != "" || len(o.addEntry)+len(o.removeEntry) > 0 || len(values) != 1 ||
		values[0] != "true" && values[0] != "false" {
		return userErr("%s is one value for the whole project: fugaro settings set %s true, or false", mobileEnabledKey, mobileEnabledKey)
	}
	if o.ask || o.jsonOut {
		return userErr("%s takes neither --ask nor --json", mobileEnabledKey)
	}
	on := values[0] == "true"
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	_, lc, err := settingsAimedSelection(o)
	if err != nil {
		return err
	}
	if on {
		if err := raiseOwnerOnly(cmd, "turning phone access on", ownerRaiseCommand(cmd, "", lc.Name)); err != nil {
			return err
		}
	}
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := requireOwnBudgetDB(ctx, lc, db, "nothing was changed"); err != nil {
		return err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return err
	}
	if err := settingsAccessGate(ctx, lc, "fugaro settings set"); err != nil {
		return err
	}
	name := safetext.Field(lc.Name)
	word := map[bool]string{true: "on", false: "off"}[on]
	for range setAttempts {
		s, err := readMobileSwitch(ctx, db)
		if err != nil && !errors.Is(err, errMobileSwitchValue) {
			return dbErr(lc, err, false)
		}
		if o.dryRun {
			fmt.Fprintf(out, "dry run: phone access would be %s for %s; nothing was written\n", word, name)
			return nil
		}
		already := ""
		if s.chosen != nil && *s.chosen == on {
			already = "already "
		} else if err := db.PutIfMatch(ctx, mobilesession.EnabledPath, s.etag, on); errors.Is(err, rtdb.ErrPrecondition) {
			continue
		} else if err != nil {
			return dbErr(lc, err, true)
		}
		switch {
		case on && s.serving:
			fmt.Fprintf(out, "phone access is %s%s for %s: its paired phones connect\n", already, word, name)
		case on:
			fmt.Fprintf(out, "phone access is %s%s for %s: run `fugaro update` to start its public mobile service\n", already, word, name)
		case s.older:
			fmt.Fprintf(out, "the switch is %s%s, but phones of %s connect until you run `fugaro update`: an older release's service ignores it\n", already, word, name)
			fmt.Fprintln(out, "nothing of the paired phones is deleted")
		default:
			fmt.Fprintf(out, "phone access is %s%s for %s: no new phone can join, and paired phones stop within about an hour\n", already, word, name)
			if s.serving {
				fmt.Fprintln(out, "nothing of theirs is deleted, and people still sign in on their computers")
			}
		}
		if on {
			// Said and not done: a first publish decides which repositories run.
			if _, published, _, err := readPolicyNode(ctx, db, lc); err == nil && !published {
				fmt.Fprintln(out, "no phone can join until the project has a policy: run `fugaro project policy publish`")
			}
		}
		return nil
	}
	return remote(fmt.Errorf("%s kept changing under the write; run it again", mobileEnabledKey))
}
