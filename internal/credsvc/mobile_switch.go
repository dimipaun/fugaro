package credsvc

import (
	"context"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// MobileSwitch reads the project's one switch for phone access
// (mobilesession.EnabledPath). The routes ask it on every call, so off holds before
// the update that removes this service.
type MobileSwitch interface {
	// On reports whether the project turned phone access on. A switch nobody set is
	// off, and one that cannot be read is an error and never an answer.
	On(ctx context.Context) (bool, error)
}

type rtdbMobileSwitch struct{ db creds.DB }

// NewMobileSwitch is the switch a deployment wires, over the installation's database.
func NewMobileSwitch(db creds.DB) MobileSwitch { return rtdbMobileSwitch{db: db} }

func (s rtdbMobileSwitch) On(ctx context.Context) (bool, error) {
	var on bool
	if _, _, err := s.db.GetETag(ctx, mobilesession.EnabledPath, &on); err != nil {
		return false, &mobileStoreFault{Path: mobilesession.EnabledPath, Err: err}
	}
	return on, nil
}

const (
	// mobileOffSentence is what a phone and a member are told while the switch is off.
	mobileOffSentence = "phone access is turned off for this project: ask an admin"
	// mobileSwitchUnreadable is the service's own failure to read it.
	mobileSwitchUnreadable = "the project's phone access switch could not be read"
)
