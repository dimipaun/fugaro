package cli

//fugaro:labels update

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"

	"cloud.google.com/go/iam/apiv1/iampb"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"google.golang.org/api/option"
	"google.golang.org/genproto/googleapis/type/expr"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
)

// Taken before TestMain replaces it.
var readMailboxKeyInCloud = mailboxKeyInCloud

// fakeKMS answers the names it holds: NotFound for the rest, and fail for every
// call where it is set.
type fakeKMS struct {
	kmspb.UnimplementedKeyManagementServiceServer
	iampb.UnimplementedIAMPolicyServer
	key      *kmspb.CryptoKey
	version  *kmspb.CryptoKeyVersion
	policies map[string]*iampb.Policy
	ring     string
	fail     error
}

func (f *fakeKMS) answer(held bool) error {
	if f.fail == nil && !held {
		return status.Error(codes.NotFound, "not found")
	}
	return f.fail
}

func (f *fakeKMS) GetKeyRing(_ context.Context, r *kmspb.GetKeyRingRequest) (*kmspb.KeyRing, error) {
	return &kmspb.KeyRing{Name: r.Name}, f.answer(r.Name == f.ring)
}

func (f *fakeKMS) GetCryptoKey(_ context.Context, r *kmspb.GetCryptoKeyRequest) (*kmspb.CryptoKey, error) {
	return f.key, f.answer(f.key != nil && r.Name == f.key.Name)
}

func (f *fakeKMS) GetCryptoKeyVersion(_ context.Context, r *kmspb.GetCryptoKeyVersionRequest) (*kmspb.CryptoKeyVersion, error) {
	return f.version, f.answer(f.version != nil && r.Name == f.version.Name)
}

func (f *fakeKMS) GetIamPolicy(_ context.Context, r *iampb.GetIamPolicyRequest) (*iampb.Policy, error) {
	// Below version 3 Cloud KMS leaves conditions out.
	if r.GetOptions().GetRequestedPolicyVersion() != 3 {
		return nil, status.Error(codes.InvalidArgument, "policy version")
	}
	p := f.policies[r.Resource]
	return p, f.answer(p != nil)
}

func TestMailboxKeyReadFromCloudKMS(t *testing.T) {
	const region = "us-east5"
	ring, key := mailbox.ConsumerKeyRingPath(initProject, region), mailbox.ConsumerCryptoKeyPath(initProject, region)
	policies := map[string]*iampb.Policy{
		ring: {},
		key: {Bindings: []*iampb.Binding{
			{Role: "roles/a", Members: []string{"user:one@example.com", "user:two@example.com"}},
			{Role: "roles/b", Members: []string{"user:one@example.com"}, Condition: &expr.Expr{Title: "until"}},
		}},
	}
	about := &kmspb.CryptoKey{Name: key, Purpose: kmspb.CryptoKey_ASYMMETRIC_SIGN}
	version := &kmspb.CryptoKeyVersion{Name: mailbox.ConsumerCryptoKeyVersionPath(initProject, region), State: kmspb.CryptoKeyVersion_ENABLED}
	const onKey = "key " + mailbox.ConsumerCryptoKeyName
	grants := []mailboxGrant{
		{on: onKey, role: "roles/a", member: "user:one@example.com"},
		{on: onKey, role: "roles/a", member: "user:two@example.com"},
		{on: onKey, role: "roles/b", member: "user:one@example.com", conditional: true},
	}
	for name, tc := range map[string]struct {
		fake *fakeKMS
		want cloudMailboxKey
		// state is the version's, where the key has one.
		state kmspb.CryptoKeyVersion_CryptoKeyVersionState
		err   string
	}{
		"nothing":           {fake: &fakeKMS{}},
		"a ring and no key": {fake: &fakeKMS{ring: ring, policies: policies}, want: cloudMailboxKey{ring: ring}},
		"a key that lost its version 1": {fake: &fakeKMS{ring: ring, key: about, policies: policies},
			want: cloudMailboxKey{ring: ring, key: key, grants: grants}},
		"the whole key": {fake: &fakeKMS{ring: ring, key: about, version: version, policies: policies},
			want: cloudMailboxKey{ring: ring, key: key, grants: grants}, state: kmspb.CryptoKeyVersion_ENABLED},
		"a refusal":            {fake: &fakeKMS{fail: status.Error(codes.PermissionDenied, "refused")}, err: "refused"},
		"an unreadable policy": {fake: &fakeKMS{ring: ring}, err: "who may use key ring " + mailbox.ConsumerKeyRingName},
	} {
		t.Run(name, func(t *testing.T) {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			srv := grpc.NewServer()
			kmspb.RegisterKeyManagementServiceServer(srv, tc.fake)
			iampb.RegisterIAMPolicyServer(srv, tc.fake)
			go func() { _ = srv.Serve(lis) }()
			t.Cleanup(srv.Stop)
			old := mailboxKMSOptions
			t.Cleanup(func() { mailboxKMSOptions = old })
			mailboxKMSOptions = func(lc *localcfg.Config) []option.ClientOption {
				return append(old(lc), option.WithEndpoint(lis.Addr().String()), option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())))
			}
			got, err := readMailboxKeyInCloud(t.Context(), &localcfg.Config{GCPProject: initProject, Region: region, Endpoints: localcfg.Endpoints{NoAuth: true}})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.version.GetState() != tc.state || got.about.GetPurpose() != tc.fake.key.GetPurpose() {
				t.Errorf("version %v, key %v", got.version, got.about)
			}
			if got.about, got.version = nil, nil; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("read %+v, want %+v", got, tc.want)
			}
		})
	}
}
