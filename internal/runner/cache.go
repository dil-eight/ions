package runner

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
)

// cacheEntry is what is written beside the archive of a cache.
type cacheEntry struct {
	Key     string    `json:"key"`
	Created time.Time `json:"created"`
	Size    int64     `json:"size"`
}

// cacheFolder is where the caches of a version are kept: in the cache of ions,
// so that they last from one run to the next, as they do on GitHub.
func (r *run) cacheFolder(version string) string {
	return filepath.Join(r.cacheDir(), "cache", version)
}

// cacheVersion tells caches of different paths apart, as GitHub does: the
// same key with other paths is another cache.
func cacheVersion(paths []string, crossOS bool) string {
	parts := append([]string{}, paths...)
	parts = append(parts, "gzip")
	if runtime.GOOS == "windows" && !crossOS {
		parts = append(parts, "windows-only")
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

func cacheFile(dir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:16]))
}

// findCache looks for a cache: the exact key first, then a key that starts
// with one of the restore keys, the newest in each.
func findCache(dir, key string, restore []string) (matched string, file string, ok bool) {
	if _, err := os.Stat(cacheFile(dir, key) + ".tgz"); err == nil {
		return key, cacheFile(dir, key) + ".tgz", true
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var all []cacheEntry
	for _, e := range entries {
		data, err := os.ReadFile(e)
		if err != nil {
			continue
		}
		var c cacheEntry
		if json.Unmarshal(data, &c) == nil {
			all = append(all, c)
		}
	}
	for _, prefix := range restore {
		var best *cacheEntry
		for i, c := range all {
			if strings.HasPrefix(c.Key, prefix) && (best == nil || c.Created.After(best.Created)) {
				best = &all[i]
			}
		}
		if best != nil {
			return best.Key, cacheFile(dir, best.Key) + ".tgz", true
		}
	}
	return "", "", false
}

// cacheStep does what actions/cache, actions/cache/restore and
// actions/cache/save do. The caches are on this machine.
func (s *stepRun) cacheStep(kind string) string {
	in, err := s.withInputs()
	if err != nil {
		return s.failure("%v", err)
	}
	paths := lines(in["path"])
	key := strings.TrimSpace(in["key"])
	switch {
	case len(paths) == 0:
		return s.failure("Input required and not supplied: path")
	case key == "":
		return s.failure("Input required and not supplied: key")
	case strings.Contains(key, ","):
		return s.failure("Key Validation Error: %s cannot contain commas.", key)
	}
	var restoreKeys []string
	for _, k := range lines(in["restore-keys"]) {
		restoreKeys = append(restoreKeys, k)
	}
	crossOS := in["enablecrossosarchive"] == "true"
	version := cacheVersion(paths, crossOS)

	if kind == "cache-save" {
		return s.saveCache(paths, key, version)
	}

	var act *actionRun
	if kind == "cache" {
		act = s.registerPost("success()", func(p *stepRun) (string, *int) {
			return p.cachePost(paths, key, version), nil
		})
	}
	// Only actions/cache/restore has the outputs of the keys.
	if kind == "cache-restore" {
		s.outputs.Set("cache-primary-key", key)
	}
	dir := s.j.in.r.cacheFolder(version)
	matched, file, ok := findCache(dir, key, restoreKeys)
	if !ok {
		if in["fail-on-cache-miss"] == "true" {
			return s.failure("Failed to restore cache entry. Exiting as fail-on-cache-miss is set. Input key: %s", key)
		}
		s.info("Cache not found for input keys: %s", strings.Join(append([]string{key}, restoreKeys...), ", "))
		return event.Success
	}
	exact := matched == key
	if act != nil {
		act.state["exact"] = fmt.Sprint(exact)
	}
	if in["lookup-only"] == "true" {
		s.info("Cache found and can be restored from key: %s", matched)
	} else {
		if err := s.j.extractCache(file); err != nil {
			return s.failure("Failed to restore: %v", err)
		}
		s.info("Cache restored from key: %s", matched)
	}
	s.outputs.Set("cache-hit", fmt.Sprint(exact))
	if kind == "cache-restore" {
		s.outputs.Set("cache-matched-key", matched)
	}
	return event.Success
}

// cachePost is the post of actions/cache: it saves what the step asked for,
// unless the cache it restored had the exact key.
func (s *stepRun) cachePost(paths []string, key, version string) string {
	if s.act != nil && s.act.state["exact"] == "true" {
		s.info("Cache hit occurred on the primary key %s, not saving cache.", key)
		return event.Success
	}
	return s.saveCache(paths, key, version)
}

func (s *stepRun) saveCache(paths []string, key, version string) string {
	j := s.j
	r := j.in.r
	dir := r.cacheFolder(version)
	base := cacheFile(dir, key)
	if _, err := os.Stat(base + ".tgz"); err == nil {
		s.warning("Failed to save: Unable to reserve cache with key %s, another job may be creating this cache.", key)
		return event.Success
	}
	// In a job in a container the paths are those of the container.
	search, gone := j.boxPatterns(paths)
	for _, p := range gone {
		s.warning("%s is not saved: it is a place of the container that it does not share with this machine, where ions saves caches from.", strings.TrimSpace(p))
	}
	files, err := expr.MatchFiles(j.workspace, search, false, true)
	if err != nil {
		return s.failure("%v", err)
	}
	files = j.reachable(files)
	if len(files) == 0 {
		s.warning("Path Validation Error: Path(s) specified in the action for caching do(es) not exist, hence no cache is being saved.")
		return event.Success
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return s.failure("%v", err)
	}
	size, err := j.writeCache(base+".tgz", files)
	if err != nil {
		return s.failure("Failed to save: %v", err)
	}
	data, _ := json.Marshal(cacheEntry{Key: key, Created: r.o.now().UTC(), Size: size})
	if err := os.WriteFile(base+".json", data, 0o644); err != nil {
		return s.failure("Failed to save: %v", err)
	}
	s.info("Cache Size: ~%d MB (%d B)", (size+1024*1024-1)/(1024*1024), size)
	s.info("Cache saved successfully")
	s.info("Cache saved with key: %s", key)
	return event.Success
}

// entryName is the name of a file in the archive of a cache: a file in the
// workspace by its path from there, any other by its whole path, which for a
// job in a container is the path inside it.
func (j *jobRun) entryName(file string) string {
	if rel, err := filepath.Rel(j.workspace, file); err == nil && !strings.HasPrefix(rel, "..") {
		return "ws/" + filepath.ToSlash(rel)
	}
	if c := j.inBox(); c != nil {
		return "box" + c.toBox(file)
	}
	p := filepath.ToSlash(file)
	if vol := filepath.VolumeName(file); vol != "" {
		p = strings.TrimSuffix(vol, ":") + strings.TrimPrefix(p, filepath.ToSlash(vol))
	}
	return "abs/" + strings.TrimPrefix(p, "/")
}

// fileOfEntry is the reverse of entryName. A whole path of this machine is
// not one for a job in a container, nor a path of a container one for a job
// on this machine.
func (j *jobRun) fileOfEntry(name string) (string, bool) {
	c := j.inBox()
	switch {
	case strings.HasPrefix(name, "ws/"):
		rel := filepath.FromSlash(strings.TrimPrefix(name, "ws/"))
		if !filepath.IsLocal(rel) {
			return "", false
		}
		return filepath.Join(j.workspace, rel), true
	case strings.HasPrefix(name, "box/"):
		if c == nil {
			return "", false
		}
		return c.fromBox(strings.TrimPrefix(name, "box"))
	case c != nil:
		return "", false
	case strings.HasPrefix(name, "abs/"):
		rest := strings.TrimPrefix(name, "abs/")
		if runtime.GOOS == "windows" {
			if len(rest) >= 1 && (len(rest) == 1 || rest[1] == '/') {
				return rest[:1] + ":" + filepath.FromSlash(rest[1:]), true
			}
			return "", false
		}
		return "/" + rest, true
	}
	return "", false
}

func (j *jobRun) writeCache(archive string, files []string) (int64, error) {
	tmp := archive + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp)
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	sort.Strings(files)
	for _, f := range files {
		info, err := j.lstatIn(f)
		if err != nil {
			continue
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if info.Mode()&os.ModeSymlink != 0 {
			target, lerr := j.readlinkIn(f)
			if lerr != nil {
				continue
			}
			hdr, err = tar.FileInfoHeader(info, target)
		}
		if err != nil {
			out.Close()
			return 0, err
		}
		hdr.Name = j.entryName(f)
		if err := tw.WriteHeader(hdr); err != nil {
			out.Close()
			return 0, err
		}
		if info.Mode().IsRegular() {
			in, _, err := j.openFileIn(f)
			if err != nil {
				out.Close()
				return 0, err
			}
			_, err = io.Copy(tw, in)
			in.Close()
			if err != nil {
				out.Close()
				return 0, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		out.Close()
		return 0, err
	}
	if err := gz.Close(); err != nil {
		out.Close()
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return 0, err
	}
	return info.Size(), os.Rename(tmp, archive)
}

func (j *jobRun) extractCache(archive string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		to, ok := j.fileOfEntry(hdr.Name)
		if !ok {
			continue
		}
		if err := j.mkdirAllIn(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeSymlink:
			if err := j.symlinkIn(hdr.Linkname, to); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := j.writeFileIn(to, os.FileMode(hdr.Mode).Perm(), tr); err != nil {
				return err
			}
		}
	}
}
