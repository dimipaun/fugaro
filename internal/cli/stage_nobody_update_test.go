package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// applyNobody runs one stage with no terminal and no coding agent's marker, or
// with the marker when marked (D4846).
func applyNobody(t *testing.T, s initflow.Stage, marked bool) error {
	t.Helper()
	nobody(t)
	if marked {
		t.Setenv("CLAUDECODE", "1")
	}
	_, err := s.Apply(context.Background(), initflow.Env{})
	return err
}

func retireNobody(t *testing.T, marked bool) (wrote bool, out string, err error) {
	rg := newMapRetireRig(t)
	e := rg.engine(t, &initOptions{})
	rg.node(t, withBothMembers())
	w := &syncBuf{}
	e.r.cmd.SetOut(w)
	err = applyNobody(t, newImageMapRetireStage(e), marked)
	return rg.nodeWrites() == 1, w.String(), err
}

func copyNobody(t *testing.T, marked bool) (wrote bool, out string, err error) {
	h := newCopyRig(t, nil, credsValue(t, "nobody"))
	err = applyNobody(t, h.s, marked)
	return h.adds() == 1, h.out.String(), err
}

func routeNobody(t *testing.T, marked bool) (wrote bool, out string, err error) {
	r := newRouteRig(t, "")
	routeSeedBundle(t, r.sm, config.ReviewSigningKeySecret("alice")+": "+credsValue(t, "review"))
	routeSeedPolicy(t, r.f, map[string][]string{config.AnthropicKeyAccount: {"github/acme/app"}},
		[]string{"bitbucket/acme/other", "github/acme/app"}, nil)
	err = applyNobody(t, r.s, marked)
	return r.f.db.Value(creds.RoutePathParent()) != nil, r.out.String(), err
}

func stampNobody(t *testing.T, marked bool) (wrote bool, out string, err error) {
	r, _ := stampRig(t)
	publishedSeam(t, true)
	e := stampEngine(t, r, &initOptions{door: updateDoor.name})
	w := &syncBuf{}
	e.r.cmd.SetOut(w)
	err = applyNobody(t, newVersionStampStage(e), marked)
	_, found := stampOn(t, e)
	return found, w.String(), err
}

func writesWithNobody(t *testing.T, run func(*testing.T, bool) (bool, string, error)) {
	t.Helper()
	wrote, out, err := run(t, false)
	if err != nil || !wrote {
		t.Fatalf("wrote = %v, err = %v\n%s", wrote, err, out)
	}
	if !strings.Contains(out, "note: ") {
		t.Errorf("no line says what was written:\n%s", out)
	}
}

func TestImageMapRetireWithNobodyAtTheSession(t *testing.T) { writesWithNobody(t, retireNobody) }

func TestKeysCopyWithNobodyAtTheSession(t *testing.T) { writesWithNobody(t, copyNobody) }

func TestRoutePublishWithNobodyAtTheSession(t *testing.T) { writesWithNobody(t, routeNobody) }

func TestVersionStampWithNobodyAtTheSession(t *testing.T) { writesWithNobody(t, stampNobody) }

func TestUpdateStageWritesStillRefuseAnAgentSession(t *testing.T) {
	for name, run := range map[string]func(*testing.T, bool) (bool, string, error){
		"image map": retireNobody, "keys copy": copyNobody, "route": routeNobody, "version stamp": stampNobody,
	} {
		t.Run(name, func(t *testing.T) {
			// The image map stage skips in such a session, with no error.
			if wrote, out, err := run(t, true); wrote || (err == nil && name != "image map") {
				t.Errorf("wrote = %v, err = %v: an agent's session is refused\n%s", wrote, err, out)
			}
		})
	}
}
