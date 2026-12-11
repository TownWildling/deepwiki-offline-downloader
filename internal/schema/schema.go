package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	validOwnerRe      = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_-]*[A-Za-z0-9])?$`)
	validRepoRe       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	validCommitHashRe = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)
)

// Manifest describes the canonical v1 archive manifest.json schema.
type Manifest struct {
	SchemaVersion int            `json:"schema_version"`
	Owner         string         `json:"owner"`
	Repo          string         `json:"repo"`
	Title         string         `json:"title"`
	DeepWikiURL   string         `json:"deepwiki_url"`
	GitHubURL     string         `json:"github_url"`
	CommitHash    string         `json:"commit_hash"`
	ExtractedAt   string         `json:"extracted_at,omitempty"`
	GeneratedAt   string         `json:"generated_at,omitempty"`
	TOC           []TocNode      `json:"toc"`
	Assets        []AssetEntry   `json:"assets,omitempty"`
	Diagrams      []DiagramEntry `json:"diagrams,omitempty"`
}

// TocNode represents a single entry in the ordered DeepWiki table of contents.
type TocNode struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Slug     string    `json:"slug"`
	File     string    `json:"file"`
	Children []TocNode `json:"children"`
}

// AssetEntry describes a saved image or binary asset in the archive.
type AssetEntry struct {
	Path        string `json:"path"`
	OriginalURL string `json:"original_url,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
}

// DiagramEntry describes a saved plain-text diagram file in the archive.
type DiagramEntry struct {
	ArticleSlug string `json:"article_slug"`
	Index       int    `json:"index"`
	Format      string `json:"format"`
	File        string `json:"file"`
}

// Archive holds the validated manifest and loaded contents of a DeepWiki archive.
type Archive struct {
	Manifest Manifest
	Articles map[string]string // keyed by TocNode.Slug
	Assets   map[string][]byte // keyed by archive-relative path (e.g. "assets/foo.png")
	Diagrams map[string]string // keyed by archive-relative path (e.g. "diagrams/1-overview-1.mmd")
}

// Fingerprint returns a deterministic SHA-256 hex digest of the archive's
// manifest, articles, and assets for incremental build caching.
func (a *Archive) Fingerprint() string {
	if a == nil {
		return ""
	}
	var zero [1]byte
	h := sha256.New()
	if rawManifest, err := json.Marshal(a.Manifest); err == nil {
		_, _ = h.Write(rawManifest)
	}
	_, _ = h.Write(zero[:])

	articleKeys := make([]string, 0, len(a.Articles))
	for k := range a.Articles {
		articleKeys = append(articleKeys, k)
	}
	sort.Strings(articleKeys)
	for _, k := range articleKeys {
		_, _ = io.WriteString(h, k)
		_, _ = h.Write(zero[:])
		_, _ = io.WriteString(h, a.Articles[k])
		_, _ = h.Write(zero[:])
	}

	assetKeys := make([]string, 0, len(a.Assets))
	for k := range a.Assets {
		assetKeys = append(assetKeys, k)
	}
	sort.Strings(assetKeys)
	for _, k := range assetKeys {
		_, _ = io.WriteString(h, k)
		_, _ = h.Write(zero[:])
		_, _ = h.Write(a.Assets[k])
		_, _ = h.Write(zero[:])
	}

	return hex.EncodeToString(h.Sum(nil))
}

// ExpandPath expands a leading ~ or ~/ (or ~\) to the current user's home directory.
// Spaces, parentheses, and other path characters are preserved verbatim.
func ExpandPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "~\\") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}

// FlattenTOC returns all TocNode entries in exact depth-first pre-order.
func FlattenTOC(nodes []TocNode) []TocNode {
	var out []TocNode
	var walk func([]TocNode)
	walk = func(list []TocNode) {
		for _, n := range list {
			out = append(out, n)
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	return out
}

// SanitizeSlug converts a TOC slug into a cross-platform, filesystem-safe slug.
// Characters outside [a-zA-Z0-9._-] are replaced with '-', consecutive hyphens
// are collapsed, and leading/trailing hyphens or dots are trimmed.
func SanitizeSlug(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	prevDash := false
	for _, r := range raw {
		isSafe := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-'
		if isSafe {
			if r == '-' {
				if prevDash {
					continue
				}
				prevDash = true
			} else {
				prevDash = false
			}
			b.WriteRune(r)
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	cleaned := strings.Trim(b.String(), "-.")
	if cleaned == "" {
		return "page"
	}
	return cleaned
}

// BuildIDToSlugMap builds a lookup table from TocNode.ID to TocNode.Slug across the TOC tree.
func BuildIDToSlugMap(nodes []TocNode) map[string]string {
	flat := FlattenTOC(nodes)
	m := make(map[string]string, len(flat))
	for _, n := range flat {
		if n.ID != "" {
			m[n.ID] = n.Slug
		}
	}
	return m
}

// Validate checks all required manifest fields and TOC invariants.
func (m *Manifest) Validate() error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if m.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema_version %d: expected 1", m.SchemaVersion)
	}
	required := []struct {
		name string
		val  string
	}{
		{"owner", m.Owner},
		{"repo", m.Repo},
		{"title", m.Title},
		{"deepwiki_url", m.DeepWikiURL},
		{"github_url", m.GitHubURL},
		{"commit_hash", m.CommitHash},
	}
	for _, f := range required {
		if strings.TrimSpace(f.val) == "" {
			return fmt.Errorf("manifest missing required field %q", f.name)
		}
	}
	if !validOwnerRe.MatchString(m.Owner) {
		return fmt.Errorf("manifest has invalid owner %q", m.Owner)
	}
	if !validRepoRe.MatchString(m.Repo) || m.Repo == "." || m.Repo == ".." {
		return fmt.Errorf("manifest has invalid repo %q", m.Repo)
	}
	if !validCommitHashRe.MatchString(m.CommitHash) {
		return fmt.Errorf("manifest has invalid commit_hash %q", m.CommitHash)
	}
	if len(m.TOC) == 0 {
		return errors.New("manifest toc must not be empty")
	}

	seenSlugs := make(map[string]bool)
	for _, node := range FlattenTOC(m.TOC) {
		if strings.TrimSpace(node.ID) == "" {
			return errors.New("toc node missing required field \"id\"")
		}
		if strings.TrimSpace(node.Title) == "" {
			return fmt.Errorf("toc node %q missing required field \"title\"", node.ID)
		}
		if strings.TrimSpace(node.Slug) == "" {
			return fmt.Errorf("toc node %q missing required field \"slug\"", node.ID)
		}
		if strings.TrimSpace(node.File) == "" {
			return fmt.Errorf("toc node %q missing required field \"file\"", node.ID)
		}
		if _, err := CleanRel(node.File); err != nil {
			return fmt.Errorf("toc node %q has invalid file path %q: %w", node.ID, node.File, err)
		}
		if seenSlugs[node.Slug] {
			return fmt.Errorf("duplicate toc slug %q", node.Slug)
		}
		seenSlugs[node.Slug] = true
	}
	return nil
}

// CleanRel normalizes a slash-separated relative path and rejects empty, absolute, or escaping paths.
func CleanRel(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if s == "" {
		return "", errors.New("empty path")
	}
	if strings.HasPrefix(s, "/") {
		return "", errors.New("path must be relative")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path escapes root")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if isDotSpaceRelativeSegment(seg) {
			return "", errors.New("path contains invalid segment")
		}
	}
	return cleaned, nil
}

func isDotSpaceRelativeSegment(seg string) bool {
	if seg == "." || seg == ".." {
		return true
	}
	if strings.HasPrefix(seg, ".. ") {
		return strings.TrimRight(seg[3:], ". ") == ""
	}
	if strings.HasPrefix(seg, ". ") {
		return strings.TrimRight(seg[2:], ". ") == ""
	}
	return false
}

// ShellQuote wraps s in POSIX single quotes, escaping embedded single quotes.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ShortCommit returns an 8-character prefix of a commit hash for display.
func ShortCommit(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// NormalizeBasePath cleans an optional URL base path prefix ("" for root, "/docs" for subpath).
func NormalizeBasePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = path.Clean(s)
	if s == "/" || s == "." {
		return ""
	}
	return strings.TrimRight(s, "/")
}

// URLScheme extracts the lowercased URI scheme from raw after HTML-unescaping
// and ignoring ASCII control characters, or returns ("", false) when raw has no
// scheme before '/', '?', or '#'.
func URLScheme(raw string) (string, bool) {
	return urlSchemeDecoded(trimControlAndSpace(html.UnescapeString(raw)))
}

// IsSafeArticleURL reports whether raw is a relative URL or uses http, https, or mailto.
func IsSafeArticleURL(raw string) bool {
	decoded := trimControlAndSpace(html.UnescapeString(raw))
	if decoded == "" {
		return false
	}
	scheme, hasScheme := urlSchemeDecoded(decoded)
	if !hasScheme {
		return true
	}
	return scheme == "http" || scheme == "https" || scheme == "mailto"
}

func urlSchemeDecoded(decoded string) (string, bool) {
	var scheme strings.Builder
	for i := 0; i < len(decoded); i++ {
		c := decoded[i]
		if c <= 0x1f || c == 0x7f {
			continue
		}
		switch c {
		case ':':
			return strings.ToLower(scheme.String()), true
		case '/', '?', '#':
			return "", false
		default:
			scheme.WriteByte(c)
		}
	}
	return "", false
}

func trimControlAndSpace(s string) string {
	start := 0
	for start < len(s) && (s[start] <= 0x20 || s[start] == 0x7f) {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] <= 0x20 || s[end-1] == 0x7f) {
		end--
	}
	return s[start:end]
}
