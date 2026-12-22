package runner

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/workflow"
)

// A job in a container shares folders of this machine with it: the workspace,
// RUNNER_TEMP with the home of the container, the folder of the files behind
// GITHUB_ENV and the like, and the tool cache. The container writes them as
// much as ions does, and a step can put a link there to any place of this
// machine, or put a link where a file was. What ions does in them for such a
// job, on this machine (the files of the runner, and the work of checkout,
// upload-artifact, download-artifact and cache) goes through an os.Root of
// the folder, which follows no link out of it. So the job reads and changes
// nothing of this machine but those folders, as a job in a container on
// GitHub reaches nothing of the runner but what is mounted into it.

// errOutside is the error for a path that is in none of the folders the
// container of a job shares with this machine.
var errOutside = errors.New("it is not in a folder that the container of the job shares with this machine")

// errReadOnly is the error for writing into a folder the container has
// read-only.
var errReadOnly = errors.New("the container of the job has that folder read-only")

// share is a folder of this machine that the container of a job sees.
type share struct {
	host     string // the folder on this machine, cleaned
	box      string // where the container sees it
	readOnly bool
	root     *os.Root
}

// openShares opens the folders of the mounts of a container.
func openShares(mounts []mount) ([]*share, error) {
	var out []*share
	for _, m := range mounts {
		root, err := os.OpenRoot(m.host)
		if err != nil {
			closeShares(out)
			return nil, err
		}
		out = append(out, &share{host: filepath.Clean(m.host), box: m.box, readOnly: m.readOnly, root: root})
	}
	return out, nil
}

func closeShares(shares []*share) {
	for _, s := range shares {
		s.root.Close()
	}
}

// shares gives the folders the container of the job shares with this
// machine, or nil for a job whose steps run on this machine.
func (j *jobRun) shares() []*share {
	if c := j.inBox(); c != nil {
		return c.shares
	}
	return nil
}

// closeShares lets go of the folders of the job's container and of the
// folder of its runner files.
func (j *jobRun) closeShares() {
	if j.cont != nil {
		closeShares(j.cont.shares)
		j.cont.shares = nil
	}
	if j.filesRoot != nil {
		j.filesRoot.Close()
		j.filesRoot = nil
	}
}

// escapes tells the error of an os.Root for a path that a link leads out of
// the folder, which says only "path escapes from parent", in words of the
// job: the path as its container sees it.
func (j *jobRun) escapes(p string, err error) error {
	if err != nil && strings.Contains(err.Error(), "path escapes from parent") {
		return fmt.Errorf("%s leads out of the folders that the container of the job shares with this machine: a link there is not followed", j.seenPath(p))
	}
	if errors.Is(err, errOutside) {
		return fmt.Errorf("%s: %w", j.seenPath(p), errOutside)
	}
	return err
}

// shareOf finds the folder a path of this machine is in, for a job in a
// container, and the path from that folder. boxed is false for a job on this
// machine, which uses the path as it is.
func (j *jobRun) shareOf(p string) (s *share, rel string, boxed bool, err error) {
	shares := j.shares()
	if shares == nil {
		return nil, "", false, nil
	}
	clean := filepath.Clean(p)
	for _, sh := range shares {
		if clean != sh.host && !strings.HasPrefix(clean, sh.host+string(filepath.Separator)) {
			continue
		}
		if s == nil || len(sh.host) > len(s.host) {
			s = sh
		}
	}
	if s == nil {
		return nil, "", true, errOutside
	}
	rel, err = filepath.Rel(s.host, clean)
	return s, rel, true, err
}

// hostOfBoxPath gives the path on this machine of a path that a step in the
// container of the job gives to an action that ions does on this machine: ~
// is the home of the container, and an absolute path is one inside the
// container, which this machine has only in a folder the container shares. A
// relative path is given back as it is. ok is false for a path of the
// container that is not in such a folder.
func (j *jobRun) hostOfBoxPath(p string) (string, bool) {
	c := j.inBox()
	if c == nil {
		return p, true
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = boxHome + p[1:]
	}
	if !strings.HasPrefix(p, "/") {
		return p, true
	}
	return c.fromBox(p)
}

// boxPatterns gives the patterns of an input of paths with the paths of the
// container turned into those of this machine. A pattern for a place of the
// container that this machine does not have is left out, and given back in
// gone.
func (j *jobRun) boxPatterns(patterns []string) (out, gone []string) {
	if j.inBox() == nil {
		return patterns, nil
	}
	for _, line := range patterns {
		p := strings.TrimSpace(line)
		neg := ""
		for strings.HasPrefix(p, "!") {
			neg += "!"
			p = strings.TrimSpace(p[1:])
		}
		if p == "" || strings.HasPrefix(p, "#") {
			out = append(out, line)
			continue
		}
		host, ok := j.hostOfBoxPath(strings.ReplaceAll(p, `\`, "/"))
		if !ok {
			gone = append(gone, line)
			continue
		}
		out = append(out, neg+host)
	}
	return out, gone
}

// fromBox gives the path on this machine of a path inside the container.
func (c *containers) fromBox(p string) (string, bool) {
	clean := path.Clean(p)
	best := -1
	for i, m := range c.mounts {
		if clean == m.box || strings.HasPrefix(clean, m.box+"/") {
			if best < 0 || len(m.box) > len(c.mounts[best].box) {
				best = i
			}
		}
	}
	if best < 0 {
		return "", false
	}
	m := c.mounts[best]
	rest := strings.TrimPrefix(clean, m.box)
	return filepath.Join(m.host, filepath.FromSlash(rest)), true
}

// The file operations below are those of the os package for a job on this
// machine, and those of the os.Root of a shared folder for a job in a
// container.

func (j *jobRun) lstatIn(p string) (fs.FileInfo, error) {
	s, rel, boxed, err := j.shareOf(p)
	if !boxed {
		return os.Lstat(p)
	}
	var info fs.FileInfo
	if err == nil {
		info, err = s.root.Lstat(rel)
	}
	return info, j.escapes(p, err)
}

func (j *jobRun) readlinkIn(p string) (string, error) {
	s, rel, boxed, err := j.shareOf(p)
	if !boxed {
		return os.Readlink(p)
	}
	var target string
	if err == nil {
		target, err = s.root.Readlink(rel)
	}
	return target, j.escapes(p, err)
}

// reachable leaves out of a list of files of this machine those that a job
// in a container does not reach: those a link on the way leads out of the
// folders it shares with this machine. The files a search lists are found
// with the os package, so this is where they are held to the folders.
func (j *jobRun) reachable(files []string) []string {
	if j.shares() == nil {
		return files
	}
	var out []string
	for _, f := range files {
		if _, err := j.lstatIn(f); err == nil {
			out = append(out, f)
		}
	}
	return out
}

// openFileIn opens a file to read it. It follows links, but for a job in a
// container only those that lead to a file in a folder it shares with this
// machine, a link with a whole path being one inside the container. It opens
// nothing but a regular file, so that a named pipe put there does not hold
// the job up.
func (j *jobRun) openFileIn(p string) (*os.File, fs.FileInfo, error) {
	s, rel, boxed, err := j.shareOf(p)
	var info fs.FileInfo
	if !boxed {
		info, err = os.Stat(p)
	} else {
		for hops := 0; err == nil; hops++ {
			if info, err = s.root.Lstat(rel); err != nil || info.Mode()&fs.ModeSymlink == 0 {
				break
			}
			var target string
			if target, err = s.root.Readlink(rel); err != nil {
				break
			}
			if hops == 40 {
				err = &fs.PathError{Op: "open", Path: p, Err: errors.New("too many links")}
				break
			}
			next, ok := "", true
			if filepath.VolumeName(target) != "" {
				// A whole path of Windows, which the container has not.
				ok = false
			} else if path.IsAbs(filepath.ToSlash(target)) {
				next, ok = j.inBox().fromBox(filepath.ToSlash(target))
			} else {
				next = filepath.Join(s.host, filepath.Dir(rel), target)
			}
			if !ok {
				err = &fs.PathError{Op: "open", Path: p, Err: errOutside}
				break
			}
			s, rel, _, err = j.shareOf(next)
		}
	}
	if err != nil {
		if boxed {
			err = j.escapes(p, err)
		}
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", j.seenPath(p))
	}
	var f *os.File
	if !boxed {
		f, err = os.Open(p)
	} else {
		f, err = s.root.OpenFile(rel, os.O_RDONLY|openNoWait, 0)
	}
	if err != nil {
		return nil, nil, j.escapes(p, err)
	}
	// What was opened may not be what was looked at: the container may
	// have changed it in between.
	if now, err := f.Stat(); err != nil || !now.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s is not a regular file", j.seenPath(p))
	}
	return f, info, nil
}

// writable finds the shared folder of a path that ions writes, for a job in
// a container.
func (j *jobRun) writable(p string) (s *share, rel string, boxed bool, err error) {
	s, rel, boxed, err = j.shareOf(p)
	if err == nil && boxed && s.readOnly {
		err = errReadOnly
	}
	return s, rel, boxed, err
}

func (j *jobRun) mkdirAllIn(p string, perm fs.FileMode) error {
	s, rel, boxed, err := j.writable(p)
	if !boxed {
		return os.MkdirAll(p, perm)
	}
	if err == nil {
		err = s.root.MkdirAll(rel, perm)
	}
	return j.escapes(p, err)
}

// createIn makes a file anew, in place of what was there, link or file, and
// opens it to write.
func (j *jobRun) createIn(p string, perm fs.FileMode) (*os.File, error) {
	s, rel, boxed, err := j.writable(p)
	if !boxed {
		os.Remove(p)
		return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	}
	var f *os.File
	if err == nil {
		s.root.Remove(rel)
		f, err = s.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	}
	return f, j.escapes(p, err)
}

// writeFileIn writes what r holds into a file made anew.
func (j *jobRun) writeFileIn(p string, perm fs.FileMode, r io.Reader) error {
	f, err := j.createIn(p, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// symlinkIn makes a link in place of what was there.
func (j *jobRun) symlinkIn(target, p string) error {
	s, rel, boxed, err := j.writable(p)
	if !boxed {
		os.RemoveAll(p)
		return os.Symlink(target, p)
	}
	if err == nil {
		s.root.RemoveAll(rel)
		err = s.root.Symlink(target, rel)
	}
	return j.escapes(p, err)
}

// emptyIn removes what a folder holds, and makes the folder where there is
// none. A link in its place is removed, not followed.
func (j *jobRun) emptyIn(dir string) error {
	s, rel, boxed, err := j.writable(dir)
	if !boxed {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return emptyFolder(dir)
	}
	if err == nil {
		err = emptyRooted(s.root, rel)
	}
	return j.escapes(dir, err)
}

func emptyRooted(root *os.Root, rel string) error {
	if info, err := root.Lstat(rel); err == nil && !info.IsDir() {
		if err := root.Remove(rel); err != nil {
			return err
		}
	}
	if err := root.MkdirAll(rel, 0o755); err != nil {
		return err
	}
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		if err := root.RemoveAll(filepath.Join(rel, name)); err != nil {
			return err
		}
	}
	return nil
}

// copyTreeIn copies a folder of this machine that no container sees into a
// folder of the job, with its links as links.
func (j *jobRun) copyTreeIn(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return j.mkdirAllIn(to, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return j.symlinkIn(target, to)
		case info.Mode().IsRegular():
			in, err := os.Open(p)
			if err != nil {
				return err
			}
			defer in.Close()
			return j.writeFileIn(to, info.Mode().Perm(), in)
		}
		return nil
	})
}

// seenPath gives a path of this machine as the steps of the job see it.
func (j *jobRun) seenPath(p string) string {
	if c := j.inBox(); c != nil {
		return c.toBox(p)
	}
	return p
}

// writeNewFile writes what r holds into a file of this machine, made anew.
func writeNewFile(p string, perm fs.FileMode, r io.Reader) error {
	os.Remove(p)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// loadLocalAction reads the action in a folder of the workspace. For a job in
// a container its files are read through the folder's os.Root.
func (j *jobRun) loadLocalAction(dir string) (*workflow.Action, error) {
	if j.shares() == nil {
		return workflow.LoadAction(dir)
	}
	var lastErr error
	for _, name := range []string{"action.yml", "action.yaml"} {
		file := filepath.Join(dir, name)
		f, _, err := j.openFileIn(file)
		if err != nil {
			if lastErr == nil || !errors.Is(err, fs.ErrNotExist) {
				lastErr = err
			}
			continue
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		return workflow.ParseAction(file, data)
	}
	if errors.Is(lastErr, fs.ErrNotExist) {
		if f, _, err := j.openFileIn(filepath.Join(dir, "Dockerfile")); err == nil {
			f.Close()
			return &workflow.Action{Name: "Dockerfile", Runs: workflow.ActionRuns{Using: workflow.UsingDocker, Image: "Dockerfile"}}, nil
		}
		return nil, fmt.Errorf("neither action.yml nor action.yaml is in %s", dir)
	}
	return nil, lastErr
}

// buildRoot gives the os.Root that the folder of a Docker build is read
// through for a job in a container, the path of the folder in it, and what
// lets go of it: the folder of the workspace it is in, for a local action,
// and the repository of an action from GitHub in the cache of actions.
func (j *jobRun) buildRoot(la *loaded, dir string) (*os.Root, string, func(), error) {
	if la.ref.Kind != action.Remote {
		s, rel, _, err := j.shareOf(dir)
		if err != nil {
			return nil, "", nil, err
		}
		return s.root, rel, func() {}, nil
	}
	store := filepath.Join(j.in.r.cacheDir(), "actions")
	rel, err := filepath.Rel(store, dir)
	parts := strings.Split(rel, string(filepath.Separator))
	if err != nil || !filepath.IsLocal(rel) || len(parts) < 3 {
		return nil, "", nil, errOutside
	}
	root, err := os.OpenRoot(filepath.Join(store, filepath.Join(parts[:3]...))) // owner, name, commit
	if err != nil {
		return nil, "", nil, err
	}
	inner := "."
	if len(parts) > 3 {
		inner = filepath.Join(parts[3:]...)
	}
	return root, inner, func() { root.Close() }, nil
}

// copyRooted copies a folder of an os.Root into a folder of this machine
// that no container sees, with its links as links.
func copyRooted(root *os.Root, rel, dst string) error {
	fsys := root.FS()
	return fs.WalkDir(fsys, filepath.ToSlash(rel), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		inner, err := filepath.Rel(rel, filepath.FromSlash(p))
		if err != nil {
			return err
		}
		to := filepath.Join(dst, inner)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := fs.ReadLink(fsys, p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case d.Type().IsRegular():
			in, err := root.OpenFile(filepath.FromSlash(p), os.O_RDONLY|openNoWait, 0)
			if err != nil {
				return err
			}
			defer in.Close()
			info, err := in.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("%s is not a regular file", p)
			}
			return writeNewFile(to, info.Mode().Perm(), in)
		}
		return nil
	})
}

// openForHash opens a file that hashFiles reads: for a job in a container,
// one in the folders it shares with this machine, and in any job a regular
// file only, so that a named pipe or a device does not hold the job up.
func (j *jobRun) openForHash(name string) (io.ReadCloser, error) {
	f, _, err := j.openFileIn(name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// exposeAction puts the repository of an action from GitHub that the job uses
// into the folder of actions its container sees, where it is under the same
// path as in the cache of actions. The files are links to those in the cache
// where the two folders are on one disk, else copies.
func (j *jobRun) exposeAction(dir string) error {
	if j.actionsView == "" {
		return nil
	}
	store := filepath.Join(j.in.r.cacheDir(), "actions")
	rel, err := filepath.Rel(store, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 3 {
		return nil
	}
	repo := filepath.Join(parts[:3]...) // owner, name, commit
	j.viewMu.Lock()
	defer j.viewMu.Unlock()
	dst := filepath.Join(j.actionsView, repo)
	if _, err := os.Lstat(dst); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// Made whole aside, so that the container never sees half of it.
	tmp, err := os.MkdirTemp(filepath.Dir(dst), "."+parts[2]+"-")
	if err != nil {
		return err
	}
	if err := linkTree(filepath.Join(store, repo), tmp); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// linkTree makes dst hold what src holds, with hard links to its files where
// it can, and its links as links.
func linkTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
			return os.Chmod(to, info.Mode().Perm()|0o555)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case info.Mode().IsRegular():
			if os.Link(p, to) == nil {
				return nil
			}
			in, err := os.Open(p)
			if err != nil {
				return err
			}
			defer in.Close()
			return writeNewFile(to, info.Mode().Perm(), in)
		}
		return nil
	})
}
