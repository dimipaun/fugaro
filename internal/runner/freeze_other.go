//go:build !linux

package runner

import "errors"

func freezeFence(pid int) (func() error, error) {
	return nil, errors.New("freezing the agent's fence needs Linux")
}
