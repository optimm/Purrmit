//go:build ((!darwin || ios) && (!linux || android)) || !cgo || osusergo

package credentialpolicy

func accountStore() (store, error) { return store{}, ErrUnavailable }
