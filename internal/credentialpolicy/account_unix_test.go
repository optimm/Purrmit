//go:build ((darwin && !ios) || (linux && !android)) && cgo && !osusergo

package credentialpolicy

import "testing"

func TestAccountStoreIgnoresHomeOverride(t *testing.T) {
	launcherHome := t.TempDir()
	t.Setenv("HOME", launcherHome)
	actual, err := accountStore()
	if err != nil {
		t.Fatal(err)
	}
	if actual.home == "" || actual.home == launcherHome {
		t.Fatalf("policy store resolved to %q with a launcher home override", actual.home)
	}
}
