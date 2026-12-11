package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

var errNotRegularFile = errors.New("not a regular file")

var copyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 64*1024)
		return &buf
	},
}

func copyCachedCodeAndIndex(ctx context.Context, outDir string, cache *codecache.Result, mode codecache.Mode, refresh bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var files []string
	switch mode {
	case codecache.ModeCited:
		for f, ok := range cache.CitedFiles {
			if ok {
				files = append(files, f)
			}
		}
		sort.Strings(files)
	case codecache.ModeFull:
		seen := make(map[string]struct{}, len(cache.AllFiles))
		for _, f := range cache.AllFiles {
			if _, ok := seen[f]; ok {
				continue
			}
			seen[f] = struct{}{}
			files = append(files, f)
		}
		sort.Strings(files)
	}

	if !refresh {
		if copied, ok := codeCacheMarkerMatches(outDir, cache.CommitHash, mode, len(files)); ok {
			return copied, nil
		}
	}
	if err := os.RemoveAll(filepath.Join(outDir, "code")); err != nil {
		return 0, fmt.Errorf("model: clean code dir: %w", err)
	}

	type copyJob struct {
		cleaned string
		dst     string
	}
	jobs := make([]copyJob, 0, len(files))
	for _, rel := range files {
		cleaned, err := schema.CleanRel(rel)
		if err != nil {
			return 0, fmt.Errorf("model: invalid cached file path %q: %w", rel, err)
		}
		dst := filepath.Join(outDir, "code", filepath.FromSlash(cleaned))
		jobs = append(jobs, copyJob{cleaned: cleaned, dst: dst})
	}

	if err := os.MkdirAll(filepath.Join(outDir, "code"), 0o755); err != nil {
		return 0, fmt.Errorf("model: create code dir: %w", err)
	}

	cacheRoot, err := os.OpenRoot(cache.CacheDir)
	if err != nil {
		return 0, fmt.Errorf("model: open cache dir: %w", err)
	}
	defer cacheRoot.Close()

	skipped := make([]bool, len(jobs))
	if err := parallel(ctx, len(jobs), func(idx int) error {
		job := jobs[idx]
		bufPtr := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bufPtr)
		if err := copyFileBuffered(cacheRoot, job.cleaned, job.dst, *bufPtr); err != nil {
			if err == errNotRegularFile {
				skipped[idx] = true
				return nil
			}
			return fmt.Errorf("model: copy cached file %q: %w", job.cleaned, err)
		}
		return nil
	}); err != nil {
		return 0, err
	}

	copiedJobs := make([]copyJob, 0, len(jobs))
	for i, job := range jobs {
		if !skipped[i] {
			copiedJobs = append(copiedJobs, job)
		}
	}

	var idx strings.Builder
	idx.Grow(len(copiedJobs) * 64)
	var citedPaths []string
	for _, job := range copiedJobs {
		idx.WriteString("code/")
		idx.WriteString(job.cleaned)
		if mode == codecache.ModeFull && cache.CitedFiles[job.cleaned] {
			idx.WriteString(" [cited]\n")
			citedPaths = append(citedPaths, job.cleaned)
		} else {
			idx.WriteByte('\n')
		}
	}
	if err := writeFile(filepath.Join(outDir, "code-index.txt"), []byte(idx.String())); err != nil {
		return 0, fmt.Errorf("model: write code-index.txt: %w", err)
	}

	if mode == codecache.ModeFull {
		var citedBuf strings.Builder
		citedBuf.Grow(len(citedPaths) * 48)
		for _, p := range citedPaths {
			citedBuf.WriteString("code/")
			citedBuf.WriteString(p)
			citedBuf.WriteByte('\n')
		}
		if err := writeFile(filepath.Join(outDir, "cited-files.txt"), []byte(citedBuf.String())); err != nil {
			return 0, fmt.Errorf("model: write cited-files.txt: %w", err)
		}
	}

	cleanedPaths := make([]string, len(copiedJobs))
	for i, job := range copiedJobs {
		cleanedPaths[i] = job.cleaned
	}
	treeText := renderCodeTree(cleanedPaths, cache.CitedFiles, mode)
	if err := writeFile(filepath.Join(outDir, "code-tree.txt"), []byte(treeText)); err != nil {
		return 0, fmt.Errorf("model: write code-tree.txt: %w", err)
	}

	if cache.CommitHash != "" {
		if err := writeCacheMarker(filepath.Join(outDir, "code", codeCacheMarkerName), codeCacheMarker{
			Version:     cacheMarkerVersion,
			CommitHash:  cache.CommitHash,
			Mode:        string(mode),
			FileCount:   len(files),
			CopiedCount: len(copiedJobs),
		}); err != nil {
			return 0, fmt.Errorf("model: write code cache marker: %w", err)
		}
	}

	return len(copiedJobs), nil
}

const (
	codeTreeFullFileLimit = 100
	codeTreeSummaryDepth  = 3
)

type treeDirNode struct {
	name       string
	files      []string
	dirs       map[string]*treeDirNode
	totalFiles int
	citedFiles int
}

func newTreeDirNode(name string) *treeDirNode {
	return &treeDirNode{name: name, dirs: make(map[string]*treeDirNode)}
}

func renderCodeTree(files []string, cited map[string]bool, mode codecache.Mode) string {
	root := newTreeDirNode("")
	for _, f := range files {
		isCited := mode == codecache.ModeCited || cited[f]
		parts := strings.Split(f, "/")
		cur := root
		cur.totalFiles++
		if isCited {
			cur.citedFiles++
		}
		for i := 0; i < len(parts)-1; i++ {
			seg := parts[i]
			next, ok := cur.dirs[seg]
			if !ok {
				next = newTreeDirNode(seg)
				cur.dirs[seg] = next
			}
			cur = next
			cur.totalFiles++
			if isCited {
				cur.citedFiles++
			}
		}
		cur.files = append(cur.files, parts[len(parts)-1])
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Code tree (mode: %s, %d files", mode, root.totalFiles)
	if mode == codecache.ModeFull {
		fmt.Fprintf(&b, ", %d cited", root.citedFiles)
	}
	b.WriteString(")\n\n")

	if root.totalFiles <= codeTreeFullFileLimit {
		writeFullCodeTree(&b, root, "", "", cited, mode)
	} else {
		if len(root.files) > 0 {
			rootCited := 0
			for _, name := range root.files {
				if mode == codecache.ModeCited || cited[name] {
					rootCited++
				}
			}
			fmt.Fprintf(&b, "./ (%s)\n", formatTreeCounts(len(root.files), rootCited, mode))
		}
		writeSummaryCodeTree(&b, root, 0, mode)
		b.WriteString("\nFor exact file paths, see ")
		if mode == codecache.ModeFull {
			b.WriteString("cited-files.txt (cited only) or code-index.txt (all files).\n")
		} else {
			b.WriteString("code-index.txt.\n")
		}
	}
	return b.String()
}

func formatTreeCounts(total, cited int, mode codecache.Mode) string {
	fileWord := "files"
	if total == 1 {
		fileWord = "file"
	}
	if mode == codecache.ModeFull && cited > 0 {
		return fmt.Sprintf("%d %s, %d cited", total, fileWord, cited)
	}
	return fmt.Sprintf("%d %s", total, fileWord)
}

func sortedDirNames(dirs map[string]*treeDirNode) []string {
	names := make([]string, 0, len(dirs))
	for k := range dirs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func writeFullCodeTree(b *strings.Builder, node *treeDirNode, prefix, relDir string, cited map[string]bool, mode codecache.Mode) {
	for _, name := range sortedDirNames(node.dirs) {
		child := node.dirs[name]
		label := name
		childRel := name
		if relDir != "" {
			childRel = relDir + "/" + name
		}
		for len(child.files) == 0 && len(child.dirs) == 1 {
			for subName, subNode := range child.dirs {
				label += "/" + subName
				childRel += "/" + subName
				child = subNode
			}
		}
		fmt.Fprintf(b, "%s%s/\n", prefix, label)
		writeFullCodeTree(b, child, prefix+"  ", childRel, cited, mode)
	}
	sort.Strings(node.files)
	for _, f := range node.files {
		fullRel := f
		if relDir != "" {
			fullRel = relDir + "/" + f
		}
		b.WriteString(prefix)
		b.WriteString(f)
		if mode == codecache.ModeFull && cited[fullRel] {
			b.WriteString(" [cited]")
		}
		b.WriteByte('\n')
	}
}

func writeSummaryCodeTree(b *strings.Builder, node *treeDirNode, depth int, mode codecache.Mode) {
	indent := strings.Repeat("  ", depth)
	for _, name := range sortedDirNames(node.dirs) {
		child := node.dirs[name]
		label := name
		for len(child.files) == 0 && len(child.dirs) == 1 {
			for subName, subNode := range child.dirs {
				label += "/" + subName
				child = subNode
			}
		}
		fmt.Fprintf(b, "%s%s/ (%s)\n", indent, label, formatTreeCounts(child.totalFiles, child.citedFiles, mode))
		if depth+1 < codeTreeSummaryDepth && len(child.dirs) > 0 && child.totalFiles > 5 {
			writeSummaryCodeTree(b, child, depth+1, mode)
		}
	}
}

func openRegularNoFollow(root *os.Root, rel string) (*os.File, error) {
	parts := strings.Split(rel, "/")
	cur := ""
	var info os.FileInfo
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		var err error
		info, err = root.Lstat(filepath.FromSlash(cur))
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errNotRegularFile
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, errNotRegularFile
		}
	}
	if info == nil || !info.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(info, finfo) {
		_ = f.Close()
		return nil, errNotRegularFile
	}
	return f, nil
}

func readCachedRegularFile(cacheRoot *os.Root, rel string) ([]byte, error) {
	cleaned, err := schema.CleanRel(rel)
	if err != nil {
		return nil, os.ErrNotExist
	}
	f, err := openRegularNoFollow(cacheRoot, cleaned)
	if err != nil {
		if err == errNotRegularFile {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func copyFileBuffered(cacheRoot *os.Root, rel, dst string, buf []byte) error {
	in, err := openRegularNoFollow(cacheRoot, rel)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	for {
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	return out.Close()
}
