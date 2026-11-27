//go:build unix

package trust

import (
	"os/exec"
	"syscall"
)

// killProcessGroup makes cancellation kill the command and every process it
// started, so a background child cannot keep the driver waiting.
func killProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
