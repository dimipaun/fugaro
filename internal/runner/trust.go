package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// maxTrustNote leaves room in a 140-character line for what the report and
// diagnose put before a note.
const maxTrustNote = 128

// whoCounts is who steers a follow-up, and what it learnt asking.
type whoCounts struct {
	trust followup.Trust
	notes []string          // who could not be asked about, and why
	links map[string]string // by account ID, those the service answered about
	// noRoute is set when no service here can say who holds a role.
	noRoute bool
}

// learn keeps the service's answer about ids.
func (w *whoCounts) learn(ids []string, ans creds.FollowUpTrustAnswer) {
	for _, id := range ids {
		w.links[id] = runstore.LinkNotLinked
	}
	for _, id := range ans.Linked {
		w.links[id] = runstore.LinkLinked
	}
}

// askWhoCounts asks who may steer this follow-up besides its trusted list: the
// credentials service who holds a Fugaro role, then the host who has a say,
// each about those still undecided (docs/followup-trust). A failure that lasts
// stops the run, since it is not "nobody"; a definite refusal leaves a note.
func (r *run) askWhoCounts(ctx context.Context, all []gitprov.Comment, since time.Time) (whoCounts, error) {
	w := whoCounts{trust: followup.NewTrust(r.cfg.Followup, r.follow.pr), links: map[string]string{}}
	note := func(format string, args ...any) {
		s := safetext.Field(r.redact(fmt.Sprintf(format, args...)))
		if utf8.RuneCountInString(s) > maxTrustNote {
			s = safetext.Clip(s, maxTrustNote-1) + "…"
		}
		r.d.Log.Warn("not every comment author could be asked about", "note", s)
		w.notes = append(w.notes, s)
	}
	undecided := func() []gitprov.Comment {
		return slices.DeleteFunc(followup.Undecided(all, since, w.trust), func(c gitprov.Comment) bool { return c.AuthorID == "" })
	}

	// The role needs the association too, so the others are not asked about.
	ids := authorIDs(undecided(), func(c gitprov.Comment) bool { return c.Collaborator })
	if len(ids) > 0 {
		service, err := r.trustService()
		if err != nil {
			return w, err
		}
		if service == nil {
			w.noRoute = true
			note("Fugaro roles were not checked: this job has no credentials service address.")
		}
		w.trust.Roles = map[string]bool{}
		for batch := range slices.Chunk(ids, creds.MaxFollowUpTrustIDs) {
			if w.noRoute {
				break
			}
			ans, err := retrying(ctx, r, "asking who holds a Fugaro role", func() (creds.FollowUpTrustAnswer, error) {
				ans, err := service.FollowUpTrust(ctx, batch)
				if errors.Is(err, creds.ErrFollowUpTrustAbsent) {
					w.noRoute, err = true, nil
				}
				return ans, err
			})
			if err != nil {
				return w, redactedErr{err: err, text: safetext.Screen(r.redact(fmt.Sprintf("asking who counts on PR #%d: %v", r.spec.PR, err)))}
			}
			if w.noRoute {
				note("Fugaro roles were not checked: the credentials service has no route for it; run fugaro update.")
				break
			}
			for _, id := range ans.Trusted {
				w.trust.Roles[id] = true
			}
			w.learn(batch, ans)
		}
	}

	host, ok := r.provider.(gitprov.TrustReader)
	if !ok {
		return w, nil
	}
	left := undecided()
	if len(left) == 0 {
		return w, nil
	}
	ans, err := retrying(ctx, r, "asking the host who counts", func() (gitprov.HostTrust, error) { return host.HostTrust(ctx, left) })
	if err != nil {
		// The error can quote the host's answer, which only the log may hold.
		r.d.Log.Error("the host did not say who counts", "err", safetext.Field(r.redact(err.Error())))
		return w, redactedErr{err: err, text: fmt.Sprintf("asking who counts on PR #%d: the host failed %d times; the run's log says how", r.spec.PR, prAttempts)}
	}
	w.trust.Host = ans.Reasons
	if ans.Refused != "" {
		note("Not every author was checked: %s", ans.Refused)
	}
	if ans.NotAsked > 0 {
		note("Not checked: %s; a follow-up asks the host about a limited number.", Plural(ans.NotAsked, "more author"))
	}
	return w, nil
}

// authorLinks is whether each author of sel is linked to a person, by display
// name. It decides nothing, so a question that fails leaves "unknown" alone.
func (r *run) authorLinks(ctx context.Context, sel followup.Selection, w whoCounts) map[string]string {
	ids := authorIDs(sel.Comments, func(c gitprov.Comment) bool { return w.links[c.AuthorID] == "" })
	if ids = ids[:min(len(ids), creds.MaxFollowUpTrustIDs)]; len(ids) > 0 && !w.noRoute {
		if service, err := r.trustService(); err == nil && service != nil {
			if ans, err := service.FollowUpTrust(ctx, ids); err == nil {
				w.learn(ids, ans)
			}
		}
	}
	var links map[string]string
	for _, c := range sel.Comments {
		if links == nil {
			links = map[string]string{}
		}
		links[c.Author] = runstore.MergeLinks(links[c.Author], cmp.Or(w.links[c.AuthorID], runstore.LinkUnknown))
	}
	return links
}

// trustService is the project's own credentials service, nil when the job names
// none. A workspace's is never asked: the roles are the project's.
func (r *run) trustService() (*creds.ServiceFollowUpTrust, error) {
	url := envLookup(r.d.Env, providers.EnvCredentialsServiceURL)
	if url == "" {
		return nil, nil
	}
	job, err := r.jobName()
	if err != nil {
		return nil, err
	}
	return &creds.ServiceFollowUpTrust{
		URL: url, Job: job, RunIDToken: r.runIDToken,
		IDToken: func(ctx context.Context) (string, error) { return metadataIDToken(ctx, r.d.Env, url) },
	}, nil
}

// authorIDs is each author ID of the comments keep holds for, once.
func authorIDs(comments []gitprov.Comment, keep func(gitprov.Comment) bool) []string {
	var ids []string
	for _, c := range comments {
		if keep(c) && !slices.Contains(ids, c.AuthorID) {
			ids = append(ids, c.AuthorID)
		}
	}
	return ids
}
