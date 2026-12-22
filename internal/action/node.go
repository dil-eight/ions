package action

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	return s.claim(s.nodeFor(ctx, major))
}

// PrefetchNode gets what NodeFor gives ahead of the step that asks for it,
// which then waits for it, and gets the note of the download.
func (s *Store) PrefetchNode(ctx context.Context, major int) {
	s.keep(s.nodeFor(ctx, major))
}

func (s *Store) nodeFor(ctx context.Context, major int) (path, note string, err error) {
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
// folder NodeFolder gives. With musl it is a build for an image whose C
// library is musl, such as Alpine, which the builds of nodejs.org do not
// run on.
func (s *Store) NodeForLinux(ctx context.Context, major int, goarch string, musl bool) (path, note string, err error) {
	return s.claim(s.nodeForLinux(ctx, major, goarch, musl))
}

// PrefetchNodeForLinux gets what NodeForLinux gives ahead of the step that
// asks for it, as PrefetchNode does.
func (s *Store) PrefetchNodeForLinux(ctx context.Context, major int, goarch string, musl bool) {
	s.keep(s.nodeForLinux(ctx, major, goarch, musl))
}

// keep holds the note of a build that was downloaded ahead, for claim.
func (s *Store) keep(path, note string, err error) {
	if err != nil || note == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fresh == nil {
		s.fresh = map[string]string{}
	}
	s.fresh[path] = note
}

// claim gives a build the note of its download ahead, once.
func (s *Store) claim(path, note string, err error) (string, string, error) {
	if err != nil || note != "" {
		return path, note, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	note = s.fresh[path]
	delete(s.fresh, path)
	return path, note, nil
}

func (s *Store) nodeForLinux(ctx context.Context, major int, goarch string, musl bool) (path, note string, err error) {
	l := s.lock("node")
	l.Lock()
	defer l.Unlock()
	if musl && goarch == "amd64" {
		// The build GitHub's runner has; it has one for x64 only.
		path, note, err, found := s.alpineBuild(ctx, major)
		if found {
			return path, note, err
		}
	}
	if musl {
		return s.muslBuild(ctx, major, goarch)
	}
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
	return s.install(ctx, fmt.Sprintf("%s/%s/%s", base, version, file), sum, version, suffix, ext, goos, "nodejs.org", false)
}

// alpineBuild finds or downloads the build of Node for Alpine on x64 that
// GitHub's runner has: it is linked so that it needs nothing of the image,
// and is published as releases of actions/alpine_nodejs, each with the
// checksum of its file. found is false when there is no such build of the
// major version.
func (s *Store) alpineBuild(ctx context.Context, major int) (path, note string, err error, found bool) {
	const suffix = "-alpine-x64"
	root := filepath.Join(s.Dir, "node")
	if best := latestBuild(root, major, suffix, "linux"); best != "" {
		return nodeProgram(filepath.Join(root, best), "linux"), "", nil, true
	}
	if s.Offline {
		return "", "", fmt.Errorf("Node %d for Alpine is needed, and ions is offline.", major), true
	}
	repo := s.AlpineNodeRepo
	if repo == "" {
		repo = "actions/alpine_nodejs"
	}
	version, link, sum := "", "", ""
	for page := 1; page <= 10; page++ {
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/repos/%s/releases?per_page=100&page=%d", s.api(), repo, page), nil)
		if err != nil {
			return "", "", err, true
		}
		req.Header.Set("User-Agent", "ions")
		req.Header.Set("Accept", "application/vnd.github+json")
		if s.Token != "" {
			req.Header.Set("Authorization", "Bearer "+s.Token)
		}
		resp, err := s.client().Do(req)
		if err != nil {
			return "", "", fmt.Errorf("Node %d for Alpine is needed; looking up a download failed: %v", major, err), true
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("Node %d for Alpine is needed; looking up a download failed: GitHub answered %s", major, resp.Status), true
		}
		var releases []struct {
			Tag    string `json:"tag_name"`
			Assets []struct {
				Name   string `json:"name"`
				URL    string `json:"browser_download_url"`
				Digest string `json:"digest"`
			} `json:"assets"`
		}
		if err := json.Unmarshal(body, &releases); err != nil {
			return "", "", fmt.Errorf("Node %d for Alpine is needed; the list of downloads cannot be read: %v", major, err), true
		}
		for _, release := range releases {
			if !strings.HasPrefix(release.Tag, "v"+strconv.Itoa(major)+".") || (version != "" && !versionLess(version, release.Tag)) {
				continue
			}
			for _, asset := range release.Assets {
				digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
				if ok && asset.Name == "node-"+release.Tag+suffix+".tar.gz" {
					version, link, sum = release.Tag, asset.URL, digest
				}
			}
		}
		if len(releases) < 100 {
			break
		}
	}
	if version == "" {
		return "", "", nil, false
	}
	path, note, err = s.install(ctx, link, sum, version, suffix, ".tar.gz", "linux", "github.com/"+repo, true)
	return path, note, err, true
}

// muslBuild finds or downloads the build of Node for Linux with musl. The
// Node.js project publishes those apart from its official builds, at
// unofficial-builds.nodejs.org, with a list of the versions and a checksum
// for every file.
func (s *Store) muslBuild(ctx context.Context, major int, goarch string) (path, note string, err error) {
	_, arch, ext, err := nodePlatform("linux", goarch)
	if err != nil {
		return "", "", err
	}
	suffix := "-linux-" + arch + "-musl"
	root := filepath.Join(s.Dir, "node")
	if best := latestBuild(root, major, suffix, "linux"); best != "" {
		return nodeProgram(filepath.Join(root, best), "linux"), "", nil
	}
	if s.Offline {
		return "", "", fmt.Errorf("Node %d for musl is needed, and ions is offline.", major)
	}
	base := strings.TrimSuffix(s.MuslNodeURL, "/")
	if base == "" {
		base = "https://unofficial-builds.nodejs.org/download/release"
	}
	index, err := s.get(ctx, base+"/index.json")
	if err != nil {
		return "", "", fmt.Errorf("Node %d for musl is needed; looking up a download failed: %v", major, err)
	}
	var releases []struct {
		Version string
		Files   []string
	}
	if err := json.Unmarshal(index, &releases); err != nil {
		return "", "", fmt.Errorf("Node %d for musl is needed; the list of downloads cannot be read: %v", major, err)
	}
	version := ""
	for _, release := range releases {
		if !strings.HasPrefix(release.Version, "v"+strconv.Itoa(major)+".") {
			continue
		}
		for _, file := range release.Files {
			if file == strings.TrimPrefix(suffix, "-") && (version == "" || versionLess(version, release.Version)) {
				version = release.Version
			}
		}
	}
	if version == "" {
		return "", "", fmt.Errorf("There is no build of Node %d for linux/%s with musl.", major, arch)
	}
	sums, err := s.get(ctx, fmt.Sprintf("%s/%s/SHASUMS256.txt", base, version))
	if err != nil {
		return "", "", fmt.Errorf("Unable to read the checksums of Node %s: %v", version, err)
	}
	file := "node-" + version + suffix + ext
	sum := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[1] == file {
			sum = fields[0]
		}
	}
	if sum == "" {
		return "", "", fmt.Errorf("There is no checksum for %s, and it was not used.", file)
	}
	return s.install(ctx, fmt.Sprintf("%s/%s/%s", base, version, file), sum, version, suffix, ext, "linux", "unofficial-builds.nodejs.org", false)
}

// install downloads an archive of Node, checks it against its checksum and
// unpacks it into the cache. flat: the files of the archive are not in a
// folder of their own.
//
// A .tar.gz is unpacked as it arrives, into a folder of its own that is
// thrown away when the checksum does not match at the end: the download, the
// checksum and the unpacking take the time of the slowest of them, and the
// archive is not held in memory.
func (s *Store) install(ctx context.Context, url, sum, version, suffix, ext, goos, from string, flat bool) (path, note string, err error) {
	root := filepath.Join(s.Dir, "node")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", "", err
	}
	tmp := filepath.Join(root, ".tmp-"+randomName())
	defer os.RemoveAll(tmp)
	mismatch := fmt.Errorf("The download of Node %s does not match its published checksum, and was not used.", version)
	if ext == ".zip" {
		data, err := s.get(ctx, url)
		if err != nil {
			return "", "", fmt.Errorf("Unable to download Node %s: %v", version, err)
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != strings.ToLower(sum) {
			return "", "", mismatch
		}
		if err := unzip(data, tmp); err != nil {
			return "", "", fmt.Errorf("Unable to unpack Node %s: %v", version, err)
		}
	} else {
		body, err := s.open(ctx, url)
		if err != nil {
			return "", "", fmt.Errorf("Unable to download Node %s: %v", version, err)
		}
		defer body.Close()
		hash := sha256.New()
		read := io.TeeReader(body, hash)
		unpacked := untarFrom(read, tmp, !flat)
		// The checksum is of the whole file, past the end of the archive.
		if _, err := io.Copy(io.Discard, read); err != nil {
			return "", "", fmt.Errorf("Unable to download Node %s: %v", version, err)
		}
		if hex.EncodeToString(hash.Sum(nil)) != strings.ToLower(sum) {
			return "", "", mismatch
		}
		if unpacked != nil {
			return "", "", fmt.Errorf("Unable to unpack Node %s: %v", version, unpacked)
		}
	}
	target := filepath.Join(root, version+suffix)
	if err := os.Rename(tmp, target); err != nil {
		if _, statErr := os.Stat(nodeProgram(target, goos)); statErr != nil {
			return "", "", err
		}
	}
	return nodeProgram(target, goos), fmt.Sprintf("Node %s was downloaded from %s", version, from), nil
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
	case "ppc64le", "s390x":
		arch = goarch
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
	body, err := s.open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

// open starts a download, and gives what arrives.
func (s *Store) open(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ions")
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s answered %s", url, resp.Status)
	}
	return resp.Body, nil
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
