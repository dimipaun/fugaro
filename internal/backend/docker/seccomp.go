package docker

import (
	_ "embed"
	"os"
)

// seccompProfile is Docker's default (moby/profiles seccomp v0.3.0) plus the
// rules commented "fugaro:", which the fence needs without CAP_SYS_ADMIN.
// `--security-opt seccomp=` replaces the default, so the whole file ships.
//
//go:embed seccomp.json
var seccompProfile []byte

// writeSeccompProfile puts the profile where the docker CLI can read it; the
// caller removes it once `docker run` has returned.
func writeSeccompProfile() (string, error) {
	f, err := os.CreateTemp("", "fugaro-seccomp-*.json")
	if err != nil {
		return "", err
	}
	_, err = f.Write(seccompProfile)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
