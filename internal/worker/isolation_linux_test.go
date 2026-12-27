//go:build linux && !android

package worker

import (
	"strings"
	"testing"
)

func TestVerifyProcessStatus(t *testing.T) {
	const status = `Name: agent-security
CapInh: 0000000000000000
CapPrm: 0000000000000000
CapEff: 0000000000000000
CapBnd: 0000000000000000
CapAmb: 0000000000000000
NoNewPrivs: 1
`
	if err := verifyProcessStatus(strings.NewReader(status)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(status, "CapEff: 0000000000000000", "CapEff: 0000000000000001", 1),
		strings.Replace(status, "CapBnd: 0000000000000000\n", "", 1),
		strings.Replace(status, "NoNewPrivs: 1", "NoNewPrivs: 0", 1),
	} {
		if err := verifyProcessStatus(strings.NewReader(invalid)); err == nil {
			t.Fatalf("accepted malformed or unrestricted status %q", invalid)
		}
	}
}
