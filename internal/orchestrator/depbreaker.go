package orchestrator

import (
	"math/rand/v2"
	"time"
)

// Dependency is an outside service whose outage holds only the calls to it.
type Dependency string

const (
	DepGitHub             Dependency = "github"
	DepBitbucket          Dependency = "bitbucket"
	DepCloudRun           Dependency = "cloud-run"
	DepCloudBatch         Dependency = "cloud-batch"
	DepDatabase           Dependency = "database"
	DepCredentialsService Dependency = "credentials-service"
)

var dependencies = []Dependency{DepGitHub, DepBitbucket, DepCloudRun, DepCloudBatch, DepDatabase, DepCredentialsService}

const (
	depCoolOffFirst = 30 * time.Second
	depCoolOffMax   = 15 * time.Minute
)

// DepState is a breaker's state. The zero value is closed, so a dependency
// with nothing stored is one that works.
type DepState string

const (
	DepClosed   DepState = ""
	DepOpen     DepState = "open"
	DepHalfOpen DepState = "half-open"
)

// DepBreaker is one dependency's breaker. BreakerHealth is its stored form.
type DepBreaker struct {
	State DepState
	// CoolOff is kept without jitter, so that doubling does not drift.
	CoolOff time.Duration
	RetryAt time.Time
}

// Allow reports whether a call may go out at now. Past the retry time it lets
// one probe through, and another only a cool-off later: a probe that never
// reports, or died with its process, must not hold the breaker for good.
func (b *DepBreaker) Allow(now time.Time) bool {
	if b.State == DepClosed {
		return true
	}
	if now.Before(b.RetryAt) {
		return false
	}
	b.State, b.RetryAt = DepHalfOpen, now.Add(b.CoolOff)
	return true
}

// Succeed records that the dependency answered. An open breaker ignores it: the
// call was already in flight, and must not cut a promised wait short.
func (b *DepBreaker) Succeed() {
	if b.State != DepOpen {
		*b = DepBreaker{}
	}
}

// Fail records an infrastructure, rate-limit or permission failure; a work
// outcome never belongs here. retryAt is the server's own retry time, or zero.
func (b *DepBreaker) Fail(now, retryAt time.Time, permission bool) {
	// A call that was already in flight when the breaker opened says nothing new.
	late := b.State == DepOpen && (!permission || b.CoolOff == depCoolOffMax)
	if late {
		if retryAt.After(b.RetryAt) {
			b.RetryAt = retryAt
		}
		return
	}
	probe := b.State == DepHalfOpen
	b.State = DepOpen
	b.CoolOff = min(max(2*b.CoolOff, depCoolOffFirst), depCoolOffMax)
	if permission {
		b.CoolOff = depCoolOffMax
	}
	at := retryAt
	if !at.After(now) {
		// Jitter only shortens, so the maximum stays the maximum.
		at = now.Add(b.CoolOff - rand.N(b.CoolOff/5))
	}
	// A probe replaces its own hold; otherwise a wait already promised stands.
	if probe || at.After(b.RetryAt) {
		b.RetryAt = at
	}
}
