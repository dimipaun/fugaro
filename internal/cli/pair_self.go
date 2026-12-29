package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// pairSelfCodesOpen is whether `fugaro pair` gets the caller's code from the
// project's mobile service. No released app can read that code yet, so until the
// release that ships one sets this true, the command pairs as it always has.
var pairSelfCodesOpen = false

// pairRunSelfCode gets any member a code for their own phone. It proves who they
// are with their Google sign-in and reads nothing in the database, so a viewer
// can run it (docs/mobile-identity-pairing/pairing-rules.md, R10).
func pairRunSelfCode(ctx context.Context, cmd *cobra.Command, o *pairOptions, ev *pairEventWriter, lc *localcfg.Config) error {
	if o.name != "" || o.role != "" {
		return pairRefuse(ev, o, pairRefusedSelfFlag,
			errors.New("drop --name and --role: your phone gets the role you hold on the project"))
	}
	endpoint, err := pairMobileEndpoint(lc)
	// The project's shared config names this address, and a viewer cannot check
	// it against the installation, so a Google token goes to Cloud Run alone.
	if u, bad := url.Parse(endpoint); err == nil && (bad != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, ".run.app")) {
		err = errors.New("not a Cloud Run address")
	}
	if err != nil {
		return pairRefuse(ev, o, pairRefusedSelfEndpoint,
			fmt.Errorf("the address of %s's mobile service is unknown: ask an admin to run `fugaro update`", lc.Name))
	}
	mint, err := pairIdentity(ctx, endpoint)
	if err != nil {
		return pairRefuse(ev, o, pairRefusalCode(err, pairRefusedSelfSignIn), err)
	}
	status, body, err := pairAskSelfCode(ctx, endpoint, mint.Token)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedUnreachable, remote(fmt.Errorf("%s's mobile service could not be reached, try again: %w", lc.Name, err)))
	}
	if status != http.StatusOK {
		code, err := pairSelfCodeRefusal(lc.Name, status, body)
		return pairRefuse(ev, o, code, err)
	}
	answer, err := pairReadSelfCode(body)
	if err != nil {
		return pairRefuse(ev, o, pairRefusedSelfAnswer,
			remote(fmt.Errorf("%s's mobile service answered no usable code: %w", lc.Name, err)))
	}

	payload, err := json.Marshal(pairInviteQR{
		V:                      pairQRVersion,
		Endpoint:               answer.Endpoint,
		Email:                  answer.Email,
		Nonce:                  answer.Nonce,
		ConsumerKeyFingerprint: answer.ConsumerKeyFingerprint,
	})
	if err != nil {
		return userErr("building the QR payload: %v", err)
	}
	expiresAt := answer.ExpiresAt.UTC().Format(time.RFC3339)
	if o.asJSON {
		return ev.emit(pairEvent{Event: pairEventSelfCode, Payload: string(payload), ExpiresAt: expiresAt})
	}
	out := cmd.OutOrStdout()
	if err := renderPairQR(out, string(payload)); err != nil {
		return err
	}
	fmt.Fprintf(out, "scan this in the mobile app, signed in as %s, before %s\n", answer.Email, expiresAt)
	return nil
}

// pairAskSelfCode makes the one call. The token travels in the person header
// alone: Cloud Run's front end changes one it finds in Authorization.
func pairAskSelfCode(ctx context.Context, endpoint, token string) (int, []byte, error) {
	body, err := json.Marshal(mobilesession.SelfCodeRequest{})
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+mobilesession.RouteSelfCode, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(credsvc.HeaderPersonIdentity, token)
	resp, err := slipClient().Do(req)
	if err != nil {
		// The URL is the installation's own, and the cause is what the person needs.
		var asked *url.Error
		if errors.As(err, &asked) {
			err = asked.Err
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxPairAnswerBytes))
	return resp.StatusCode, answer, err
}

// pairSelfCodeRefusal is what the person is told for an answer that is no code,
// and its stable refusal code.
func pairSelfCodeRefusal(project string, status int, body []byte) (string, error) {
	var said struct {
		Code  mobilesession.Code `json:"code"`
		Error string             `json:"error"`
	}
	_ = json.Unmarshal(body, &said)
	switch {
	case status == http.StatusNotFound:
		return pairRefusedSelfService, fmt.Errorf("%s's mobile service gives no codes yet: ask an admin to run `fugaro update`", project)
	case status != http.StatusForbidden:
	case said.Code == mobilesession.CodeNotAMember:
		return pairRefusedSelfMember, fmt.Errorf("you're not on %s: ask an admin to invite you", project)
	case said.Code == mobilesession.CodeStrictNeedsAdmin:
		return pairRefusedSelfStrict, fmt.Errorf("%s needs an admin to approve each phone: ask your admin for a code", project)
	case said.Code == mobilesession.CodeMobileDisabled:
		return pairRefusedSelfOff, fmt.Errorf("phone access is turned off for %s: ask an admin to turn it on", project)
	case said.Error == credsvc.ErrorUnverifiedJobIdentity:
		return pairRefusedSelfSignIn, errors.New("your Google sign-in was not accepted: run `gcloud auth application-default login`, then try again")
	}
	return pairRefusedUnreachable, remote(fmt.Errorf("%s's mobile service answered %d: try again, or ask an admin if it goes on", project, status))
}

// pairReadSelfCode reads the answer and holds each part to what the phone needs,
// so an unusable one is refused here and not on the phone.
func pairReadSelfCode(body []byte) (mobilesession.SelfCodeResponse, error) {
	var a mobilesession.SelfCodeResponse
	if err := json.Unmarshal(body, &a); err != nil {
		return a, errors.New("it is not JSON")
	}
	if err := checkSlipServiceURL(a.Endpoint); err != nil {
		return a, errors.New("its endpoint is not an address a phone may call")
	}
	if _, err := accesslib.Member(a.Email); err != nil {
		return a, errors.New("its email is not an address")
	}
	if strings.TrimSpace(a.Nonce) == "" || a.ConsumerKeyFingerprint == "" || a.ExpiresAt.IsZero() {
		return a, errors.New("it names no nonce, fingerprint or expiry")
	}
	return a, nil
}
