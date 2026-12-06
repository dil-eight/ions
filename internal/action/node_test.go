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
