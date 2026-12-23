package credsvc

// The label route's Bitbucket half (D2736, G5): the one act a Bitbucket
// repository of the installation answers, and the read token it is performed
// with.
//
// `get` is that act, and it is the daemon's merge read: the state of one pull
// request — open, merged or closed — which is what the orchestrator waits on
// before it folds a run's outcome into the node. It serves a Bitbucket
// repository because the read the daemon needs there is exactly one the host
// can answer, and the four acts around it are refused as unsupported, because
// Bitbucket Cloud pull requests carry no labels at all (R7, and the host's own
// adapter says the same: internal/gitprov/bitbucket/labels.go).
//
// Four things are the whole of this half's design:
//
//   - The repository's HOST is decided here, and never stated by the caller
//     (labelHostOf): the name the call carries is resolved against the GitHub
//     inventory and then the Bitbucket one, because the two inventories are two
//     slugs of one table and a name may be held by both. A name both resolve is
//     refused as ambiguous rather than guessed at, and a name neither resolves
//     is refused as unknown — the daemon sends "owner/name" and the service, not
//     the daemon, is what knows which host that is.
//   - The token is the bundle's own, chosen by the Bitbucket proxy's selection
//     (chooseBitbucketToken: the narrowest token that covers the repository,
//     read-only) on the snapshot of the policy and the bundle this call read
//     (D3903, G25). No token is minted. No
//     token, or none that covers the repository, is a refusal and never a
//     fallback (D143). The token never leaves this process: no answer, log line
//     or error of this file carries it.
//   - The read goes through the host's own adapter (bitbucket.Provider), which
//     is the same code the daemon's own provider is (T1): the state it reports
//     is gitprov.PRState's spelling and the mapping from Bitbucket's words is
//     the adapter's, so the two ends of R8 cannot disagree about what "merged"
//     means. The answer carries no label field with anything in it, because the
//     host has none.
//   - Every refusal here names the Bitbucket token as its credential and not the
//     App key the route's GitHub acts name (labelCredential): the chosen
//     token's name once one was chosen, the legacy name before.

import (
	"context"
	"errors"
	"net/http"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
)

// The two refusals this half adds to the route's own.
var (
	// ErrLabelAmbiguousRepository is a repository name whose host cannot be
	// resolved: the project's policy admits it under both spellings and the
	// installation's table does not hold it on one host alone. It is refused
	// rather than resolved in either direction: the two readings are two
	// different repositories — one GitHub's and one Bitbucket's — and this
	// service would otherwise be deciding, from a name it cannot see the host
	// of, which of them a caller meant.
	ErrLabelAmbiguousRepository = errors.New("credsvc: the repository is admitted under both hosts, and neither the project's policy nor the installation's table says which")
	// ErrLabelBitbucket is bitbucket.org refusing the pull request read, or the
	// call to it failing. It is ErrLabelGitHub's counterpart, and like it the
	// host's own text reaches neither a caller nor a log line: the request that
	// failed carried an access token.
	ErrLabelBitbucket = errors.New("credsvc: bitbucket.org did not answer the label call")
)

// labelHost is one repository's host as this route resolved it: the slug the
// line is keyed by, which host it is, and the two path segments that host's API
// addresses the repository by.
//
// owner and name are GitHub's owner and repository and Bitbucket's workspace and
// repository slug, which is one pair of fields rather than two because the route
// reads them in one place: which host they belong to is bitbucket below, and
// every use of them is behind a branch on it.
type labelHost struct {
	slug      string
	bitbucket bool
	owner     string
	name      string
}

// labelHostOf resolves the host of the repository one call names, and it is the
// only place the route decides which host an act is for.
//
// The repository is spelled "owner/name", and the same text is a candidate on
// both hosts: the two canonical spellings differ only by the provider's kind, so
// each is put to the project's published policy with AdmitRepo and the answer is
// which host this repository is. Both spellings are put to it every time. A name
// the policy admits under both is not resolved — a wildcard allow_repos entry
// admits every repository without saying which host one is on — and it is
// refused by name (ErrLabelAmbiguousRepository): the installation's table broke
// that tie in phase 1 and is gone (T8, R1), and a rule that preferred one host
// where nothing names it would be a rule a caller could not see, whose wrong
// answer is a read of another repository's pull request. A name the policy
// admits under neither is refused as unknown (ErrLabelUnknownRepository, the
// reading the GitHub read mint gives the same name).
//
// A project with no published policy serves nothing (T8, R5): the table was the
// phase-1 fallback and is gone, so every name is unknown. The policy is read
// once, so an unreadable policy is answered as unavailable (R3, ScopeFault)
// rather than as a refusal of the caller's name.
func (s *Server) labelHostOf(ctx context.Context, policy PolicyReader, repo string) (labelHost, error) {
	p, err := bodyRepoPolicy(ctx, policy)
	if err != nil {
		return labelHost{}, err
	}
	gh, ghOK := bodyRepoOf(gitprov.KindGitHub, repo)
	bb, bbOK := bodyRepoOf(gitprov.KindBitbucket, repo)
	ghAdmitted := ghOK && p != nil && bodyRepoAdmitted(p.AllowRepos, true, gh)
	bbAdmitted := false
	if bbOK && p != nil {
		if bbAdmitted, err = s.admits(ctx, p, p.AllowRepos, bb.canonical); err != nil {
			return labelHost{}, &ScopeFault{What: unreadProject, Err: err}
		}
	}
	switch {
	case ghAdmitted && bbAdmitted:
		return labelHost{}, ErrLabelAmbiguousRepository
	case ghAdmitted:
		return labelHost{slug: gh.slug, owner: gh.owner, name: gh.name}, nil
	case bbAdmitted:
		return labelHost{slug: bb.slug, bitbucket: true, owner: bb.owner, name: bb.name}, nil
	}
	return labelHost{}, ErrLabelUnknownRepository
}

// checkAppID holds one call's App ID to what its host takes.
//
// A GitHub act names one and cannot be performed without it: the App ID is what
// the service signs its JWT as, and the service's own environment does not hold
// it. A Bitbucket act names NONE, and a call that carries one is refused: there
// is no GitHub App on that host, so an App ID beside a Bitbucket repository is
// either a caller that resolved the repository wrongly or a field this contract
// must not let a Bitbucket call carry at all — and the second is why the refusal
// is here rather than a field quietly dropped.
//
// The presence rule lives after the host is known (labelHostOf) and the SHAPE
// rule before it, in readLabelCall — which is the only place that rule is
// spelled, and which has already refused a malformed ID for every call by the
// time one reaches here: what is left at this point is presence alone, so a
// second shape check here would be a branch nothing can take. An empty field is
// a field this code cannot read as a malformed ID until it knows whether the
// host wants one, so a call whose App ID is absent is refused for the absence
// and not for its shape.
func (h labelHost) checkAppID(appID string) error {
	switch {
	case h.bitbucket && appID != "":
		// The field is named and its value is not, which is this package's rule
		// for a caller's own claim — and the shape rule before this point is
		// what makes the value a number if anything below ever wants it.
		return errors.New("the call names an App ID, and a Bitbucket call names none: that host has no GitHub App, and this route reads its pull requests with the bundle's Bitbucket token")
	case !h.bitbucket && appID == "":
		return errors.New("the call names no GitHub App ID, which every act on a GitHub repository takes")
	}
	return nil
}

// labelCredential is the credential one host's acts are performed with, and it
// is the name an audit line carries for the act.
//
// The purpose comes from routeAct, the ONE rule, and it is the same for both
// hosts: the act a line records is this route's and the two hosts are where it
// was performed. The credential is the one that differs, and it differs because
// the two acts really are performed with two credentials (D2736): a GitHub act
// with the App key's installation token, and a Bitbucket `get` with the bundle's
// Bitbucket token. A line that named the App key for a
// Bitbucket read would be claiming a credential this route never read.
func labelCredential(bitbucket bool) string {
	if bitbucket {
		return string(bbtokens.LegacyName)
	}
	_, credential := routeAct(LabelPath)
	return credential
}

// labelBitbucketGet performs the one act a Bitbucket repository answers: the
// state of one pull request, read with the bundle's narrowest covering token.
//
// The repository is already resolved (labelHostOf). The bundle and the policy
// are read once and the token is chosen from that snapshot by the proxy's own
// selection, as a read (D3903, G25); a refusal of the selection is the route's
// answer and never a fallback to another token (D143).
func (s *Server) labelBitbucketGet(ctx context.Context, w http.ResponseWriter, caller, purpose string, host labelHost, call labelCall) {
	credential := labelCredential(true)
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	shared, found, err := s.cfg.Policy.Shared(ctx)
	if err != nil || !found {
		s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, "the project's published policy could not be read")
		return
	}
	repo, _ := bodyRepoOf(gitprov.KindBitbucket, call.req.Repository)
	name, token, err := s.chooseBitbucketToken(ctx, scopeOfCall(ctx, s).Forge().Bitbucket(),
		bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}, repo.canonical, false)
	if err != nil {
		var refusal *bbtokens.Refusal
		if errors.As(err, &refusal) {
			s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, refusal.Error())
			return
		}
		s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, "the Bitbucket token could not be chosen")
		return
	}
	credential = string(name)
	provider, err := bitbucket.New(bitbucket.Options{
		Workspace: host.owner, Slug: host.name, Token: token, HTTP: s.cfg.Client,
	})
	if err != nil {
		s.log.Warn("credsvc: the Bitbucket provider for a label read could not be built", "purpose", purpose, "credential", credential, "repository", host.slug)
		s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, ErrLabelBitbucket.Error())
		return
	}
	info, err := provider.PullRequest(ctx, call.req.Number)
	if err != nil {
		s.log.Warn("credsvc: the Bitbucket pull request of a label read could not be read", "purpose", purpose, "credential", credential, "repository", host.slug)
		s.refuseLabel(ctx, w, caller, host.slug, credential, StatusUnavailable, ErrorStateUnavailable, ErrLabelBitbucket.Error())
		return
	}
	// No labels, and the field is present and empty rather than absent: "this
	// pull request carries none" is this host's answer and not an omission the
	// caller has to read as one.
	s.answerLabel(ctx, w, caller, host.slug, credential, creds.LabelAnswer{
		PullRequests: []creds.LabelPullRequest{{
			Number: call.req.Number, State: string(info.State), Labels: []string{},
		}},
	})
}
