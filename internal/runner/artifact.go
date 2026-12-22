package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
)

// artifactStore keeps the artifacts of a run, which jobs of the run, and the
// jobs of the workflows they call, share. They are folders under the files
// of the run, so --temp keeps them.
type artifactStore struct {
	mu  sync.Mutex
	dir string
	// kept is the folder that holds the artifacts of all runs, when they
	// are kept between runs: dir is then the folder of this run in it.
	kept  string
	next  int
	items map[string]*artifact
}

type artifact struct {
	id     int
	name   string
	size   int64
	digest string
	files  []string
	// url is where the archive of an artifact of another run is, on
	// GitHub, and root the folder of a run on this machine that is not
	// this one.
	url  string
	root string
}

func newArtifactStore(dir string) *artifactStore {
	return &artifactStore{dir: dir, items: map[string]*artifact{}}
}

// uploadArtifact does what actions/upload-artifact does: it keeps the files
// the paths name, under a name, for the jobs of the run to download.
func (s *stepRun) uploadArtifact() string {
	j := s.j
	r := j.in.r
	in, err := s.withInputs()
	if err != nil {
		return s.failure("%v", err)
	}
	name := in["name"]
	if name == "" {
		name = "artifact"
	}
	patterns := lines(in["path"])
	if len(patterns) == 0 {
		return s.failure("Input required and not supplied: path")
	}
	ifNo := strings.ToLower(in["if-no-files-found"])
	switch ifNo {
	case "":
		ifNo = "warn"
	case "warn", "error", "ignore":
	default:
		return s.failure("Unexpected input '%s', must be one of: warn, error, ignore", in["if-no-files-found"])
	}
	overwrite := in["overwrite"] == "true"
	hidden := in["include-hidden-files"] == "true"
	// GitHub refuses the slashes too, and with them a name is a path: the
	// artifacts are folders of this machine named by their names.
	for _, c := range `"':<>|*?\/` + "\r\n" {
		if strings.ContainsRune(name, c) {
			return s.failure("The artifact name is not valid: %s. Contains the following character: %q", name, string(c))
		}
	}
	if !filepath.IsLocal(name) {
		return s.failure("The artifact name is not valid: %s. It is not the name of a folder.", name)
	}

	// In a job in a container the paths are those of the container.
	search, gone := j.boxPatterns(patterns)
	for _, p := range gone {
		s.warning("%s is not looked at: it is a place of the container that it does not share with this machine, where ions uploads from.", strings.TrimSpace(p))
	}
	files, err := expr.MatchFiles(j.workspace, search, false, true)
	if err != nil {
		return s.failure("%v", err)
	}
	files = j.reachable(files)
	root := searchRoot(j.workspace, search, files)
	var kept []string
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if !hidden && hasHiddenSegment(rel) {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		msg := fmt.Sprintf("No files were found with the provided path: %s. No artifacts will be uploaded.", strings.Join(patterns, "\n"))
		switch ifNo {
		case "error":
			return s.failure("%s", msg)
		case "warn":
			s.warning("%s", msg)
		default:
			s.info("%s", msg)
		}
		return event.Success
	}
	s.info("With the provided path, there will be %d file%s uploaded", len(kept), plural(len(kept)))

	store := r.artifacts
	store.mu.Lock()
	defer store.mu.Unlock()
	if old := store.items[name]; old != nil {
		if !overwrite {
			return s.failure("Failed to CreateArtifact: Received non-retryable error: Failed request: (409) Conflict: an artifact with this name already exists on the workflow run")
		}
		// GitHub deletes the one there was and says so, without a warning.
		s.info("Artifact '%s' (ID: %d) deleted", name, old.id)
		os.RemoveAll(filepath.Join(store.dir, name))
		delete(store.items, name)
	}

	target := filepath.Join(store.dir, name)
	h := sha256.New()
	var size int64
	var rels []string
	sort.Strings(kept)
	for _, f := range kept {
		rel, _ := filepath.Rel(root, f)
		to := filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return s.failure("%v", err)
		}
		// In a job in a container, a link leads only to a file of the
		// folders it shares with this machine.
		in, info, err := j.openFileIn(f)
		if err != nil {
			return s.failure("%v", err)
		}
		err = writeNewFile(to, info.Mode().Perm(), in)
		in.Close()
		if err != nil {
			return s.failure("%v", err)
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), info.Size())
		if err := hashInto(h, to); err != nil {
			return s.failure("%v", err)
		}
		size += info.Size()
		rels = append(rels, filepath.ToSlash(rel))
	}
	store.next++
	a := &artifact{id: store.next, name: name, size: size, digest: hex.EncodeToString(h.Sum(nil)), files: rels}
	store.items[name] = a

	github := func(key string) string {
		g, _ := j.named.Get("github")
		v, _ := g.(*expr.Object).Get(key)
		return expr.ToString(v)
	}
	url := fmt.Sprintf("%s/%s/actions/runs/%s/artifacts/%d", github("server_url"), github("repository"), github("run_id"), a.id)
	s.info("Artifact %s has been successfully uploaded! Final size is %d bytes. Artifact ID is %d", name, size, a.id)
	s.info("Artifact download URL: %s", url)
	s.outputs.Set("artifact-id", strconv.Itoa(a.id))
	s.outputs.Set("artifact-url", url)
	s.outputs.Set("artifact-digest", a.digest)
	return event.Success
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func hashInto(h io.Writer, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(h, f)
	return err
}

// hasHiddenSegment reports whether a path has a part that starts with a dot.
func hasHiddenSegment(rel string) bool {
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." {
			return true
		}
	}
	return false
}

// searchRoot is the folder the files of an upload are named from: the folder
// that holds all the places the patterns search, which is the folder of the
// first part of a pattern before it has a wildcard.
func searchRoot(workspace string, patterns, files []string) string {
	var roots []string
	for _, p := range patterns {
		if strings.HasPrefix(p, "!") {
			continue
		}
		p = filepath.ToSlash(p)
		abs := p
		switch {
		case strings.HasPrefix(p, "~/"):
			if home, err := os.UserHomeDir(); err == nil {
				abs = filepath.ToSlash(home) + p[1:]
			}
		case !filepath.IsAbs(filepath.FromSlash(p)) && !strings.HasPrefix(p, "/"):
			abs = filepath.ToSlash(workspace) + "/" + strings.TrimPrefix(p, "./")
		}
		var keep []string
		for _, seg := range strings.Split(abs, "/") {
			if strings.ContainsAny(seg, "*?[]{}") {
				break
			}
			keep = append(keep, seg)
		}
		root := filepath.FromSlash(strings.Join(keep, "/"))
		if root == "" {
			root = string(filepath.Separator)
		}
		if info, err := os.Stat(root); err == nil && !info.IsDir() {
			root = filepath.Dir(root)
		}
		roots = append(roots, root)
	}
	if len(roots) == 0 {
		return workspace
	}
	lca := roots[0]
	for _, r := range roots[1:] {
		lca = commonFolder(lca, r)
	}
	return lca
}

// commonFolder gives the deepest folder that holds both.
func commonFolder(a, b string) string {
	as, bs := strings.Split(a, string(filepath.Separator)), strings.Split(b, string(filepath.Separator))
	var common []string
	for i := 0; i < len(as) && i < len(bs) && as[i] == bs[i]; i++ {
		common = append(common, as[i])
	}
	if len(common) == 0 || (len(common) == 1 && common[0] == "") {
		return string(filepath.Separator)
	}
	return strings.Join(common, string(filepath.Separator))
}

// downloadArtifact does what actions/download-artifact does: it puts
// artifacts, one or several, in a folder. They are those of this run, and
// with github-token those of the run and the repository that run-id and
// repository name, which GitHub is asked for.
func (s *stepRun) downloadArtifact() string {
	j := s.j
	r := j.in.r
	in, err := s.withInputs()
	if err != nil {
		return s.failure("%v", err)
	}
	// Without a token the action does not look at run-id and repository
	// (recording fidelity-artifact-runs).
	asked, remote := in["github-token"] != "", false
	github := func(key string) string {
		g, _ := j.named.Get("github")
		v, _ := g.(*expr.Object).Get(key)
		return expr.ToString(v)
	}
	repository, runID := github("repository"), github("run_id")
	if asked {
		if in["repository"] != "" && in["repository"] != repository {
			repository, remote = in["repository"], true
		}
		if in["run-id"] != "" && in["run-id"] != runID {
			runID, remote = in["run-id"], true
		}
	}
	dest := in["path"]
	if dest == "" {
		dest = "."
	}
	if j.inBox() != nil {
		// A path of the container, which ions writes on this machine.
		host, ok := j.hostOfBoxPath(strings.ReplaceAll(dest, `\`, "/"))
		if !ok {
			return s.failure("Unable to download artifact(s): %s is a place of the container that it does not share with this machine, where ions downloads to.", dest)
		}
		dest = host
	} else if strings.HasPrefix(dest, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			dest = filepath.Join(home, dest[1:])
		}
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(j.workspace, dest)
	}
	merge := in["merge-multiple"] == "true"

	store := r.artifacts
	items := store.items
	if earlier := r.earlierRun(in["run-id"], in["repository"], github); earlier != "" {
		// A run that was kept on this machine is asked for by its id,
		// with a token or without.
		s.info("Downloading artifacts from the run %s on this machine: %s", in["run-id"], earlier)
		found, err := artifactsIn(earlier)
		if err != nil {
			return s.failure("Unable to download artifact(s): %v", err)
		}
		items, asked = found, true
	} else if remote {
		s.info("Downloading artifacts from %s, run %s", repository, runID)
		found, err := r.artifactsOf(j.in.soft, repository, runID, in["github-token"])
		if err != nil {
			return s.failure("Unable to download artifact(s): %v", err)
		}
		items = found
	} else {
		store.mu.Lock()
		defer store.mu.Unlock()
	}
	var names []string
	for name := range items {
		names = append(names, name)
	}
	sort.Strings(names)

	var chosen []*artifact
	single := false
	switch {
	case in["name"] != "":
		a := items[in["name"]]
		if a == nil && asked {
			return s.failure("Unable to download artifact(s): Artifact not found for name: %s\n        Please ensure that your artifact is not expired and the artifact was uploaded using a compatible version of toolkit/upload-artifact.\n        For more information, visit the GitHub Artifacts FAQ: https://github.com/actions/toolkit/blob/main/packages/artifact/docs/faq.md", in["name"])
		}
		if a == nil {
			return s.failure("Unable to download artifact(s): Artifact not found for name: %s\n        Please ensure that your artifact is not expired and the artifact was uploaded using a compatible version of toolkit/upload-artifact.\n        For more information, visit the GitHub Artifacts FAQ: https://github.com/actions/toolkit/blob/main/packages/artifact/docs/faq.md", in["name"])
		}
		chosen, single = []*artifact{a}, true
		s.info("Downloading single artifact")
	case in["artifact-ids"] != "":
		for _, id := range strings.Split(in["artifact-ids"], ",") {
			id = strings.TrimSpace(id)
			found := false
			for _, name := range names {
				if strconv.Itoa(items[name].id) == id {
					chosen, found = append(chosen, items[name]), true
				}
			}
			if !found {
				return s.failure("Unable to download artifact(s): Artifact not found for id: %s", id)
			}
		}
		single = len(chosen) == 1
		s.info("Downloading artifacts by ID")
	default:
		for _, name := range names {
			if in["pattern"] != "" {
				if ok, _ := path.Match(strings.ReplaceAll(in["pattern"], "**", "*"), name); !ok {
					continue
				}
			}
			chosen = append(chosen, items[name])
		}
		if len(chosen) == 0 && in["pattern"] != "" {
			return s.failure("Unable to download artifact(s): No artifacts found matching pattern '%s'", in["pattern"])
		}
		s.info("Downloading multiple artifacts")
	}

	s.info("Preparing to download the following artifacts:")
	for _, a := range chosen {
		s.info("- %s (ID: %d, Size: %d, Digest: %s)", a.name, a.id, a.size, a.digest)
	}
	for _, a := range chosen {
		target := dest
		if !single && !merge {
			if !filepath.IsLocal(a.name) || strings.ContainsAny(a.name, `/\`) {
				return s.failure("Unable to download artifact(s): the name of the artifact %q is not the name of a folder", a.name)
			}
			target = filepath.Join(dest, a.name)
		}
		if err := j.mkdirAllIn(target, 0o755); err != nil {
			return s.failure("%v", err)
		}
		if a.url != "" {
			if err := r.fetchArtifact(j.in.soft, j, a, in["github-token"], target); err != nil {
				return s.failure("Unable to download artifact(s): %v", err)
			}
		}
		for _, rel := range a.files {
			root := store.dir
			if a.root != "" {
				root = a.root
			}
			from := filepath.Join(root, a.name, filepath.FromSlash(rel))
			to := filepath.Join(target, filepath.FromSlash(rel))
			if err := j.mkdirAllIn(filepath.Dir(to), 0o755); err != nil {
				return s.failure("%v", err)
			}
			in, err := os.Open(from)
			if err != nil {
				return s.failure("%v", err)
			}
			info, err := in.Stat()
			if err == nil {
				err = j.writeFileIn(to, info.Mode().Perm(), in)
			}
			in.Close()
			if err != nil {
				return s.failure("%v", err)
			}
		}
		s.info("Extracting artifact entry: %s", j.seenPath(target))
	}
	s.info("Artifact download completed successfully.")
	if len(chosen) > 1 || !single {
		s.info("Total of %d artifact(s) downloaded", len(chosen))
	}
	s.outputs.Set("download-path", j.seenPath(dest))
	s.info("Download artifact has finished successfully")
	return event.Success
}
