package creds

// The config-mirror act's client (GM2, D4099): the call a person's CLI makes so
// the credentials service commits one published project-config generation to
// the project's mirror repository. The request names a document and a
// generation and carries no content: the service reads the bytes itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// PersonActConfigMirror is the third act of the person act route.
const PersonActConfigMirror = "config-mirror"

// The two documents the act mirrors.
const (
	ConfigMirrorLayer   = "layer"
	ConfigMirrorProject = "project"
)

// ConfigMirrorRequest is the act's body, strictly decoded by the service.
type ConfigMirrorRequest struct {
	Act        string `json:"act"`
	Document   string `json:"document"`
	Generation int64  `json:"generation"`
	Message    string `json:"message,omitempty"`
}

// ConfigMirrorAnswer is the commit the service made, or found already there.
type ConfigMirrorAnswer struct {
	Commit string `json:"commit"`
	Branch string `json:"branch"`
}

// MarshalConfigMirrorAnswer is the service's encoder for the answer.
func MarshalConfigMirrorAnswer(commit, branch string) ([]byte, error) {
	return json.Marshal(ConfigMirrorAnswer{Commit: commit, Branch: branch})
}

// ConfigMirror asks the service to commit generation of document.
func (s *ServicePersonAct) ConfigMirror(ctx context.Context, document string, generation int64, message string) (ConfigMirrorAnswer, error) {
	if document != ConfigMirrorLayer && document != ConfigMirrorProject {
		return ConfigMirrorAnswer{}, fmt.Errorf("%w: the document is layer or project", ErrPersonAct)
	}
	if generation <= 0 {
		return ConfigMirrorAnswer{}, fmt.Errorf("%w: the generation is a positive number", ErrPersonAct)
	}
	if len(message) > personActMaxSubject || strings.ContainsAny(message, "\r\n") {
		return ConfigMirrorAnswer{}, fmt.Errorf("%w: the message is one line of at most %d bytes", ErrPersonAct, personActMaxSubject)
	}
	body, err := json.Marshal(ConfigMirrorRequest{Act: PersonActConfigMirror, Document: document, Generation: generation, Message: message})
	if err != nil {
		return ConfigMirrorAnswer{}, fmt.Errorf("%w: the request could not be built", ErrPersonAct)
	}
	data, err := s.post(ctx, body)
	if err != nil {
		return ConfigMirrorAnswer{}, err
	}
	var ans ConfigMirrorAnswer
	if err := json.Unmarshal(data, &ans); err != nil || ans.Commit == "" || ans.Branch == "" {
		return ConfigMirrorAnswer{}, fmt.Errorf("%w: the service's answer is not an act's", ErrPersonAct)
	}
	return ans, nil
}
