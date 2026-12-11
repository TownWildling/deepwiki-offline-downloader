package site

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func requireNode(t *testing.T) string {
	t.Helper()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required to test generated app.js: %v", err)
	}
	return nodePath
}

func runAppJSInNode(nodePath, appJS, afterRunJS string) ([]byte, error) {
	script := `
const fs = require('fs');
const vm = require('vm');
const code = fs.readFileSync(0, 'utf8');
const clickListeners = [];
const mermaidCalls = [];
const elements = {
  'dw-code-modal': { hidden: true, addEventListener() {} },
  'dw-modal-title': { textContent: '' },
  'dw-modal-lang': { textContent: '' },
  'dw-modal-range': { textContent: '', hidden: true },
  'dw-modal-open-page': { href: '', hidden: true },
  'dw-modal-body': { innerHTML: '' },
  'dw-modal-close': { addEventListener() {} },
};
const bodyAttrs = {
  'data-base-path': '',
  'data-has-code-cache': 'false',
  'data-cache-mode': 'none',
  'data-owner': 'sindresorhus',
  'data-repo': 'awesome',
  'data-commit': 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90',
  'data-page': 'article',
};
const sandbox = {
  window: {
    location: { search: '', hash: '' },
    history: { replaceState() {} },
    addEventListener() {},
    mermaid: {
      initialize(cfg) { mermaidCalls.push(cfg); },
      render() { return Promise.resolve({ svg: '' }); },
    },
  },
  document: {
    body: { getAttribute: (k) => bodyAttrs[k] ?? null },
    documentElement: { classList: { contains: () => false, add() {}, remove() {} } },
    getElementById: (id) => elements[id] || null,
    querySelectorAll: (sel) => sel === '.dw-diagram' ? [{ querySelector: () => null }] : [],
    addEventListener: (ev, fn) => { if (ev === 'click') clickListeners.push(fn); },
  },
  navigator: {},
  URLSearchParams,
  encodeURIComponent,
  parseInt,
  console,
};
vm.runInNewContext(code, sandbox);
` + afterRunJS

	cmd := exec.Command(nodePath, "-e", script)
	cmd.Stdin = strings.NewReader(appJS)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("node app.js run failed: %w\n%s", err, out)
	}
	return out, nil
}

func TestAppJSQuotesGHCommands(t *testing.T) {
	nodePath := requireNode(t)
	outDir := t.TempDir()
	archive := makeTestArchive()
	archive.Articles["1-overview"] = "# Overview\n\nSee [docs/note;1'2$a.md:5-8]() for details.\n"
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	appJS := readFileString(t, filepath.Join(outDir, "assets", "app.js"))
	afterRun := `
const citeEl = {
  getAttribute(k) {
    return { 'data-path': "docs/note;1'2$a.md", 'data-start': '5', 'data-end': '8' }[k] || '';
  },
};
for (const fn of clickListeners) {
  fn({ target: { closest: (sel) => sel === 'a.dw-cite' ? citeEl : null }, preventDefault() {} });
}
const m = elements['dw-modal-body'].innerHTML.match(/<pre class="dw-gh-cmd">([\s\S]*?)<\/pre>/);
if (!m) {
  console.error('missing dw-gh-cmd in modal HTML:', elements['dw-modal-body'].innerHTML);
  process.exit(1);
}
process.stdout.write(m[1]);
`
	out, err := runAppJSInNode(nodePath, appJS, afterRun)
	if err != nil {
		t.Fatal(err)
	}
	got := html.UnescapeString(string(out))
	want := `gh api 'repos/sindresorhus/awesome/contents/docs/note;1'\''2$a.md?ref=c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90' -q .content | base64 -d | sed -n '5,8p'`
	if got != want {
		t.Fatalf("modal gh command = %q, want %q", got, want)
	}
}

func checkMermaidStrictSecurityLevel(nodePath, appJS string) error {
	out, err := runAppJSInNode(nodePath, appJS, `process.stdout.write(JSON.stringify(mermaidCalls));`)
	if err != nil {
		return err
	}
	var calls []map[string]any
	if err := json.Unmarshal(out, &calls); err != nil {
		return fmt.Errorf("parse mermaid.initialize calls (%q): %w", string(out), err)
	}
	if len(calls) != 1 {
		return fmt.Errorf("expected exactly 1 mermaid.initialize call, got %d", len(calls))
	}
	level, _ := calls[0]["securityLevel"].(string)
	if level != "strict" {
		return fmt.Errorf("mermaid.initialize securityLevel = %q, want %q", level, "strict")
	}
	return nil
}

func TestBuildMermaidUsesStrictSecurityLevel(t *testing.T) {
	nodePath := requireNode(t)
	outDir := t.TempDir()
	if err := Build(context.Background(), Options{
		Archive: makeTestArchive(),
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	appJS := readFileString(t, filepath.Join(outDir, "assets", "app.js"))
	if err := checkMermaidStrictSecurityLevel(nodePath, appJS); err != nil {
		t.Error(err)
	}

	for _, tc := range []struct {
		name string
		src  string
	}{
		{
			name: "strict only in comment",
			src:  "// securityLevel: 'strict'\nwindow.mermaid.initialize({ startOnLoad: false });",
		},
		{
			name: "double-quoted loose",
			src:  `window.mermaid.initialize({ startOnLoad: false, securityLevel: "loose" });`,
		},
		{
			name: "duplicate key overriding strict with loose",
			src:  `window.mermaid.initialize({ securityLevel: 'strict', securityLevel: "loose" });`,
		},
		{
			name: "second call without strict",
			src:  `window.mermaid.initialize({ securityLevel: 'strict' }); window.mermaid.initialize({ startOnLoad: false });`,
		},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if err := checkMermaidStrictSecurityLevel(nodePath, tc.src); err == nil {
				t.Fatalf("expected checkMermaidStrictSecurityLevel to fail for %s", tc.name)
			}
		})
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	for _, want := range []string{
		`<div class="dw-diagram"`,
		`<div class="dw-diagram-canvas"></div>`,
		`<pre class="dw-mermaid-src" hidden="">flowchart TD`,
	} {
		if !strings.Contains(overviewHTML, want) {
			t.Errorf("overview page missing expected Mermaid SVG container markup %q", want)
		}
	}
}
