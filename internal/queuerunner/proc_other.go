//go:build !unix

package queuerunner

import (
	"os"
	"os/exec"
	"time"
)

func configureProcessGroup(_ *exec.Cmd) {}

func stopProcessGroup(cmd *exec.Cmd, done <-chan error, _ time.Duration) error {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}

	return <-done
}

func processSignaled(ps *os.ProcessState) bool {
	if ps == nil {
		return true
	}

	code := ps.ExitCode()
	// Shells report a child killed by signal n as exit status 128+n, and on
	// Windows a crash or Ctrl-C yields a large NTSTATUS code (e.g. 0xC0000005);
	// treating exit codes above 128 as signaled errs on the side of retrying
	// sibling files.
	return code < 0 || code > 128
}
