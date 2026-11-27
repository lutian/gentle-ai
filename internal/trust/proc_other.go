//go:build !unix

package trust

import "os/exec"

// killProcessGroup is a no-op where process groups are unavailable; WaitDelay
// still stops the driver from waiting on pipes a child keeps open.
func killProcessGroup(*exec.Cmd) {}
