package cli

//fugaro:labels credentials

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	batch "google.golang.org/api/batch/v1"
	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// fakeVMLinkClients points the service's Batch link at fakes.
func fakeVMLinkClients(t *testing.T, bf *gcpfake.Batch) *gcpfake.Compute {
	t.Helper()
	cf := gcpfake.NewCompute(t)
	cf.Project, cf.Zones = bf.Project, []string{bf.Region + "-b"}
	prev := openVMLinkClients
	t.Cleanup(func() { openVMLinkClients = prev })
	openVMLinkClients = func(ctx context.Context) (*batch.Service, *compute.Service, error) {
		bs, err := batch.NewService(ctx, option.WithEndpoint(bf.URL+"/"), option.WithoutAuthentication())
		if err != nil {
			return nil, nil, err
		}
		cs, err := compute.NewService(ctx, option.WithEndpoint(cf.URL+"/compute/v1/"), option.WithoutAuthentication())
		return bs, cs, err
	}
	return cf
}

// The claim itself, admitted and refused through the service built this way, is
// TestAContextRunResumesOnBatchAndLocally's.
func TestCredentialsServeWiresTheBatchLinkOnlyWhereOptedIn(t *testing.T) {
	for _, tc := range []struct {
		name, on string
		openErr  error
		linked   bool
		says     string
	}{
		{name: "opted in", on: credsvc.BatchOnValue, linked: true},
		{name: "not opted in"},
		{name: "opted in and the clients do not open", on: credsvc.BatchOnValue, openErr: errors.New("no default credentials"), says: "no default credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range credentialsServiceEnvNames {
				t.Setenv(n, credentialsServeEnv[n])
			}
			t.Setenv(envBatchEnabled, tc.on)
			fakeCredentialsService(t)
			prev, opened := openVMLinkClients, false
			t.Cleanup(func() { openVMLinkClients = prev })
			openVMLinkClients = func(context.Context) (*batch.Service, *compute.Service, error) {
				opened = true
				return &batch.Service{}, &compute.Service{}, tc.openErr
			}
			var out bytes.Buffer
			cfg, err := credentialsServiceConfig(context.Background(), os.Getenv, &out)
			if err != nil {
				t.Fatalf("the service does not start: %v", err)
			}
			if linked := cfg.Identity.VMIdentity != nil; linked != tc.linked {
				t.Errorf("the link is wired: %v, want %v", linked, tc.linked)
			}
			if wired := cfg.OpenBatch != nil; wired != (tc.on != "") {
				t.Errorf("the Batch launch is wired: %v, with the switch %q", wired, tc.on)
			}
			if opened != (tc.on != "") {
				t.Errorf("the Batch and Compute clients were opened: %v, with the switch %q", opened, tc.on)
			}
			if !strings.Contains(out.String(), tc.says) {
				t.Errorf("the service does not say why no Batch run is served: %q", out.String())
			}
			if l, ok := cfg.Identity.VMIdentity.(*credsvc.VMJobLink); tc.linked && (!ok || l.Project != credentialsServeEnv[envGCPProject] || l.Region != credentialsServeEnv[envRegion]) {
				t.Errorf("the link reads another installation: %+v", cfg.Identity.VMIdentity)
			}
		})
	}
}
