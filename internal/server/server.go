package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"deepwiki-site/internal/highlight"
	"deepwiki-site/internal/schema"
)

const (
	defaultHost     = "127.0.0.1"
	defaultPort     = 8080
	maxPortAttempts = 100
	maxPortNumber   = 65535
	readinessLimit  = 5 * time.Second
	shutdownTimeout = 5 * time.Second
)

type Options struct {
	Dir         string
	Host        string
	Port        int
	NoOpen      bool
	Out         io.Writer
	Err         io.Writer
	OpenBrowser func(url string) error
}

const highlightEndpointSuffix = "/code-data/highlight"

func NewHandler(dir string) http.Handler {
	absRoot, _ := filepath.Abs(dir)
	fs := http.FileServer(http.Dir(dir))
	var highlightCache sync.Map // map[string][]byte
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanURLPath := path.Clean("/" + r.URL.Path)
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(cleanURLPath == highlightEndpointSuffix || strings.HasSuffix(cleanURLPath, highlightEndpointSuffix)) {
			serveOnDemandHighlight(w, r, absRoot, cleanURLPath, &highlightCache)
			return
		}
		switch strings.ToLower(path.Ext(r.URL.Path)) {
		case ".md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		case ".txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		fs.ServeHTTP(w, r)
	})
}

func serveOnDemandHighlight(w http.ResponseWriter, r *http.Request, absRoot, cleanURLPath string, cache *sync.Map) {
	w.Header().Set("X-DeepWiki-Highlight", "1")
	cleanedRel, err := schema.CleanRel(r.URL.Query().Get("file"))
	if err != nil {
		http.Error(w, "invalid file parameter", http.StatusBadRequest)
		return
	}

	prefix := strings.TrimSuffix(cleanURLPath, highlightEndpointSuffix)
	prefix = strings.TrimPrefix(prefix, "/")
	relCodeDir := "code"
	if prefix != "" {
		relCodeDir = filepath.Join(filepath.FromSlash(prefix), "code")
	}

	root, err := os.OpenRoot(absRoot)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()

	codeRoot, err := root.OpenRoot(relCodeDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer codeRoot.Close()

	relTarget := filepath.FromSlash(cleanedRel)
	info, err := codeRoot.Stat(relTarget)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	cacheKey := fmt.Sprintf("%s|%s|%d|%d", relCodeDir, cleanedRel, info.Size(), info.ModTime().UnixNano())
	if cached, ok := cache.Load(cacheKey); ok {
		payload := cached.([]byte)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = w.Write(payload)
		}
		return
	}

	raw, err := codeRoot.ReadFile(relTarget)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	payload, err := highlight.CodeFile(cleanedRel, raw)
	if err != nil {
		http.Error(w, "failed to highlight file", http.StatusInternalServerError)
		return
	}
	cache.Store(cacheKey, payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}

func Serve(ctx context.Context, opts Options) error {
	if strings.TrimSpace(opts.Dir) == "" {
		return errors.New("serve directory is required")
	}
	info, err := os.Stat(opts.Dir)
	if err != nil {
		return fmt.Errorf("stat serve directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("serve path is not a directory: %s", opts.Dir)
	}

	host := opts.Host
	if host == "" {
		host = defaultHost
	}
	port := opts.Port
	if port <= 0 {
		port = defaultPort
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	errOut := opts.Err
	if errOut == nil {
		errOut = os.Stderr
	}
	openBrowser := opts.OpenBrowser
	if openBrowser == nil {
		openBrowser = defaultOpenBrowser
	}

	ln, boundPort, err := listenWithFallback(host, port)
	if err != nil {
		return err
	}

	handler := NewHandler(opts.Dir)
	if isLoopbackAddr(ln.Addr()) {
		handler = requireLoopbackHost(handler, host)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	probeURL := fmt.Sprintf("http://%s/", net.JoinHostPort(probeHost(host), strconv.Itoa(boundPort)))
	if err := waitForReady(ctx, probeURL, serveErr); err != nil {
		shutdownErr := shutdownServer(srv, serveErr)
		if ctx.Err() != nil {
			return shutdownErr
		}
		return err
	}

	if boundPort != port {
		fmt.Fprintf(errOut, "Port %d is in use. Serving on %d.\n", port, boundPort)
	}

	activeURL := fmt.Sprintf("http://%s/", net.JoinHostPort(host, strconv.Itoa(boundPort)))
	if _, err := fmt.Fprintln(out, activeURL); err != nil {
		_ = shutdownServer(srv, serveErr)
		return fmt.Errorf("write active url: %w", err)
	}
	if _, err := fmt.Fprintln(out, "Press Ctrl-C to stop."); err != nil {
		_ = shutdownServer(srv, serveErr)
		return fmt.Errorf("write stop hint: %w", err)
	}

	if !opts.NoOpen {
		_ = openBrowser(activeURL)
	}

	select {
	case <-ctx.Done():
		return shutdownServer(srv, serveErr)
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func listenWithFallback(host string, startPort int) (net.Listener, int, error) {
	var lastErr error
	for i := 0; i < maxPortAttempts; i++ {
		port := startPort + i
		if port > maxPortNumber {
			break
		}
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, port, nil
		}
		lastErr = err
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, 0, fmt.Errorf("listen %s: %w", addr, err)
		}
	}
	return nil, 0, fmt.Errorf("no free port available starting at %s:%d after %d attempts: %w", host, startPort, maxPortAttempts, lastErr)
}

func probeHost(host string) string {
	switch host {
	case "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	default:
		return host
	}
}

func isLoopbackAddr(addr net.Addr) bool {
	tcpAddr, ok := addr.(*net.TCPAddr)
	return ok && tcpAddr.IP != nil && tcpAddr.IP.IsLoopback()
}

func requireLoopbackHost(next http.Handler, boundHost string) http.Handler {
	allowedName := ""
	if boundHost != "" {
		if _, err := netip.ParseAddr(boundHost); err != nil {
			allowedName = strings.ToLower(boundHost)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLoopbackHost(r.Host, allowedName) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isAllowedLoopbackHost(hostHeader, allowedName string) bool {
	if hostHeader == "" {
		return false
	}

	host := hostHeader
	bracketed := false
	if h, port, err := net.SplitHostPort(hostHeader); err == nil {
		if !isValidPort(port) {
			return false
		}
		host = h
		bracketed = strings.HasPrefix(hostHeader, "[")
	} else if strings.HasPrefix(hostHeader, "[") && strings.HasSuffix(hostHeader, "]") {
		host = hostHeader[1 : len(hostHeader)-1]
		bracketed = true
	} else if strings.ContainsAny(hostHeader, ":[]") {
		return false
	}

	if bracketed {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is6() && !addr.Is4In6() && addr.IsLoopback()
	}

	lower := strings.ToLower(host)
	if lower == "localhost" || (allowedName != "" && lower == allowedName) {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is4() && addr.IsLoopback()
}

func isValidPort(port string) bool {
	if port == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= maxPortNumber
}

func waitForReady(ctx context.Context, probeURL string, serveErr <-chan error) error {
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   500 * time.Millisecond,
	}
	deadline := time.NewTimer(readinessLimit)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, probeURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-serveErr:
			if err == nil || errors.Is(err, http.ErrServerClosed) {
				return errors.New("server stopped before becoming ready")
			}
			return err
		case <-deadline.C:
			return fmt.Errorf("server did not become ready at %s: %w", probeURL, err)
		case <-ticker.C:
		}
	}
}

func shutdownServer(srv *http.Server, serveErr <-chan error) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	default:
	}
	return nil
}

func defaultOpenBrowser(targetURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	return cmd.Start()
}
