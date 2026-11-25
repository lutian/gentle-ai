package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunArgsTrustHelpRunsWithoutSystemDetection(t *testing.T) {
	var output bytes.Buffer

	if err := RunArgs([]string{"trust", "--help"}, &output); err != nil {
		t.Fatalf("RunArgs(trust --help) error = %v", err)
	}

	if !strings.HasPrefix(output.String(), "gentle-ai trust — Opt-in agent trust layer for a project\n") {
		t.Fatalf("stdout = %q, want trust help", output.String())
	}
}
