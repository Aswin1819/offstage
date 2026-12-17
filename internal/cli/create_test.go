package cli

import (
	"bytes"
	"strings"
	"testing"
)

// Off Linux, create names the Windows kinds and does not point at cage.
func TestCreateOffLinux(t *testing.T) {
	old := createOS
	createOS = "windows"
	t.Cleanup(func() { createOS = old })
	var out, errb bytes.Buffer
	code := Run([]string{"create"}, nil, &out, &errb)
	msg := errb.String()
	if code != ExitUsage || !strings.Contains(msg, "windows-apps") || strings.Contains(strings.ToLower(msg), "cage") {
		t.Fatalf("exit %d, stderr %q", code, msg)
	}
}
