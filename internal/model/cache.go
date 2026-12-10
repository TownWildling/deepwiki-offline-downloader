package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"deepwiki-site/internal/codecache"
)

const (
	codeCacheMarkerName  = ".dw-code-cache.json"
	modelCacheMarkerName = ".dw-model-cache.json"
)

type modelCacheMarker struct {
	ArchiveFingerprint string   `json:"archive_fingerprint"`
	CommitHash         string   `json:"commit_hash"`
	CacheMode          string   `json:"cache_mode"`
	CachedFileCount    int      `json:"cached_file_count"`
	MissingCited       []string `json:"missing_cited,omitempty"`
	Summary            Summary  `json:"summary"`
}

type codeCacheMarker struct {
	CommitHash string `json:"commit_hash"`
	Mode       string `json:"mode"`
	FileCount  int    `json:"file_count"`
}

func writeCacheMarker(dst string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFile(dst, data)
}

func expectedCodeFileCount(cache *codecache.Result, mode codecache.Mode) int {
	if cache == nil {
		return 0
	}
	if mode == codecache.ModeCited {
		return len(cache.CitedFiles)
	}
	if mode == codecache.ModeFull {
		return len(cache.AllFiles)
	}
	return 0
}

func loadMatchingModelCache(outDir, archiveFP, commitHash string, mode codecache.Mode, cache *codecache.Result, hasCache bool) (*Summary, bool) {
	if archiveFP == "" {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(outDir, modelCacheMarkerName))
	if err != nil {
		return nil, false
	}
	var m modelCacheMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	if m.ArchiveFingerprint != archiveFP || m.CommitHash != commitHash || m.CacheMode != string(mode) {
		return nil, false
	}
	if m.CachedFileCount != expectedCodeFileCount(cache, mode) {
		return nil, false
	}
	var missingCited []string
	if hasCache && cache != nil {
		missingCited = cache.MissingCited
	}
	if !slices.Equal(m.MissingCited, missingCited) {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(outDir, "llms.txt")); err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(outDir, "llms-full.txt")); err != nil {
		return nil, false
	}
	if hasCache && !codeCacheMarkerMatches(outDir, cache.CommitHash, mode, expectedCodeFileCount(cache, mode)) {
		return nil, false
	}
	sum := m.Summary
	return &sum, true
}

func codeCacheMarkerMatches(outDir, commitHash string, mode codecache.Mode, fileCount int) bool {
	if commitHash == "" {
		return false
	}
	for _, name := range []string{"code-index.txt", "code-tree.txt"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			return false
		}
	}
	if mode == codecache.ModeFull {
		if _, err := os.Stat(filepath.Join(outDir, "cited-files.txt")); err != nil {
			return false
		}
	}
	raw, err := os.ReadFile(filepath.Join(outDir, "code", codeCacheMarkerName))
	if err != nil {
		return false
	}
	var m codeCacheMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return m.CommitHash == commitHash && m.Mode == string(mode) && m.FileCount == fileCount
}
