package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func reservePort(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func waitForLine(t *testing.T, buf *lockedBuffer) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s := strings.TrimSpace(buf.String()); s != "" {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for server URL output")
	return ""
}

func writeFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestServeStaticFilesMIMETypesAndSpecialPaths(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "index.html", "<html><body>home</body></html>")
	writeFixtureFile(t, dir, "wiki/getting-started/index.html", "<html><body>wiki page</body></html>")
	writeFixtureFile(t, dir, "md/overview.md", "# Overview\n")
	writeFixtureFile(t, dir, "llms.txt", "llms index\n")
	writeFixtureFile(t, dir, "notes/my file (v1).md", "# Special Path\n")
	writeFixtureFile(t, dir, "wiki/topic (draft)/index.html", "<html><body>special dir</body></html>")

	busy, busyPort := reservePort(t)
	_ = busy.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out lockedBuffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   busyPort,
			NoOpen: true,
			Out:    &out,
		})
	}()

	baseURL := waitForLine(t, &out)
	expectedURL := fmt.Sprintf("http://127.0.0.1:%d/", busyPort)
	if baseURL != expectedURL {
		t.Fatalf("active URL = %q, want %q", baseURL, expectedURL)
	}

	cases := []struct {
		name        string
		reqPath     string
		wantBody    string
		wantCT      string
		checkPrefix bool
	}{
		{
			name:        "markdown file",
			reqPath:     "md/overview.md",
			wantBody:    "# Overview\n",
			wantCT:      "text/markdown; charset=utf-8",
			checkPrefix: false,
		},
		{
			name:        "text file",
			reqPath:     "llms.txt",
			wantBody:    "llms index\n",
			wantCT:      "text/plain; charset=utf-8",
			checkPrefix: false,
		},
		{
			name:        "wiki directory index",
			reqPath:     "wiki/getting-started/",
			wantBody:    "<html><body>wiki page</body></html>",
			wantCT:      "text/html",
			checkPrefix: true,
		},
		{
			name:        "markdown path with spaces and parentheses",
			reqPath:     "notes/my%20file%20(v1).md",
			wantBody:    "# Special Path\n",
			wantCT:      "text/markdown; charset=utf-8",
			checkPrefix: false,
		},
		{
			name:        "directory path with spaces and parentheses",
			reqPath:     "wiki/topic%20(draft)/",
			wantBody:    "<html><body>special dir</body></html>",
			wantCT:      "text/html",
			checkPrefix: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Get(baseURL + tc.reqPath)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.reqPath, err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			gotCT := resp.Header.Get("Content-Type")
			if tc.checkPrefix {
				if !strings.HasPrefix(gotCT, tc.wantCT) {
					t.Fatalf("Content-Type = %q, want prefix %q", gotCT, tc.wantCT)
				}
			} else if gotCT != tc.wantCT {
				t.Fatalf("Content-Type = %q, want %q", gotCT, tc.wantCT)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if string(body) != tc.wantBody {
				t.Fatalf("body = %q, want %q", string(body), tc.wantBody)
			}
		})
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error on shutdown: %v", err)
	}
}

func TestServeFallsBackToNextFreePort(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "index.html", "ok")

	blocker, busyPort := reservePort(t)
	defer blocker.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out lockedBuffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   busyPort,
			NoOpen: true,
			Out:    &out,
		})
	}()

	activeURL := waitForLine(t, &out)
	busyURL := fmt.Sprintf("http://127.0.0.1:%d/", busyPort)
	if activeURL == busyURL {
		t.Fatalf("expected fallback away from busy port %d, got %q", busyPort, activeURL)
	}

	resp, err := http.Get(activeURL)
	if err != nil {
		t.Fatalf("GET fallback URL %s: %v", activeURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("GET %s = (%d, %q), want (200, %q)", activeURL, resp.StatusCode, string(body), "ok")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestServeOpenBrowserAfterReady(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "index.html", "ready")

	tmpLn, port := reservePort(t)
	_ = tmpLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out lockedBuffer
	openedCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   port,
			NoOpen: false,
			Out:    &out,
			OpenBrowser: func(u string) error {
				resp, err := http.Get(u)
				if err != nil {
					return err
				}
				_ = resp.Body.Close()
				openedCh <- u
				return nil
			},
		})
	}()

	select {
	case openedURL := <-openedCh:
		printedURL := waitForLine(t, &out)
		if openedURL != printedURL {
			t.Fatalf("opened URL = %q, printed URL = %q", openedURL, printedURL)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for OpenBrowser hook")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestServeNoOpenSkipsBrowserHook(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "index.html", "no-open")

	tmpLn, port := reservePort(t)
	_ = tmpLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out lockedBuffer
	opened := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   port,
			NoOpen: true,
			Out:    &out,
			OpenBrowser: func(u string) error {
				opened <- u
				return nil
			},
		})
	}()

	activeURL := waitForLine(t, &out)
	resp, err := http.Get(activeURL)
	if err != nil {
		t.Fatalf("GET %s: %v", activeURL, err)
	}
	_ = resp.Body.Close()

	select {
	case u := <-opened:
		t.Fatalf("OpenBrowser called with %q despite NoOpen: true", u)
	case <-time.After(100 * time.Millisecond):
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}
