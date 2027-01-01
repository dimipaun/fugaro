package credsvc

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"

	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// computerHeld is a caller who proved they hold a signed-in computer.
type computerHeld struct {
	act   computerAct
	node  computersession.Computer
	token string
}

// held reads the body of a refresh or a logout, which are one shape, and checks that
// the computer's own key signed the token. Nothing before that names a caller, so
// its refusals write no audit line.
func (c *Computers) held(w http.ResponseWriter, r *http.Request, purpose, auditPurpose string) (computerHeld, bool) {
	ctx := r.Context()
	var none computerHeld
	var req computersession.RefreshRequest
	if !readComputerBody(w, r, &req) {
		return none, false
	}
	over := func() (computerHeld, bool) {
		computerError(w, http.StatusForbidden, computersession.CodeSignInAgain, computerSentence(computersession.CodeSignInAgain))
		return none, false
	}
	uid, ok, err := c.refresh.Owner(ctx, c.Project.ProjectID, req.RefreshToken)
	if err != nil || !ok {
		return over()
	}
	node, found, err := c.nodes.Computer(ctx, uid)
	if err != nil {
		c.Log.Error("credsvc: a computer's node could not be read", "error", err)
		computerError(w, StatusUnavailable, "", computerFault)
		return none, false
	}
	if !found {
		if err := c.refresh.Revoke(ctx, c.Project.ProjectID, uid); err != nil {
			c.Log.Error("credsvc: a refresh family whose computer is gone could not be removed", "device", uid, "error", err)
		}
		return over()
	}
	key, err := mobileDecode(node.PublicKey, mobilesession.DevicePublicKeySize)
	if err != nil {
		c.Log.Error("credsvc: a computer's public key could not be read", "device", uid)
		computerError(w, StatusUnavailable, "", computerFault)
		return none, false
	}
	message := computersession.SignatureMessage(purpose, req.RefreshToken)
	sig, err := mobileDecode(req.Signature, mobilesession.DeviceSignatureSize)
	if err != nil || message == nil || !ed25519.Verify(ed25519.PublicKey(key), message, sig) {
		c.Log.Warn("credsvc: a computer's token came with a signature its key does not make", "device", uid, "purpose", purpose)
		return over()
	}
	return computerHeld{act: computerAct{purpose: auditPurpose, caller: node.Email, device: uid}, node: node, token: req.RefreshToken}, true
}

// serveRefresh reads the roster again, rotates the refresh token and lends new
// tokens. Whatever fails after the rotation costs nothing: the token presented works
// until its successor is used (pairing-rules.md, R15).
func (c *Computers) serveRefresh(w http.ResponseWriter, r *http.Request, dep ComputerDeployment) {
	ctx := r.Context()
	h, ok := c.held(w, r, computersession.PurposeRefresh, PurposeComputerRefresh)
	if !ok {
		return
	}
	uid := h.act.device
	over := func(code computersession.Code) {
		if err := c.end(ctx, uid); err != nil {
			c.Log.Error("credsvc: a session that is over could not be removed", "device", uid, "error", err)
		}
		c.refuse(ctx, w, h.act, code)
	}
	_, role, code, err := c.roster(ctx, h.node.Email)
	if err != nil {
		c.fault(ctx, w, h.act, err)
		return
	}
	if code != "" {
		over(code)
		return
	}
	h.act.role = role
	if h.node.Role != string(role) {
		err := c.nodes.setRole(ctx, uid, role)
		if errors.Is(err, errMobileDeviceGone) {
			over(computersession.CodeSignInAgain)
			return
		}
		if err != nil {
			c.fault(ctx, w, h.act, err)
			return
		}
	}
	grant, err := c.refresh.Rotate(ctx, c.Project.ProjectID, h.token)
	if err != nil {
		if refreshFamilyOver(err) {
			c.Log.Warn("credsvc: a computer's refresh token was refused", "device", uid, "error", err)
			over(computersession.CodeSignInAgain)
			return
		}
		c.fault(ctx, w, h.act, err)
		return
	}
	tokens, err := c.lend(ctx, dep, uid, role, h.node)
	if err != nil {
		c.fault(ctx, w, h.act, err)
		return
	}
	tokens.RefreshToken = grant.Token
	if err := c.audit(ctx, h.act, StatusOK); err != nil {
		c.Log.Error("credsvc: a computer refresh's audit line was not written", "error", err)
		computerError(w, StatusUnavailable, "", computerFault)
		return
	}
	c.answer(w, tokens)
}

// logout ends the caller's own computer. It never asks the roster: a removed person
// may still sign out.
func (c *Computers) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, ok := c.held(w, r, computersession.PurposeLogout, PurposeComputerLogout)
	if !ok {
		return
	}
	if err := c.end(ctx, h.act.device); err != nil {
		c.fault(ctx, w, h.act, err)
		return
	}
	if err := c.audit(ctx, h.act, StatusOK); err != nil {
		c.Log.Error("credsvc: a computer sign-out's audit line was not written", "error", err)
	}
	c.answer(w, computersession.LogoutResponse{})
}

// end removes the family and then the node: a node left without a family admits no
// refresh, and the next one removes it. A caller who hangs up does not stop it.
func (c *Computers) end(ctx context.Context, uid string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mobileUndoTimeout)
	defer cancel()
	return errors.Join(c.refresh.Revoke(ctx, c.Project.ProjectID, uid), c.nodes.remove(ctx, uid))
}
