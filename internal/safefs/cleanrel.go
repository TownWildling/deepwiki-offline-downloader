package safefs

import (
	"errors"
	"path"
	"strings"
)

// CleanRel normalizes a slash-separated relative path and rejects empty,
// absolute, escaping, NUL-bearing, drive-prefixed, or dot-space relative segments.
func CleanRel(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if s == "" {
		return "", errors.New("empty path")
	}
	if strings.IndexByte(s, 0) != -1 {
		return "", errors.New("path contains NUL byte")
	}
	if strings.HasPrefix(s, "/") || hasWindowsDrivePrefix(s) {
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

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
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
