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
// WHEN IT RUNS. selectProject, on a selection that fell back to the shared
// config alone, and only for a command this CLI fence would itself fence: a
// console read (runs ls, watch) presents no token, and a teammate whose whole
// reach is the bucket must not meet a Cloud Run read it never needed. A config
// that names no credentials service has no address to send anything to, and the
// command refuses in its own words later.
//
// Two callers ask it themselves, whatever the verdict: the daemon before it uses
// a published config (openDaemonBudget), and a launch of a long process each
// time it reads that config again (cloudEnv.readConfig).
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
	"strings"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	runapi "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// serviceFenceMismatch is the refusal a shared config earns when the
// credentials service it names is not the installation's own. It prints the two
// hosts, because "not this installation's service" without them leaves the
// reader unable to tell a tampered file from a converged one, and it names the
// cause.
const serviceFenceMismatch = "the shared config names %s, not this installation's own credentials service %s: someone may have edited it"

// serviceFenceUnread is the one stderr line a service the caller cannot read at
// all earns: what could not be read, and what was therefore not checked. It is
// a note and not a refusal (this file's comment says why).
const serviceFenceUnread = "fugaro: note: this installation's own credentials service could not be read, so the address the shared config names was not checked (%s)"

// serviceFenceAbsent is the refusal an answer of "no such service here" earns:
// the region the shared config names holds none. It prints the address the
// config names and the region the read asked, because the region is the read's
// own input and it comes from the same shared config, so it is what a bucket
// writer sets to earn this answer for a service that is not theirs.
const serviceFenceAbsent = "the shared config names %s, and Cloud Run answers no %s service in %s: someone may have edited it"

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
	case err != nil:
		fmt.Fprintf(errw, serviceFenceUnread+"\n", oneLineCLI(err.Error()))
		return nil
	}
	if sameHost(named, own) {
		return nil
	}
	return userErr(serviceFenceMismatch, safetext.Field(hostOf(named)), safetext.Field(hostOf(own)))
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
