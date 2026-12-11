package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
		s := buf.String()
		if idx := strings.IndexByte(s, '\n'); idx != -1 {
			return strings.TrimSpace(s[:idx])
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for server URL output")
	return ""
}

func waitForSubstring(t *testing.T, buf *lockedBuffer, sub string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), sub) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in output %q", sub, buf.String())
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

	var out, errBuf lockedBuffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   busyPort,
			NoOpen: true,
			Out:    &out,
			Err:    &errBuf,
		})
	}()

	activeURL := waitForLine(t, &out)
	waitForSubstring(t, &out, "Press Ctrl-C to stop.")
	busyURL := fmt.Sprintf("http://127.0.0.1:%d/", busyPort)
	if activeURL == busyURL {
		t.Fatalf("expected fallback away from busy port %d, got %q", busyPort, activeURL)
	}
	wantErrPrefix := fmt.Sprintf("Port %d is in use. Serving on ", busyPort)
	if !strings.Contains(errBuf.String(), wantErrPrefix) {
		t.Fatalf("stderr = %q, want substring %q", errBuf.String(), wantErrPrefix)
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

func TestOnDemandHighlightEndpoint(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "code/lib/main.go", "package main\nfunc main() {}\n")
	writeFixtureFile(t, dir, "acme/demo/code/src/app.ts", "export const x: number = 1;\n")
	writeFixtureFile(t, dir, "secret.txt", "do not leak\n")
	binPath := filepath.Join(dir, "code", "data.bin")
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatalf("write binary fixture: %v", err)
	}

	h := NewHandler(dir)

	// 1. Single-wiki highlight
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/code-data/highlight?file=lib/main.go", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("single-wiki highlight status = %d, want 200", rec.Code)
	}
	var payload struct {
		Path     string   `json:"path"`
		Language string   `json:"language"`
		Lines    []string `json:"lines"`
		Binary   bool     `json:"binary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal highlight response: %v", err)
	}
	if payload.Path != "lib/main.go" || payload.Language != "Go" || payload.Binary || len(payload.Lines) < 2 {
		t.Fatalf("unexpected highlight payload: %+v", payload)
	}

	// 2. Multi-wiki subpath highlight
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/acme/demo/code-data/highlight?file=src/app.ts", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("multi-wiki highlight status = %d, want 200", rec2.Code)
	}
	if !strings.Contains(rec2.Body.String(), `"TypeScript"`) {
		t.Fatalf("expected TypeScript language in response, got %s", rec2.Body.String())
	}

	// 3. Binary file detection
	recBin := httptest.NewRecorder()
	h.ServeHTTP(recBin, httptest.NewRequest(http.MethodGet, "/code-data/highlight?file=data.bin", nil))
	if recBin.Code != http.StatusOK || !strings.Contains(recBin.Body.String(), `"binary":true`) {
		t.Fatalf("expected binary:true response, got status=%d body=%s", recBin.Code, recBin.Body.String())
	}

	// 4. Path traversal rejected
	for _, bad := range []string{
		"/code-data/highlight?file=../secret.txt",
		"/code-data/highlight?file=/etc/passwd",
		"/code-data/highlight",
	} {
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, bad, nil))
		if recBad.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", bad, recBad.Code)
		}
	}

	// 5. Symlink escaping code root is rejected
	symlinkPath := filepath.Join(dir, "code", "escape.txt")
	if err := os.Symlink(filepath.Join(dir, "secret.txt"), symlinkPath); err == nil {
		recSym := httptest.NewRecorder()
		h.ServeHTTP(recSym, httptest.NewRequest(http.MethodGet, "/code-data/highlight?file=escape.txt", nil))
		if recSym.Code != http.StatusNotFound {
			t.Fatalf("symlink escape status = %d, want 404", recSym.Code)
		}
	}

	// 6. Missing file returns 404 with endpoint marker header
	recMiss := httptest.NewRecorder()
	h.ServeHTTP(recMiss, httptest.NewRequest(http.MethodGet, "/code-data/highlight?file=nope.go", nil))
	if recMiss.Code != http.StatusNotFound {
		t.Fatalf("missing file status = %d, want 404", recMiss.Code)
	}
	if recMiss.Header().Get("X-DeepWiki-Highlight") != "1" {
		t.Fatalf("missing X-DeepWiki-Highlight header on 404 response")
	}
}

func doRawHostRequest(t *testing.T, dialAddr, reqPath, hostHeader string) (int, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", dialAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", dialAddr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	rawReq := fmt.Sprintf("GET /%s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", reqPath, hostHeader)
	if _, err := io.WriteString(conn, rawReq); err != nil {
		t.Fatalf("write request for Host %q: %v", hostHeader, err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read response for Host %q: %v", hostHeader, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body for Host %q: %v", hostHeader, err)
	}
	return resp.StatusCode, string(body)
}

func reservePortOnHost(t *testing.T, host string) (int, bool) {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, false
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, true
}

func findLoopbackAlias() string {
	for _, candidate := range []string{"ip6-localhost", "localhost6", "localhost4", "localhost.localdomain"} {
		ips, err := net.LookupIP(candidate)
		if err != nil || len(ips) == 0 {
			continue
		}
		allLoopback := true
		for _, ip := range ips {
			if !ip.IsLoopback() {
				allLoopback = false
				break
			}
		}
		if allLoopback {
			return candidate
		}
	}
	return ""
}

func TestIsAllowedLoopbackHost(t *testing.T) {
	cases := []struct {
		host        string
		allowedName string
		want        bool
	}{
		{"127.0.0.1:8080", "", true},
		{"127.0.0.1", "", true},
		{"127.0.0.2:8080", "", true},
		{"localhost:8080", "", true},
		{"localhost", "", true},
		{"LOCALHOST", "", true},
		{"[::1]:8080", "", true},
		{"[::1]", "", true},
		{"[0:0:0:0:0:0:0:1]:8080", "", true},
		{"[0:0:0:0:0:0:0:1]", "", true},
		{"[::0:1]:8080", "", true},
		{"[0000:0000:0000:0000:0000:0000:0000:0001]:8080", "", true},
		{"[::1%lo]:8080", "", true},
		{"[::1%lo]", "", true},
		{"ip6-localhost:8080", "ip6-localhost", true},
		{"IP6-LOCALHOST", "ip6-localhost", true},
		{"", "", false},
		{"rebind.example", "", false},
		{"rebind.example:8080", "", false},
		{"localhost.rebind.example", "", false},
		{"127.0.0.1.rebind.example:8080", "", false},
		{"localhost:notaport", "", false},
		{"localhost:0", "", false},
		{"localhost:+80", "", false},
		{"localhost:65536", "", false},
		{"[127.0.0.1]:8080", "", false},
		{"[localhost]:8080", "", false},
		{"[::1].", "", false},
		{"::1", "", false},
		{"[::1%]:8080", "", false},
		{"[::ffff:127.0.0.1]:8080", "", false},
		{"[fe80::1]:8080", "", false},
		{"192.0.2.1:8080", "", false},
		{"ip6-localhost:8080", "", false},
	}
	for _, tc := range cases {
		if got := isAllowedLoopbackHost(tc.host, tc.allowedName); got != tc.want {
			t.Errorf("isAllowedLoopbackHost(%q, %q) = %v, want %v", tc.host, tc.allowedName, got, tc.want)
		}
	}
}

func TestServeHostHeaderAllowlistOnLoopback(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "index.html", "home")
	writeFixtureFile(t, dir, "code/main.go", "package main\n")

	tmpLn, port := reservePort(t)
	_ = tmpLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out lockedBuffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- Serve(ctx, Options{
			Dir:    dir,
			Host:   "127.0.0.1",
			Port:   port,
			NoOpen: true,
			Out:    &out,
		})
	}()

	_ = waitForLine(t, &out)
	dialAddr := fmt.Sprintf("127.0.0.1:%d", port)

	allowedHosts := []string{
		fmt.Sprintf("127.0.0.1:%d", port),
		"localhost",
		fmt.Sprintf("[0:0:0:0:0:0:0:1]:%d", port),
	}
	for _, hostHeader := range allowedHosts {
		t.Run("allow_"+hostHeader, func(t *testing.T) {
			status, body := doRawHostRequest(t, dialAddr, "code/main.go", hostHeader)
			if status != http.StatusOK || body != "package main\n" {
				t.Fatalf("Host %q -> (%d, %q), want (200, %q)", hostHeader, status, body, "package main\n")
			}
		})
	}

	rejectedHosts := []string{
		"rebind.example",
		fmt.Sprintf("rebind.example:%d", port),
	}
	for _, hostHeader := range rejectedHosts {
		for _, reqPath := range []string{"code/main.go", "code-data/highlight?file=main.go"} {
			t.Run("reject_"+hostHeader+"_"+reqPath, func(t *testing.T) {
				status, body := doRawHostRequest(t, dialAddr, reqPath, hostHeader)
				if status != http.StatusForbidden {
					t.Fatalf("Host %q %s -> status %d (body %q), want 403", hostHeader, reqPath, status, body)
				}
				if body != "forbidden host\n" {
					t.Fatalf("Host %q %s -> body %q, want %q", hostHeader, reqPath, body, "forbidden host\n")
				}
			})
		}
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestServeLoopbackAlternativeBindsAllowPrintedURLAndRejectForeignHost(t *testing.T) {
	cases := []struct {
		name            string
		host            string
		extraAllowHosts func(port int) []string
	}{
		{
			name: "ipv6_loopback",
			host: "::1",
			extraAllowHosts: func(port int) []string {
				return []string{
					fmt.Sprintf("[0:0:0:0:0:0:0:1]:%d", port),
					"[0:0:0:0:0:0:0:1]",
					fmt.Sprintf("[::1%%lo]:%d", port),
				}
			},
		},
		{
			name: "ipv4_noncanonical_loopback",
			host: "127.0.0.2",
		},
	}
	if alias := findLoopbackAlias(); alias != "" {
		cases = append(cases, struct {
			name            string
			host            string
			extraAllowHosts func(port int) []string
		}{
			name: "hosts_loopback_alias_" + alias,
			host: alias,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			port, ok := reservePortOnHost(t, tc.host)
			if !ok {
				t.Skipf("cannot listen on %s", tc.host)
			}

			dir := t.TempDir()
			writeFixtureFile(t, dir, "index.html", "home")
			writeFixtureFile(t, dir, "code/main.go", "package main\n")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var out lockedBuffer
			errCh := make(chan error, 1)
			go func() {
				errCh <- Serve(ctx, Options{
					Dir:    dir,
					Host:   tc.host,
					Port:   port,
					NoOpen: true,
					Out:    &out,
				})
			}()

			baseURL := waitForLine(t, &out)
			client := &http.Client{Timeout: 2 * time.Second}
			dialAddr := net.JoinHostPort(tc.host, fmt.Sprintf("%d", port))

			resp, err := client.Get(baseURL + "code/main.go")
			if err != nil {
				t.Fatalf("GET %scode/main.go: %v", baseURL, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != "package main\n" {
				t.Fatalf("GET printed URL %scode/main.go -> (%d, %q), want (200, %q)", baseURL, resp.StatusCode, string(body), "package main\n")
			}

			if tc.extraAllowHosts != nil {
				for _, hostHeader := range tc.extraAllowHosts(port) {
					status, body := doRawHostRequest(t, dialAddr, "code/main.go", hostHeader)
					if status != http.StatusOK || body != "package main\n" {
						t.Fatalf("Host %q -> (%d, %q), want (200, %q)", hostHeader, status, body, "package main\n")
					}
				}
			}

			foreignHost := fmt.Sprintf("rebind.example:%d", port)
			status, rawBody := doRawHostRequest(t, dialAddr, "code/main.go", foreignHost)
			if status != http.StatusForbidden || rawBody != "forbidden host\n" {
				t.Fatalf("foreign Host %q -> (%d, %q), want (403, %q)", foreignHost, status, rawBody, "forbidden host\n")
			}

			cancel()
			if err := <-errCh; err != nil {
				t.Fatalf("Serve returned error: %v", err)
			}
		})
	}
}

func TestServeAllowsForeignHostOnNonLoopback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bindHost string
		dialHost string
	}{
		{name: "ipv4_wildcard", bindHost: "0.0.0.0", dialHost: "127.0.0.1"},
		{name: "ipv6_wildcard", bindHost: "::", dialHost: "::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port, ok := reservePortOnHost(t, tc.bindHost)
			if !ok {
				t.Skipf("cannot listen on %s", tc.bindHost)
			}

			dir := t.TempDir()
			writeFixtureFile(t, dir, "index.html", "home")
			writeFixtureFile(t, dir, "code/main.go", "package main\n")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var out lockedBuffer
			errCh := make(chan error, 1)
			go func() {
				errCh <- Serve(ctx, Options{
					Dir:    dir,
					Host:   tc.bindHost,
					Port:   port,
					NoOpen: true,
					Out:    &out,
				})
			}()

			_ = waitForLine(t, &out)
			dialAddr := net.JoinHostPort(tc.dialHost, fmt.Sprintf("%d", port))
			foreignHost := fmt.Sprintf("preview.example:%d", port)
			status, body := doRawHostRequest(t, dialAddr, "code/main.go", foreignHost)
			if status != http.StatusOK || body != "package main\n" {
				t.Fatalf("non-loopback Host %q -> (%d, %q), want (200, %q)", foreignHost, status, body, "package main\n")
			}

			cancel()
			if err := <-errCh; err != nil {
				t.Fatalf("Serve returned error: %v", err)
			}
		})
	}
}
