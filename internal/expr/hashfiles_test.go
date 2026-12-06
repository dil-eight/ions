package expr

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tree writes files, given as path and content, into a new folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	// macOS keeps its temporary folders behind a link.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// hashOf is the hash GitHub gives for files with these contents, in order.
func hashOf(contents ...string) string {
	all := sha256.New()
	for _, c := range contents {
		one := sha256.Sum256([]byte(c))
		all.Write(one[:])
	}
	return hex.EncodeToString(all.Sum(nil))
}

var hashTree = map[string]string{
	"go.mod":               "module x",
	"go.sum":               "sums",
	"README.md":            "read me",
	".hidden/go.sum":       "hidden sums",
	"core/go.sum":          "core sums",
	"core/main.go":         "package main",
	"core/internal/a.go":   "package a",
	"core/internal/b.go":   "package b",
	"core/internal/b.txt":  "text",
	"docs/guide/intro.md":  "intro",
	"docs/guide/[odd].md":  "odd",
	"web/package-lock.txt": "lock",
}

func TestMatchFiles(t *testing.T) {
	root := tree(t, hashTree)
	cases := []struct {
		patterns string
		want     string
	}{
		{"go.sum", "go.sum"},
		{"./go.sum", "go.sum"},
		{"missing.txt", ""},
		{"*.sum", "go.sum"},
		{"go.*", "go.mod go.sum"},
		{"**/go.sum", ".hidden/go.sum core/go.sum go.sum"},
		{"**/*.go", "core/internal/a.go core/internal/b.go core/main.go"},
		{"core/**/*.go", "core/internal/a.go core/internal/b.go core/main.go"},
		{"core/*/?.go", "core/internal/a.go core/internal/b.go"},
		{"core/internal/[ab].go", "core/internal/a.go core/internal/b.go"},
		{"core/internal/[!a].go", "core/internal/b.go"},
		{"core/internal/[^a].go", "core/internal/b.go"},
		// A folder stands for everything in it, also one a wildcard matched.
		{"core/internal", "core/internal/a.go core/internal/b.go core/internal/b.txt"},
		{"core/internal/", "core/internal/a.go core/internal/b.go core/internal/b.txt"},
		{"docs/**", "docs/guide/[odd].md docs/guide/intro.md"},
		{"docs", "docs/guide/[odd].md docs/guide/intro.md"},
		{"core/*", "core/go.sum core/internal/a.go core/internal/b.go core/internal/b.txt core/main.go"},
		{"core/*.go", "core/main.go"},
		// ! takes away from what the lines before it matched.
		{"core/**\n!core/internal/**", "core/go.sum core/main.go"},
		{"core/**\n!**/*.go", "core/go.sum core/internal/b.txt"},
		{"!core/go.sum\ncore/*.sum", "core/go.sum"},
		{"core/**\n!core/internal\ncore/internal/b.txt", "core/go.sum core/internal/b.txt core/main.go"},
		{"core/*.go\n!!core/go.sum", "core/go.sum core/main.go"},
		// Comments and empty lines are skipped.
		{"# a comment\n\n  go.mod  \n", "go.mod"},
		// Folders are searched in the order of the patterns, each one once.
		{"web/**\ncore/*.go\ncore/go.sum", "web/package-lock.txt core/go.sum core/main.go"},
		{"go.sum\ngo.mod", "go.sum go.mod"},
		// A pattern that searches the whole workspace covers the folders of
		// the others, so they are not walked ahead of it.
		{"web/**\n**/go.mod", "go.mod web/package-lock.txt"},
		// A set in brackets is one character. Escaped, the brackets are
		// ordinary characters, and so is one that does not close.
		{"docs/guide/[odd].md", ""},
		{"docs/guide/\\[odd\\].md", "docs/guide/[odd].md"},
		{"docs/guide/[odd*", "docs/guide/[odd].md"},
	}

	for _, c := range cases {
		if runtime.GOOS == "windows" && strings.Contains(c.patterns, `\`) {
			continue // there a backslash is a separator, and escapes nothing
		}
		files, err := matchFiles(root, strings.Split(c.patterns, "\n"), false)
		if err != nil {
			t.Errorf("%q: %v", c.patterns, err)
			continue
		}
		var rel []string
		for _, f := range files {
			r, err := filepath.Rel(root, f)
			if err != nil {
				t.Fatal(err)
			}
			rel = append(rel, filepath.ToSlash(r))
		}
		if got := strings.Join(rel, " "); got != c.want {
			t.Errorf("%q matched\n  %s\nwant\n  %s", c.patterns, got, c.want)
		}
	}
}

func TestMatchFilesRejectsParentFolders(t *testing.T) {
	root := tree(t, hashTree)
	for _, p := range []string{"../x", "core/../go.sum", "core/./go.sum"} {
		if _, err := matchFiles(root, []string{p}, false); err == nil {
			t.Errorf("%q: no error", p)
		}
	}
}

func TestMatchFilesOutsideTheWorkspace(t *testing.T) {
	root := tree(t, hashTree)
	other := tree(t, map[string]string{"go.sum": "other"})
	files, err := matchFiles(root, []string{filepath.Join(other, "go.sum"), filepath.Join(root, "go.sum")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != filepath.Join(root, "go.sum") {
		t.Errorf("matched %v", files)
	}
}

func TestMatchFilesAndLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	root := tree(t, map[string]string{
		"real/a.txt": "a",
		"b.txt":      "b",
	})
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "b.txt"), filepath.Join(root, "c.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "real", "loop")); err != nil {
		t.Fatal(err)
	}

	names := func(follow bool) string {
		files, err := matchFiles(root, []string{"**/*.txt"}, follow)
		if err != nil {
			t.Fatal(err)
		}
		var rel []string
		for _, f := range files {
			r, _ := filepath.Rel(root, f)
			rel = append(rel, filepath.ToSlash(r))
		}
		return strings.Join(rel, " ")
	}
	// A link to a file is a file. A link to a folder is not walked into.
	if got := names(false); got != "b.txt c.txt real/a.txt" {
		t.Errorf("without following links: %s", got)
	}
	// Following links walks into them, but never into a folder it is already in.
	if got := names(true); got != "b.txt c.txt linked/a.txt real/a.txt" {
		t.Errorf("following links: %s", got)
	}
}

func TestHashFiles(t *testing.T) {
	root := tree(t, hashTree)
	ctx := &Context{Workspace: root}
	cases := []struct {
		src  string
		want string
	}{
		{"hashFiles('go.sum')", hashOf("sums")},
		{"hashFiles('**/go.sum')", hashOf("hidden sums", "core sums", "sums")},
		{"hashFiles('go.sum', 'go.mod')", hashOf("sums", "module x")},
		{"hashFiles('go.*')", hashOf("module x", "sums")},
		{"hashFiles('--follow-symbolic-links', 'go.sum')", hashOf("sums")},
		{"hashFiles('core/internal/*.go', '!core/internal/a.go')", hashOf("package b")},
		{"hashFiles('missing/**')", ""},
		{"hashFiles('docs')", hashOf("odd", "intro")},
		{"HASHFILES('go.sum') == hashFiles('./go.sum')", "true"},
	}
	for _, c := range cases {
		got, err := EvalString(c.src, ctx)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		if ToString(got) != c.want {
			t.Errorf("%s = %s, want %s", c.src, ToString(got), c.want)
		}
	}
}

func TestHashFilesErrors(t *testing.T) {
	root := tree(t, hashTree)
	if _, err := EvalString("hashFiles('go.sum')", &Context{}); err == nil || !strings.Contains(err.Error(), "hashFiles") {
		t.Errorf("without a workspace: %v", err)
	}
	if _, err := EvalString("hashFiles('../x')", &Context{Workspace: root}); err == nil {
		t.Error("a pattern with ..: no error")
	}
	if _, err := EvalString("hashFiles('--nope', 'go.sum')", &Context{Workspace: root}); err == nil || !strings.Contains(err.Error(), "--nope") {
		t.Errorf("an unknown option: %v", err)
	}
	if _, err := Parse("hashFiles()"); err == nil {
		t.Error("hashFiles(): no error")
	}
}
