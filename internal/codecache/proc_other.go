//go:build !unix

package codecache

import (
	"os/exec"
	"time"
)

func configureGitCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = time.Second
}

func killGitProcessGroup(int) {}
