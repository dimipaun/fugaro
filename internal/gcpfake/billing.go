package gcpfake

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Billing is a fake of the Cloud Billing calls Fugaro makes: a project's
// billing info (projects/<id>/billingInfo) and the accounts the caller may
// link a project to (billingAccounts.list). A project it doesn't know is a
// 403, as the real API answers a project the caller can't read.
type Billing struct {
	*Server

	mu      sync.Mutex
	enabled map[string]bool
	account map[string]string // the account linked to a project
	// accounts are the billing accounts the caller may link (id: open); with
	// none registered any account is accepted.
	accounts map[string]bool
	// names are the display names those accounts were added with; an account
	// added without one has none, as an account the API reports without a
	// name.
	names    map[string]string
	currency map[string]string
	crm      *CRM
	hidden   map[string]bool
	links    []Link
	failLink *apiError
	// afterReads counts down the reads of a project's billing info still to be
	// answered before afterFn runs, once (AfterBillingReads).
	afterReads int
	afterFn    func()
}

// Link is an updateBillingInfo the fake accepted.
type Link struct{ Project, Account string }

var (
	billingInfoRE    = regexp.MustCompile(`^/v1/projects/([^/:]+)/billingInfo$`)
	billingAccountRE = regexp.MustCompile(`^/v1/billingAccounts/([^/:]+)$`)
	// billingAccountsRE is the account list's path. The fake answers every
	// account it knows, closed ones included: filtering the closed ones out is
	// the client's rule, not the API's.
	billingAccountsRE = regexp.MustCompile(`^/v1/billingAccounts$`)
	// billingAccountsPage is the page billingAccounts.list answers with when
	// the query asks for none: the real API's own default and maximum.
	billingAccountsPage = 100
)

// NewBilling starts a Cloud Billing fake that lives until the test ends.
func NewBilling(t *testing.T) *Billing {
	t.Helper()
	f := &Billing{enabled: map[string]bool{}, account: map[string]string{}, accounts: map[string]bool{},
		names: map[string]string{}, currency: map[string]string{}, hidden: map[string]bool{}}
	f.Server = newServer(t, f.handle)
	return f
}

// SetBilling makes project known, with billing on or off.
func (f *Billing) SetBilling(project string, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled[project] = enabled
}

// UseCRM makes the projects the Resource Manager fake knows (the ones a
// test created) known here too, without billing until linked.
func (f *Billing) UseCRM(c *CRM) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.crm = c
}

// SetSuspended makes the project keep a link to account while billing is
// disabled (a suspended or closed account).
func (f *Billing) SetSuspended(project, account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled[project], f.account[project] = false, "billingAccounts/"+account
}

// HideBilling makes reads and links of the project's billing answer 403, as
// for a caller without billing.resourceAssociations.list.
func (f *Billing) HideBilling(project string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hidden[project] = true
}

// AddAccount makes billing account id one the caller may link projects to;
// a closed account refuses a link with FAILED_PRECONDITION. It is
// AddAccountNamed without a display name.
func (f *Billing) AddAccount(id string, open bool) {
	f.AddAccountNamed(id, "", open)
}

// AddAccountNamed is AddAccount with the display name billingAccounts.list
// reports the account under ("" for none).
func (f *Billing) AddAccountNamed(id, displayName string, open bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts[id] = open
	f.names[id] = displayName
}

// SetCurrency makes billing account id billed in code; USD where it is not set.
func (f *Billing) SetCurrency(id, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.currency[id] = code
}

// FailLinks makes every link answer code, status and msg. A code of 0 lifts it.
func (f *Billing) FailLinks(code int, status, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failLink = nil
	if code != 0 {
		f.failLink = &apiError{code: code, status: status, msg: msg}
	}
}

// Attempts counts the writes (PUTs) received, accepted or refused: a test
// that says "nothing was written" asserts this is zero, so it fails when a
// write is attempted even though the fake refuses it.
func (f *Billing) Attempts() int {
	n := 0
	for _, r := range f.Requests() {
		if r.Method != http.MethodGet {
			n++
		}
	}
	return n
}

// AfterBillingReads runs fn once, after the next n reads of a project's
// billing info have been answered, and not while the fake's own lock is held.
// It is for a test that needs the world to change between two of one run's
// reads of the same project — the plan's, which decides what to do, and the
// guard read infra.LinkBilling makes before a write, which refuses to replace
// a link that appeared in between. The confirmation that used to sit between
// the two no longer reads a line (T7, docs/no-prompt-policy), so a test that
// took its moment there takes it here: n counts the reads before the one the
// run decides on.
func (f *Billing) AfterBillingReads(n int, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.afterReads, f.afterFn = n, fn
}

// Links are the updateBillingInfo calls accepted so far.
func (f *Billing) Links() []Link {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Link(nil), f.links...)
}

// listAccounts answers billingAccounts.list: every account the fake knows, in
// ID order, paged as the query asks (pageSize, then pageToken as the offset of
// the next page, like the other fakes' listings).
func (f *Billing) listAccounts(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.accounts))
	for id := range f.accounts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if size <= 0 {
		size = billingAccountsPage
	}
	start, _ := strconv.Atoi(q.Get("pageToken"))
	start = min(max(start, 0), len(ids))
	end := min(start+size, len(ids))
	out := make([]any, 0, end-start)
	for _, id := range ids[start:end] {
		out = append(out, map[string]any{"name": "billingAccounts/" + id, "displayName": f.names[id], "open": f.accounts[id]})
	}
	resp := map[string]any{"billingAccounts": out}
	if end < len(ids) {
		resp["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (f *Billing) handle(w http.ResponseWriter, r *http.Request, req []byte) {
	if r.Method == http.MethodGet && billingAccountsRE.MatchString(r.URL.Path) {
		f.listAccounts(w, r)
		return
	}
	if a := billingAccountRE.FindStringSubmatch(r.URL.Path); a != nil && r.Method == http.MethodGet {
		f.mu.Lock()
		currency := cmpOr(f.currency[a[1]], "USD")
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"name": "billingAccounts/" + a[1], "open": true, "currencyCode": currency})
		return
	}
	m := billingInfoRE.FindStringSubmatch(r.URL.Path)
	if m == nil || (r.Method != http.MethodGet && r.Method != http.MethodPut) {
		f.unhandled(w, r)
		return
	}
	after := f.billingInfo(w, r, m[1], req)
	if after != nil {
		after()
	}
}

// billingInfo answers one project's billing info, and returns the hook the
// caller must run once this reply has been written — outside the lock, since
// the hook is what a test uses to change the state the next read answers from
// (AfterBillingRead).
func (f *Billing) billingInfo(w http.ResponseWriter, r *http.Request, project string, req []byte) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, known := f.enabled[project]; !known && f.crm != nil && f.crm.Has(project) {
		f.enabled[project] = false
	}
	if f.hidden[project] {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
		return nil
	}
	if r.Method == http.MethodPut {
		f.link(w, project, req)
		return nil
	}
	on, ok := f.enabled[project]
	if !ok {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
		return nil
	}
	body := map[string]any{"name": "projects/" + project + "/billingInfo", "projectId": project, "billingEnabled": on}
	if on || f.account[project] != "" {
		body["billingAccountName"] = cmpOr(f.account[project], "billingAccounts/000000-000000-000000")
	}
	writeJSON(w, http.StatusOK, body)
	if f.afterFn == nil {
		return nil
	}
	f.afterReads--
	if f.afterReads > 0 {
		return nil
	}
	after := f.afterFn
	f.afterFn, f.afterReads = nil, 0
	return after
}

func (f *Billing) link(w http.ResponseWriter, project string, body []byte) {
	if _, ok := f.enabled[project]; !ok {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
		return
	}
	if f.account[project] != "" || f.enabled[project] {
		// The fake refuses a replacement with 403. It does not model the real
		// API's documented replace behaviour (updateBillingInfo on a linked
		// project replaces the link for a caller allowed to), so it proves
		// only that init does not try, which is what Attempts asserts.
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller may not replace the project's existing billing link")
		return
	}
	if f.failLink != nil {
		writeError(w, f.failLink.code, f.failLink.status, f.failLink.msg)
		return
	}
	var in struct {
		BillingAccountName string `json:"billingAccountName"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "bad body")
		return
	}
	id := strings.TrimPrefix(in.BillingAccountName, "billingAccounts/")
	if len(f.accounts) > 0 {
		open, ok := f.accounts[id]
		switch {
		case !ok:
			writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission to link to this billing account")
			return
		case !open:
			writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "Billing account "+id+" is closed")
			return
		}
	}
	f.enabled[project], f.account[project] = true, in.BillingAccountName
	f.links = append(f.links, Link{Project: project, Account: id})
	writeJSON(w, http.StatusOK, map[string]any{"name": "projects/" + project + "/billingInfo", "projectId": project,
		"billingEnabled": true, "billingAccountName": in.BillingAccountName})
}
