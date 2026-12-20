package cli

//fugaro:labels sharedcfg

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// stubAgentDoc makes the bucket's document pub at generation gen, written by
// writer ("" when its writer is unknown).
func stubAgentDoc(t *testing.T, pub *localcfg.Config, writer string) {
	t.Helper()
	oldRead, oldWriter := agentViewRead, agentViewWriter
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return pub, 5, nil, true, nil
	}
	agentViewWriter = func(*localcfg.Config, int64) string { return writer }
	t.Cleanup(func() { agentViewRead, agentViewWriter = oldRead, oldWriter })
}

// TestAgentViewIsBucketPlusLocal: an agent's view takes every project key from
// the published document and every local key from this machine's file (R9).
func TestAgentViewIsBucketPlusLocal(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\ncommit_name: Mine\n")
	file, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	pub := *file
	pub.MaxParallel, pub.CommitName = 33, ""
	stubAgentDoc(t, &pub, moveRelease)
	r, _ := agentRun(t, p)
	v, err := r.loadView(context.Background(), p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if v.MaxParallel != 33 || v.CommitName != "Mine" {
		t.Errorf("view = max_parallel %d, commit_name %q; want the document's 33 and the file's Mine", v.MaxParallel, v.CommitName)
	}
}

// TestAgentViewKeepsUnpublishedSharedKey: while the bucket's generation was
// written before moveRelease, or by a writer nobody can name, a key that
// release made shared is kept from the file where the document lacks it; a
// document moveRelease or later wrote is the view, its deletion standing (R17).
func TestAgentViewKeepsUnpublishedSharedKey(t *testing.T) {
	for writer, want := range map[string]int{"0.44.0": 30, "": 30, "dev": 30, moveRelease: 0, "0.46.1": 0} {
		t.Run("writer "+writer, func(t *testing.T) {
			p := newPinRig(t)
			p.appendConfig(t, "secret_rotation_days: 30\n")
			file, err := localcfg.Load(p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			pub := *file
			pub.SecretRotationDays = 0
			stubAgentDoc(t, &pub, writer)
			r, _ := agentRun(t, p)
			v, err := r.loadView(context.Background(), p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if v.SecretRotationDays != want {
				t.Errorf("secret_rotation_days = %d, want %d", v.SecretRotationDays, want)
			}
		})
	}
}

// TestAgentViewRefusesProjectKeyInLocalFile: a project key in the local file
// never stands in for the published value; the read refuses it by name (R14).
func TestAgentViewRefusesProjectKeyInLocalFile(t *testing.T) {
	for name, local := range map[string]string{
		"budget":                  "budget:\n    per_run_usd: 999\n",
		"credentials_service.url": "credentials_service:\n    url: https://fugaro-credentials-x.example\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := newPinRig(t)
			file, err := localcfg.Load(p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			stubAgentDoc(t, file, moveRelease)
			r, _ := agentRun(t, p)
			if err := os.WriteFile(localcfg.LocalHalfPath(p.cfg), []byte(local), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = r.loadView(context.Background(), p.cfg)
			if err == nil || !strings.Contains(err.Error(), strings.SplitN(name, ".", 2)[0]) {
				t.Errorf("a local %s reached the view: %v", name, err)
			}
		})
	}
}

// TestWrittenBeforeMove: an unknown or development writer is older (R12).
func TestWrittenBeforeMove(t *testing.T) {
	for v, want := range map[string]bool{"": true, "dev": true, "0.44.9": true, "0.9.0": true, moveRelease: false, "0.45.1": false, "1.0.0": false, "0.100.0": false} {
		if got := writtenBeforeMove(v); got != want {
			t.Errorf("writtenBeforeMove(%q) = %v, want %v", v, got, want)
		}
	}
}
