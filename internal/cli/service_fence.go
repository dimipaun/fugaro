// service_fence.go is the address fence: the one check that the credentials
// service a project's config names is this installation's own before a
// person's Google ID token is sent to it.
//
// WHY THE ADDRESS AND NOT THE ORIGIN. Every cloud command may select its
// project from the config published to the runs bucket, and anyone who can
// write that bucket may edit `credentials_service.url`. That is the whole
// exposure F13 and F15 name: a token, or the intake address derived from the
// service's by one label swap (intakeURLOf), travelling to a host of the
// writer's. Refusing the selection because it came from the shared config is
// the wrong key -- the shared config is how a teammate reaches the
// installation at all, and who may act is the role the installation enforces
// (the owner's ruling of 2026-12-07) -- so the thing checked is the address
// itself.
//
// WHAT IT READS. The installation's own Cloud Run service
// (infra.CredentialsServiceName) in the project and region the selection names,
// through the caller's own ADC: `run.googleapis.com` services.get is
// IAM-controlled, so an answer cannot be forged by whoever writes the bucket,
// and the URI it reports is the address Cloud Run really serves the service on.
// The two are compared by host. A config that names the installation's own
// service passes; one that names another installation's, or a host of the
// writer's own, is refused by name.
//
// WHEN IT RUNS. Where a person's token is about to be minted for the address
// (personIdentity), whatever the command: doctor and the console reads (runs ls,
// watch) send one only for some lookups, and a teammate whose whole reach is the
// bucket must not meet a Cloud Run read the command never needed. The answer is
// kept for the process (sharedAddress). selectProject asks sooner for a command
// this CLI fence would itself fence, so that one is refused before it starts. A
// config that names no credentials service has no address to send anything to,
// and the command refuses in its own words later.
//
// A coding agent's session on a machine with its own file is asked too, when the
// published project keys laid over that file name another service
// (noteAgentAddress).
//
// A published document about to become this machine's own file is asked about
// first, as the file is trusted from then on (checkRecordedAddress).
//
// Two callers ask it again on each config they read, as the address may have
// changed: the daemon before it uses a published config (openDaemonBudget), and
// a launch of a long process (cloudEnv.readConfig).
//
// WHAT AN UNREADABLE ANSWER DOES. An answer that could not be read at all -- a
// permission the caller lacks, a transport the network dropped -- is one stderr
// note, and the command goes on. That is not a hole in the fence: a writer of
// the runs bucket cannot make the caller's own IAM refuse or its network drop,
// so a note there can only mean a real infrastructure problem, and refusing
// would stop an operator for a fact nobody forged.
//
// CLOUD RUN SAYING THE SERVICE IS NOT THERE IS NOT THAT. The read's own input
// is the region, and the region comes from the shared config -- so a writer can
// name a region the installation has no service in and earn a 404. A 404 is
// therefore a fact about the config and not an outage, and it refuses like a
// mismatch does: the address the config names was not confirmed, and it is a
// bucket write that made it unconfirmable.
//
// NOT A JOB DEFINITION, YET (#7287). A launcher may read jobs (`run.jobs.get`),
// but no profile job carries the service's address: it is put on each
// execution at launch, from config. A fence on
// job definitions first needs `fugaro update` to write the address there, and an
// answer for an installation with no job and for a config naming an empty
// region.

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	runapi "google.golang.org/api/run/v2"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// serviceFenceMismatch is the refusal a shared config earns when the
// credentials service it names is not the installation's own. It prints the two
// hosts, because "not this installation's service" without them leaves the
// reader unable to tell a tampered file from a converged one, and it names the
// cause.
const serviceFenceMismatch = "the shared config names %s, not this installation's own credentials service %s" + serviceFenceCause

// serviceFenceUnread is the one stderr line a service the caller cannot read at
// all earns: what could not be read, and what was therefore not checked. It is
// a note and not a refusal (this file's comment says why).
const serviceFenceUnread = serviceFenceNote + "this installation's own credentials service could not be read, so the address the shared config names was not checked (%s)"

// serviceFenceAbsent is the refusal an answer of "no such service here" earns:
// the region the shared config names holds none. It prints the address the
// config names and the region the read asked, because the region is the read's
// own input and it comes from the same shared config, so it is what a bucket
// writer sets to earn this answer for a service that is not theirs.
const serviceFenceAbsent = "the shared config names %s, and Cloud Run answers no %s service in %s" + serviceFenceCause

// serviceFenceCause ends both refusals, where no repair is this reader's to run.
const serviceFenceCause = ": someone may have edited it"

// serviceFenceNote starts the note, for a caller that prints a prefix of its own.
const serviceFenceNote = "fugaro: note: "

// serviceAbsentError is the read's answer when Cloud Run reports no such
// service under the name it asked about (NOT_FOUND, or the INVALID_ARGUMENT of
// a location that is not one): the failures of it a writer of the runs bucket
// can cause, so verifyInstallationServiceAddress refuses on them instead of
// printing serviceFenceUnread.
type serviceAbsentError struct{ project, region string }

func (e *serviceAbsentError) Error() string {
	return fmt.Sprintf("Cloud Run holds no %s service in %s/%s", infra.CredentialsServiceName, e.project, e.region)
}

// verifyInstallationServiceAddress refuses a selection that fell back to the
// shared config when the credentials service it names is not this
// installation's own, and answers nil for a config that names none and for a
// service the caller cannot read at all (with one note on errw).
func verifyInstallationServiceAddress(ctx context.Context, lc *localcfg.Config, errw io.Writer) error {
	named := configuredCredentialsServiceURL(lc)
	if named == "" {
		return nil
	}
	own, err := installationCredentialsServiceURI(ctx, lc)
	var absent *serviceAbsentError
	switch {
	case errors.As(err, &absent):
		// Cloud Run said the service is not there. The region is the read's own
		// input and the region comes from the shared config, so this answer is
		// one a bucket writer can produce for a service that is not theirs.
		return userErr(serviceFenceAbsent, safetext.Field(hostOf(named)), infra.CredentialsServiceName, safetext.Field(absent.region))
	case errors.Is(err, personsession.ErrSignInAgain):
		// Not an outage: a pass here would hold for a gcloud token as well.
		return userErr("%w", errSignInAgain)
	case err != nil:
		fmt.Fprintf(errw, serviceFenceUnread+"\n", oneLineCLI(err.Error()))
		return nil
	}
	if sameHost(named, own) {
		return nil
	}
	return userErr(serviceFenceMismatch, safetext.Field(hostOf(named)), safetext.Field(hostOf(own)))
}

// sharedAddressTimeout bounds the check: an answer later than this is one that
// could not be read.
const sharedAddressTimeout = 10 * time.Second

// sharedAddress is the check of the service one published config names, made
// once, when a token is first wanted for it.
type sharedAddress struct {
	lc    *localcfg.Config
	errw  func() io.Writer
	start sync.Once
	done  chan struct{}
	err   error
	note  strings.Builder
	noted sync.Once
}

// sharedAddresses are the checks of this process by host: the service's own, and
// the intake's, which is read from the same config. A config that is a file of
// this machine is never in it.
var (
	sharedAddressesMu sync.Mutex
	sharedAddresses   = map[string]*sharedAddress{}
	// localAddresses is which GCP project's own config on this machine, served by
	// the daemon, names each host: "" where two do.
	localAddresses map[string]string
)

// newSharedAddress puts lc, a published config, in sharedAddresses. Its check's
// note goes to errw.
func newSharedAddress(lc *localcfg.Config, errw func() io.Writer) *sharedAddress {
	a := unlistedAddress(lc, errw)
	a.list(func(*sharedAddress) bool { return true })
	return a
}

func unlistedAddress(lc *localcfg.Config, errw func() io.Writer) *sharedAddress {
	// The config as published: --region, or a deploy, changes the caller's later.
	was := *lc
	return &sharedAddress{lc: &was, errw: errw, done: make(chan struct{})}
}

// list puts a in sharedAddresses under each of its hosts whose entry, nil for
// none, over takes.
func (a *sharedAddress) list(over func(was *sharedAddress) bool) {
	named := configuredCredentialsServiceURL(a.lc)
	if named == "" {
		return
	}
	hosts := []string{addressHost(named)}
	if intake, err := intakeURLOf(a.lc); err == nil {
		hosts = append(hosts, addressHost(intake))
	}
	sharedAddressesMu.Lock()
	defer sharedAddressesMu.Unlock()
	for _, host := range hosts {
		if over(sharedAddresses[host]) {
			sharedAddresses[host] = a
		}
	}
}

// checkPublishedAddress checks lc, a published config, before a daemon that
// serves several projects uses it. A refusal is lc's own: listed, it would stop
// the project whose service that is, so it replaces only an earlier check of the
// same installation, whose running loop must not go on sending there.
//
// An address that a project set up here names is refused before the check, whose
// answer may be unreadable: listed, it could later refuse that project.
func checkPublishedAddress(ctx context.Context, lc *localcfg.Config, errw func() io.Writer) error {
	named := configuredCredentialsServiceURL(lc)
	sharedAddressesMu.Lock()
	owner, local := localAddresses[addressHost(named)]
	sharedAddressesMu.Unlock()
	if named != "" && local && owner != lc.GCPProject {
		return userErr("the shared config names %s, which another project on this machine names as its own", safetext.Field(hostOf(named)))
	}
	a := unlistedAddress(lc, errw)
	err := a.check(ctx)
	a.list(func(was *sharedAddress) bool {
		return err == nil || was != nil && was.lc.GCPProject == lc.GCPProject
	})
	return err
}

// noteSharedAddress is newSharedAddress for a selection, which a command may
// make more than once: the same service is not checked again.
func noteSharedAddress(lc *localcfg.Config, errw func() io.Writer) {
	sharedAddressesMu.Lock()
	was := sharedAddresses[addressHost(configuredCredentialsServiceURL(lc))]
	sharedAddressesMu.Unlock()
	if was == nil || was.lc.GCPProject != lc.GCPProject || was.lc.Region != lc.Region || was.lc.Endpoints != lc.Endpoints {
		newSharedAddress(lc, errw)
	}
}

// noteAgentAddress is noteSharedAddress for an agent session's view, which lays
// the published project keys over file. An address file holds is this machine's.
func noteAgentAddress(file, view *localcfg.Config, errw func() io.Writer) {
	if !sameHost(configuredCredentialsServiceURL(file), configuredCredentialsServiceURL(view)) {
		noteSharedAddress(view, errw)
	}
}

// forgetSharedAddress drops the check of an address this run's own deploy
// answered: it may have been refused while the service was not there yet.
func forgetSharedAddress(address string) {
	sharedAddressesMu.Lock()
	defer sharedAddressesMu.Unlock()
	a := sharedAddresses[addressHost(address)]
	for host, b := range sharedAddresses {
		if a != nil && b == a {
			delete(sharedAddresses, host)
		}
	}
}

// checkSharedAddress refuses an address a published config named that is not the
// installation's own. An address no published config named is not asked about.
func checkSharedAddress(ctx context.Context, address string) error {
	sharedAddressesMu.Lock()
	a := sharedAddresses[addressHost(address)]
	sharedAddressesMu.Unlock()
	if a == nil {
		return nil
	}
	return a.check(ctx)
}

// check answers from the one read. The read outlives the caller that started it,
// so a caller with little time left neither cuts it short nor passes unchecked.
func (a *sharedAddress) check(ctx context.Context) error {
	a.start.Do(func() {
		go func() {
			defer close(a.done)
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedAddressTimeout)
			defer cancel()
			a.err = verifyInstallationServiceAddress(rctx, a.lc, &a.note)
		}()
	})
	select {
	case <-a.done:
	case <-ctx.Done():
		return remote(fmt.Errorf("the credentials service's address was not checked: %w", ctx.Err()))
	}
	a.noted.Do(func() {
		if a.note.Len() != 0 {
			fmt.Fprint(a.errw(), a.note.String())
		}
	})
	return a.err
}

// checkRecordedAddress is the check before a published project document becomes
// this machine's own file (recordProjectConfig), whose address is asked about no
// more. An address the file already holds is this machine's, and passes. The
// read goes through lc's endpoints, never through one the document names.
// fix, where given, is the command that repairs the published document.
func checkRecordedAddress(ctx context.Context, lc *localcfg.Config, doc []byte, a SharedAnchor, warn func(string), fix func() string) error {
	path := policyConfigPath(lc)
	if path == "" {
		return nil // nothing is recorded
	}
	next, err := parseSharedDoc(withoutUnknownKeys(doc), a, true)
	if err != nil {
		return err
	}
	file, _, err := localcfg.ReadConfigHalves(path)
	if err != nil {
		return userErr("reading %s: %v", path, err)
	}
	var held struct {
		CredentialsService struct {
			URL string `yaml:"url"`
		} `yaml:"credentials_service"`
	}
	// A file that does not parse holds no address, so the document's is checked.
	_ = yaml.Unmarshal(file, &held)
	if sameHost(held.CredentialsService.URL, configuredCredentialsServiceURL(next)) {
		return nil
	}
	next.Endpoints = lc.Endpoints
	ctx, cancel := context.WithTimeout(ctx, sharedAddressTimeout)
	defer cancel()
	var note strings.Builder
	err = verifyInstallationServiceAddress(ctx, next, &note)
	if note.Len() != 0 {
		warn(strings.TrimPrefix(strings.TrimSpace(note.String()), serviceFenceNote))
	}
	if err != nil && fix != nil && !errors.Is(err, personsession.ErrSignInAgain) {
		return userErr("%s; %s", strings.TrimSuffix(err.Error(), serviceFenceCause), fix())
	}
	return err
}

// rollbackFix names the rollback that takes a foreign address out of the published
// project config of generation gen: to the one this machine recorded, where gen
// directly follows it. A rollback replaces the whole document, so past any other
// publish in between it would undo that one too. A generation someone deleted by
// hand leaves no trace in the bucket, so one missing in between is not seen.
func rollbackFix(ctx context.Context, b *blobx.Bucket, recorded string, gen int64) func() string {
	return func() string {
		if vs, err := b.ListVersions(ctx, infra.ProjectConfigObject); err == nil && len(vs) > 1 &&
			vs[0].Generation == gen && strconv.FormatInt(vs[1].Generation, 10) == recorded {
			return "run fugaro config rollback " + recorded
		}
		return "find the last good one in fugaro config history, then run fugaro config rollback <generation>"
	}
}

// addressHost is where a token sent to address goes, as sameHost compares it.
func addressHost(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return strings.ToLower(u.Host)
	}
	return address
}

// installationCredentialsServiceURI is the address Cloud Run serves this
// installation's own credentials service on: the service's Uri, read from the
// project and region the selection names with the caller's own ADC. A project
// and region that hold no such service answer a *serviceAbsentError.
func installationCredentialsServiceURI(ctx context.Context, lc *localcfg.Config) (string, error) {
	if lc == nil || lc.GCPProject == "" || lc.Region == "" {
		return "", errors.New("the project or region is not known")
	}
	opts, err := gcp.RetryReads(ctx, lc.Endpoints.NoAuth, doctorAPIOpts(lc, "")...)
	if err != nil {
		return "", fmt.Errorf("the Cloud Run client could not be built (%s)", oneLineCLI(err.Error()))
	}
	svc, err := runapi.NewService(ctx, append(opts, option.WithEndpoint(lc.Endpoints.Run))...)
	if err != nil {
		return "", fmt.Errorf("the Cloud Run client could not be built (%s)", oneLineCLI(err.Error()))
	}
	name := fmt.Sprintf("projects/%s/locations/%s/services/%s", lc.GCPProject, lc.Region, infra.CredentialsServiceName)
	s, err := svc.Projects.Locations.Services.Get(name).Context(ctx).Do()
	if err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && (ge.Code == http.StatusNotFound || ge.Code == http.StatusBadRequest) {
			return "", &serviceAbsentError{project: lc.GCPProject, region: lc.Region}
		}
		if errors.Is(err, personsession.ErrSignInAgain) {
			return "", err
		}
		return "", fmt.Errorf("the read of it failed (%s)", oneLineCLI(err.Error()))
	}
	if strings.TrimSpace(s.Uri) == "" {
		return "", fmt.Errorf("%s reports no address", infra.CredentialsServiceName)
	}
	return s.Uri, nil
}

// sameHost reports whether two addresses name the same host, so that a config
// naming the service with a trailing slash, another case or its default port
// still passes: what is compared is where the token would go, and a difference
// in the path is refused by the checks that read one (checkIntakeServiceURL).
func sameHost(a, b string) bool {
	au, aerr := url.Parse(a)
	bu, berr := url.Parse(b)
	if aerr != nil || berr != nil || au.Host == "" || bu.Host == "" {
		return a == b
	}
	return strings.EqualFold(au.Host, bu.Host)
}
