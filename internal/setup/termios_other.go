//go:build !linux && !darwin

package setup

import "errors"

var errNoRawMode = errors.New("raw terminal mode unsupported on this platform")

func enableRawMode(_ int) (func(), error) {
	return nil, errNoRawMode
}
