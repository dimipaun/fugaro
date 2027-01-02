package creds

// The person check client (G3, D3902): the checks a person's CLI asks the
// installation's credentials service for instead of opening the bundle. The
// SERVICE signs as the GitHub App and presents the Bitbucket tokens; what comes
// back is a verdict or a listing and never a value. Like the act client it presents one
// Google ID token for the service's URL and nothing else, and its request and
// answer are the service's own decode and encode targets
// (credsvc/personcheck.go).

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

// PersonCheckPath is the path the checks are asked on, spelled as the service
// spells it (credsvc.PersonCheckPath).
const PersonCheckPath = "/v1/git/check"

// PersonIdentityHeader repeats the person's token beside Authorization: a front end replaces Authorization.
const PersonIdentityHeader = "X-Fugaro-Person-Identity"

// The checks the route answers.
const (
	// PersonCheckApp lists the repositories the App is installed on, or, with a
	// repository, what that installation grants.
	PersonCheckApp = "github-app"
	// PersonCheckTokens asks Bitbucket whether it accepts each token of the
	// bundle and what it covers.
	PersonCheckTokens = "bitbucket-tokens"
	// PersonCheckBitbucketRepos lists one Bitbucket workspace with the
	// installation's token: every project, and only the names allow_repos admits.
	PersonCheckBitbucketRepos = "bitbucket-repositories"
	// PersonCheckGitAccounts lists the accounts of one repository's host, for a
	// project admin. Repository is canonical here, unlike in the App check.
	PersonCheckGitAccounts = "git-accounts"
)

const (
	personCheckMaxAnswer = 256 << 10
	// personCheckMaxListing is the two listings' cap: 2000 long names pass the
	// default one.
	personCheckMaxListing = 1 << 20
	personCheckMaxMessage = 240
)

// ErrPersonCheck is the service refusing, or the call to it failing. Its text
// carries the service's own sentence when it sent one: that sentence names a
// field or a rule and never a credential.
var ErrPersonCheck = errors.New("creds: the credentials service did not answer the check")

// PersonCheckRequest is the route's body, strictly decoded by the service.
type PersonCheckRequest struct {
	Check string `json:"check"`
	// AppID names the App; the service falls back to the one it records for
	// Repository.
	AppID      string `json:"app_id,omitempty"`
	Repository string `json:"repository,omitempty"`
	// Workspace is the Bitbucket workspace the listing check names.
	Workspace string `json:"workspace,omitempty"`
}

// PersonCheckInstallation is what one repository's installation grants,
// against what Fugaro asks for. Installed is false, with Problem, where the App
// is not installed there or GitHub refused the App's key.
type PersonCheckInstallation struct {
	Installed      bool     `json:"installed"`
	InstallationID int64    `json:"installation_id,omitempty"`
	Problem        string   `json:"problem,omitempty"`
	Missing        []string `json:"missing,omitempty"`
	Fix            string   `json:"fix,omitempty"`
	Forbidden      []string `json:"forbidden,omitempty"`
	Extra          []string `json:"extra,omitempty"`
	// Optional are the permissions not granted that only an opt-in feature needs.
	Optional []string `json:"optional,omitempty"`
}

// PersonCheckToken is one bundle token's verdict: its name (a document key,
// never its value), whether Bitbucket accepts it, and what it covers.
type PersonCheckToken struct {
	Name       string   `json:"name"`
	Accepted   bool     `json:"accepted"`
	Message    string   `json:"message,omitempty"`
	Covers     []string `json:"covers,omitempty"`
	ReadScopes []string `json:"read_scopes,omitempty"`
}

// PersonCheckAnswer is what the service answers; the check asked sets its own
// fields.
type PersonCheckAnswer struct {
	Repositories []string                 `json:"repositories,omitempty"`
	Installation *PersonCheckInstallation `json:"installation,omitempty"`
	Tokens       []PersonCheckToken       `json:"tokens,omitempty"`
	// BitbucketProjects and NotAdmitted answer the workspace listing.
	BitbucketProjects []PersonCheckBitbucketProject `json:"bitbucket_projects,omitempty"`
	NotAdmitted       int                           `json:"not_admitted,omitempty"`
	// Accounts, Partial and Public answer the accounts listing (GitAccounts).
	Accounts []PersonCheckAccount `json:"accounts,omitempty"`
	Partial  bool                 `json:"partial,omitempty"`
	Public   bool                 `json:"public,omitempty"`
}

// ServicePersonCheck is the check route reached over HTTP at the installation's
// credentials service.
type ServicePersonCheck struct {
	// URL is the credentials service's base URL.
	URL string
	// HTTP is the client the calls are made with; nil means this package's own
	// hardened one (serviceCallClient).
	HTTP *http.Client
	// IDToken mints the person's Google ID token for URL, on every call.
	IDToken func(ctx context.Context) (string, error)
}

// Repositories lists the repositories the App is installed on.
func (s *ServicePersonCheck) Repositories(ctx context.Context, appID string) ([]string, error) {
	ans, err := s.call(ctx, PersonCheckRequest{Check: PersonCheckApp, AppID: appID})
	return ans.Repositories, err
}

// Installation asks what the App's installation on repo grants.
func (s *ServicePersonCheck) Installation(ctx context.Context, appID, repo string) (PersonCheckInstallation, error) {
	ans, err := s.call(ctx, PersonCheckRequest{Check: PersonCheckApp, AppID: appID, Repository: repo})
	if err == nil && ans.Installation == nil {
		return PersonCheckInstallation{}, fmt.Errorf("%w: the answer holds no installation", ErrPersonCheck)
	}
	if err != nil {
		return PersonCheckInstallation{}, err
	}
	return *ans.Installation, nil
}

// BitbucketTokens asks whether Bitbucket accepts each token of the bundle.
func (s *ServicePersonCheck) BitbucketTokens(ctx context.Context) ([]PersonCheckToken, error) {
	ans, err := s.call(ctx, PersonCheckRequest{Check: PersonCheckTokens})
	return ans.Tokens, err
}

func (s *ServicePersonCheck) call(ctx context.Context, req PersonCheckRequest) (PersonCheckAnswer, error) {
	if s.URL == "" || s.IDToken == nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: there is no credentials service to ask", ErrPersonCheck)
	}
	if req.Check != PersonCheckBitbucketRepos && req.Workspace != "" {
		return PersonCheckAnswer{}, fmt.Errorf("%w: only the workspace listing takes a workspace", ErrPersonCheck)
	}
	switch req.Check {
	case PersonCheckApp:
		if req.Repository != "" && !repoShape(req.Repository) {
			return PersonCheckAnswer{}, fmt.Errorf("%w: the call names no repository (owner/name)", ErrPersonCheck)
		}
		if req.Repository == "" && req.AppID == "" {
			return PersonCheckAnswer{}, fmt.Errorf("%w: the call names no App", ErrPersonCheck)
		}
	case PersonCheckTokens:
		if req.AppID != "" || req.Repository != "" {
			return PersonCheckAnswer{}, fmt.Errorf("%w: the token check takes no App and no repository", ErrPersonCheck)
		}
	case PersonCheckBitbucketRepos:
		if req.AppID != "" || req.Repository != "" || !workspaceShape(req.Workspace) {
			return PersonCheckAnswer{}, fmt.Errorf("%w: the listing takes one workspace slug and nothing else", ErrPersonCheck)
		}
	case PersonCheckGitAccounts:
		if req.AppID != "" || !canonicalRepoShape(req.Repository) {
			return PersonCheckAnswer{}, fmt.Errorf("%w: the accounts listing takes one repository (provider/owner/name) and nothing else", ErrPersonCheck)
		}
	default:
		return PersonCheckAnswer{}, fmt.Errorf("%w: the call names no check this route answers", ErrPersonCheck)
	}
	if err := checkServiceURL(s.URL, ErrPersonCheck); err != nil {
		return PersonCheckAnswer{}, err
	}
	id, err := s.IDToken(ctx)
	if err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: your identity token could not be minted: %v", ErrPersonCheck, err)
	}
	if !printableValue(id) {
		return PersonCheckAnswer{}, fmt.Errorf("%w: your identity token is not one header value", ErrPersonCheck)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: the request could not be built", ErrPersonCheck)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.URL, "/")+PersonCheckPath, bytes.NewReader(body))
	if err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: the request could not be built", ErrPersonCheck)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if err := googlecred.Authorize(httpReq, id); err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: %w", ErrPersonCheck, err)
	}
	resp, err := serviceCallClient(s.HTTP).Do(httpReq)
	if err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: the credentials service could not be reached", ErrPersonCheck)
	}
	defer resp.Body.Close()
	limit := personCheckMaxAnswer
	if req.Check == PersonCheckBitbucketRepos || req.Check == PersonCheckGitAccounts {
		limit = personCheckMaxListing
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil || len(data) > limit {
		return PersonCheckAnswer{}, fmt.Errorf("%w: the service's answer could not be read", ErrPersonCheck)
	}
	if resp.StatusCode != http.StatusOK {
		return PersonCheckAnswer{}, fmt.Errorf("%w: %s", ErrPersonCheck, personCheckRefusal(resp.StatusCode, data))
	}
	var ans PersonCheckAnswer
	if err := json.Unmarshal(data, &ans); err != nil {
		return PersonCheckAnswer{}, fmt.Errorf("%w: the service's answer is not a check's", ErrPersonCheck)
	}
	return ans, nil
}

// personCheckRefusal is the service's own sentence for a refusal, one line and
// bounded, or its status when it sent none.
func personCheckRefusal(status int, data []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &e) == nil && e.Message != "" {
		m := strings.Join(strings.Fields(e.Message), " ")
		if len(m) > personCheckMaxMessage {
			m = m[:personCheckMaxMessage]
		}
		return m
	}
	return fmt.Sprintf("the service answered %d", status)
}
