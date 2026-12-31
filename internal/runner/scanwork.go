package runner

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/redact"
)

// publicLookupTimeout bounds reading what the start commit holds.
const publicLookupTimeout = time.Minute

// formsIn is what the start commit already holds; tests replace it.
var formsIn = (*gitops.Repo).FormsIn

// scanForSecrets scans every commit of since..until (HEAD when until is empty)
// for the values the run redacts, but for the forms of them that are public: a
// push cannot leak what every commit of the run carries or the repository
// already holds, such as a registry username of "fugaro" (#7548). name is the
// variable whose value was hit, "" when the run knows none.
func (r *run) scanForSecrets(ctx context.Context, since, until string) (scan gitops.WorkScan, name string, err error) {
	forms := slices.DeleteFunc(redact.Forms(r.secretList()), func(f string) bool { return r.publicForms[f] })
	if scan, name, err = r.scanForms(ctx, since, until, forms); err != nil || !scan.Hit {
		return scan, name, err
	}
	private := r.privateForms(ctx, forms)
	if ctx.Err() != nil { // cut off by the stage's end: no verdict on the commits
		return scan, "", ctx.Err()
	}
	if len(private) == len(forms) {
		return scan, name, nil
	}
	return r.scanForms(ctx, since, until, private)
}

func (r *run) scanForms(ctx context.Context, since, until string, forms []string) (scan gitops.WorkScan, name string, err error) {
	hit := func(text string) bool {
		i := slices.IndexFunc(forms, func(f string) bool { return strings.Contains(text, f) })
		if i >= 0 {
			name = r.secretNameOf(forms[i])
		}
		return i >= 0
	}
	if until == "" {
		scan, err = r.repo.ScanWork(ctx, since, hit)
	} else {
		scan, err = r.repo.ScanRange(ctx, since, until, hit)
	}
	return scan, name, err
}

// privateForms is forms without the public ones. A form is judged by itself,
// not with its secret: one line of a stored login can be public and the next
// not. A failed lookup leaves its forms private, and the next hit asks again.
func (r *run) privateForms(ctx context.Context, forms []string) []string {
	if r.publicForms == nil {
		r.publicForms = map[string]bool{}
	}
	own := r.ownCommitText()
	var ask []string
	for _, f := range forms {
		if strings.Contains(own, f) {
			r.publicForms[f] = true
		} else if _, known := r.publicForms[f]; !known {
			ask = append(ask, f)
		}
	}
	// Only a start commit read before the agent ran: a ref is the agent's to move.
	if base := r.workBase(); len(ask) > 0 && gitops.IsFullSHA(base) {
		lctx, cancel := context.WithTimeout(ctx, publicLookupTimeout)
		defer cancel()
		held, err := formsIn(r.repo, lctx, base, ask)
		if err != nil {
			r.d.Log.Warn("reading what the start commit already holds failed", "err", r.redact(err.Error()))
		} else {
			for _, f := range ask {
				r.publicForms[f] = slices.Contains(held, f)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(forms), func(f string) bool { return r.publicForms[f] })
}

// ownCommitText is what Fugaro itself writes on the commits of a run, and the
// branch they are pushed to.
func (r *run) ownCommitText() string {
	text := []string{r.rec.Branch}
	for _, v := range gitops.IdentityFor(r.identity) {
		text = append(text, v)
	}
	if r.stampAuthor != nil {
		text = append(text, r.stampAuthor.Name, r.stampAuthor.Email)
	}
	for _, stage := range []string{"implement", "fix"} {
		for _, t := range r.stampTrailers(r.stageModel(stage)) {
			text = append(text, t.Key, t.Value)
		}
	}
	return strings.Join(text, "\n")
}

// addNamedSecret is addSecret for a value that came in under a variable's name.
func (r *run) addNamedSecret(name, value string) {
	r.addSecret(value)
	r.secMu.Lock()
	defer r.secMu.Unlock()
	if r.secretNames == nil {
		r.secretNames = map[string]string{}
	}
	if _, ok := r.secretNames[value]; !ok {
		r.secretNames[value] = name
	}
}

// secretNameOf is the variable whose value form is a form of, or "".
func (r *run) secretNameOf(form string) string {
	r.secMu.RLock()
	defer r.secMu.RUnlock()
	for _, v := range r.secrets {
		if name := r.secretNames[v]; name != "" && slices.Contains(redact.Forms([]string{v}), form) {
			return name
		}
	}
	return ""
}

// heldValue says which value the scan hit, for a message.
func heldValue(name, unnamed string) string {
	if name == "" {
		return unnamed
	}
	return "the value of " + name
}
