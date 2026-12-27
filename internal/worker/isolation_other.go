//go:build !linux || android

package worker

import "errors"

func verifyIsolation() error {
	return errors.New("worker isolation probe requires Linux")
}
