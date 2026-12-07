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
// WHAT AN UNREADABLE ANSWER DOES. One stderr note, and the command goes on.
//
// That is not a hole in the fence: a writer of the runs bucket cannot make this
// read fail (it is the caller's own IAM and the project's own service, neither
// of which a bucket write reaches), so a note can only mean a real
// infrastructure problem -- an installation mid-update, a service not deployed,
// an account that may not read it. Refusing there would stop an operator for a
// fact nobody forged, and the address the note leaves unverified is the one the
// person's own installation published, not one a stranger chose.
//
// A SOURCE OF TRUTH BESIDE THIS ONE, for whoever comes next: a job of the
// installation carries the service's address in its environment
// (envCredentialsServiceURL, written by the installation's own Terraform), and
// `fugaroLauncher` already holds the `run.jobs.get` that reads it. A fence that
// read that instead would bite for every launcher; this one bites wherever
// `run.services.get` is held, which is the project's own owners and editors.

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
	runapi "google.golang.org/api/run/v2"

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

// serviceFenceUnread is the one stderr line an unreadable service earns: what
// could not be read, and what was therefore not checked. It is a note and not a
// refusal (this file's comment says why).
const serviceFenceUnread = "fugaro: note: this installation's own credentials service could not be read, so the address the shared config names was not checked (%s)"

// verifyInstallationServiceAddress refuses a selection that fell back to the
// shared config when the credentials service it names is not this
// installation's own, and answers nil for a config that names none and for a
// service that could not be read (with one note on errw).
func verifyInstallationServiceAddress(ctx context.Context, lc *localcfg.Config, errw io.Writer) error {
	named := configuredCredentialsServiceURL(lc)
	if named == "" {
		return nil
	}
	own, err := installationCredentialsServiceURI(ctx, lc)
	if err != nil {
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
// project and region the selection names with the caller's own ADC.
func installationCredentialsServiceURI(ctx context.Context, lc *localcfg.Config) (string, error) {
	if lc == nil || lc.GCPProject == "" || lc.Region == "" {
		return "", errors.New("the project or region is not known")
	}
	svc, err := runapi.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Run)...)
	if err != nil {
		return "", fmt.Errorf("the Cloud Run client could not be built (%s)", oneLineCLI(err.Error()))
	}
	name := fmt.Sprintf("projects/%s/locations/%s/services/%s", lc.GCPProject, lc.Region, infra.CredentialsServiceName)
	s, err := svc.Projects.Locations.Services.Get(name).Context(ctx).Do()
	if err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
			return "", fmt.Errorf("Cloud Run holds no service %s in %s", infra.CredentialsServiceName, lc.GCPProject)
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
