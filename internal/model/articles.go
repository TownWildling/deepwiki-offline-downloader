package model

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

func writeArticlesAndFull(
	ctx context.Context,
	outDir string,
	manifest schema.Manifest,
	flatTOC []schema.TocNode,
	tocArticles map[string]*citation.Article,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
) ([]citation.SnippetKey, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mdDir := filepath.Join(outDir, "md")
	if err := os.MkdirAll(mdDir, 0o755); err != nil {
		return nil, fmt.Errorf("model: create md directory: %w", err)
	}

	fullParts := make([]string, len(flatTOC))
	if err := parallel(ctx, len(flatTOC), func(idx int) error {
		node := flatTOC[idx]
		art := tocArticles[node.Slug]
		rewrittenMD, rewrittenFull := rewriteArticleDual(art, idToSlug, cache, hasCache)
		outPath := filepath.Join(mdDir, node.Slug+".md")
		if err := os.WriteFile(outPath, []byte(rewrittenMD), 0o644); err != nil {
			return fmt.Errorf("model: write article %q: %w", node.Slug, err)
		}
		fullParts[idx] = rewrittenFull
		return nil
	}); err != nil {
		return nil, err
	}

	totalFullLen := 512
	for _, part := range fullParts {
		totalFullLen += len(part) + 256
	}
	var full strings.Builder
	full.Grow(totalFullLen)
	fmt.Fprintf(&full, "# %s\n\n", manifest.Title)
	fmt.Fprintf(&full, "Commit: `%s`\n", manifest.CommitHash)
	fmt.Fprintf(&full, "GitHub: %s\n", manifest.GitHubURL)
	fmt.Fprintf(&full, "DeepWiki: %s\n", manifest.DeepWikiURL)

	for idx, node := range flatTOC {
		full.WriteString("\n================================================================================\nArticle ")
		full.WriteString([invalid URL])
		full.WriteString(": ")
		full.WriteString(node.Title)
		full.WriteString(" (md/")
		full.WriteString(node.Slug)
		full.WriteString(".md)\n================================================================================\n\n")
		full.WriteString(strings.TrimRight(fullParts[idx], "\n"))
		full.WriteByte('\n')
	}

	if err := os.WriteFile(filepath.Join(outDir, "llms-full.txt"), []byte(full.String()), 0o644); err != nil {
		return nil, fmt.Errorf("model: write llms-full.txt: %w", err)
	}

	return citation.CollectSnippetsFromArticles(tocArticles), nil
}

func rewriteArticleDual(
	art *citation.Article,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
) (string, string) {
	formatCitation := func(c citation.Citation) (string, string) {
		switch c.Kind {
		case citation.KindRange:
			base := path.Base(c.Path)
			startStr := strconv.Itoa(c.StartLine)
			endStr := strconv.Itoa(c.EndLine)
			var label string
			if c.StartLine == c.EndLine {
				label = base + " L" + startStr
			} else {
				label = base + " L" + startStr + "-" + endStr
			}
			suffix := "snippets/" + c.Path + "/L" + startStr + "-L" + endStr + ".md"
			return "[" + label + "](../" + suffix + ")", "[" + label + "](" + suffix + ")"
		case citation.KindFile:
			label := c.Label
			if label == "" {
				label = c.Path
			}
			if hasCache && cache != nil && cache.CitedFiles[c.Path] {
				return "[" + label + "](../code/" + c.Path + ")", "[" + label + "](code/" + c.Path + ")"
			}
			link := "[" + label + "](" + c.Path + ")"
			return link, link
		default:
			return c.Raw, c.Raw
		}
	}

	return citation.RewriteSpansDual(art.Body, art.BodySpans, func(sp citation.Span) (string, string, bool) {
		if sp.SectionID != "" {
			slug, found := idToSlug[sp.SectionID]
			if !found {
				return "", "", false
			}
			return "[" + sp.Label + "](" + slug + ".md)", "[" + sp.Label + "](md/" + slug + ".md)", true
		}
		if len(sp.Citations) == 1 {
			a, b := formatCitation(sp.Citations[0])
			return a, b, true
		}
		var a, b strings.Builder
		for i, c := range sp.Citations {
			if i > 0 {
				a.WriteByte(' ')
				b.WriteByte(' ')
			}
			ra, rb := formatCitation(c)
			a.WriteString(ra)
			b.WriteString(rb)
		}
		return a.String(), b.String(), true
	})
}
