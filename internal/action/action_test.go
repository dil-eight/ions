package action

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseRef(t *testing.T) {
	cases := []struct {
		uses string
		want Ref
	}{
		{"actions/checkout@v4", Ref{Kind: Remote, Owner: "actions", Repo: "checkout", Version: "v4"}},
		{"owner/repo/sub/dir@feature/x", Ref{Kind: Remote, Owner: "owner", Repo: "repo", Path: "sub/dir", Version: "feature/x"}},
		{"./local/action", Ref{Kind: Local, Dir: "./local/action"}},
		{"./", Ref{Kind: Local, Dir: "./"}},
		{"docker://alpine:3.20", Ref{Kind: Docker, Image: "alpine:3.20"}},
		{"docker://ghcr.io/o/i@sha256:abc", Ref{Kind: Docker, Image: "ghcr.io/o/i@sha256:abc"}},
	}
	for _, c := range cases {
		got, err := ParseRef(c.uses)
		c.want.Raw = c.uses
		if err != nil || got != c.want {
			t.Errorf("%q = %+v, %v; want %+v", c.uses, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "checkout", "actions/checkout", "actions@v4", "/x@v1", "a/@v1", "a/b@", "docker://", "../../x@v1", "a/..@v1", "a b/c@v1", "a/b%2f..@v1", `a\\..\\b/c@v1`} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestRefHelpers(t *testing.T) {
	r, _ := ParseRef("Actions/Checkout@v4")
	if r.Repository() != "Actions/Checkout" || r.ContextName() != "__Actions_Checkout" {
		t.Errorf("%q %q", r.Repository(), r.ContextName())
	}
	for _, c := range []struct {
		uses string
		want bool
	}{
		{"o/r/.github/workflows/ci.yml@main", true},
		{"./.github/workflows/ci.yaml", true},
		{"o/r@v1", false},
		{"o/r/.github/actions/x@v1", false},
	} {
		r, err := ParseRef(c.uses)
		if err != nil || r.IsWorkflow() != c.want {
			t.Errorf("%q: IsWorkflow = %v, %v", c.uses, r.IsWorkflow(), err)
		}
	}
}

// archive makes the .tar.gz GitHub gives for a commit: all files in one
// folder.
func archive(t *testing.T, files map[string]string, links map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(tw.WriteHeader(&tar.Header{Name: "o-r-abc1234/", Typeflag: tar.TypeDir, Mode: 0o755}))
	for name, body := range files {
		mode := int64(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		must(tw.WriteHeader(&tar.Header{Name: "o-r-abc1234/" + name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		must(err)
	}
	for name, target := range links {
		must(tw.WriteHeader(&tar.Header{Name: "o-r-abc1234/" + name, Typeflag: tar.TypeSymlink, Linkname: target}))
	}
	must(tw.Close())
	must(gz.Close())
	return buf.Bytes()
}

const sha1 = "0123456789abcdef0123456789abcdef01234567"
const sha2 = "fedcba9876543210fedcba9876543210fedcba98"

// github is a stand-in for the API: v1 is a tag that can be moved.
type github struct {
	tag                  atomic.Value // the commit of v1
	etag                 atomic.Value
	resolves, downloads  atomic.Int32
	notModified, offline atomic.Bool
}

// archiveOf is archive without a testing.T, for the handler of the server.
func archiveOf(files map[string]string) []byte {
	return archive(&testing.T{}, files, nil)
}

func newGithub() (*github, *httptest.Server) {
	g := &github{}
	g.tag.Store(sha1)
	g.etag.Store(`"one"`)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/r/commits/", func(w http.ResponseWriter, r *http.Request) {
		g.resolves.Add(1)
		if g.offline.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/nope") {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("If-None-Match") == g.etag.Load().(string) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", g.etag.Load().(string))
		w.Write([]byte(g.tag.Load().(string)))
	})
	mux.HandleFunc("/repos/o/r/tarball/", func(w http.ResponseWriter, r *http.Request) {
		g.downloads.Add(1)
		sha := strings.TrimPrefix(r.URL.Path, "/repos/o/r/tarball/")
		w.Write(archiveOf(nil2(sha)))
	})
	return g, httptest.NewServer(mux)
}

// nil2 gives the files of a commit.
func nil2(sha string) map[string]string {
	return map[string]string{"action.yml": "name: " + sha, "dist/main.js": "// " + sha, "run.sh": "#!/bin/sh", "sub/action.yml": "name: sub"}
}

func TestFetch(t *testing.T) {
	g, server := newGithub()
	defer server.Close()
	store := &Store{Dir: t.TempDir(), APIURL: server.URL, Token: "t"}
	ref, _ := ParseRef("o/r/sub@v1")

	f, err := store.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if f.SHA != sha1 || filepath.Base(f.Dir) != "sub" || f.Note != "" {
		t.Errorf("Fetched = %+v", f)
	}
	if data, _ := os.ReadFile(filepath.Join(f.Dir, "action.yml")); string(data) != "name: sub" {
		t.Errorf("action.yml = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(f.Root, "dist", "main.js")); string(data) != "// "+sha1 {
		t.Errorf("main.js = %q", data)
	}
	if info, _ := os.Stat(filepath.Join(f.Root, "run.sh")); info.Mode()&0o111 == 0 && filepath.Separator == '/' {
		t.Error("the script lost its executable bit")
	}

	// The second run asks again, learns the tag has not moved, and does not
	// download.
	if _, err := store.Fetch(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if g.resolves.Load() != 2 || g.downloads.Load() != 1 {
		t.Errorf("resolves = %d, downloads = %d", g.resolves.Load(), g.downloads.Load())
	}

	// The tag moves: the new commit is downloaded, the old one stays.
	g.tag.Store(sha2)
	g.etag.Store(`"two"`)
	moved, err := store.Fetch(context.Background(), ref)
	if err != nil || moved.SHA != sha2 || g.downloads.Load() != 2 {
		t.Errorf("after the tag moved: %+v, %v, downloads = %d", moved, err, g.downloads.Load())
	}
	if _, err := os.Stat(f.Root); err != nil {
		t.Error("the old commit was removed")
	}
}

func TestFetchByCommitAsksNothing(t *testing.T) {
	g, server := newGithub()
	defer server.Close()
	store := &Store{Dir: t.TempDir(), APIURL: server.URL}
	ref, _ := ParseRef("o/r@" + sha2)
	for i := 0; i < 2; i++ {
		if f, err := store.Fetch(context.Background(), ref); err != nil || f.SHA != sha2 {
			t.Fatalf("Fetch = %+v, %v", f, err)
		}
	}
	if g.resolves.Load() != 0 || g.downloads.Load() != 1 {
		t.Errorf("resolves = %d, downloads = %d", g.resolves.Load(), g.downloads.Load())
	}
}

func TestFetchWhenGitHubIsDown(t *testing.T) {
	g, server := newGithub()
	defer server.Close()
	store := &Store{Dir: t.TempDir(), APIURL: server.URL}
	ref, _ := ParseRef("o/r@v1")
	if _, err := store.Fetch(context.Background(), ref); err != nil {
		t.Fatal(err)
	}

	g.offline.Store(true)
	f, err := store.Fetch(context.Background(), ref)
	if err != nil || f.SHA != sha1 || !strings.Contains(f.Note, "kept from an earlier run") {
		t.Errorf("with GitHub down: %+v, %v", f, err)
	}
	offline := &Store{Dir: store.Dir, APIURL: server.URL, Offline: true}
	if f, err := offline.Fetch(context.Background(), ref); err != nil || f.SHA != sha1 {
		t.Errorf("offline: %+v, %v", f, err)
	}
	other, _ := ParseRef("o/r@v2")
	if _, err := offline.Fetch(context.Background(), other); err == nil {
		t.Error("offline, never seen: no error")
	}

	fresh := &Store{Dir: t.TempDir(), APIURL: server.URL}
	if _, err := fresh.Fetch(context.Background(), ref); err == nil {
		t.Error("GitHub down and nothing in the cache: no error")
	}
}

func TestFetchUnknownVersion(t *testing.T) {
	_, server := newGithub()
	defer server.Close()
	store := &Store{Dir: t.TempDir(), APIURL: server.URL}
	ref, _ := ParseRef("o/r@nope")
	if _, err := store.Fetch(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Errorf("err = %v", err)
	}
}

func TestUntarRefusesFilesOutsideTheFolder(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "top/../../escape", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	if err := untar(&buf, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("no error")
	}
}
