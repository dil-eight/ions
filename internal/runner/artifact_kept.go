package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"

	"github.com/dil-eight/ions/internal/expr"
)

// A run id that may name a folder.
var runIDName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// keepArtifacts gives the run a folder of its own among the kept artifacts,
// named by its id: the one github.run_id was given, or the number after the
// highest that is there.
func (r *run) keepArtifacts() error {
	kept, err := filepath.Abs(r.o.Artifacts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(kept, 0o755); err != nil {
		return err
	}
	id, given := r.o.GitHub["run_id"]
	if given {
		if !runIDName.MatchString(id) {
			return fmt.Errorf("the run_id '%s' cannot name a folder of artifacts", id)
		}
		if err := os.Mkdir(filepath.Join(kept, id), 0o755); err != nil {
			if entries, _ := os.ReadDir(filepath.Join(kept, id)); len(entries) > 0 {
				return fmt.Errorf("the run %s already has artifacts in %s: give another run_id, or remove that folder", id, filepath.Join(kept, id))
			}
		}
	} else {
		next := 1
		entries, _ := os.ReadDir(kept)
		for _, e := range entries {
			if n, err := strconv.Atoi(e.Name()); err == nil && n >= next {
				next = n + 1
			}
		}
		// Another run may take the same number at the same moment.
		for ; ; next++ {
			err := os.Mkdir(filepath.Join(kept, strconv.Itoa(next)), 0o755)
			if err == nil {
				break
			}
			if !os.IsExist(err) {
				return err
			}
		}
		id = strconv.Itoa(next)
		values := map[string]string{"run_id": id}
		for k, v := range r.o.GitHub {
			values[k] = v
		}
		r.o.GitHub = values
	}
	r.artifacts = newArtifactStore(filepath.Join(kept, id))
	r.artifacts.kept = kept
	return nil
}

// runID is github.run_id.
func (r *run) runID() string {
	v, _ := r.github.Get("run_id")
	return expr.ToString(v)
}

// artifactsDir is the folder of the artifacts of the run when they are kept
// between runs, and "" otherwise.
func (r *run) artifactsDir() string {
	if r.artifacts == nil || r.artifacts.kept == "" {
		return ""
	}
	return r.artifacts.dir
}

// earlierRun gives the folder of the artifacts of another run on this
// machine that run-id names, or "" when there is none: the artifacts are
// not kept, the run is this one, or another repository is asked for.
func (r *run) earlierRun(runID, repository string, github func(string) string) string {
	store := r.artifacts
	if store.kept == "" || runID == "" || runID == github("run_id") || !runIDName.MatchString(runID) {
		return ""
	}
	if repository != "" && repository != github("repository") {
		return ""
	}
	dir := filepath.Join(store.kept, runID)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// artifactsIn reads the artifacts a run left in its folder: every folder in
// it is one, named by the folder, with the files in it.
func artifactsIn(dir string) (map[string]*artifact, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	items := map[string]*artifact{}
	id := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id++
		a := &artifact{id: id, name: e.Name(), root: dir}
		top := filepath.Join(dir, e.Name())
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(top, p)
			a.files = append(a.files, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Strings(a.files)
		h := sha256.New()
		for _, rel := range a.files {
			p := filepath.Join(top, filepath.FromSlash(rel))
			info, err := os.Stat(p)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(h, "%s\x00%d\x00", rel, info.Size())
			if err := hashInto(h, p); err != nil {
				return nil, err
			}
			a.size += info.Size()
		}
		a.digest = hex.EncodeToString(h.Sum(nil))
		items[a.name] = a
	}
	return items, nil
}
