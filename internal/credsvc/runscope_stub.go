package credsvc

import (
	"context"
	"errors"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// This file is the one part of the run-scope contract that goes away: the stub
// source C-RS ships, which answers the service's half of that contract the way
// that can never serve a run by accident. I-RS deletes this file and wires the
// real source in place of it, so the deletion is a deletion and not an edit.
//
// What it is for is the contract arriving before its implementations: RS1
// (admission by the claim set), RS2a, RS2b and RS6 (the git mint, the Bitbucket
// proxy and the workflow secrets, each read off the scope) and RS3 (the storage
// route) are written against this seam, and the seam has to answer before any of
// them exists. The answers it gives in the meantime are the ones that can never
// serve a call by accident — the zero scope, which identitywire.RunScope
// refuses, and an error for a storage token that is the service's own failure —
// so a side written against C-RS runs its own tests against a real signature and
// no side can pass a credential out of a stub.
//
// **It decides nothing.** It reads no token, no policy, no repository and no
// database: the arguments are not looked at, and two runs of two repositories
// get the same answer. That is the stub rule the other scaffolding in this tree
// follows (sealkey_stub.go, internal/backend/gcp/jobname_stub.go).

// RunScopeSource is the service's half of the run-scope contract
// (identitywire.RunScope): the claim set one verified run identity carries, and
// the storage token its bucket access is cut down to. Both are answered against
// the identity and the service's own tables and never against anything a job
// holds.
//
// It is one interface and not two functions because the two answers are one
// subject read twice: what the identity claims (RunScope) is what the storage
// token's boundary is derived from, so a deployment that could answer one and
// not the other would be a service whose git tokens and bucket access disagree
// about which repository a run is.
type RunScopeSource interface {
	// RunScope answers the claim set the verified run identity carries (RS1,
	// RS7). The zero RunScope is the fail-closed answer: a reader that finds it
	// refuses the call, so an identity whose claims are absent is served
	// nothing rather than served its own repository by default.
	RunScope(Identity) identitywire.RunScope
	// StorageToken answers the run's downscoped storage token and the prefixes
	// it reaches (RS3), or an error that is the SERVICE's failure — a boundary
	// that could not be drawn — and never a decision about the caller.
	StorageToken(context.Context, identitywire.RunScope) (identitywire.StorageTokenAnswer, error)
}

// ErrRunScopeUnserved is the answer of a service whose run-scope source is the
// stub: this build serves no storage token. It is the service's own failure and
// is answered as one, so a run halts where it stands rather than opening a
// bucket with the job's own credentials (RS4's rule: the job's credentials open
// nothing).
var ErrRunScopeUnserved = errors.New("credsvc: this build serves no run-scope answer")

// stubRunScopeSource is the source until I-RS wires the real one: no scope for
// anything, and no storage token.
//
// RunScope answers the zero scope rather than a scope built from the identity,
// and that is the fail-closed direction read correctly: an identity's claims are
// the thing the real source reads (RS7's token.Claims fields), and a stub that
// assembled one from the fields that exist TODAY would be a service that serves
// a run under a claim set no launcher wrote — the widening this whole contract
// exists to remove. StorageToken answers the error for the same reason: it has
// no boundary to draw, and drawing one over the job's own credentials is what
// the contract forbids.
type stubRunScopeSource struct{}

func (stubRunScopeSource) RunScope(Identity) identitywire.RunScope {
	return identitywire.RunScope{}
}

func (stubRunScopeSource) StorageToken(context.Context, identitywire.RunScope) (identitywire.StorageTokenAnswer, error) {
	return identitywire.StorageTokenAnswer{}, ErrRunScopeUnserved
}

// The stub is a source: a compile-time check, because RS1, RS2a, RS2b, RS3 and
// RS6 are written against the interface, and a stub that no longer satisfied it
// would fail to build only once one of them existed to say so. It goes with this
// file, so no test has to be edited when the stub is deleted.
var _ RunScopeSource = stubRunScopeSource{}

// The assignment stands only while nothing else has made one.
//
// The guard is the one every stub of this shape carries (sealkey_stub.go,
// internal/runner/suspend_stub.go), and provider_wire_bundle.go records why: the
// toolchain presents a package's files in name order, so whether this init runs
// before or after a real source's depends on what that file is called — I-RS's
// wiring sorts after this file (server.go) today and a name that sorts before it
// (github.go, identity_claim.go) would put the stub back over the real source
// with nothing failing to compile. Asking whether the source is still nil makes
// this file what it is meant to be whatever the real one's file is called: the
// answer that stands until a real one exists, and never one that stands over a
// real one.
var runScopeSource RunScopeSource

func init() {
	if runScopeSource == nil {
		runScopeSource = stubRunScopeSource{}
	}
}
