package creds

// The person act client (G2, D3900, D3907, D3908): the call a person's CLI
// makes to push one file to a Bitbucket repository through the installation's
// credentials service. The SERVICE pushes, with a token of its own bundle; no
// token comes back. Like the label client it presents one Google ID token for
// the service's URL and nothing else, and its request and answer are the
// service's own decode and encode targets (credsvc/personact.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/googlecred"
)

// PersonActPath is the path the act is asked for on, spelled as the service
// spells it (credsvc.PersonActPath).
const PersonActPath = "/v1/bitbucket/act"

// The two acts the route performs. A starter pushes fugaro.yaml on
// fugaro/starter-fugaro-yaml; a state save pushes one file under the published
// reports_commit folder on fugaro/state-<stamp>.
const (
	PersonActStarter = "starter"
	PersonActState   = "state"
)

// Bounds respelled from the service's (credsvc's personActMax*), so a call this
// client sends is one the service reads.
const (
	personActMaxContent = 512 << 10
	personActMaxSubject = 200
	personActMaxBody    = 8 << 10
	personActMaxAnswer  = 64 << 10
	personActMaxMessage = 240
)

// ErrPersonAct is the service refusing, or the call to it failing. Its text
// carries the service's own sentence when it sent one: that sentence names a
// field or a rule and never a credential.
var ErrPersonAct = errors.New("creds: the credentials service did not perform the act")

// PersonActRequest is the route's body, strictly decoded by the service. The
// branch, the path of a starter and the destination of a state save are the
// service's, not fields: a caller names the repository, the stamp and the file
// and cannot name anything else.
type PersonActRequest struct {
	Act        string `json:"act"`
	Repository string `json:"repository"`
	// Stamp is the part of a state save's branch after fugaro/state-.
	Stamp string `json:"stamp,omitempty"`
	// File is a state save's path under the published folder.
	File    string `json:"file,omitempty"`
	Content []byte `json:"content"`
	Subject string `json:"subject"`
	Body    string `json:"body,omitempty"`
}

// PersonActAnswer is what the service answers: the pull request, and whether
// this call pushed the branch or found a pull request already open on it.
type PersonActAnswer struct {
	URL    string `json:"url"`
	Number int    `json:"number"`
	Branch string `json:"branch"`
	Pushed bool   `json:"pushed"`
}

// ServicePersonAct is the act route reached over HTTP at the installation's
// credentials service.
type ServicePersonAct struct {
	// URL is the credentials service's base URL.
	URL string
	// HTTP is the client the calls are made with; nil means this package's own
	// hardened one (serviceCallClient).
	HTTP *http.Client
	// IDToken mints the person's Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

// Starter asks the service to open the starter fugaro.yaml pull request in repo.
func (s *ServicePersonAct) Starter(ctx context.Context, repo string, content []byte, subject, body string) (PersonActAnswer, error) {
	return s.call(ctx, PersonActRequest{Act: PersonActStarter, Repository: repo, Content: content, Subject: subject, Body: body})
}

// StateSave asks the service to push file under its published reports_commit
// folder on fugaro/state-<stamp> and open the pull request.
func (s *ServicePersonAct) StateSave(ctx context.Context, repo, stamp, file string, content []byte, subject, body string) (PersonActAnswer, error) {
	return s.call(ctx, PersonActRequest{Act: PersonActState, Repository: repo, Stamp: stamp, File: file, Content: content, Subject: subject, Body: body})
}

func (s *ServicePersonAct) call(ctx context.Context, req PersonActRequest) (PersonActAnswer, error) {
	if err := checkPersonActRequest(req); err != nil {
		return PersonActAnswer{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return PersonActAnswer{}, fmt.Errorf("%w: the request could not be built", ErrPersonAct)
	}
	data, err := s.post(ctx, body)
	if err != nil {
		return PersonActAnswer{}, err
	}
	var ans PersonActAnswer
	if err := json.Unmarshal(data, &ans); err != nil || ans.URL == "" || ans.Branch == "" {
		return PersonActAnswer{}, fmt.Errorf("%w: the service's answer is not an act's", ErrPersonAct)
	}
	return ans, nil
}

// post sends one act's body and returns the service's 200 answer.
func (s *ServicePersonAct) post(ctx context.Context, body []byte) ([]byte, error) {
	if s.URL == "" || s.IDToken == nil {
		return nil, fmt.Errorf("%w: there is no credentials service to ask", ErrPersonAct)
	}
	if err := checkServiceURL(s.URL, ErrPersonAct); err != nil {
		return nil, err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: your identity token could not be minted: %v", ErrPersonAct, err)
	}
	if !printableValue(id) {
		return nil, fmt.Errorf("%w: your identity token is not one header value", ErrPersonAct)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+PersonActPath, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: the request could not be built", ErrPersonAct)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if err := googlecred.Authorize(httpReq, id); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPersonAct, err)
	}
	resp, err := serviceCallClient(s.HTTP).Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: the credentials service could not be reached", ErrPersonAct)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, personActMaxAnswer+1))
	if err != nil || len(data) > personActMaxAnswer {
		return nil, fmt.Errorf("%w: the service's answer could not be read", ErrPersonAct)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %s", ErrPersonAct, personActRefusal(resp.StatusCode, data))
	}
	return data, nil
}

// personActRefusal is the service's own sentence for a refusal, one line and
// bounded, or its status when it sent none.
func personActRefusal(status int, data []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &e) == nil && e.Message != "" {
		m := strings.Join(strings.Fields(e.Message), " ")
		if len(m) > personActMaxMessage {
			m = m[:personActMaxMessage]
		}
		return m
	}
	return fmt.Sprintf("the service answered %d", status)
}

// checkPersonActRequest refuses a call the service would refuse, one round trip
// earlier.
func checkPersonActRequest(req PersonActRequest) error {
	if !repoShape(req.Repository) {
		return fmt.Errorf("%w: the call names no repository (owner/name)", ErrPersonAct)
	}
	switch req.Act {
	case PersonActStarter:
		if req.Stamp != "" || req.File != "" {
			return fmt.Errorf("%w: a starter names no stamp and no file", ErrPersonAct)
		}
	case PersonActState:
		if req.Stamp == "" || req.File == "" {
			return fmt.Errorf("%w: a state save names a stamp and a file", ErrPersonAct)
		}
	default:
		return fmt.Errorf("%w: the call names no act this route performs", ErrPersonAct)
	}
	if len(req.Content) == 0 || len(req.Content) > personActMaxContent {
		return fmt.Errorf("%w: the content is empty or larger than %d bytes", ErrPersonAct, personActMaxContent)
	}
	if req.Subject == "" || len(req.Subject) > personActMaxSubject || strings.ContainsAny(req.Subject, "\r\n") {
		return fmt.Errorf("%w: the subject is one line of at most %d bytes", ErrPersonAct, personActMaxSubject)
	}
	if len(req.Body) > personActMaxBody {
		return fmt.Errorf("%w: the body is larger than %d bytes", ErrPersonAct, personActMaxBody)
	}
	return nil
}
