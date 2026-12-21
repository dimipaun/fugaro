package credsvc

import (
	"net/http"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// Launched is what the service holds once a launch is validated, for the env
// builder. SV2 gives it its fields' use; I-launch deletes this file.
type Launched struct {
	Ticket     string
	URL        string
	Review     bool
	KeysServed bool
}

// LaunchEnvFor builds the execution's env (D4609). The stub returns nil until SV2.
var LaunchEnvFor = func(identitywire.LaunchRequest, Launched) []string { return nil }

// refuseLaunchNotServed is the launch route's answer until SV1 mounts it.
func (s *Server) refuseLaunchNotServed(w http.ResponseWriter) {
	s.refuse(w, StatusUnavailable, identitywire.RefusalNotServed, "this service does not serve launches yet; run fugaro update")
}
