package infra

// Creating the GCP project, adding Firebase to it and linking billing
// (M11 task 16, design m11-setup-and-skills.md §3.1 "Project", §14 items 3
// and 6). Everything here is the user's own call, with the user's
// credentials, and nothing here confirms anything: the CLI's project stage
// owns the two typed confirmations (the project's ID, then the billing
// account's), and --yes reaches neither.
//
// The documented path is Cloud Resource Manager v3 projects.create (a
// long-running operation, polled), then Firebase Management v1beta1
// projects.addFirebase (also an operation), then, only when the user passes
// --link-billing and types the account's ID, Cloud Billing
// projects.updateBillingInfo. The parent is set only from --parent; an
// organization is never guessed. These clients set no quota project of their
// own: the project being created cannot pay for its own creation, so the
// calls use the one in the user's Application Default Credentials (or
// GOOGLE_CLOUD_QUOTA_PROJECT), which the confirmation states. That quota
// project also pays for the first enables on the new project, Service Usage
// first; QuotaProjectAPIsOff reads beforehand which of those APIs it lacks.
//
// Deliberate deviations from the design text: this stage does not list the
// caller's billing accounts (billingAccounts.list) even to guide, because
// that reveals every account the user can reach and the account is theirs to
// name; it prints the gcloud line with a placeholder, and the user names the
// account.
//
// That rule is no longer the whole tree's (W4.5, the owner's answer to D6).
// The setup wizard's billing question does list the operator's open accounts,
// by number, so they can pick one instead of looking its ID up — through
// internal/billing, whose package doc writes the reversal and all of its
// bounds down. The conditions under which the list is asked for are those and
// no others: a real terminal, not --non-interactive, not --json, not a coding
// agent's session (internal/cli's canType(), asked once, in that one call
// site), open accounts only, an ID and a display name only, no cache, no
// file, no log. Everywhere else — here, in this stage, and in every other
// command — the rule stands as it is written above. What never happens
// anywhere, the picker included, is printing the account a project is already
// linked to: this file reads that link for its presence and never for its
// name (ProjectInfo carries no account field), and no run prints one.
//
// The project an installation lives in is one fugaro setup created, or one it
// adopted (the owner's ruling of 2026-11-22): an ID that already exists and
// holds nothing of Fugaro's is used as if setup had created it. CreateProject
// labels the projects it makes CreatedLabelKey=CreatedLabelValue in the create
// request itself, so the label is there from the project's first moment; the
// run that adopts a project writes CreatedLabelKey=AdoptedLabelValue instead,
// because the value states the project's origin and an adopted project's
// origin is not this program. Either value is what a later run of fugaro setup
// that finds the ID taken reads to tell a project of Fugaro's own (one whose
// earlier run stopped for billing, or before its installation was applied: the
// resume) from a project someone else made, which it still refuses.
// The label is a statement about the project's origin and not a privilege:
// anyone who may update the project can set it. A managed project still needs
// the creation fact in its runs bucket, which the creating run writes, or, for
// a resumed creation, the resuming run only after the person types the
// project's ID at their own terminal (internal/cli's confirmResumedMark): the
// label alone never marks a project.
//
// UNVERIFIED against the real services (the design's §14 items 3 and 6;
// the fakes in internal/gcpfake encode what the documentation says, not
// what was observed):
//   - how long a new project takes to become readable (reads answer 403
//     meanwhile: WaitProject retries for a bounded time);
//   - addFirebase's operation polling and the time it takes;
//   - which organization-policy constraints refuse project creation, and the
//     exact text of their errors (surfaced verbatim, with a likely cause);
//   - the billing quota per account (an account linked to its limit of
//     projects refuses; the error is surfaced verbatim);
//   - whether a project ID is reusable or reserved after a failed create,
//     and the full list of restricted words in an ID (ValidateNewProjectID
//     refuses only the ones the documentation names);
//   - the picker's permissions (W4.5): whether the roles an operator setting
//     Fugaro up holds grant billing.accounts.list, and what the API answers
//     when they do not. internal/billing surfaces that as its typed
//     ErrNoPermission, and internal/gcpfake answers the documented
//     PERMISSION_DENIED rather than an observed one.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	billing "google.golang.org/api/cloudbilling/v1"
	crm3 "google.golang.org/api/cloudresourcemanager/v3"
	firebase "google.golang.org/api/firebase/v1beta1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	serviceusage "google.golang.org/api/serviceusage/v1"

	"github.com/dimipaun/fugaro/internal/shellword"
)

// ProjectClients are the clients of the project stage: Resource Manager v3,
// Firebase Management and Cloud Billing. No quota project is set on them.
type ProjectClients struct {
	CRM      *crm3.Service
	Firebase *firebase.Service
	Billing  *billing.APIService
	// ServiceUsage turns on the APIs a created project is then billed through
	// (EnableForProject); nil without its endpoint under fakes.
	ServiceUsage *serviceusage.Service
}

// ProjectEndpoints override the APIs' roots, so fakes can stand in.
type ProjectEndpoints struct {
	ResourceManager, Firebase, Billing string
	// ServiceUsage is optional: without it (and with no_auth) there is no client.
	ServiceUsage string
	// QuotaProject is the project every call is billed to, named by the caller
	// (an installation's own project). Empty names none: the credentials' own
	// quota project then applies, which only a call that has no project of its
	// own yet (the creation of one) may leave to it.
	QuotaProject string
}

// NewProjectClients connects with the user's credentials (noAuth: none, for
// fakes, which then need every endpoint).
func NewProjectClients(ctx context.Context, e ProjectEndpoints, noAuth bool, hc *http.Client) (*ProjectClients, error) {
	if noAuth {
		for name, v := range map[string]string{"resource_manager": e.ResourceManager, "firebase_management": e.Firebase, "cloud_billing": e.Billing} {
			if v == "" {
				return nil, fmt.Errorf("endpoints: no_auth is set but the %s endpoint is not", name)
			}
		}
	}
	opts := func(endpoint string) []option.ClientOption {
		out := []option.ClientOption{option.WithLogger(discardLogger)}
		if endpoint != "" {
			out = append(out, option.WithEndpoint(endpoint))
		}
		if noAuth {
			out = append(out, option.WithoutAuthentication())
		} else if e.QuotaProject != "" {
			out = append(out, option.WithQuotaProject(e.QuotaProject))
		}
		if hc != nil {
			out = append(out, option.WithHTTPClient(hc))
		}
		return out
	}
	var c ProjectClients
	var err error
	if c.CRM, err = crm3.NewService(ctx, opts(e.ResourceManager)...); err != nil {
		return nil, fmt.Errorf("connecting to Resource Manager: %w", err)
	}
	if c.Firebase, err = firebase.NewService(ctx, opts(e.Firebase)...); err != nil {
		return nil, fmt.Errorf("connecting to Firebase Management: %w", err)
	}
	if c.Billing, err = billing.NewService(ctx, opts(e.Billing)...); err != nil {
		return nil, fmt.Errorf("connecting to Cloud Billing: %w", err)
	}
	if !noAuth || e.ServiceUsage != "" {
		if c.ServiceUsage, err = serviceusage.NewService(ctx, opts(e.ServiceUsage)...); err != nil {
			return nil, fmt.Errorf("connecting to Service Usage: %w", err)
		}
	}
	return &c, nil
}

// ServiceUsageAPI is enabled first: the other enables go through it.
const ServiceUsageAPI = "serviceusage.googleapis.com"

// ProjectBillingAPIs are the APIs the calls made on a project this run created
// are billed through, once the project itself is their quota project.
var ProjectBillingAPIs = []string{"cloudresourcemanager.googleapis.com", "firebase.googleapis.com", "cloudbilling.googleapis.com"}

// PropagationRetries are the waits while a fresh enable or project propagates:
// a few minutes in all. Tests replace them.
var PropagationRetries = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	30 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}

// RetryUserProjectDenied runs call, and again on PropagationRetries while it
// answers USER_PROJECT_DENIED (a new project not yet usable as a quota
// project) or SERVICE_DISABLED (an API just enabled has not propagated). It
// gives up with the error it last saw.
func RetryUserProjectDenied(ctx context.Context, call func() error) error {
	for i := 0; ; i++ {
		err := call()
		if r := errorReason(err); err == nil || (r != "USER_PROJECT_DENIED" && r != "SERVICE_DISABLED") || i >= len(PropagationRetries) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(PropagationRetries[i]):
		}
	}
}

// QuotaProjectAPIsOff names, of Service Usage and ProjectBillingAPIs, the
// ones that are off on quota, the project that pays for the first enables.
// With Service Usage itself off nothing can be read, so all are named; a
// refused read is an error (ProjectDenied), never "off".
func QuotaProjectAPIsOff(ctx context.Context, pc *ProjectClients, quota string) ([]string, error) {
	if pc.ServiceUsage == nil {
		return nil, nil
	}
	all := append([]string{ServiceUsageAPI}, ProjectBillingAPIs...)
	var off []string
	for _, api := range all {
		st, err := pc.ServiceUsage.Services.Get("projects/" + quota + "/services/" + api).Context(ctx).Do()
		if svc, disabled := disabledAny(err); disabled && svc == ServiceUsageAPI {
			return all, nil
		}
		if err != nil {
			return nil, classify(err, "reading "+api+" on project "+quota)
		}
		if st.State != "ENABLED" {
			off = append(off, api)
		}
	}
	return off, nil
}

// EnableForProject turns on Service Usage and then each of ProjectBillingAPIs
// in project, calling done(api) after each. Without a Service Usage client
// (fakes with no endpoint for it) there is nothing to call.
func EnableForProject(ctx context.Context, pc *ProjectClients, project string, done func(api string)) error {
	if pc.ServiceUsage == nil {
		return nil
	}
	for _, api := range append([]string{ServiceUsageAPI}, ProjectBillingAPIs...) {
		if err := EnableService(ctx, &Clients{ServiceUsage: pc.ServiceUsage}, project, api); err != nil {
			return err
		}
		if done != nil {
			done(api)
		}
	}
	return nil
}

var (
	// billingAccountRE is a billing account's ID: three groups of six
	// uppercase hexadecimal digits.
	billingAccountRE = regexp.MustCompile(`^[0-9A-F]{6}-[0-9A-F]{6}-[0-9A-F]{6}$`)
	parentRE         = regexp.MustCompile(`^(organizations|folders)/[0-9]{1,20}$`)
	displayNameRE    = regexp.MustCompile(`^[A-Za-z0-9'"!\- ]{4,30}$`)
	// restrictedInID are the words a project ID may not contain.
	restrictedInID = []string{"google", "ssl", "null", "undefined"}
)

// ValidateNewProjectID refuses an ID Google would refuse (6 to 30
// characters of a-z, 0-9 and -, starting with a letter and not ending with a
// hyphen, no restricted word), before any call is made.
func ValidateNewProjectID(id string) error {
	if !ValidProjectID(id) {
		return userErr("%q is not a project ID (6 to 30 characters of a-z, 0-9 and '-', starting with a letter and not ending with '-')", id)
	}
	for _, w := range restrictedInID {
		if strings.Contains(id, w) {
			return userErr("project ID %q contains %q, which Google does not allow in an ID", id, w)
		}
	}
	return nil
}

// ValidateParent accepts organizations/N or folders/N (and nothing else).
func ValidateParent(p string) error {
	if !parentRE.MatchString(p) {
		return userErr("--parent %q is not organizations/<number> or folders/<number>", p)
	}
	return nil
}

// ValidateDisplayName accepts what Google does for a project's name.
func ValidateDisplayName(n string) error {
	if !displayNameRE.MatchString(n) {
		return userErr("--display-name %q must be 4 to 30 letters, digits, spaces, quotes, hyphens or '!'", n)
	}
	return nil
}

// ValidateBillingAccount accepts a billing account's bare ID, such as
// 0123AB-4567CD-89EF01 (no billingAccounts/ prefix).
func ValidateBillingAccount(a string) error {
	if !billingAccountRE.MatchString(a) {
		return userErr("--link-billing %q is not a billing account ID (three groups of six uppercase hex digits, such as 0123AB-4567CD-89EF01)", a)
	}
	return nil
}

// ProjectErrorKind says what a project call's failure means for the stage.
type ProjectErrorKind string

const (
	ProjectTaken     ProjectErrorKind = "taken"        // the ID is held by a project the caller cannot read
	ProjectDeleted   ProjectErrorKind = "deleted"      // the project is DELETE_REQUESTED
	ProjectAPIOff    ProjectErrorKind = "api-disabled" // an API is off on the credentials' quota project
	ProjectDenied    ProjectErrorKind = "denied"       // a permission or an organization policy refused
	ProjectLinkGuard ProjectErrorKind = "link-guard"   // billing is, or may now be, linked: nothing was written
	ProjectOther     ProjectErrorKind = "other"
)

// ProjectError is a failed project call: the service's own text, verbatim,
// and the likely cause and the one-line fix where there is one.
type ProjectError struct {
	Kind ProjectErrorKind
	Err  error
	// Refused is whether the call was refused for want of a permission or
	// because of an organization policy: the case the CLI answers with one
	// helpful line naming what to ask the organization for (init_project.go,
	// the owner's ruling of 2026-10-23). It is set for a 403 and for the other
	// shapes the same refusal takes (a 400 whose own text reads like one, and
	// an operation's PERMISSION_DENIED or FAILED_PRECONDITION).
	//
	// It is deliberately false for everything else this classification
	// recognises: a quota (a 429, or RESOURCE_EXHAUSTED), an API that is off
	// on the credentials' quota project, a billing account that is closed or
	// an ID that is taken all keep the message they always had, and the CLI
	// prints that message unchanged.
	Refused bool
	// Hint is the likely cause; Fix is the one line to run or do.
	Hint, Fix string
}

func (e *ProjectError) Error() string {
	if e.Hint == "" {
		return e.Err.Error()
	}
	return e.Err.Error() + "; likely cause: " + e.Hint
}
func (e *ProjectError) Unwrap() error { return e.Err }

// ProjectInfo is what a read of the project found.
type ProjectInfo struct {
	// Exists is whether the caller can read the project. A project that does
	// not exist and one the caller may not read look the same (Google
	// answers 403 for both), which is why a create's own refusal, not this,
	// says "taken".
	Exists bool
	State  string // ACTIVE, DELETE_REQUESTED, ...
	// CreatedLabel is the value of CreatedLabelKey on the project, verbatim:
	// "" when the project carries no such label at all. CreatedByFugaro and
	// AdoptedByFugaro read the two values this program writes; a project
	// carrying the key with any other value is one this program did not
	// write, and it is refused rather than adopted.
	CreatedLabel string
	Firebase     bool
	// BillingKnown is false when the caller cannot read the project's
	// billing; BillingEnabled is meaningful only when it is true. The
	// account the project is linked to is deliberately not read out.
	BillingKnown, BillingEnabled bool
	// BillingLinked is whether a billing account is named at all, enabled
	// or not (a suspended or closed account keeps its link): such a link is
	// never replaced.
	BillingLinked bool
}

// CreatedByFugaro is whether the project carries the label CreateProject puts
// on every project it creates (CreatedLabelKey=CreatedLabelValue).
func (i ProjectInfo) CreatedByFugaro() bool { return i.CreatedLabel == CreatedLabelValue }

// AdoptedByFugaro is whether it carries CreatedLabelKey=AdoptedLabelValue
// instead: the label the run that adopted an existing project writes. It says
// the project is Fugaro's own without saying Fugaro created it.
func (i ProjectInfo) AdoptedByFugaro() bool { return i.CreatedLabel == AdoptedLabelValue }

// ReadProject reads the project, its Firebase resource and its billing
// state. It changes nothing.
func ReadProject(ctx context.Context, pc *ProjectClients, id string) (ProjectInfo, error) {
	var info ProjectInfo
	p, err := pc.CRM.Projects.Get("projects/" + id).Context(ctx).Do()
	switch {
	case isAbsent(err):
		return info, nil
	case err != nil:
		return info, classify(err, "reading project "+id)
	}
	info.Exists, info.State = true, p.State
	info.CreatedLabel = p.Labels[CreatedLabelKey]
	if p.State != "" && p.State != "ACTIVE" {
		return info, nil
	}
	if _, err := pc.Firebase.Projects.Get("projects/" + id).Context(ctx).Do(); err == nil {
		info.Firebase = true
	} else if !isAbsent(err) {
		return info, classify(err, "reading project "+id+"'s Firebase resource")
	}
	bi, err := pc.Billing.Projects.GetBillingInfo("projects/" + id).Context(ctx).Do()
	switch {
	case err == nil:
		info.BillingKnown, info.BillingEnabled, info.BillingLinked = true, bi.BillingEnabled, bi.BillingAccountName != ""
	case isAbsent(err):
		// Billing cannot be read: unknown, never assumed on or off.
	default:
		return info, classify(err, "reading project "+id+"'s billing")
	}
	return info, nil
}

func isAbsent(err error) bool {
	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code == 0 {
		return false
	}
	if ge.Code == http.StatusNotFound {
		return true
	}
	if ge.Code == http.StatusForbidden {
		_, off := disabledAny(err)
		return !off && errorReason(err) != "USER_PROJECT_DENIED"
	}
	return false
}

// errorReason is the ErrorInfo reason of a Google error, if it has one.
func errorReason(err error) string {
	var ge *googleapi.Error
	if !errors.As(err, &ge) {
		return ""
	}
	for _, d := range ge.Details {
		if m, ok := d.(map[string]any); ok && m["@type"] == "type.googleapis.com/google.rpc.ErrorInfo" {
			r, _ := m["reason"].(string)
			return r
		}
	}
	return ""
}

// disabledAny is the service a SERVICE_DISABLED answer names and the
// consumer (the credentials' quota project) it names.
func disabledAny(err error) (service string, off bool) {
	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code != http.StatusForbidden {
		return "", false
	}
	for _, d := range ge.Details {
		m, ok := d.(map[string]any)
		if !ok || m["@type"] != "type.googleapis.com/google.rpc.ErrorInfo" || m["reason"] != "SERVICE_DISABLED" {
			continue
		}
		md, _ := m["metadata"].(map[string]any)
		s, _ := md["service"].(string)
		return s, true
	}
	return "", false
}

// classify turns a Google error into a ProjectError, keeping its text.
func classify(err error, what string) error {
	var ge *googleapi.Error
	wrapped := fmt.Errorf("%s: %w", what, err)
	if !errors.As(err, &ge) {
		return &ProjectError{Kind: ProjectOther, Err: wrapped}
	}
	if svc, off := disabledAny(err); off {
		consumer := ""
		for _, d := range ge.Details {
			if m, ok := d.(map[string]any); ok {
				if md, ok := m["metadata"].(map[string]any); ok {
					consumer, _ = md["consumer"].(string)
				}
			}
		}
		quota := strings.TrimPrefix(consumer, "projects/")
		hint := "the " + svc + " API is disabled on the quota project of your credentials"
		fix := "gcloud services enable " + shellword.Quote(svc) + " --project <the quota project of your credentials>"
		if quota != "" {
			hint = "the " + svc + " API is disabled on " + quota + ", the quota project of your credentials"
			fix = "gcloud services enable " + shellword.Quote(svc) + " --project " + shellword.Quote(quota)
		}
		return &ProjectError{Kind: ProjectAPIOff, Err: wrapped, Hint: hint, Fix: fix}
	}
	if errorReason(err) == "USER_PROJECT_DENIED" {
		return &ProjectError{Kind: ProjectDenied, Err: wrapped,
			Hint: "you may not use the quota project of your credentials (USER_PROJECT_DENIED), which is not the same as the project being missing; you need roles/serviceusage.serviceUsageConsumer on it",
			Fix:  "gcloud auth application-default set-quota-project <a project you may use>"}
	}
	switch ge.Code {
	case http.StatusForbidden:
		// A 403 is always "you may not": a permission the caller lacks, or an
		// organization policy. (An API that is off and a quota project the
		// caller may not use are 403s too, and both were answered above.)
		return &ProjectError{Kind: ProjectDenied, Err: wrapped, Refused: true}
	case http.StatusBadRequest:
		// A 400 is a refusal only when its own text says so: the code alone
		// cannot tell a missing permission or a violated constraint from the
		// other 400s these APIs answer with, and a closed billing account is
		// one of those — a helpful line about a role would be false of it.
		return &ProjectError{Kind: ProjectDenied, Err: wrapped, Refused: refusalWords(ge.Message)}
	case http.StatusTooManyRequests:
		// A quota: the service's own text, and no helpful line (the ruling of
		// 2026-10-23 keeps a quota's message as it was).
		return &ProjectError{Kind: ProjectDenied, Err: wrapped}
	}
	return &ProjectError{Kind: ProjectOther, Err: wrapped}
}

// refusalWords are the words a 400's own message holds when the call was
// refused for want of a permission or because of an organization policy. A
// message that names a quota is not a refusal whatever else it says: a quota
// has its own message, and "exceeded" is not a role the caller can be granted.
func refusalWords(message string) bool {
	m := strings.ToLower(message)
	if strings.Contains(m, "quota") {
		return false
	}
	for _, w := range []string{"permission", "constraint", "organization policy", "forbidden"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

// refusedOperation is refusalWords for a long-running operation's own error,
// whose code is a google.rpc.Code rather than an HTTP status: 7 is
// PERMISSION_DENIED and 9 is FAILED_PRECONDITION, which is how an organization
// policy answers. 8 (RESOURCE_EXHAUSTED) is a quota, and every other code is
// not a refusal.
func refusedOperation(code int64, message string) bool {
	switch code {
	case 7:
		return true
	case 9:
		return refusalWords(message)
	}
	return false
}

// CreatedLabelKey is the label that says a project is one of Fugaro's own,
// and its value says how it became one: CreatedLabelValue for a project
// fugaro setup created (CreateProject sends it in the create request), and
// AdoptedLabelValue for one it adopted because it was there and held nothing
// of Fugaro's (internal/cli's project stage). A later run reads it to tell a
// project it may resume from one it must refuse.
const (
	CreatedLabelKey   = "fugaro_created"
	CreatedLabelValue = "true"
	AdoptedLabelValue = "adopted"
)

// WriteAdoptedLabel records that project is one fugaro setup adopted: it
// writes CreatedLabelKey=AdoptedLabelValue, and it refuses a project that
// carries the key with any value at all. The value states where the project
// came from, and the label is written once, by the run that made the project
// Fugaro's — CreateProject's create request for a created one, this for an
// adopted one. Nothing here re-reads whether the project held anything of
// Fugaro's: that read is the caller's (internal/cli's footprint), and this
// writes what it decided.
//
// Everything else is the shape managed.writeManagedLabel writes the other
// label in: the project is read first, every other label is kept, and the
// whole object is written back with one label added — projects.update
// replaces the project's editable state with the request's, so a body holding
// only labels would take the owner's display name off the project.
func WriteAdoptedLabel(ctx context.Context, c *Clients, project string) error {
	if project == "" {
		return fmt.Errorf("refusing to write the %s label: no project name", CreatedLabelKey)
	}
	if c == nil || c.CRM == nil {
		return fmt.Errorf("refusing to label %s as %s=%s: no Resource Manager client", project, CreatedLabelKey, AdoptedLabelValue)
	}
	p, err := c.CRM.Projects.Get(project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("reading project %s before labelling it %s=%s: %w", project, CreatedLabelKey, AdoptedLabelValue, err)
	}
	if v := p.Labels[CreatedLabelKey]; v != "" {
		return fmt.Errorf("refusing to label %s as %s=%s: it already carries %s=%s, and the label is written once, by the run that made the project Fugaro's", project, CreatedLabelKey, AdoptedLabelValue, CreatedLabelKey, v)
	}
	labels := make(map[string]string, len(p.Labels)+1)
	for k, v := range p.Labels {
		labels[k] = v
	}
	labels[CreatedLabelKey] = AdoptedLabelValue
	p.Labels = labels
	if _, err := c.CRM.Projects.Update(project, p).Context(ctx).Do(); err != nil {
		return fmt.Errorf("labelling project %s %s=%s: %w", project, CreatedLabelKey, AdoptedLabelValue, err)
	}
	return nil
}

// CreateSpec is what the user confirmed.
type CreateSpec struct {
	ID, DisplayName string
	// Parent is organizations/N or folders/N; empty means no parent (the
	// project is created outside any organization). It is never guessed.
	Parent string
	// OnOperation, when set, is told the create's operation name as soon as
	// it is known, so a run that then times out can say what to wait for.
	OnOperation func(name string)
}

// Wait is how the operation polls and the reads wait for a new project to
// become readable. Tests replace it.
var Wait = struct {
	Interval time.Duration
	Tries    int
}{Interval: 3 * time.Second, Tries: 100}

func sleep(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(Wait.Interval):
		return nil
	}
}

// Suffix is the random part of the ID suggested when one is taken. Tests
// replace it.
var Suffix = func() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// SuggestProjectID is an ID near id that is valid and unlikely to be taken:
// id (cut to fit) and a random suffix.
func SuggestProjectID(id string) string {
	suf := Suffix()
	if max := 30 - 1 - len(suf); len(id) > max {
		id = id[:max]
	}
	return strings.TrimRight(id, "-") + "-" + suf
}

// CreateProject creates the project and waits for the operation. An ID held
// by a project the caller cannot read is a ProjectTaken error.
//
// Its return is the creation fact, and the only one: a caller that gets nil
// here created the project, and a project Fugaro created is a project Fugaro
// manages (the owner's addendum of 2026-10-15; design D56/D57, Task 0.1 of
// docs/managed-projects/implementation-plan.md). init turns it into
// initResult.Created and records it in the runs bucket
// (internal/infra/managed.WriteMarker, called from init's markCreated);
// nothing here writes that object, because at this moment the bucket does
// not exist yet. AddFirebase is deliberately not part of the fact: it runs
// on projects that already existed (D73).
func CreateProject(ctx context.Context, pc *ProjectClients, s CreateSpec) error {
	if err := ValidateNewProjectID(s.ID); err != nil {
		return err
	}
	if s.Parent != "" {
		if err := ValidateParent(s.Parent); err != nil {
			return err
		}
	}
	op, err := pc.CRM.Projects.Create(&crm3.Project{ProjectId: s.ID, DisplayName: s.DisplayName, Parent: s.Parent, Labels: map[string]string{CreatedLabelKey: CreatedLabelValue}}).Context(ctx).Do()
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == http.StatusConflict {
		return &ProjectError{Kind: ProjectTaken, Err: fmt.Errorf("creating project %s: %w", s.ID, err),
			Hint: "the ID is held by another project (possibly one in someone else's account, one deleted in the last 30 days, or one you created a moment ago that cannot be read yet), and project IDs are global and never reused",
			Fix:  "if an earlier run of yours created " + s.ID + " a moment ago (it said \"created but cannot be read yet\" or timed out), this is the resume: wait a few minutes and rerun with the same ID; only if not, choose another --gcp-project, such as " + SuggestProjectID(s.ID)}
	}
	if err != nil {
		return orgPolicyHint(classify(err, "creating project "+s.ID))
	}
	if s.OnOperation != nil {
		s.OnOperation(op.Name)
	}
	for i := 0; !op.Done; i++ {
		if i >= Wait.Tries {
			return &ProjectError{Kind: ProjectOther, Err: fmt.Errorf("creating project %s: the operation %s is not done yet", s.ID, op.Name),
				Fix: "rerun fugaro setup with the same ID to continue once it is: it resumes a project it created"}
		}
		if err := sleep(ctx); err != nil {
			return err
		}
		if op, err = pc.CRM.Operations.Get(op.Name).Context(ctx).Do(); err != nil {
			return classify(err, "waiting for project "+s.ID+"'s creation")
		}
	}
	if op.Error != nil {
		e := fmt.Errorf("creating project %s: %s (code %d)", s.ID, op.Error.Message, op.Error.Code)
		if op.Error.Code == 6 { // ALREADY_EXISTS
			return &ProjectError{Kind: ProjectTaken, Err: e, Hint: "the ID is held by another project"}
		}
		return orgPolicyHint(&ProjectError{Kind: ProjectDenied, Err: e, Refused: refusedOperation(op.Error.Code, op.Error.Message)})
	}
	return nil
}

// orgPolicyHint adds the likely cause to a refusal that reads like an
// organization policy or a missing permission; the text stays verbatim.
func orgPolicyHint(err error) error {
	var pe *ProjectError
	if !errors.As(err, &pe) || pe.Kind != ProjectDenied || pe.Hint != "" {
		return err
	}
	m := strings.ToLower(pe.Err.Error())
	switch {
	case strings.Contains(m, "polic") || strings.Contains(m, "constraint"):
		pe.Hint = "an organization policy forbids creating a project here; ask your organization's administrator, or create it under a --parent that allows it"
	default:
		pe.Hint = "you may lack resourcemanager.projects.create (on the --parent organization or folder, or on your account's own organization); ask your administrator"
	}
	return pe
}

// WaitReadable reads the project until it is ACTIVE: a new project answers
// 403 for a while. It gives up after Wait.Tries reads.
func WaitReadable(ctx context.Context, pc *ProjectClients, id string) error {
	for i := 0; ; i++ {
		p, err := pc.CRM.Projects.Get("projects/" + id).Context(ctx).Do()
		switch {
		case err == nil && p.State == "ACTIVE":
			return nil
		case err == nil:
			return &ProjectError{Kind: ProjectOther, Err: fmt.Errorf("project %s is %s, not ACTIVE", id, p.State)}
		case !isAbsent(err):
			return classify(err, "reading project "+id)
		case i >= Wait.Tries:
			return &ProjectError{Kind: ProjectOther, Err: fmt.Errorf("project %s was created but cannot be read yet: %w", id, err),
				Fix: "rerun fugaro setup with the same ID in a few minutes: it resumes the project it created once it can be read"}
		}
		if err := sleep(ctx); err != nil {
			return err
		}
	}
}

// AddFirebase adds Firebase to the project and waits for the operation. It
// is not the creation fact: init calls it for a project it just created and
// for one that already existed (init_project.go), and only the first makes
// the project managed (Task 0.1's step 2, D73).
func AddFirebase(ctx context.Context, pc *ProjectClients, id string) error {
	op, err := pc.Firebase.Projects.AddFirebase("projects/"+id, &firebase.AddFirebaseRequest{}).Context(ctx).Do()
	if err != nil {
		return classify(err, "adding Firebase to project "+id)
	}
	for i := 0; !op.Done; i++ {
		if i >= Wait.Tries {
			return &ProjectError{Kind: ProjectOther, Err: fmt.Errorf("adding Firebase to project %s: the operation %s is not done yet", id, op.Name),
				Fix: "rerun fugaro setup to continue once it is"}
		}
		if err := sleep(ctx); err != nil {
			return err
		}
		if op, err = pc.Firebase.Operations.Get(op.Name).Context(ctx).Do(); err != nil {
			return classify(err, "waiting for Firebase on project "+id)
		}
	}
	if op.Error != nil {
		return &ProjectError{Kind: ProjectDenied, Err: fmt.Errorf("adding Firebase to project %s: %s (code %d)", id, op.Error.Message, op.Error.Code)}
	}
	return nil
}

// VerifyFirebase refuses unless the project has its Firebase resource.
func VerifyFirebase(ctx context.Context, pc *ProjectClients, id string) error {
	if _, err := pc.Firebase.Projects.Get("projects/" + id).Context(ctx).Do(); err != nil {
		return classify(err, "verifying Firebase on project "+id)
	}
	return nil
}

// LinkBilling links the billing account to the project: the one call that
// can commit the user's money. It never relinks: a project that already has
// billing is the caller's to have refused before this.
//
// expectNoLink is the guard for a project this run did not create: the
// billing is read again right before the write, and the write is refused
// (ProjectLinkGuard, nothing sent) if an account is now linked or the read
// fails. The invariant "never replace a link" lives with the only write.
func LinkBilling(ctx context.Context, pc *ProjectClients, id, account string, expectNoLink bool) error {
	if err := ValidateBillingAccount(account); err != nil {
		return err
	}
	if expectNoLink {
		bi, err := pc.Billing.Projects.GetBillingInfo("projects/" + id).Context(ctx).Do()
		switch {
		case err != nil:
			return &ProjectError{Kind: ProjectLinkGuard, Err: fmt.Errorf("not linking billing to project %s: its billing cannot be read right before the link: %w", id, err)}
		case bi.BillingEnabled || bi.BillingAccountName != "":
			return &ProjectError{Kind: ProjectLinkGuard, Err: fmt.Errorf("not linking billing to project %s: it is now linked to a billing account, and fugaro never replaces a link", id)}
		}
	}
	_, err := pc.Billing.Projects.UpdateBillingInfo("projects/"+id, &billing.ProjectBillingInfo{BillingAccountName: "billingAccounts/" + account}).Context(ctx).Do()
	if err != nil {
		pe, _ := classify(err, "linking billing to project "+id).(*ProjectError)
		if pe != nil && pe.Kind == ProjectDenied && pe.Hint == "" {
			pe.Hint = "you need billing.resourceAssociations.create on the billing account (ask its billing administrator) and the Owner or Project Billing Manager role on the project; or the account is closed, or it has reached its limit of linked projects (a per-account quota)"
		}
		return pe
	}
	return nil
}

// VerifyBilling refuses unless the project reports billing enabled.
func VerifyBilling(ctx context.Context, pc *ProjectClients, id string) error {
	bi, err := pc.Billing.Projects.GetBillingInfo("projects/" + id).Context(ctx).Do()
	if err != nil {
		return classify(err, "verifying project "+id+"'s billing")
	}
	if !bi.BillingEnabled {
		return &ProjectError{Kind: ProjectOther, Err: fmt.Errorf("project %s still reports no billing after the link", id)}
	}
	return nil
}
