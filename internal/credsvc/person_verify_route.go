package credsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// PersonVerifyPath answers the secrets intake who the person behind a signed-in
// computer is, because the intake has no database access.
const PersonVerifyPath = "/v1/person/verify"

// PersonVerifyResponse names the verified person.
type PersonVerifyResponse struct {
	Account string `json:"account"`
	Sub     string `json:"sub"`
}

type personVerifier interface {
	VerifyIntake(ctx context.Context, tok string) (string, error)
	VerifyComputer(ctx context.Context, tok string) (LauncherCaller, error)
}

func (s *Server) personVerify(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	auth, ok := s.cfg.Auth.(personVerifier)
	if !ok {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "this service cannot verify a signed-in computer")
		return
	}
	// The intake's own token is read from Authorization alone: the other header
	// carries the person it asks about.
	tok, err := bearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := auth.VerifyIntake(ctx, tok)
	switch {
	case errors.Is(err, ErrUnverifiedJob):
		s.refuseOutsiderToken(ctx, w, tok, PurposePersonVerify, ErrorUnverifiedJobIdentity, "this route answers the secrets intake alone")
		return
	case err != nil:
		s.refuseVerifier(w, err)
		return
	}
	line := func(status, reason string) error {
		return s.audit.Write(ctx, AuditEvent{Caller: caller, Purpose: PurposePersonVerify, Status: status, Reason: reason})
	}
	refuse := func(status int, typ, audited, msg string) {
		if err := line(audited, msg); err != nil {
			s.log.Error("credsvc: a refused person check could not be audited", "error", err)
		}
		s.refuse(w, status, typ, msg)
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		if r.Header.Get(h) != "" {
			refuse(StatusUnverified, ErrorUnverifiedRunIdentity, ErrorUnverifiedRunIdentity, "this route takes no run or build identity")
			return
		}
	}
	person := r.Header.Values(HeaderPersonIdentity)
	if len(person) != 1 || !printableHeaderValue(person[0], maxTokenBytes) {
		refuse(StatusRequestRefused, ErrorRequestRefused, ErrorRequestRefused, requestRefused+"it carries no one token in "+HeaderPersonIdentity)
		return
	}
	who, err := auth.VerifyComputer(ctx, person[0])
	switch {
	case errors.Is(err, ErrUnverifiedJob):
		// Its own type, so the intake tells a refused person from its own refusal.
		refuse(StatusUnverified, identitywire.RefusalCallerNotAdmitted, ErrorUnverifiedJobIdentity, err.Error())
		return
	case err != nil:
		refuse(StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	body, err := json.Marshal(PersonVerifyResponse{Account: who.Account, Sub: who.Sub})
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	if err := line(StatusOK, ""); err != nil {
		s.log.Error("credsvc: a person check could not be audited", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the call could not be audited, so it was not answered")
		return
	}
	writeReadAnswer(w, body)
}

// maxPersonVerifyAnswerBytes bounds the answer RemoteCallers reads.
const maxPersonVerifyAnswerBytes = 8 << 10

// RemoteCallers verifies the intake's callers: a Google ID token in Local, and a
// signed-in computer's token by asking the credentials service.
type RemoteCallers struct {
	Local LauncherVerifier
	// URL is the credentials service's own. Empty refuses every computer.
	URL string
	// Token answers the intake's own ID token for URL.
	Token  func(ctx context.Context, audience string) (string, error)
	Client *http.Client
	Log    *slog.Logger
}

// VerifyLauncher answers the person, ErrUnverifiedJob for a caller refused, or
// ErrUnavailable where the credentials service could not say.
func (c RemoteCallers) VerifyLauncher(ctx context.Context, tok string) (LauncherCaller, error) {
	if !issuedByFirebase(tok) {
		return c.Local.VerifyLauncher(ctx, tok)
	}
	who, err := c.ask(ctx, tok)
	if err != nil && !errors.Is(err, ErrUnverifiedJob) {
		err = fmt.Errorf("%w: %w", ErrUnavailable, err)
		if c.Log != nil {
			c.Log.Error("a signed-in computer could not be checked", "error", err)
		}
	}
	return who, err
}

func (c RemoteCallers) ask(ctx context.Context, tok string) (LauncherCaller, error) {
	if c.URL == "" || c.Token == nil {
		return LauncherCaller{}, errors.New("this service was not told where the credentials service is")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	own, err := c.Token(ctx, c.URL)
	if err != nil {
		return LauncherCaller{}, fmt.Errorf("no identity token to ask the credentials service with: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.URL, "/")+PersonVerifyPath, http.NoBody)
	if err != nil {
		return LauncherCaller{}, errors.New("the credentials service's address is not usable")
	}
	req.Header.Set("Authorization", "Bearer "+own)
	req.Header.Set(HeaderPersonIdentity, tok)
	resp, err := upstreamClient(c.Client).Do(req)
	if err != nil {
		return LauncherCaller{}, errors.New("the credentials service could not be reached")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPersonVerifyAnswerBytes))
	if err != nil {
		return LauncherCaller{}, errors.New("the credentials service's answer could not be read")
	}
	if resp.StatusCode != http.StatusOK {
		if e, err := ReadWireError(resp.StatusCode, body); err == nil && e.Error == identitywire.RefusalCallerNotAdmitted {
			return LauncherCaller{}, fmt.Errorf("%w: the credentials service does not admit this computer", ErrUnverifiedJob)
		}
		return LauncherCaller{}, fmt.Errorf("the credentials service answered %d", resp.StatusCode)
	}
	var who PersonVerifyResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&who); err != nil {
		return LauncherCaller{}, errors.New("the credentials service's answer is not JSON")
	}
	folded, ok := foldEmail(who.Account)
	if !ok || isServiceAccountAddress(folded) || !gateway.ValidCredentialOwner(who.Sub) {
		return LauncherCaller{}, errors.New("the credentials service's answer names no person")
	}
	return LauncherCaller{Account: who.Account, Sub: who.Sub, Computer: true}, nil
}
