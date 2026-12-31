package watch

import (
	"fmt"
	"strings"
)

// Why the Google login's name is not known. NoLogin is an absent credentials file
// and an unreadable one alike: Google's library does not tell them apart. Each says its use in its first
// words: a narrow screen cuts the end.
const (
	LoginRetry      = "reopen to retry: some may be hidden"
	NoLogin         = "no usable login: some may be hidden"
	LoginExpired    = "login expired: some may be hidden"
	LoginRefused    = "login refused: some may be hidden"
	NoLoginEmail    = "no login email: some may be hidden"
	UnverifiedEmail = "unverified email: some may be hidden"
)

// Viewer is the person watching, and whose work they asked to see.
type Viewer struct {
	// Names is every name the person's runs and approvals may carry; empty when
	// nobody could tell who they are.
	Names       []string
	LoginUnread string // why the Google login's name is missing from Names, "" when it is not
	Everyone    bool   // everyone's work, not the person's own
	ByFlag      bool   // --launched-by chose the launchers instead
}

// Mine is the names the view is narrowed to, nil when it shows everyone's work.
func (w Viewer) Mine() []string {
	if w.Everyone || w.ByFlag {
		return nil
	}
	return w.Names
}

// Scope is what the line above the runs says of v, which is not yet narrowed.
func (w Viewer) Scope(v View, keys, loading bool) Scope {
	if w.ByFlag {
		return Scope{}
	}
	_, others := RunningCount(v, w.Mine())
	return Scope{
		Mine:        len(w.Mine()) > 0,
		Everyone:    w.Everyone,
		Unknown:     !w.Everyone && len(w.Names) == 0,
		LoginUnread: w.LoginUnread,
		Loading:     loading,
		Keys:        keys && len(w.Names) > 0,
		Others:      others,
	}
}

// Scope is whose work a frame shows; the zero value says nothing.
type Scope struct {
	Mine, Everyone, Unknown bool
	LoginUnread             string // why the person's work under their Google login is not in Mine
	Loading                 bool   // everyone's runs are still being read
	Keys                    bool   // the e key works here
	Others                  int    // running runs the frame hides
}

// ScopeText is the line for s, "" when there is nothing to say.
func ScopeText(s Scope, sep string) string {
	var parts []string
	switch {
	case s.Unknown:
		return "everyone: cannot tell who you are, set user in the local config"
	case s.Everyone && s.Loading:
		return "everyone" + sep + "loading"
	case s.Everyone:
		parts = append(parts, "everyone")
		if s.Keys {
			parts = append(parts, "e: mine")
		}
	case s.Mine:
		parts = append(parts, "mine")
		if s.Keys {
			parts = append(parts, "e: everyone")
		}
		if s.Others > 0 {
			parts = append(parts, fmt.Sprintf("%d running by others", s.Others))
		}
		if s.LoginUnread != "" { // last: a narrow screen cuts the end, and its first words are enough
			parts = append(parts, s.LoginUnread)
		}
	}
	return strings.Join(parts, sep)
}
