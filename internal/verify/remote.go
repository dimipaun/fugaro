package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
)

// SocketEnv names the unix socket the runner serves an agent's verify on. Set,
// `fugaro verify` asks the runner to run it, and the runner keeps the record.
const SocketEnv = "FUGARO_VERIFY_SOCKET"

// Request is all an agent may ask for: the kind and the three flags. Where the
// command runs, under what fence and with which settings is the runner's.
type Request struct {
	Kind  Kind     `json:"kind"`
	Rerun bool     `json:"rerun_failed,omitempty"`
	Final bool     `json:"final,omitempty"`
	Shard []string `json:"shard,omitempty"`
}

// Response is the verify's output once it ended, then the record's summary. A
// refusal or a failure to run sets Error and nothing else.
type Response struct {
	Output  string `json:"output,omitempty"`
	Summary string `json:"summary,omitempty"`
	Passed  bool   `json:"passed"`
	Error   string `json:"error,omitempty"`
}

// Validate refuses what Run would refuse before it runs anything, with Run's
// own sentences: the runner calls it before it freezes the agent, so a bad
// request costs the agent nothing and the refusal is the same on every OS.
func Validate(o Options) error {
	switch o.Kind {
	case KindBuild, KindTest, KindLint:
	default:
		return fmt.Errorf("unknown verify kind %q (want build, test or lint)", o.Kind)
	}
	if o.Final {
		switch {
		case o.Kind != KindTest:
			return errors.New("--final only applies to test")
		case o.Rerun:
			return errors.New("--final does not apply to --rerun-failed")
		}
	}
	s, err := settingsFor(o)
	if err != nil {
		return err
	}
	if err := validateBuild(o, s); err != nil {
		return err
	}
	return validatePick(o, s)
}

// RunRemote sends req to the runner's socket and waits for the answer. A
// cancelled ctx only closes the connection: the runner runs the verify to its end.
func RunRemote(ctx context.Context, socket string, req Request) (Response, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return Response{}, fmt.Errorf("the runner's verify socket is not reachable: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return Response{}, fmt.Errorf("the runner gave no answer to the verify: %w", err)
	}
	if resp.Error != "" {
		return Response{}, errors.New(resp.Error)
	}
	return resp, nil
}
