//go:build unix

package codecache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunGitCancelKillsProcessGroup(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "child.pid")
	scriptPath := filepath.Join(tmp, "fake-git.sh")
	script := "#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runGit(ctx, scriptPath, tmp, nil)
	}()

	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatalf("timed out waiting for shell-script child pid")
	}

	start := time.Now()
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runGit err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("runGit did not return within 2s after cancel")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("runGit took %v to exit after cancel, want < 2s", elapsed)
	}

	// Verify the grandchild sleep process is gone.
	goneDeadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(goneDeadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after cancel", childPID)
}

func TestRunGitCancelKillsGrandchildAfterDirectChildExits(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "grandchild.pid")
	scriptPath := filepath.Join(tmp, "fake-git-orphan.sh")
	script := "#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nexit 0\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runGit(ctx, scriptPath, tmp, nil)
	}()

	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatalf("timed out waiting for grandchild pid")
	}

	// Give the direct /bin/sh child time to exit while sleep still holds stderr.
	time.Sleep(150 * time.Millisecond)
	if err := syscall.Kill(childPID, 0); err != nil {
		t.Fatalf("expected grandchild %d to be alive before cancel: %v", childPID, err)
	}

	start := time.Now()
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runGit err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("runGit did not return within 2s after cancel")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("runGit took %v to exit after cancel, want < 1s", elapsed)
	}

	goneDeadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(goneDeadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after cancel", childPID)
}
