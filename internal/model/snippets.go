package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/safefs"
	"deepwiki-site/internal/schema"
)

func writeSnippets(
	ctx context.Context,
	outDir string,
	manifest schema.Manifest,
	snippets []citation.SnippetKey,
	cache *codecache.Result,
	hasCache bool,
	missingSet map[string]struct{},
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(snippets) == 0 {
		return nil
	}

	type snippetGroup struct {
		path string
		dir  string
		keys []citation.SnippetKey
	}
	groupIdx := make(map[string]int)
	groups := make([]snippetGroup, 0)
	for _, s := range snippets {
		idx, ok := groupIdx[s.Path]
		if !ok {
			idx = len(groups)
			groupIdx[s.Path] = idx
			groups = append(groups, snippetGroup{
				path: s.Path,
				dir:  filepath.Join(outDir, "snippets", filepath.FromSlash(s.Path)),
			})
		}
		groups[idx].keys = append(groups[idx].keys, s)
	}

	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.MkdirAll(g.dir, 0o755); err != nil {
			return fmt.Errorf("model: create snippet dir %q: %w", g.path, err)
		}
	}

	var cacheRoot *safefs.Dir
	if hasCache {
		var err error
		cacheRoot, err = safefs.OpenDir(cache.CacheDir)
		if err != nil {
			return fmt.Errorf("model: open cache dir: %w", err)
		}
		defer cacheRoot.Close()
	}

	var missingMu sync.Mutex
	return parallel(ctx, len(groups), func(idx int) error {
		g := groups[idx]
		var (
			lines   []string
			missing bool
		)
		if hasCache {
			data, err := readCachedRegularFile(cacheRoot, g.path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					missing = true
					missingMu.Lock()
					missingSet[g.path] = struct{}{}
					missingMu.Unlock()
				} else {
					return fmt.Errorf("model: read cached file %q: %w", g.path, err)
				}
			} else {
				lines = splitSourceLines(string(data))
			}
		}

		for _, s := range g.keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			var content string
			switch {
			case !hasCache:
				content = renderSnippetWithoutCache(manifest, s)
			case missing:
				content = renderSnippetMissing(manifest, s)
			default:
				content = renderSnippetFromLines(manifest, s, lines)
			}
			outPath := filepath.Join(g.dir, fmt.Sprintf("L%d-L%d.md", s.StartLine, s.EndLine))
			if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
				return fmt.Errorf("model: write snippet %s L%d-L%d: %w", s.Path, s.StartLine, s.EndLine, err)
			}
		}
		return nil
	})
}

func formatLineRange(start, end int) string {
	if start == end {
		return "L" + strconv.Itoa(start)
	}
	return "L" + strconv.Itoa(start) + "-L" + strconv.Itoa(end)
}

func writeSnippetHeader(b *strings.Builder, manifest schema.Manifest, s citation.SnippetKey, startStr, endStr string) {
	b.WriteString("# ")
	b.WriteString(s.Path)
	b.WriteString(" (")
	b.WriteString(formatLineRange(s.StartLine, s.EndLine))
	b.WriteString(")\n\n- File: `")
	b.WriteString(s.Path)
	b.WriteString("`\n- Lines: ")
	b.WriteString(startStr)
	b.WriteByte('-')
	b.WriteString(endStr)
	b.WriteString("\n- Commit: `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`\n\n")
}

func renderSnippetFromLines(manifest schema.Manifest, s citation.SnippetKey, lines []string) string {
	extracted := sliceLines(lines, s.StartLine, s.EndLine)
	lang := langFromPath(s.Path)
	fence := safeFence(extracted)
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)

	var b strings.Builder
	b.Grow(len(extracted) + len(s.Path)*2 + len(manifest.CommitHash) + 96)
	writeSnippetHeader(&b, manifest, s, startStr, endStr)
	b.WriteString(fence)
	b.WriteString(lang)
	b.WriteByte('\n')
	if extracted != "" {
		b.WriteString(extracted)
		if !strings.HasSuffix(extracted, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(fence)
	b.WriteByte('\n')
	return b.String()
}

func renderSnippetMissing(manifest schema.Manifest, s citation.SnippetKey) string {
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)
	var b strings.Builder
	b.Grow(len(s.Path)*3 + len(manifest.CommitHash)*2 + 128)
	writeSnippetHeader(&b, manifest, s, startStr, endStr)
	b.WriteString("The cited file `")
	b.WriteString(s.Path)
	b.WriteString("` was not found at commit `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`.\n")
	return b.String()
}

func renderSnippetWithoutCache(manifest schema.Manifest, s citation.SnippetKey) string {
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)
	endpoint := "repos/" + manifest.Owner + "/" + manifest.Repo + "/contents/" + s.Path + "?ref=" + manifest.CommitHash
	quotedEndpoint := schema.ShellQuote(endpoint)
	quotedSed := schema.ShellQuote(startStr + "," + endStr + "p")
	var b strings.Builder
	b.Grow(len(s.Path)*3 + len(manifest.CommitHash)*2 + len(quotedEndpoint) + 256)
	writeSnippetHeader(&b, manifest, s, startStr, endStr)
	b.WriteString("Local code cache is absent for this build. Fetch these lines with the GitHub CLI:\n\n```bash\ngh api ")
	b.WriteString(quotedEndpoint)
	b.WriteString(" --jq .content | base64 -d | sed -n ")
	b.WriteString(quotedSed)
	b.WriteString("\n```\n")
	return b.String()
}

func splitSourceLines(source string) []string {
	normalized := source
	if strings.IndexByte(normalized, '\r') != -1 {
		normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	}
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return nil
	}
	return strings.Split(normalized, "\n")
}

func sliceLines(lines []string, startLine, endLine int) string {
	if len(lines) == 0 {
		return ""
	}
	if startLine < 1 {
		startLine = 1
	}
	if startLine > len(lines) || endLine < startLine {
		return ""
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}
	return strings.Join(lines[startLine-1:endLine], "\n")
}

func safeFence(content string) string {
	maxRun := 0
	cur := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fenceLen := 3
	if maxRun >= fenceLen {
		fenceLen = maxRun + 1
	}
	return strings.Repeat("`", fenceLen)
}

func langFromPath(p string) string {
	base := path.Base(p)
	switch base {
	case "Dockerfile":
		return "dockerfile"
	case "Makefile":
		return "makefile"
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".go":
		return "go"
	case ".dart":
		return "dart"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "jsx"
	case ".ts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".py":
		return "python"
	case ".rb":
		return "ruby"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".cxx", ".hpp":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".swift":
		return "swift"
	case ".php":
		return "php"
	case ".sh", ".bash", ".zsh":
		return "bash"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".toml":
		return "toml"
	case ".xml":
		return "xml"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".sql":
		return "sql"
	case ".md", ".markdown":
		return "markdown"
	case ".proto":
		return "protobuf"
	case ".tf":
		return "hcl"
	case ".lua":
		return "lua"
	case ".scala":
		return "scala"
	case ".ex", ".exs":
		return "elixir"
	case ".zig":
		return "zig"
	case ".nix":
		return "nix"
	default:
		return ""
	}
}
