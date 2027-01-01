package cli

import (
	"context"
	"errors"
	"fmt"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/safetext"
)

const doctorSignInID = "sign-in"

// doctorSignInCheck reports this computer's `fugaro login` session, or that it has
// none and no Google login either. It is nil where gcloud's login answers.
func doctorSignInCheck(ctx context.Context, lc *localcfg.Config) *doctorCheck {
	project := safetext.Field(lc.Name)
	s := sessionOf(lc)
	if s == nil {
		if !needsSignIn(lc) || findGoogleLogin(ctx) == nil {
			return nil
		}
		c := &doctorCheck{ID: doctorSignInID, Problem: "this computer is not signed in to " + project,
			Fix: "run `fugaro login` (an admin: gcloud auth application-default login)", fixCommand: "fugaro login"}
		if lc.Terraform.StateBucket != "" {
			// Only a computer that has set up or updated the installation records this.
			c.Fix, c.fixCommand = "run `gcloud auth application-default login`", "gcloud auth application-default login"
		}
		return c
	}
	_, err := s.TokenSource(ctx).Token()
	switch {
	case errors.Is(err, personsession.ErrSignInAgain):
		return &doctorCheck{ID: doctorSignInID, Problem: "your sign-in to " + project + " has ended", Fix: "run `fugaro login`"}
	case err != nil:
		return &doctorCheck{ID: doctorSignInID, unread: true,
			Problem: fmt.Sprintf("your sign-in to %s could not be renewed: %s", project, safetext.FieldErr(err)),
			Fix:     "try again in a few minutes"}
	}
	email, _ := s.Person()
	problem := fmt.Sprintf("signed in to %s as %s", project, safetext.Field(email))
	if r, ok := s.(interface{ Role() accesslib.Role }); ok {
		problem += fmt.Sprintf(" (%s)", r.Role())
	}
	return &doctorCheck{ID: doctorSignInID, OK: true, Severity: "info", Problem: problem + " with fugaro login"}
}
