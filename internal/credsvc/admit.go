package credsvc

// Admission with project patterns (D4740, R3): projectpolicy's two functions,
// with each repository's project read from Bitbucket by this service.

import (
	"context"
	"errors"
	"slices"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// unreadProject is a refusal for a project lookup that failed.
const unreadProject = "the repository's Bitbucket project could not be read"

// admits is projectpolicy.AdmitRepoIn for one call. An error is a read that
// failed, and never "not admitted". shared is the policy patterns came from, so
// pins and patterns are one read; nil reads it.
func (s *Server) admits(ctx context.Context, shared *projectpolicy.Policy, patterns []string, canonical string) (bool, error) {
	if projectpolicy.AdmitRepo(patterns, canonical) {
		return true, nil
	}
	// The pins are read only when a project pattern is left to decide.
	if !slices.ContainsFunc(patterns, func(p string) bool {
		_, _, _, ok := projectpolicy.ProjectPattern(p)
		return ok
	}) {
		return false, nil
	}
	if shared == nil {
		var err error
		if shared, err = s.sharedForProjects(ctx); err != nil {
			return false, err
		}
	}
	return projectpolicy.AdmitRepoIn(ctx, serviceProjects{s, shared}, patterns, shared.BitbucketProjectPins, canonical)
}

// offeringOf is the call's scope's offering, with this service's project
// lookup handed to a workspace's, whose member admission needs it.
func (s *Server) offeringOf(ctx context.Context, b *Bundle) ([]creds.Credential, error) {
	o := scopeOfCall(ctx, s).Offering()
	if w, ok := o.(workspaceOffering); ok {
		w.projects = func(p *projectpolicy.Policy) projectpolicy.ProjectResolver { return serviceProjects{s, p} }
		o = w
	}
	return o.Offering(ctx, b)
}

type projectsKey struct{}

// withProjects hands this service's project lookup to a launch-scope check,
// which holds no Server.
func withProjects(ctx context.Context, s *Server) context.Context {
	return context.WithValue(ctx, projectsKey{}, s)
}

// projectsFrom is withProjects's resolver over shared, or nil, which admits by
// no project pattern.
func projectsFrom(ctx context.Context, shared *projectpolicy.Policy) projectpolicy.ProjectResolver {
	if s, ok := ctx.Value(projectsKey{}).(*Server); ok {
		return serviceProjects{s, shared}
	}
	return nil
}

// policyAdmits is p.AdmitsIn for one call: Admits, with project patterns.
func (s *Server) policyAdmits(ctx context.Context, p *projectpolicy.Policy, profile, canonical string) (bool, error) {
	return p.AdmitsIn(ctx, serviceProjects{s, p}, profile, canonical)
}

func (s *Server) sharedForProjects(ctx context.Context) (*projectpolicy.Policy, error) {
	shared, found, err := scopeOfCall(ctx, s).Policy().Shared(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("credsvc: the project's policy is not published")
	}
	return shared, nil
}

// serviceProjects is the resolver over the call's scope. shared is the policy
// the caller already read, or nil.
type serviceProjects struct {
	s      *Server
	shared *projectpolicy.Policy
}

func (p serviceProjects) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	var none projectpolicy.RepoProject
	shared := p.shared
	if shared == nil {
		var err error
		if shared, err = p.s.sharedForProjects(ctx); err != nil {
			return none, err
		}
	}
	sel := scopeOfCall(ctx, p.s).Forge().Bitbucket()
	if sel == nil {
		return none, &bbtokens.Refusal{Class: bbtokens.ClassNoToken}
	}
	b, err := p.s.cfg.Bundles.Load(ctx)
	if err != nil {
		return none, errors.New(BundleRefusal(err))
	}
	snap := bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}
	return p.s.projectCache(sel).lookupFor(tokenRecords(snap), snap.Bundle).Admission(sel, snap).RepoProject(ctx, canonical)
}

// projectCache holds sel's project lookups. The installation's store holds the
// lookup its selections use, so the proxy's 403/404 eviction reaches these too.
func (s *Server) projectCache(sel bbtokens.Selector) *bitbucketTokens {
	if cache, ok := sel.(*bitbucketTokens); ok {
		return cache
	}
	return &s.projects
}
