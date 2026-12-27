package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

const orchestratorKey = "orchestrator_enabled"

func newProjectOrchestratorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "orchestrator",
		Short: "Turn the project's orchestrator off or on",
		Args:  cobra.NoArgs,
	}
	for _, on := range []bool{false, true} {
		var o cloudOptions
		name, short := "off", "Publish orchestrator_enabled: false; the daemon launches nothing"
		if on {
			name, short = "on", "Clear orchestrator_enabled; the daemon launches runs again"
		}
		sub := &cobra.Command{
			Use:   name,
			Short: short,
			Args:  cobra.NoArgs,
			RunE:  func(cmd *cobra.Command, _ []string) error { return runProjectOrchestrator(cmd, o, on) },
		}
		addCloudFlags(sub, &o)
		cmd.AddCommand(sub)
	}
	return cmd
}

func runProjectOrchestrator(cmd *cobra.Command, o cloudOptions, on bool) error {
	state := map[bool]string{true: "on", false: "off"}[on]
	return runPolicyNodeEdit(cmd, o, "fugaro project orchestrator", "orchestrator "+state,
		func(old *projectpolicy.Policy, doc map[string]json.RawMessage) (string, error) {
			if cur := old.OrchestratorEnabled; (on && (cur == nil || *cur)) || (!on && cur != nil && !*cur) {
				return "the orchestrator is already " + state, nil
			}
			// Absent means on (R5), so an older reader sees what it always did.
			if on {
				delete(doc, orchestratorKey)
			} else {
				doc[orchestratorKey] = json.RawMessage("false")
			}
			return "", nil
		})
}

// runPolicyNodeEdit writes one key to the live node, not a node rebuilt from the
// local config, so a member a newer writer added survives; it keeps the guards
// of `project policy publish`. edit changes doc, or answers why there is nothing
// to write; it runs again on every attempt.
func runPolicyNodeEdit(cmd *cobra.Command, o cloudOptions, what, done string, edit func(old *projectpolicy.Policy, doc map[string]json.RawMessage) (string, error)) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	agent := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))
	lc, db, configPath, err := openProjectBudget(ctx, o, "nothing was published")
	if err != nil {
		return err
	}
	if err := settingsAccessGate(ctx, lc, what); err != nil {
		return err
	}
	if err := requirePolicyRules(ctx, db, lc); err != nil {
		return err
	}
	gate, err := policyPublishGate(ctx, lc, db, agent)
	if err != nil {
		return err
	}
	for attempt := 1; attempt <= setAttempts; attempt++ {
		etag, exists, raw, err := readPolicyNode(ctx, db, lc)
		if err != nil {
			return err
		}
		if !exists {
			return userErr("no policy is published: run fugaro project policy publish first")
		}
		if err := refuseNewerPolicy(raw); err != nil {
			return err
		}
		old, _, err := projectpolicy.Decode(raw)
		if err != nil {
			return userErr("the published policy does not decode: %v", err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			return userErr("the published policy is not a JSON object: %v", err)
		}
		already, err := edit(old, doc)
		if err != nil {
			return err
		}
		if already != "" {
			fmt.Fprintln(out, already)
			return nil
		}
		body, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		pol, _, err := projectpolicy.Decode(body)
		if err != nil {
			return userErr("the policy to publish does not decode: %v", err)
		}
		m, err := gate.admit(ctx, policyPublishVerdict(old, pol, body, false, false))
		if err != nil {
			return err
		}
		if err := policyPublishProceed(agent, out, m, false); err != nil {
			return err
		}
		err = db.PutIfMatch(ctx, projectpolicy.PathShared(), etag, json.RawMessage(body))
		switch {
		case err == nil:
			if err := gate.recorded(ctx); err != nil {
				return err
			}
			// Left stale, the next `fugaro update` here would take the re-seed path.
			if lc.PolicyGeneration == etag {
				if err := recordPublishedGeneration(ctx, out, db, lc, configPath, body, nil); err != nil {
					return err
				}
			}
			fmt.Fprintln(out, done)
			return nil
		case errors.Is(err, rtdb.ErrPrecondition):
			fmt.Fprintln(out, "changed by someone else meanwhile; reading it again")
		default:
			return fmt.Errorf("%w; %s is as it was", dbErr(lc, err, true), projectpolicy.PathShared())
		}
	}
	return remote(fmt.Errorf("the policy node kept changing under the write (%d attempts); it is as it was; run it again", setAttempts))
}
