package cli

// The credentials service's mobile mode (I1): the same image in its second
// Cloud Run service (P5), started with `credentials serve --mobile`, mounting
// C1's allowlisted mobile routes and none of the credentials routes
// (internal/credsvc's mobile_server.go). This file is the mode's configuration:
// what the process reads to build a mobile Server, and nothing else.
//
// THE SEVEN NAMES ARE THE WHOLE ENVIRONMENT, and they are the same seven the
// private service carries (credentialsServiceEnvNames, mobile_service.tf's own
// env block). The mobile routes use a subset of them — this project, its
// database and its Firebase project — and the rest are what the process refuses
// to bind a port without, whatever mode it is in. Beside them is the Firebase web
// API key (envFirebaseAPIKey), which this mode alone reads.
//
// WHAT THE SEVEN DO NOT CARRY, AND WHERE IT COMES FROM INSTEAD. The public
// service's container cannot know facts a caller could then name: its own URL
// (a resource cannot read its own uri), the restricted Firebase API key and the
// challenge key the restore route stamps with, and the account the device-only
// signer signs as. They are the deployment's own, read from the installation's
// database under config/admin/mobile/deployment.
//
// HOW IT REACHES THE DATABASE. With a Firebase token of its own
// (rules.PublicServiceUID), under the rules, which let it write its session nodes
// and no roster, policy or budget. Its account holds no role on the database. A deployment that has not published the node is a
// service that refuses to start and says so, rather than an endpoint that
// admits a device and answers with empty values.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/assertion"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runner"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"
)

// mobileFlagName is the mode's own name: `credentials serve --mobile`. It is
// three words in the module (internal/infra/tf's mobileServiceArgs) and the
// whole of what tells the public service from the private one running the same
// pin.
const mobileFlagName = "mobile"

// envFirebaseAPIKey is the project's Firebase web API key, which is no secret: the
// process signs in to the database with it before it can read anything there.
const envFirebaseAPIKey = "FUGARO_FIREBASE_API_KEY"

// mobileDeploymentPath is where the deployment's mobile facts are published,
// written by whoever provisions the public service. It is under the same
// admin-only subtree the device nodes and the refresh families live in.
const mobileDeploymentPath = "config/admin/mobile/deployment"

// mobileSeqFloorPath is where the assertion verifier keeps the highest key set
// sequence it has seen (O7, P1): plan-visible state, never a process's memory,
// so a rotation is not replayable across instances.
const mobileSeqFloorPath = "config/admin/mobile/keyset-seq"

// mobileChallengeKeyBytes is the shortest challenge key the restore route
// accepts, matching credsvc's own floor: a shorter one is a value a caller
// could guess.
const mobileChallengeKeyBytes = 32

// mobileGrantWait is how long the start waits for its first sign-in: the update that
// creates the service grants its account the signer shortly before, and IAM takes a
// minute or two to say so. It is under Cloud Run's 240 s startup probe.
var (
	mobileGrantWait = 3 * time.Minute
	mobileGrantPoll = 5 * time.Second
)

// mobileDeployment is the deployment's own mobile facts as published at
// mobileDeploymentPath. Unknown keys are ignored, by the rule every document a
// separately deployed binary may have written follows.
type mobileDeployment struct {
	// Endpoint is this service's own URL, the audience an assertion must name.
	Endpoint string `json:"endpoint"`
	// APIKey is the installation's restricted Firebase web API key, which a
	// paired phone needs to reach its mailbox.
	APIKey string `json:"api_key"`
	// ChallengeKey is the unpadded base64url key the restore route stamps a
	// challenge with.
	ChallengeKey string `json:"challenge_key"`
	// SignerAccount is the device-only signer service account (O8) the service
	// mints a phone's custom token as.
	SignerAccount string `json:"signer_account"`
}

// mobileFlag registers the mode on the command. It is a bool with no shorthand:
// a container's argv spells it out (mobileServiceArgs), and a shorthand is one
// more way to write a mode a plan is read for.
func mobileFlag(cmd *cobra.Command) {
	cmd.Flags().Bool(mobileFlagName, false, "Serve the mobile routes and none of the credentials routes")
}

// mobileServiceConfig builds the public service's configuration out of the same
// seven names the private service carries, the web API key and the deployment node
// above. It
// refuses, by name, a deployment missing any of them: a public endpoint that
// started with no challenge key or no signer would admit a phone and answer it
// nothing.
func mobileServiceConfig(ctx context.Context, getenv func(string) string, errw io.Writer) (credsvc.Config, error) {
	env := map[string]string{}
	for _, k := range credentialsServiceEnvNames {
		if env[k] = getenv(k); env[k] == "" {
			return credsvc.Config{}, userErr("%s", credentialsServiceMissing("", k))
		}
	}
	if err := rtdb.ValidateURL(env[envRTDBURL], false); err != nil {
		return credsvc.Config{}, userErr("%s is not a realtime database URL: it must be https://<database>.firebaseio.com or https://<database>.<region>.firebasedatabase.app, with no credentials, path, query or fragment. Nothing was started and no credential was issued", envRTDBURL)
	}
	if err := credentialsServiceDatabase(env[envRTDBURL], env[envFirebaseFP]); err != nil {
		return credsvc.Config{}, userErr("%v", err)
	}

	apiKey := getenv(envFirebaseAPIKey)
	if apiKey == "" {
		return credsvc.Config{}, userErr("%s is not set, so the public service cannot sign in to the database: run fugaro update", envFirebaseAPIKey)
	}

	iamTokens := func(ctx context.Context) (oauth2.TokenSource, error) {
		return serviceTokenSource(ctx, cloudPlatformScope)
	}
	if credentialsTest != nil && credentialsTest.tokens != nil {
		iamTokens = credentialsTest.tokens
	}
	iam, err := iamTokens(ctx)
	if err != nil {
		return credsvc.Config{}, remote(fmt.Errorf("no credentials to mint a session with: %w", err))
	}
	db, signedIn, err := mobileDatabase(env[envRTDBURL], env[envProject], env[envFirebaseFP], apiKey, iam)
	if err != nil {
		return credsvc.Config{}, userErr("the public service cannot sign in to the database: %v", err)
	}
	deployment, err := mobileFirstReach(ctx, db, signedIn, getenv("K_REVISION"))
	if err != nil {
		return credsvc.Config{}, err
	}
	challengeKey, err := mobileChallengeKey(deployment.ChallengeKey)
	if err != nil {
		return credsvc.Config{}, userErr("%v", err)
	}

	log := runner.NewLogger(errw)
	audit, err := credsvc.NewAuditor(log.Handler(), credsvc.WithAuditScrub(func(s string) string {
		return agent.Redact(s, append(mobileSecrets(deployment), signedIn.Secrets()...))
	}))
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot record an act, so it will not start: %v", err)
	}

	minter, err := credsvc.NewDeviceMinter(deployment.SignerAccount, iam)
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot mint a device session, so it will not start: %v", err)
	}

	addresses, err := credentialsServiceImplicitAdmins(getenv(envImplicitAdmins))
	if err != nil {
		return credsvc.Config{}, userErr("%v", err)
	}
	implicit := credentialsImplicitMembers(addresses)

	project := credsvc.MobileProjectConfig{
		ProjectID:   env[envProject],
		Endpoint:    deployment.Endpoint,
		DatabaseURL: env[envRTDBURL],
		APIKey:      deployment.APIKey,
	}
	refresh := credsvc.RTDBRefreshStore{DB: db}
	devices := credsvc.RTDBDevices{DB: db}
	nodes := credsvc.NewMobileDevices(db)
	members := credsvc.NewMobileMemberStore(db, nil)
	records := credsvc.RTDBAccess{DB: db}
	policy := credsvc.RTDBPolicy{DB: db}
	claims := credsvc.RTDBClaimStore{DB: db}
	enabled := credsvc.NewMobileSwitch(db)

	floor, err := assertion.NewSeqFloor(db, mobileSeqFloorPath)
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot keep the identity key set's sequence, so it will not start: %v", err)
	}
	verifier, err := assertion.New(claims,
		assertion.WithPins(assertion.DefaultPins()),
		assertion.WithSeqFloorStore(floor))
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot verify an assertion, so it will not start: %v", err)
	}
	admit := credsvc.NewMobilePolicy(credsvc.MobilePolicyConfig{
		Switch:         enabled,
		Policy:         policy,
		Records:        records,
		Members:        members,
		ImplicitAdmins: implicit,
	})

	pair := credsvc.NewMobilePairDeps(db, credsvc.MobilePairConfig{
		Verifier:       verifier,
		Refresh:        refresh,
		Minter:         minter,
		Policy:         policy,
		Records:        records,
		ImplicitAdmins: implicit,
		Project:        project,
		DeviceTokens:   credsvc.NewMobileDeviceTokens(credsvc.NewGoogleKeys(), env[envFirebaseFP], devices, nil),
		GoogleKeys:     credsvc.NewGoogleKeys(credsvc.WithKeysEndpoint(credsvc.GoogleOAuthCertsURL)),
	})
	session, err := credsvc.NewMobileSession(credsvc.MobileSessionConfig{
		Project: env[envProject],
		Refresh: refresh,
		Mint:    minter,
		Devices: devices,
		Roster:  credsvc.RTDBRoster{Records: records, Implicit: implicit},
		Switch:  enabled,
		Policy:  policy,
		Audit:   audit,
		Log:     log,
	})
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot serve a session, so it will not start: %v", err)
	}
	restore, err := credsvc.NewMobileRestore(credsvc.MobileRestore{
		Project:      project,
		ChallengeKey: challengeKey,
		Policy:       policy,
		Verifier:     verifier,
		Membership:   admit,
		Members:      members,
		Claims:       claims,
		Refresh:      refresh,
		Minter:       minter,
		Devices:      nodes,
		Closures:     credsvc.NewMobileRestoreClosures(db),
		Audit:        audit,
		Log:          log,
	})
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot serve a restore, so it will not start: %v", err)
	}
	computers, err := credsvc.NewComputers(credsvc.ComputersConfig{
		Project:      project,
		ChallengeKey: challengeKey,
		Deployment: func(ctx context.Context) (credsvc.ComputerDeployment, error) {
			return computerDeploymentRead(ctx, db)
		},
		DB:             db,
		Verifier:       verifier,
		GoogleKeys:     credsvc.NewGoogleKeys(credsvc.WithKeysEndpoint(credsvc.GoogleOAuthCertsURL)),
		Policy:         policy,
		Records:        records,
		ImplicitAdmins: implicit,
		Minter:         minter,
		Tokens:         credsvc.NewPersonTokens(iam),
		Audit:          audit,
		Log:            log,
	})
	if err != nil {
		return credsvc.Config{}, userErr("the mobile service cannot sign in a computer, so it will not start: %v", err)
	}

	return credsvc.Config{
		Log:      log,
		AuditLog: log.Handler(),
		Mobile: &credsvc.MobileConfig{
			Pair:      pair,
			Session:   session,
			Restore:   restore,
			Computers: computers,
			Audit:     audit,
		},
	}, nil
}

// mobileDatabase is the database as the public service's own identity reaches it. Its
// claim names project, which the rules compare with /fugaro/project; firebaseProject
// only says where the signer lives.
func mobileDatabase(url, project, firebaseProject, apiKey string, iam oauth2.TokenSource) (*rtdb.Client, *token.ServiceSession, error) {
	cfg := token.Config{APIKey: apiKey}
	var opts []token.IAMOption
	if credentialsTest != nil && credentialsTest.mobile != nil {
		opts = credentialsTest.mobile(&cfg, &url)
	}
	signer, err := token.NewIAMSigner(tf.DeviceSignerAccountID+"@"+firebaseProject+".iam.gserviceaccount.com", iam, opts...)
	if err != nil {
		return nil, nil, err
	}
	session := token.NewServiceSession(cfg, signer, rules.PublicServiceUID, rules.PublicServiceClaim, project)
	db, err := rtdb.New(url, rtdb.Auth{IDToken: session.Token})
	return db, session, err
}

// mobileFirstReach signs in, reads the deployment node and records that this
// revision needs no database role. It waits out a grant IAM does not show yet, and
// a service that cannot do all three does not start, so the revision before it
// keeps serving.
func mobileFirstReach(ctx context.Context, db *rtdb.Client, session *token.ServiceSession, revision string) (mobileDeployment, error) {
	ctx, cancel := context.WithTimeout(ctx, mobileGrantWait)
	defer cancel()
	err := session.Renew(ctx)
	for err != nil {
		select {
		case <-ctx.Done():
			return mobileDeployment{}, remote(fmt.Errorf("the public service could not sign in to the database: %w", err))
		case <-time.After(mobileGrantPoll):
		}
		if next := session.Renew(ctx); next == nil || ctx.Err() == nil {
			err = next
		}
	}
	d, err := mobileDeploymentRead(ctx, db)
	if err != nil || revision == "" {
		return d, err
	}
	if err := (credsvc.RTDBClaimStore{DB: db}).RecordReach(ctx, revision); err != nil {
		return mobileDeployment{}, remote(fmt.Errorf("the public service could not write to the database: %w", err))
	}
	return d, nil
}

// mobileDeploymentRead reads the deployment node and refuses a missing or
// unreadable one by name. It is not an error to find unknown keys in it.
func mobileDeploymentRead(ctx context.Context, db *rtdb.Client) (mobileDeployment, error) {
	var raw json.RawMessage
	found, err := db.Get(ctx, mobileDeploymentPath, &raw)
	if err != nil {
		return mobileDeployment{}, remote(fmt.Errorf("the mobile service could not read its deployment node %s: %w", mobileDeploymentPath, err))
	}
	if !found {
		return mobileDeployment{}, userErr("the mobile service has no deployment node at %s: publish it before this service starts (nothing was started)", mobileDeploymentPath)
	}
	var d mobileDeployment
	if err := json.Unmarshal(raw, &d); err != nil {
		return mobileDeployment{}, userErr("the mobile service's deployment node %s is not the document this release reads: %v", mobileDeploymentPath, err)
	}
	switch {
	case strings.TrimSpace(d.Endpoint) == "":
		return mobileDeployment{}, userErr("the mobile service's deployment node %s names no endpoint, so no assertion's audience could be derived", mobileDeploymentPath)
	case strings.TrimSpace(d.APIKey) == "":
		return mobileDeployment{}, userErr("the mobile service's deployment node %s names no API key, so a paired phone could not reach its mailbox", mobileDeploymentPath)
	case strings.TrimSpace(d.SignerAccount) == "":
		return mobileDeployment{}, userErr("the mobile service's deployment node %s names no signer account, so no device session could be minted", mobileDeploymentPath)
	}
	return d, nil
}

// computerDeploymentRead reads the deployment node's keys for `fugaro login`, which
// `fugaro update` may not have written yet. It is apart from mobileDeployment so that
// a bad one of them never keeps the phones' routes from starting.
func computerDeploymentRead(ctx context.Context, db *rtdb.Client) (credsvc.ComputerDeployment, error) {
	var d struct {
		GCPProject string   `json:"gcp_project"`
		Region     string   `json:"region"`
		Services   []string `json:"services"`
		Config     string   `json:"config"`
	}
	if _, err := db.Get(ctx, mobileDeploymentPath, &d); err != nil {
		return credsvc.ComputerDeployment{}, fmt.Errorf("reading %s: %w", mobileDeploymentPath, err)
	}
	return credsvc.ComputerDeployment(d), nil
}

// mobileChallengeKey decodes the deployment's challenge key and refuses one
// shorter than the route's floor: a short key is one a caller could guess, and
// the whole of what tells a challenge this service issued from one a phone
// invented is that no caller can compute it.
func mobileChallengeKey(encoded string) ([]byte, error) {
	key, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, errors.New("the mobile service's challenge key is not unpadded base64url")
	}
	if len(key) < mobileChallengeKeyBytes {
		return nil, fmt.Errorf("the mobile service's challenge key is %d bytes, and a key a caller could not guess is at least %d", len(key), mobileChallengeKeyBytes)
	}
	return key, nil
}

// mobileSecrets is the set the public service's auditor redacts: the two keys
// its own container holds. The device-only signer's account is not a credential
// and is kept out, so an audit line that names it reads as the account it is.
func mobileSecrets(d mobileDeployment) []string {
	return []string{strings.TrimSpace(d.APIKey), strings.TrimSpace(d.ChallengeKey)}
}
