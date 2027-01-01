// Package computersession is the contract of a computer's sign-in, `fugaro
// login`: the routes of the installation's public service, their shapes and
// refusal codes, and where a signed-in computer is recorded. The CLI and
// internal/credsvc both speak it. A reader ignores a key it does not know.
package computersession

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/mobileauth"
)

const (
	RouteChallenge = "/computer/v1/challenge"
	RouteLogin     = "/computer/v1/login"
	RouteRefresh   = "/computer/v1/refresh"
	RouteLogout    = "/computer/v1/logout"
)

// Routes is the closed set the public service mounts beside the phone's.
func Routes() []string {
	return []string{RouteChallenge, RouteLogin, RouteRefresh, RouteLogout}
}

const (
	// ComputersRoot holds one Computer per uid. It is apart from the phones'
	// devices, whose nodes the database rules let a client read by.
	ComputersRoot = "config/admin/computers"
	// MembersRoot holds the first Google identity accepted per address, by
	// mobileauth.EncodeNodeKey. It is apart from the phones' record, which may
	// name another provider.
	MembersRoot = "config/admin/computer_members"
	// RefreshRoot holds one refresh family per computer uid. It is apart from the
	// phones', so neither side's route can use or end the other's.
	RefreshRoot = "config/admin/computer_refresh"
	// ClosedRoot holds one node per person whose computer an admin disconnected.
	// While it is there only an admin's link signs them in, which clears it. It is
	// apart from the phones' mark, which a phone's own code may clear.
	ClosedRoot = "config/admin/computer_closed"
)

// MemberPath is one address's node under MembersRoot.
func MemberPath(address string) (string, error) { return addressPath(MembersRoot, address) }

// ClosedPath is one address's node under ClosedRoot. A reader asks only whether it exists.
func ClosedPath(address string) (string, error) { return addressPath(ClosedRoot, address) }

// addressPath folds the case, because the roster may spell an address another way later.
func addressPath(root, address string) (string, error) {
	email, err := mobileauth.NormalizeEmail(address)
	if err != nil {
		return "", err
	}
	key, err := mobileauth.EncodeNodeKey(strings.ToLower(email))
	if err != nil {
		return "", err
	}
	return root + "/" + key, nil
}

// AccessTokenLifetime bounds how long a removed person keeps working.
const AccessTokenLifetime = 10 * time.Minute

// Provider is the one sign-in accepted: a person's launches, pools and secrets
// are keyed on their numeric Google id.
const Provider = "google.com"

// The two shared accounts a person's commands act as.
const (
	OperatorAccountID = "fugaro-person-operator"
	ViewerAccountID   = "fugaro-person-viewer"
)

// AccountFor is the shared account of a project-wide role, or false where the
// role admits nobody. An admin gets the operator's: admin commands use gcloud.
func AccountFor(role access.Role, gcpProject string) (string, bool) {
	if gcpProject == "" {
		return "", false
	}
	id := ""
	switch role {
	case access.RoleViewer:
		id = ViewerAccountID
	case access.RoleOperator, access.RoleAdmin:
		id = OperatorAccountID
	default:
		return "", false
	}
	return id + "@" + gcpProject + ".iam.gserviceaccount.com", true
}

// Binding is the challenge the assertion must carry. It covers the device key,
// so a copied assertion signs in no other computer. It is empty where a part is.
func Binding(challenge, devicePublicKey string) string {
	if challenge == "" || devicePublicKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("fugaro-computer-login:" + challenge + ":" + devicePublicKey))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

const (
	PurposeRefresh = "refresh"
	PurposeLogout  = "logout"
)

// SignatureMessage is what the device key signs to use a refresh token, or nil
// for a purpose this contract does not have.
func SignatureMessage(purpose, refreshToken string) []byte {
	if refreshToken == "" || purpose != PurposeRefresh && purpose != PurposeLogout {
		return nil
	}
	return []byte("fugaro-computer-" + purpose + ":" + refreshToken)
}

type ChallengeResponse struct {
	Challenge string `json:"challenge"`
	ExpiresIn int    `json:"expires_in"`
}

type LoginRequest struct {
	Assertion string `json:"assertion"`
	Challenge string `json:"challenge"`
	// DevicePublicKey is an Ed25519 key in unpadded base64url.
	DevicePublicKey string `json:"device_public_key"`
	// Nonce is an invitation's. Without one the caller proves the account with a
	// Google ID token in X-Fugaro-Person-Identity, or has signed in before.
	Nonce string `json:"nonce,omitempty"`
	// Label is the computer's name for people, printable and at most 64 bytes.
	Label string `json:"label,omitempty"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
	Signature    string `json:"signature"`
}

type LogoutRequest struct {
	RefreshToken string `json:"refresh_token"`
	Signature    string `json:"signature"`
}

type LogoutResponse struct{}

// Tokens is what a sign-in and every refresh answer.
type Tokens struct {
	RefreshToken string      `json:"refresh_token"`
	Role         access.Role `json:"role"`
	Email        string      `json:"email"`
	// Sub is the person's numeric Google id.
	Sub string `json:"sub"`
	// AccessToken is the shared account's, good until ExpiresAt.
	AccessToken string    `json:"access_token"`
	ExpiresAt   time.Time `json:"expires_at"`
	// FrontDoor holds, per private service URL, the shared account's ID token.
	// It opens Cloud Run's door and names nobody.
	FrontDoor map[string]string `json:"front_door"`
	// CustomToken is exchanged once for the Firebase ID token that names the person.
	CustomToken string `json:"custom_token"`
}

type LoginResponse struct {
	Tokens
	ProjectID  string `json:"project_id"`
	GCPProject string `json:"gcp_project"`
	Region     string `json:"region"`
	APIKey     string `json:"api_key"`
	// Config is the published project config, as YAML.
	Config string `json:"config"`
}

// Computer is the node at ComputersRoot/<uid>.
type Computer struct {
	Email     string `json:"email"`
	Sub       string `json:"sub"`
	Role      string `json:"role"`
	PublicKey string `json:"public_key"`
	Label     string `json:"label,omitempty"`
	At        string `json:"at"`
}

// Code is what the CLI branches on; it prints Error.Message for one it does not
// know.
type Code string

const (
	CodeNotAMember         Code = "not_a_member"
	CodeRepoRoleOnly       Code = "repo_role_only"
	CodeNeedsLink          Code = "needs_link"
	CodeStrictNeedsLink    Code = "strict_needs_link"
	CodeInviteVoid         Code = "invite_void"
	CodeInviteUsed         Code = "invite_used"
	CodeInviteExpired      Code = "invite_expired"
	CodeInviteWrongAccount Code = "invite_wrong_account"
	CodeSignInAgain        Code = "sign_in_again"
	CodeGoogleOnly         Code = "google_only"
)

// Codes is every code.
func Codes() []Code {
	return []Code{
		CodeNotAMember, CodeRepoRoleOnly, CodeNeedsLink, CodeStrictNeedsLink, CodeInviteVoid,
		CodeInviteUsed, CodeInviteExpired, CodeInviteWrongAccount, CodeSignInAgain, CodeGoogleOnly,
	}
}

type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}
