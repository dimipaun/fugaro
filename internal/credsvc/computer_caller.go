package credsvc

import (
	"context"
	"fmt"
	"strings"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// ComputerReader reads the record of one signed-in computer.
type ComputerReader interface {
	Computer(ctx context.Context, uid string) (computersession.Computer, bool, error)
}

// ComputerCallers is what the launcher class reads on every call: the signed-in
// computers and the live roster. The zero value admits no computer and leaves
// the class to AuthConfig.LauncherAccounts.
type ComputerCallers struct {
	Computers ComputerReader
	Records   AccessRecords
	// Implicit are the implicit admins as members ("user:<address>").
	Implicit []string
}

// NewComputerCallers reads both from the installation's database.
func NewComputerCallers(db *rtdb.Client, implicit []string) ComputerCallers {
	return ComputerCallers{Computers: rtdbComputerReader{db: db}, Records: RTDBAccess{DB: db}, Implicit: implicit}
}

type rtdbComputerReader struct{ db Getter }

func (r rtdbComputerReader) Computer(ctx context.Context, uid string) (computersession.Computer, bool, error) {
	var c computersession.Computer
	found, err := r.db.Get(ctx, computersession.ComputersRoot+"/"+uid, &c)
	return c, found, err
}

// onRoster answers the address in the roster's spelling and its project-wide
// role. written is false where no roster was ever written. An error is
// ErrUnavailable, or ErrUnverifiedJob for an address the roster spells two ways.
func (c ComputerCallers) onRoster(ctx context.Context, address string) (account string, role accesslib.Role, written bool, err error) {
	node, err := c.Records.Read(ctx)
	written = node.Found
	if err == nil && !written {
		written, err = c.Records.Migrated(ctx)
	}
	if err != nil {
		return "", accesslib.RoleNone, false, fmt.Errorf("%w: the project's roster could not be read", ErrUnavailable)
	}
	in, member, err := accesslib.Place(accesslib.Input{Grants: node.Grants, Implicit: c.Implicit}, address)
	if err != nil {
		return "", accesslib.RoleNone, written, fmt.Errorf("%w: %w", ErrUnverifiedJob, err)
	}
	return strings.TrimPrefix(member, "user:"), accesslib.EffectiveAtProject(in, member), written, nil
}

// launcherAccount answers the launcher a verified Google address is. The live
// roster decides; the deployed list stands in where there is none to read.
func (a *Authenticator) launcherAccount(ctx context.Context, folded string) (string, bool, error) {
	listed, ok := a.launcherAccounts[folded]
	if a.cfg.Computers.Records == nil || isServiceAccountAddress(folded) {
		return listed, ok, nil
	}
	account, role, written, err := a.cfg.Computers.onRoster(ctx, folded)
	switch {
	case err != nil && ok:
		return listed, true, nil
	case err != nil:
		return "", false, err
	case role.AtLeast(accesslib.RoleOperator):
		return account, true, nil
	case !written:
		return listed, ok, nil
	}
	return "", false, nil
}

func isServiceAccountAddress(folded string) bool {
	return strings.HasSuffix(folded, ".gserviceaccount.com")
}

// issuedByFirebase only routes a token to its check: the claim is unverified.
func issuedByFirebase(tok string) bool {
	_, claims, err := decodeJWT(tok)
	return err == nil && strings.HasPrefix(claimString(claims, "iss"), firebaseIssuer(""))
}

// VerifyComputer admits the person behind a signed-in computer. Runs and phones
// hold tokens of the same Firebase project, so the computer's own record is what
// tells it from them. A refusal is ErrUnverifiedJob; any other error is the
// service's own failure.
func (a *Authenticator) VerifyComputer(ctx context.Context, tok string) (LauncherCaller, error) {
	refuse := func(why string) (LauncherCaller, error) {
		return LauncherCaller{}, fmt.Errorf("%w: the computer's token %s", ErrUnverifiedJob, why)
	}
	c := a.cfg.Computers
	if c.Computers == nil || c.Records == nil {
		return refuse("is not one this service takes")
	}
	uid, why, err := firebaseTokenUID(ctx, a.cfg.Keys, a.cfg.FirebaseProject, a.now(), tok)
	if err != nil {
		return LauncherCaller{}, fmt.Errorf("%w: Firebase's public keys could not be read", ErrUnavailable)
	}
	if why != "" {
		return refuse(why)
	}
	if !computerUIDValid(uid) {
		return refuse("names no signed-in computer")
	}
	computer, found, err := c.Computers.Computer(ctx, uid)
	if err != nil {
		return LauncherCaller{}, fmt.Errorf("%w: the computer's record could not be read", ErrUnavailable)
	}
	if !found {
		return refuse("names no signed-in computer")
	}
	if !gateway.ValidCredentialOwner(computer.Sub) {
		return refuse("names a computer recorded with no Google account id")
	}
	account, role, _, err := c.onRoster(ctx, computer.Email)
	if err != nil {
		return LauncherCaller{}, err
	}
	if !role.AtLeast(accesslib.RoleOperator) {
		return refuse("is of a person who is not an operator of this project")
	}
	return LauncherCaller{Account: account, Sub: computer.Sub, Computer: true}, nil
}

// computerUIDValid holds a uid to one safe path segment before it is read by.
func computerUIDValid(uid string) bool {
	if uid == "" || len(uid) > 128 {
		return false
	}
	return !strings.ContainsFunc(uid, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '~')
	})
}

// VerifyIntake admits the secrets intake's own account and nobody else.
func (a *Authenticator) VerifyIntake(ctx context.Context, tok string) (string, error) {
	return a.verifyOneAccount(ctx, tok, a.cfg.IntakeAccount, "secrets intake")
}

// verifyOneAccount admits account by a Google ID token for this service's URL,
// and nobody where account is empty.
func (a *Authenticator) verifyOneAccount(ctx context.Context, tok, account, name string) (string, error) {
	claims, folded, err := a.callerClaims(ctx, tok)
	if err != nil {
		return "", err
	}
	if err := checkCallerAudience(claims, a.cfg.Audience); err != nil {
		return "", err
	}
	if account == "" || !sameAccount(folded, account) {
		return "", fmt.Errorf("%w: the caller is not this installation's %s", ErrUnverifiedJob, name)
	}
	if err := checkCallerToken(claims, a.now()); err != nil {
		return "", err
	}
	return account, nil
}
