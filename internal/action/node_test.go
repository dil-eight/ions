package action

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeNode is a stand-in for nodejs.org with one build of Node 20 for the
// platform of the test.
func fakeNode(t *testing.T, version string, corrupt bool) (*httptest.Server, *int) {
	t.Helper()
	osName, arch, ext, err := nodePlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	file := fmt.Sprintf("node-%s-%s-%s%s", version, osName, arch, ext)
	top := fmt.Sprintf("node-%s-%s-%s", version, osName, arch)

	var archiveBytes []byte
	if ext == ".zip" {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create(top + "/node.exe")
		w.Write([]byte("MZ"))
		zw.Close()
		archiveBytes = buf.Bytes()
	} else {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		tw.WriteHeader(&tar.Header{Name: top + "/bin/node", Typeflag: tar.TypeReg, Mode: 0o755, Size: 2})
		tw.Write([]byte("#!"))
		tw.Close()
		gz.Close()
		archiveBytes = buf.Bytes()
	}
	sum := sha256.Sum256(archiveBytes)
	listed := hex.EncodeToString(sum[:])
	if corrupt {
		listed = strings.Repeat("0", 64)
	}
	downloads := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/latest-v20.x/SHASUMS256.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  node-v20.1.0-other.tar.gz\n%s  %s\n", strings.Repeat("a", 64), listed, file)
	})
	mux.HandleFunc("/"+version+"/"+file, func(w http.ResponseWriter, r *http.Request) {
		downloads++
		w.Write(archiveBytes)
	})
	return httptest.NewServer(mux), &downloads
}

func TestNodeIsDownloadedOnce(t *testing.T) {
	server, downloads := fakeNode(t, "v20.19.0", false)
	defer server.Close()
	store := &Store{Dir: t.TempDir(), NodeURL: server.URL, lookPath: func(string) (string, error) { return "", errors.New("no node") }}

	path, note, err := store.NodeFor(context.Background(), 20)
	if err != nil || !strings.Contains(note, "v20.19.0") {
		t.Fatalf("NodeFor = %q, %q, %v", path, note, err)
	}
	if _, err := os.Stat(path); err != nil || !strings.Contains(path, filepath.Join("node", "v20.19.0-")) {
		t.Errorf("the program is not at %s: %v", path, err)
	}
	again, note, err := store.NodeFor(context.Background(), 20)
	if err != nil || again != path || note != "" || *downloads != 1 {
		t.Errorf("second call = %q, %q, %v, downloads = %d", again, note, err, *downloads)
	}

	offline := &Store{Dir: store.Dir, Offline: true, lookPath: store.lookPath}
	if got, _, err := offline.NodeFor(context.Background(), 20); err != nil || got != path {
		t.Errorf("offline = %q, %v", got, err)
	}
	if _, _, err := offline.NodeFor(context.Background(), 24); err == nil {
		t.Error("offline, a version that was never downloaded: no error")
	}
}

func TestNodeDownloadMustMatchItsChecksum(t *testing.T) {
	server, _ := fakeNode(t, "v20.19.0", true)
	defer server.Close()
	store := &Store{Dir: t.TempDir(), NodeURL: server.URL, lookPath: func(string) (string, error) { return "", errors.New("no node") }}
	if _, _, err := store.NodeFor(context.Background(), 20); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(store.Dir, "node")); len(entries) != 0 {
		t.Errorf("the corrupt download was kept: %v", entries)
	}
}

// TestMain lets the test binary answer --version the way node does.
func TestMain(m *testing.M) {
	if os.Getenv("IONS_FAKE_NODE") == "1" {
		fmt.Println("v22.3.0")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestNodeFromPath(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("IONS_FAKE_NODE", "1")
	store := &Store{Dir: t.TempDir(), Offline: true, lookPath: func(string) (string, error) { return self, nil }}
	if got, _, err := store.NodeFor(context.Background(), 20); err != nil || got != self {
		t.Errorf("a newer node on PATH: %q, %v", got, err)
	}
	if _, _, err := store.NodeFor(context.Background(), 24); err == nil {
		t.Error("an older node on PATH, and no way to download: no error")
	}
	store.NodeBinary = "/chosen/node"
	if got, _, err := store.NodeFor(context.Background(), 24); err != nil || got != "/chosen/node" {
		t.Errorf("NodeBinary: %q, %v", got, err)
	}
}

func TestVersionLess(t *testing.T) {
	if !versionLess("v20.9.0-linux-x64", "v20.19.0-linux-x64") || versionLess("v20.19.0", "v20.9.0") || versionLess("v20.1.1", "v20.1.1") {
		t.Error("versions are not ordered by their numbers")
	}
}

// A container with musl gets the newest build for musl of the major version
// that the list has for its architecture.
func TestNodeForMusl(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "node-v20.9.1-linux-arm64-musl/bin/node", Typeflag: tar.TypeReg, Mode: 0o755, Size: 2})
	tw.Write([]byte("#!"))
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(buf.Bytes())
	mux := http.NewServeMux()
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"version":"v22.1.0","files":["linux-x64-musl"]},
			{"version":"v20.10.0","files":["linux-x64-glibc-217"]},
			{"version":"v20.9.1","files":["linux-arm64-musl","linux-x64-musl"]},
			{"version":"v20.9.0","files":["linux-x64-musl"]}]`)
	})
	mux.HandleFunc("/v20.9.1/SHASUMS256.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  node-v20.9.1-linux-arm64-musl.tar.xz\n%s  node-v20.9.1-linux-arm64-musl.tar.gz\n", strings.Repeat("a", 64), hex.EncodeToString(sum[:]))
	})
	mux.HandleFunc("/v20.9.1/node-v20.9.1-linux-arm64-musl.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		w.Write(buf.Bytes())
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := &Store{Dir: t.TempDir(), MuslNodeURL: server.URL}
	path, note, err := store.NodeForLinux(context.Background(), 20, "arm64", true)
	if err != nil || !strings.Contains(note, "v20.9.1") {
		t.Fatalf("NodeForLinux = %q, %q, %v", path, note, err)
	}
	if want := filepath.Join(store.Dir, "node", "v20.9.1-linux-arm64-musl", "bin", "node"); path != want {
		t.Errorf("the program is at %s, want %s", path, want)
	}
	server.Close()
	if again, note, err := store.NodeForLinux(context.Background(), 20, "arm64", true); err != nil || again != path || note != "" {
		t.Errorf("second call = %q, %q, %v", again, note, err)
	}
	if _, _, err := store.NodeForLinux(context.Background(), 18, "arm64", true); err == nil {
		t.Error("a version the list does not have: no error")
	}
}

// An Alpine container on x64 gets the build GitHub's runner has, from the
// releases of a repository; its files are not in a folder of their own.
func TestNodeForAlpine(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "./bin/", Typeflag: tar.TypeDir, Mode: 0o755})
	tw.WriteHeader(&tar.Header{Name: "./bin/node", Typeflag: tar.TypeReg, Mode: 0o755, Size: 2})
	tw.Write([]byte("#!"))
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(buf.Bytes())
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/actions/alpine_nodejs/releases", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("the list was asked for without the token")
		}
		fmt.Fprintf(w, `[
			{"tag_name":"v24.1.0","assets":[{"name":"node-v24.1.0-alpine-x64.tar.gz","browser_download_url":"%[1]s/no","digest":"sha256:00"}]},
			{"tag_name":"v20.9.0","assets":[{"name":"node-v20.9.0-alpine-x64.tar.gz","browser_download_url":"%[1]s/old","digest":"sha256:00"}]},
			{"tag_name":"v20.19.2","assets":[{"name":"node-v20.19.2-alpine-x64.tar.gz","browser_download_url":"%[1]s/file","digest":"sha256:%[2]s"}]}]`,
			server.URL, hex.EncodeToString(sum[:]))
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("the token was sent with the download")
		}
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) })
	server = httptest.NewServer(mux)
	defer server.Close()

	store := &Store{Dir: t.TempDir(), APIURL: server.URL, Token: "tok", MuslNodeURL: server.URL}
	path, note, err := store.NodeForLinux(context.Background(), 20, "amd64", true)
	if err != nil || !strings.Contains(note, "v20.19.2") {
		t.Fatalf("NodeForLinux = %q, %q, %v", path, note, err)
	}
	if want := filepath.Join(store.Dir, "node", "v20.19.2-alpine-x64", "bin", "node"); path != want {
		t.Errorf("the program is at %s, want %s", path, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
	// A major version GitHub has no build of is looked for among the musl
	// builds of the Node.js project.
	if _, _, err := store.NodeForLinux(context.Background(), 16, "amd64", true); err == nil || !strings.Contains(err.Error(), "musl") {
		t.Errorf("Node 16: %v", err)
	}
}

func TestNodePlatformNames(t *testing.T) {
	for _, c := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", "linux-x64.tar.gz"},
		{"linux", "arm64", "linux-arm64.tar.gz"},
		{"linux", "ppc64le", "linux-ppc64le.tar.gz"},
		{"linux", "s390x", "linux-s390x.tar.gz"},
		{"darwin", "arm64", "darwin-arm64.tar.gz"},
		{"windows", "amd64", "win-x64.zip"},
		{"windows", "arm64", "win-arm64.zip"},
		{"freebsd", "amd64", ""},
		{"linux", "riscv64", ""},
	} {
		osName, arch, ext, err := nodePlatform(c.goos, c.goarch)
		got := osName + "-" + arch + ext
		if err != nil {
			got = ""
		}
		if got != c.want {
			t.Errorf("nodePlatform(%s, %s) = %q, %v; want %q", c.goos, c.goarch, got, err, c.want)
		}
	}
}

// TestPrefetchNodeLeavesItsNoteToTheStep: Node downloaded ahead is found by
// the step that asks for it, with the note of the download, once.
func TestPrefetchNodeLeavesItsNoteToTheStep(t *testing.T) {
	server, downloads := fakeNode(t, "v20.19.0", false)
	defer server.Close()
	store := &Store{Dir: t.TempDir(), NodeURL: server.URL, lookPath: func(string) (string, error) { return "", errors.New("no node") }}
	store.PrefetchNode(context.Background(), 20)
	path, note, err := store.NodeFor(context.Background(), 20)
	if err != nil || !strings.Contains(note, "was downloaded") || *downloads != 1 {
		t.Fatalf("after the prefetch: %q, %q, %v, downloads = %d", path, note, err, *downloads)
	}
	if _, note, _ := store.NodeFor(context.Background(), 20); note != "" {
		t.Errorf("the note was given twice: %q", note)
	}
}
