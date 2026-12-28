package creds

// The ladder-comment client: the orchestrator daemon asks the credentials
// service to post the ladder's comment on a pull request its run opened. The
// request carries no text: the service writes the sentence and the marker, and
// no token comes back.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// LadderCommentPath is the route's path, spelled as the service spells it
// (credsvc.LadderCommentPath).
const LadderCommentPath = "/v1/github/ladder-comments"

// ErrLadderComment is a ladder comment that was not posted.
var ErrLadderComment = errors.New("creds: the ladder's comment was not posted")

var ladderRungRE = regexp.MustCompile(`^R[0-4]$`)

// ValidLadderRung reports whether rung is one of the ladder's own names.
func ValidLadderRung(rung string) bool { return ladderRungRE.MatchString(rung) }

// LadderCommentRequest is one call's body. RunID is the run that opened the
// pull request, which the service corroborates; LadderRun is the run the
// comment's marker names.
type LadderCommentRequest struct {
	Repository string `json:"repository"`
	AppID      string `json:"app_id"`
	Number     int    `json:"number"`
	RunID      string `json:"run_id"`
	Rung       string `json:"rung"`
	LadderRun  string `json:"ladder_run"`
}

// ServiceLadderComment is the route reached at the installation's credentials
// service. Every field but HTTP is required.
type ServiceLadderComment struct {
	URL   string
	AppID string
	HTTP  *http.Client
	// IDToken mints the daemon's own Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

// Comment posts the ladder's comment on pull request pr of repo. A comment
// already there is success.
func (s *ServiceLadderComment) Comment(ctx context.Context, repo string, pr int, runID, rung, ladderRun string) error {
	switch {
	case s.URL == "" || s.AppID == "" || s.IDToken == nil:
		return fmt.Errorf("%w: this daemon has no credentials service to ask", ErrLadderComment)
	case !repoShape(repo) || pr < 1 || !labelRunIDRE.MatchString(runID) || !labelRunIDRE.MatchString(ladderRun) || !ValidLadderRung(rung):
		return fmt.Errorf("%w: the call needs a repository, a pull request, two run ids and a rung", ErrLadderComment)
	}
	if err := checkServiceURL(s.URL, ErrLadderComment); err != nil {
		return err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return fmt.Errorf("%w: the daemon's identity token could not be minted: %v", ErrLadderComment, err)
	}
	if !printableValue(id) {
		return fmt.Errorf("%w: the daemon's identity token is not one header value", ErrLadderComment)
	}
	body, err := json.Marshal(LadderCommentRequest{Repository: repo, AppID: s.AppID, Number: pr, RunID: runID, Rung: rung, LadderRun: ladderRun})
	if err != nil {
		return fmt.Errorf("%w: the request could not be built", ErrLadderComment)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+LadderCommentPath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: the request could not be built", ErrLadderComment)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	resp, err := serviceCallClient(s.HTTP).Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLadderComment, httpjson.Unreachable(ctx))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxLabelAnswerBytes))
		return fmt.Errorf("%w: the service answered %w%s%s", ErrLadderComment, httpjson.NewServiceAnswer(resp.StatusCode, resp.Header, data), refusalCode(data), labelReason(data))
	}
	return nil
}
