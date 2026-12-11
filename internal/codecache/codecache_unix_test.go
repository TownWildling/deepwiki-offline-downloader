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

func TestWriteMetadataRespectsUmask(t *testing.T) {
	cases := []struct {
		name     string
		umask    int
		wantPerm os.FileMode
	}{
		{name: "restrictive 0077", umask: 0o077, wantPerm: 0o600},
		{name: "group-read 0027", umask: 0o027, wantPerm: 0o640},
		{name: "standard 0022", umask: 0o022, wantPerm: 0o644},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			outsideTarget := filepath.Join(t.TempDir(), "sentinel.txt")
			const sentinel = "original outside content\n"
			if err := os.WriteFile(outsideTarget, []byte(sentinel), 0o644); err != nil {
				t.Fatalf("write outside target: %v", err)
			}
			metaPath := filepath.Join(dir, metadataFilename)
			if err := os.Symlink(outsideTarget, metaPath); err != nil {
				t.Skipf("symlinks unsupported in test environment: %v", err)
			}

			oldMask := syscall.Umask(tc.umask)
			defer syscall.Umask(oldMask)

			meta := CacheMetadata{
				CommitHash: "abc123",
				Mode:       ModeFull,
				Complete:   true,
			}
			if err := writeMetadata(dir, meta); err != nil {
				t.Fatalf("writeMetadata error: %v", err)
			}

			info, err := os.Lstat(metaPath)
			if err != nil {
				t.Fatalf("lstat %s: %v", metaPath, err)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				t.Fatalf("%s mode = %v, want regular file", metadataFilename, info.Mode())
			}
			if got := info.Mode().Perm(); got != tc.wantPerm {
				t.Fatalf("%s perm = %04o under umask %04o, want %04o", metadataFilename, got, tc.umask, tc.wantPerm)
			}
			gotOutside, err := os.ReadFile(outsideTarget)
			if err != nil {
				t.Fatalf("read outside target: %v", err)
			}
			if string(gotOutside) != sentinel {
				t.Fatalf("outside target overwritten: got %q, want %q", string(gotOutside), sentinel)
			}
		})
	}
}
