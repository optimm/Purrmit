//go:build ((darwin && !ios) || (linux && !android)) && cgo && !osusergo

package credentialpolicy

import (
	"os"
	"os/user"
	"strconv"
)

func accountStore() (store, error) {
	uid := os.Getuid()
	if uid != os.Geteuid() {
		return store{}, ErrUnavailable
	}
	// Managed launches can set HOME. Policy lives in the real OS account home.
	account, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return store{}, ErrUnavailable
	}
	return store{home: account.HomeDir}, nil
}
