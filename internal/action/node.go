package action

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// NodeFor gives the program that runs a JavaScript action asking for a major
// version of Node. It is, in this order: the program named in NodeBinary;
// the node on PATH, when its major version is that one or a later one; a
// build kept from an earlier download; and a download of the official build
// from nodejs.org, checked against the checksum that site publishes.
func (s *Store) NodeFor(ctx context.Context, major int) (path, note string, err error) {
	if s.NodeBinary != "" {
		return s.NodeBinary, "", nil
	}
	l := s.lock("node")
	l.Lock()
	defer l.Unlock()
	look := s.lookPath
	if look == nil {
		look = exec.LookPath
	}
	if found, err := look("node"); err == nil {
		if v, err := nodeVersion(found); err == nil && v >= major {
			return found, "", nil
		}
	}

	return s.build(ctx, major, runtime.GOOS, runtime.GOARCH)
}

// NodeForLinux gives a build of Node for Linux on an architecture, to run
// JavaScript actions inside a container: the one kept from an earlier
// download, or a download. The program is a path on this machine, below the
// folder NodeFolder gives.
func (s *Store) NodeForLinux(ctx context.Context, major int, goarch string) (path, note string, err error) {
	l := s.lock("node")
	l.Lock()
	defer l.Unlock()
	return s.build(ctx, major, "linux", goarch)
}

// NodeFolder is the folder that holds the builds of Node ions has downloaded.
func (s *Store) NodeFolder() string { return filepath.Join(s.Dir, "node") }

// build finds or downloads the build of Node for a platform.
func (s *Store) build(ctx context.Context, major int, goos, goarch string) (path, note string, err error) {
	osName, arch, ext, err := nodePlatform(goos, goarch)
	if err != nil {
		return "", "", err
	}
	suffix := "-" + osName + "-" + arch
	root := filepath.Join(s.Dir, "node")
	if best := latestBuild(root, major, suffix, goos); best != "" {
		return nodeProgram(filepath.Join(root, best), goos), "", nil
	}
	if s.Offline {
		return "", "", fmt.Errorf("Node %d is needed, it is not on PATH, and ions is offline.", major)
	}

	base := strings.TrimSuffix(s.NodeURL, "/")
	if base == "" {
		base = "https://nodejs.org/dist"
	}
	sums, err := s.get(ctx, fmt.Sprintf("%s/latest-v%d.x/SHASUMS256.txt", base, major))
	if err != nil {
		return "", "", fmt.Errorf("Node %d is needed and it is not on PATH; looking up a download failed: %v", major, err)
	}
	file, sum, version := "", "", ""
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.HasPrefix(fields[1], "node-v") && strings.HasSuffix(fields[1], suffix+ext) {
			sum, file = fields[0], fields[1]
			version = strings.TrimSuffix(strings.TrimPrefix(file, "node-"), suffix+ext)
			break
		}
	}
	if file == "" {
		return "", "", fmt.Errorf("nodejs.org has no build of Node %d for %s.", major, osName+"/"+arch)
	}
	data, err := s.get(ctx, fmt.Sprintf("%s/%s/%s", base, version, file))
	if err != nil {
		return "", "", fmt.Errorf("Unable to download Node %s: %v", version, err)
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != strings.ToLower(sum) {
		return "", "", fmt.Errorf("The download of Node %s does not match its published checksum, and was not used.", version)
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", "", err
	}
	tmp := filepath.Join(root, ".tmp-"+randomName())
	defer os.RemoveAll(tmp)
	if ext == ".zip" {
		err = unzip(data, tmp)
	} else {
		err = untar(bytes.NewReader(data), tmp)
	}
	if err != nil {
		return "", "", fmt.Errorf("Unable to unpack Node %s: %v", version, err)
	}
	target := filepath.Join(root, version+suffix)
	if err := os.Rename(tmp, target); err != nil {
		if _, statErr := os.Stat(nodeProgram(target, goos)); statErr != nil {
			return "", "", err
		}
	}
	return nodeProgram(target, goos), fmt.Sprintf("Node %s was downloaded from nodejs.org", version), nil
}

// nodePlatform gives the names nodejs.org uses for a platform, and the kind
// of archive it has for it.
func nodePlatform(goos, goarch string) (osName, arch, ext string, err error) {
	switch goos {
	case "linux", "darwin":
		osName, ext = goos, ".tar.gz"
	case "windows":
		osName, ext = "win", ".zip"
	default:
		return "", "", "", fmt.Errorf("nodejs.org has no builds of Node for %s.", goos)
	}
	switch goarch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "x86"
	case "arm":
		arch = "armv7l"
	default:
		return "", "", "", fmt.Errorf("nodejs.org has no builds of Node for %s.", goarch)
	}
	return osName, arch, ext, nil
}

func nodeProgram(dir, goos string) string {
	if goos == "windows" {
		return filepath.Join(dir, "node.exe")
	}
	return filepath.Join(dir, "bin", "node")
}

// latestBuild gives the newest folder of the cache for a major version.
func latestBuild(root string, major int, suffix, goos string) string {
	entries, _ := os.ReadDir(root)
	var found []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "v"+strconv.Itoa(major)+".") && strings.HasSuffix(name, suffix) {
			if _, err := os.Stat(nodeProgram(filepath.Join(root, name), goos)); err == nil {
				found = append(found, name)
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return versionLess(found[i], found[j]) })
	if len(found) == 0 {
		return ""
	}
	return found[len(found)-1]
}

// versionLess orders names that start with v1.2.3.
func versionLess(a, b string) bool {
	parts := func(s string) [3]int {
		var out [3]int
		s = strings.TrimPrefix(s, "v")
		for i, f := range strings.SplitN(s, ".", 3) {
			digits := f
			if j := strings.IndexFunc(f, func(r rune) bool { return r < '0' || r > '9' }); j >= 0 {
				digits = f[:j]
			}
			out[i], _ = strconv.Atoi(digits)
		}
		return out
	}
	pa, pb := parts(a), parts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

// nodeVersion asks a node program for its major version.
func nodeVersion(program string) (int, error) {
	out, err := exec.Command(program, "--version").Output()
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(out))
	major, _, _ := strings.Cut(strings.TrimPrefix(text, "v"), ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return 0, fmt.Errorf("unexpected output of node --version: %q", text)
	}
	return n, nil
}

func (s *Store) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ions")
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// unzip unpacks a .zip into dir, without the folder all its files are in.
func unzip(data []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range zr.File {
		name := f.Name
		i := strings.Index(name, "/")
		if i < 0 {
			continue
		}
		name = name[i+1:]
		if name == "" {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if !within(dir, target) {
			return errors.New("the archive holds a file outside the folder: " + f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			src.Close()
			return err
		}
		_, err = io.Copy(out, src)
		src.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
