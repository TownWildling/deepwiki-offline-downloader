package model

import (
	"context"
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

	if !refresh && codeCacheMarkerMatches(outDir, cache.CommitHash, mode, len(files)) {
		return len(files), nil
	}
	_ = os.Remove(filepath.Join(outDir, "code", codeCacheMarkerName))

	type copyJob struct {
		cleaned string
		src     string
		dst     string
	}
	jobs := make([]copyJob, 0, len(files))
	dirs := make(map[string]struct{})
	for _, rel := range files {
		cleaned, err := schema.CleanRel(rel)
		if err != nil {
			return 0, fmt.Errorf("model: invalid cached file path %q: %w", rel, err)
		}
		src := filepath.Join(cache.CacheDir, filepath.FromSlash(cleaned))
		dst := filepath.Join(outDir, "code", filepath.FromSlash(cleaned))
		jobs = append(jobs, copyJob{cleaned: cleaned, src: src, dst: dst})
		dirs[filepath.Dir(dst)] = struct{}{}
	}

	if err := os.MkdirAll(filepath.Join(outDir, "code"), 0o755); err != nil {
		return 0, fmt.Errorf("model: create code dir: %w", err)
	}
	for d := range dirs {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return 0, fmt.Errorf("model: create code subdir %q: %w", d, err)
		}
	}

	if err := parallel(ctx, len(jobs), func(idx int) error {
		job := jobs[idx]
		bufPtr := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bufPtr)
		if err := copyFileBuffered(job.src, job.dst, *bufPtr); err != nil {
			return fmt.Errorf("model: copy cached file %q: %w", job.cleaned, err)
		}
		return nil
	}); err != nil {
		return 0, err
	}

	var idx strings.Builder
	idx.Grow(len(jobs) * 64)
	for _, job := range jobs {
		idx.WriteString("code/")
		idx.WriteString(job.cleaned)
		if mode == codecache.ModeFull && cache.CitedFiles[job.cleaned] {
			idx.WriteString(" [cited]\n")
		} else {
			idx.WriteByte('\n')
		}
	}
	if err := writeFile(filepath.Join(outDir, "code-index.txt"), []byte(idx.String())); err != nil {
		return 0, fmt.Errorf("model: write code-index.txt: %w", err)
	}

	if cache.CommitHash != "" {
		if err := writeCacheMarker(filepath.Join(outDir, "code", codeCacheMarkerName), codeCacheMarker{
			CommitHash: cache.CommitHash,
			Mode:       string(mode),
			FileCount:  len(jobs),
		}); err != nil {
			return 0, fmt.Errorf("model: write code cache marker: %w", err)
		}
	}

	return len(jobs), nil
}

func copyFileBuffered(src, dst string, buf []byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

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
