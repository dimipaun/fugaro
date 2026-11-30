package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/mailbox"
)

// The parity test for P5.4.5's port of `shared/front-agent`.
//
// It is here, in the CLI, rather than beside the port, because the plan's
// verification command for this task is `go test ./internal/cli -run Mailbox`,
// and a test that no one's command runs is a test that does not hold a port to
// anything. The vectors are that module's own contract: it declares this task as
// its Go reader, and every case here is a call the module itself answered before
// it wrote the file (`vectors.generate.mjs` asserts each against the live
// module).
//
// Nothing is re-derived on this side: the case's answer is compared field by
// field with the answer the port produces, and the constants travel with the
// cases so the Go side reads no second set.

type frontAgentVectors struct {
	Format    string                       `json:"format"`
	Reader    string                       `json:"reader"`
	Roles     []string                     `json:"roles"`
	Constants frontAgentVectorConstants    `json:"constants"`
	Cases     []map[string]json.RawMessage `json:"cases"`
}

type frontAgentVectorConstants struct {
	TTLMs             int64    `json:"ttl_ms"`
	MinTTLMs          int64    `json:"min_ttl_ms"`
	MaxTTLMs          int64    `json:"max_ttl_ms"`
	MaxTurns          int      `json:"max_turns"`
	MaxBrief          int      `json:"max_brief"`
	IDMax             int      `json:"id_max"`
	TextMax           int      `json:"text_max"`
	RepoMax           int      `json:"repo_max"`
	ModeMax           int      `json:"mode_max"`
	SpokenTitleMax    int      `json:"spoken_title_max"`
	TimeMax           int64    `json:"time_max"`
	CostlyModes       []string `json:"costly_modes"`
	BiometricOnCostly bool     `json:"biometric_on_costly"`
}

func readFrontAgentVectors(t *testing.T) frontAgentVectors {
	t.Helper()
	path := filepath.Join("..", "..", "shared", "front-agent", "vectors.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// Not strictly decoded: the file belongs to the module, and a key it grows
	// that this reader does not need is not this reader's to refuse.
	var vectors frontAgentVectors
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return vectors
}

// TestMailboxFrontAgentVectorsParityWithShared replays every accept-and-refuse
// case of `shared/front-agent/vectors.json` through the Go port and compares the
// answer with the module's own, key by key. A refusal is compared on its code
// and its field, an accept on every value it reports.
func TestMailboxFrontAgentVectorsParityWithShared(t *testing.T) {
	vectors := readFrontAgentVectors(t)
	if len(vectors.Cases) == 0 {
		t.Fatal("the vectors carry no cases, so this test would pass vacuously")
	}

	// The constants travel with the cases, and the two ends must not disagree
	// about one: a bound read from a second place is a bound that drifts.
	constants := vectors.Constants
	for _, bound := range []struct {
		name string
		got  int64
		want int64
	}{
		{"ttl_ms", mailbox.FrontAgentDefaultTTLMs, constants.TTLMs},
		{"min_ttl_ms", mailbox.FrontAgentMinTTLMs, constants.MinTTLMs},
		{"max_ttl_ms", mailbox.FrontAgentMaxTTLMs, constants.MaxTTLMs},
		{"max_turns", int64(mailbox.FrontAgentDefaultMaxTurns), int64(constants.MaxTurns)},
		{"max_brief", int64(mailbox.FrontAgentDefaultMaxBrief), int64(constants.MaxBrief)},
		{"id_max", int64(mailbox.FrontAgentIDMax), int64(constants.IDMax)},
		{"text_max", int64(mailbox.FrontAgentTextMax), int64(constants.TextMax)},
		{"repo_max", int64(mailbox.FrontAgentRepoMax), int64(constants.RepoMax)},
		{"mode_max", int64(mailbox.FrontAgentModeMax), int64(constants.ModeMax)},
		{"spoken_title_max", int64(mailbox.FrontAgentSpokenTitleMax), int64(constants.SpokenTitleMax)},
		{"time_max", mailbox.FrontAgentTimeMax, constants.TimeMax},
	} {
		if bound.got != bound.want {
			t.Errorf("%s: the port says %d, the vectors say %d", bound.name, bound.got, bound.want)
		}
	}
	if !reflect.DeepEqual(mailbox.FrontAgentDefaultCostlyModes, constants.CostlyModes) {
		t.Errorf("costly_modes: the port says %v, the vectors say %v", mailbox.FrontAgentDefaultCostlyModes, constants.CostlyModes)
	}
	if mailbox.FrontAgentDefaultBiometricOnCostly != constants.BiometricOnCostly {
		t.Errorf("biometric_on_costly: the port says %v, the vectors say %v", mailbox.FrontAgentDefaultBiometricOnCostly, constants.BiometricOnCostly)
	}
	if !reflect.DeepEqual(vectors.Roles, []string{mailbox.FrontAgentRolePerson, mailbox.FrontAgentRoleAgent}) {
		t.Errorf("roles: the vectors say %v, the port says [%s %s]", vectors.Roles, mailbox.FrontAgentRolePerson, mailbox.FrontAgentRoleAgent)
	}
	if vectors.Reader == "" {
		t.Error("the vectors declare no reader: this test exists because that reader is this port")
	}

	for _, one := range vectors.Cases {
		t.Run(caseName(one["name"]), func(t *testing.T) {
			call := map[string]json.RawMessage{}
			for _, field := range []string{"transcript", "reply", "now", "options"} {
				if raw, held := one[field]; held {
					call[field] = raw
				}
			}
			document, err := json.Marshal(call)
			if err != nil {
				t.Fatalf("build the call: %v", err)
			}
			answer := mailbox.FrontAgentTurn(document)
			got := map[string]any{}
			encoded, err := json.Marshal(answer)
			if err != nil {
				t.Fatalf("marshal the answer: %v", err)
			}
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("decode the answer: %v", err)
			}

			var expect map[string]any
			if err := json.Unmarshal(one["expect"], &expect); err != nil {
				t.Fatalf("decode the case's expect: %v", err)
			}
			if len(expect) == 0 {
				t.Fatal("the case carries no expect")
			}
			// Only the keys the vectors state are compared: the module's answer
			// carries the transcript too, and a transcript is not an answer.
			for key, want := range expect {
				have, held := got[key]
				if !held {
					t.Errorf("%s: the port answers no %s (want %v)", key, key, want)
					continue
				}
				if !reflect.DeepEqual(have, want) {
					t.Errorf("%s: the port answers %v, the module answers %v", key, have, want)
				}
			}
			// An accept carries a field the case does not state (the transcript
			// is the only one), so what is checked the other way is that a
			// refusal carries nothing else at all.
			if ok, _ := expect["ok"].(bool); !ok {
				for key := range got {
					if _, stated := expect[key]; !stated {
						t.Errorf("the refusal carries %s as well, and a refusal is {ok, code, field}", key)
					}
				}
			}
		})
	}
}

func caseName(raw json.RawMessage) string {
	var name string
	_ = json.Unmarshal(raw, &name)
	if name == "" {
		return "an unnamed case"
	}
	return name
}
