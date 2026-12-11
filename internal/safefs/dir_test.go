package safefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCleanRel(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"/abs/path",
		"\\abs\\path",
		"../escape.txt",
		"a/../../escape.txt",
		"C:/Windows/win.ini",
		"c:relative.txt",
		"assets/bad\x00name.png",
		"assets/.. /escape.txt",
		"assets/..  /escape.txt",
		"assets/.. ./escape.txt",
		"assets/.. ../escape.txt",
		"assets/. /escape.txt",
		"assets/.  /escape.txt",
		"assets/. ./escape.txt",
		"assets/.. .",
		".. /escape.txt",
		"assets\\.. \\escape.txt",
	}
	for _, raw := range invalid {
		t.Run("reject_"+raw, func(t *testing.T) {
			if got, err := CleanRel(raw); err == nil {
				t.Fatalf("CleanRel(%q) = %q, want error", raw, got)
			}
		})
	}

	valid := []struct {
		in   string
		want string
	}{
		{"assets/app.js", "assets/app.js"},
		{"assets/foo..bar", "assets/foo..bar"},
		{"assets/foo..bar/baz.png", "assets/foo..bar/baz.png"},
		{"assets/.hidden", "assets/.hidden"},
		{"assets/..hidden", "assets/..hidden"},
		{"assets/.../escape.txt", "assets/.../escape.txt"},
		{"assets/..../escape.txt", "assets/..../escape.txt"},
		{"assets/   /escape.txt", "assets/   /escape.txt"},
		{"diagrams/1-overview-1.mmd", "diagrams/1-overview-1.mmd"},
	}
	for _, tc := range valid {
		t.Run("accept_"+tc.in, func(t *testing.T) {
			got, err := CleanRel(tc.in)
			if err != nil {
				t.Fatalf("CleanRel(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("CleanRel(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDirRejectsInvalidPathsDirectly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	d, err := OpenDir(root)
	if err != nil {
		t.Fatalf("OpenDir: %v", err)
	}
	defer d.Close()

	for _, raw := range []string{
		"",
		"/etc/passwd",
		"..\\ok.txt",
		"../ok.txt",
		"C:/ok.txt",
		"ok\x00.txt",
		".. /ok.txt",
	} {
		f, err := d.OpenRegular(raw)
		if f != nil {
			_ = f.Close()
		}
		if !errors.Is(err, ErrNotRegularFile) {
			t.Errorf("OpenRegular(%q) err = %v, want ErrNotRegularFile", raw, err)
		}
	}
}

func TestDirRejectsSymlinksOnOpen(t *testing.T) {
	t.Run("rejects replaced final component symlink even for same inode", func(t *testing.T) {
		root := t.TempDir()
		articlesDir := filepath.Join(root, "articles")
		if err := os.MkdirAll(articlesDir, 0o755); err != nil {
			t.Fatalf("mkdir articles: %v", err)
		}
		realPath := filepath.Join(articlesDir, "real.md")
		pagePath := filepath.Join(articlesDir, "page.md")
		if err := os.WriteFile(realPath, []byte("TARGET_BYTES"), 0o644); err != nil {
			t.Fatalf("write real.md: %v", err)
		}
		if err := os.Link(realPath, pagePath); err != nil {
			t.Fatalf("hardlink page.md: %v", err)
		}

		d, err := OpenDir(root)
		if err != nil {
			t.Fatalf("OpenDir: %v", err)
		}
		defer d.Close()

		got, err := d.ReadRegularFile("articles/page.md")
		if err != nil {
			t.Fatalf("ReadRegularFile(regular) error: %v", err)
		}
		if string(got) != "TARGET_BYTES" {
			t.Fatalf("ReadRegularFile(regular) = %q, want %q", string(got), "TARGET_BYTES")
		}

		if err := os.Remove(pagePath); err != nil {
			t.Fatalf("remove page.md: %v", err)
		}
		if err := os.Symlink("real.md", pagePath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unsupported: %v", err)
			}
			t.Fatalf("symlink page.md: %v", err)
		}

		got, err = d.ReadRegularFile("articles/page.md")
		if !errors.Is(err, ErrNotRegularFile) {
			t.Fatalf("ReadRegularFile(symlink) err = %v, want ErrNotRegularFile", err)
		}
		if len(got) != 0 {
			t.Fatalf("ReadRegularFile(symlink) returned %q, want empty", string(got))
		}
	})

	t.Run("rejects intermediate symlink directory component", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "elsewhere", "nested"), 0o755); err != nil {
			t.Fatalf("mkdir elsewhere: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "elsewhere", "nested", "page.md"), []byte("INTERMEDIATE_SECRET"), 0o644); err != nil {
			t.Fatalf("write target: %v", err)
		}
		if err := os.Symlink("elsewhere", filepath.Join(root, "articles")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unsupported: %v", err)
			}
			t.Fatalf("symlink articles: %v", err)
		}

		d, err := OpenDir(root)
		if err != nil {
			t.Fatalf("OpenDir: %v", err)
		}
		defer d.Close()

		got, err := d.ReadRegularFile("articles/nested/page.md")
		if !errors.Is(err, ErrNotRegularFile) {
			t.Fatalf("ReadRegularFile(intermediate symlink) err = %v, want ErrNotRegularFile", err)
		}
		if len(got) != 0 {
			t.Fatalf("ReadRegularFile(intermediate symlink) returned %q, want empty", string(got))
		}
	})

	t.Run("WalkRegularFiles skips symlinked directory and honors skip predicate", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
			t.Fatalf("mkdir assets: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "assets", "keep.png"), []byte("KEEP"), 0o644); err != nil {
			t.Fatalf("write keep.png: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "assets", "skip.png"), []byte("SKIP"), 0o644); err != nil {
			t.Fatalf("write skip.png: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(root, "elsewhere"), 0o755); err != nil {
			t.Fatalf("mkdir elsewhere: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "elsewhere", "secret.png"), []byte("SECRET"), 0o644); err != nil {
			t.Fatalf("write secret.png: %v", err)
		}
		if err := os.Symlink("elsewhere", filepath.Join(root, "linked")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unsupported: %v", err)
			}
			t.Fatalf("symlink linked: %v", err)
		}

		d, err := OpenDir(root)
		if err != nil {
			t.Fatalf("OpenDir: %v", err)
		}
		defer d.Close()

		seen := make(map[string]string)
		err = d.WalkRegularFiles(context.Background(), "assets", func(rel string) bool {
			return rel == "assets/skip.png"
		}, func(rel string, data []byte) {
			seen[rel] = string(data)
		})
		if err != nil {
			t.Fatalf("WalkRegularFiles(assets) error: %v", err)
		}
		if len(seen) != 1 || seen["assets/keep.png"] != "KEEP" {
			t.Fatalf("WalkRegularFiles(assets) = %v, want only assets/keep.png", seen)
		}

		linkedCalled := false
		if err := d.WalkRegularFiles(context.Background(), "linked", nil, func(string, []byte) {
			linkedCalled = true
		}); err != nil {
			t.Fatalf("WalkRegularFiles(linked) error: %v", err)
		}
		if linkedCalled {
			t.Fatalf("WalkRegularFiles visited files through symlinked top-level directory")
		}
	})
}
