package action

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Store keeps the actions it has downloaded. An action at a commit never
// changes, so it is kept for good; a tag or a branch is asked about on every
// run, which costs nothing when it has not moved.
type Store struct {
	// Dir is the folder of the cache.
	Dir string
	// APIURL is the API of GitHub; "" means https://api.github.com.
	APIURL string
	// Token is sent to APIURL, and nowhere else.
	Token string
	// Client is used for all requests; nil means one with a time limit.
	Client *http.Client
	// Offline says never to ask the network: only what is in the cache.
	Offline bool
	// NodeURL is where Node is downloaded from; "" means
	// https://nodejs.org/dist. NodeBinary, when set, is the program that
	// runs JavaScript actions whatever they ask for.
	NodeURL, NodeBinary string
	// AlpineNodeRepo is the repository on GitHub whose releases hold the
	// builds of Node for Alpine that GitHub's runner has; "" means
	// actions/alpine_nodejs.
	AlpineNodeRepo string
	// MuslNodeURL is where Node for Linux with musl is downloaded from; ""
	// means https://unofficial-builds.nodejs.org/download/release.
	MuslNodeURL string

	// lookPath finds a program on PATH; nil means exec.LookPath.
	lookPath func(string) (string, error)

	mu    sync.Mutex
	locks map[string]*sync.Mutex
	// fresh are the notes of the builds of Node downloaded ahead of the
	// steps that use them, by program.
	fresh map[string]string
}

// Fetched is an action in the cache.
type Fetched struct {
	// Dir is the folder of the action, which holds its action.yml.
	Dir string
	// Root is the folder of the repository.
	Root string
	// SHA is the commit.
	SHA string
	// Note is set when the action was not what GitHub has now, for example
	// because GitHub could not be reached.
	Note string
}

var fullSHA = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

func (s *Store) api() string {
	if s.APIURL != "" {
		return strings.TrimSuffix(s.APIURL, "/")
	}
	return "https://api.github.com"
}

// API gives the address of GitHub's API, and HTTP the client that asks it.
func (s *Store) API() string        { return s.api() }
func (s *Store) HTTP() *http.Client { return s.client() }

func (s *Store) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// lock gives the lock of a name, so that two jobs asking for the same action
// download it once.
func (s *Store) lock(name string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	if s.locks[name] == nil {
		s.locks[name] = &sync.Mutex{}
	}
	return s.locks[name]
}

// Fetch makes sure the action a Remote ref names is in the cache, and says
// where.
func (s *Store) Fetch(ctx context.Context, ref Ref) (Fetched, error) {
	if ref.Kind != Remote {
		return Fetched{}, fmt.Errorf("%s is not an action on GitHub", ref.Raw)
	}
	if s.Dir == "" {
		return Fetched{}, errors.New("there is no folder for the cache of actions")
	}
	key := strings.ToLower(ref.Owner + "/" + ref.Repo)
	l := s.lock(key)
	l.Lock()
	defer l.Unlock()

	sha, note, err := s.resolve(ctx, ref)
	if err != nil {
		return Fetched{}, err
	}
	root := filepath.Join(s.Dir, "actions", filepath.FromSlash(key), sha)
	if _, err := os.Stat(filepath.Join(root, ".ions-complete")); err != nil {
		if s.Offline {
			return Fetched{}, fmt.Errorf("The action %s is not in the cache, and ions is offline.", ref.Raw)
		}
		if err := s.download(ctx, ref, sha, root); err != nil {
			return Fetched{}, fmt.Errorf("Unable to download the action %s: %v", ref.Raw, err)
		}
	}
	dir := root
	if ref.Path != "" {
		dir = filepath.Join(root, filepath.FromSlash(ref.Path))
		if !within(root, dir) {
			return Fetched{}, fmt.Errorf("The path of %s leaves the repository.", ref.Raw)
		}
	}
	return Fetched{Dir: dir, Root: root, SHA: sha, Note: note}, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// remembered is what the cache knows about a tag or a branch.
type remembered struct {
	SHA  string `json:"sha"`
	ETag string `json:"etag"`
}

// resolve finds the commit of a version. For a tag or a branch it asks
// GitHub, with the ETag of the last answer, so that an unchanged one is a
// reply that costs no rate limit.
func (s *Store) resolve(ctx context.Context, ref Ref) (sha, note string, err error) {
	if fullSHA.MatchString(ref.Version) {
		return strings.ToLower(ref.Version), "", nil
	}
	file := filepath.Join(s.Dir, "refs", strings.ToLower(ref.Owner), strings.ToLower(ref.Repo), sanitize(ref.Version)+".json")
	var known remembered
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &known)
	}
	cached := func(why string) (string, string, error) {
		if known.SHA == "" {
			return "", "", fmt.Errorf("Unable to resolve the action %s: %s", ref.Raw, why)
		}
		return known.SHA, fmt.Sprintf("%s is kept from an earlier run (%s)", ref.Raw, why), nil
	}
	if s.Offline {
		return cached("ions is offline")
	}

	req, err := http.NewRequestWithContext(ctx, "GET", s.api()+"/repos/"+url.PathEscape(ref.Owner)+"/"+url.PathEscape(ref.Repo)+"/commits/"+escapePath(ref.Version), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	req.Header.Set("User-Agent", "ions")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	if known.ETag != "" {
		req.Header.Set("If-None-Match", known.ETag)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return cached("GitHub could not be reached")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && known.SHA != "":
		return known.SHA, "", nil
	case resp.StatusCode == http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if err != nil {
			return cached("GitHub could not be reached")
		}
		sha := strings.ToLower(strings.TrimSpace(string(body)))
		if !fullSHA.MatchString(sha) {
			return "", "", fmt.Errorf("Unable to resolve the action %s: GitHub answered with something that is not a commit.", ref.Raw)
		}
		data, _ := json.Marshal(remembered{SHA: sha, ETag: resp.Header.Get("ETag")})
		if os.MkdirAll(filepath.Dir(file), 0o755) == nil {
			_ = writeFileAtomic(file, data)
		}
		return sha, "", nil
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusUnprocessableEntity:
		return "", "", fmt.Errorf("Unable to resolve the action %s: the repository or the version was not found, or it is private and there is no token.", ref.Raw)
	}
	return cached(fmt.Sprintf("GitHub answered %s", resp.Status))
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + "." + randomName()
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func randomName() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// download gets the archive of a commit and unpacks it into root.
func (s *Store) download(ctx context.Context, ref Ref, sha, root string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.api()+"/repos/"+url.PathEscape(ref.Owner)+"/"+url.PathEscape(ref.Repo)+"/tarball/"+sha, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ions")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s", resp.Status)
	}

	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(parent, ".tmp-"+randomName())
	defer os.RemoveAll(tmp)
	if err := untar(resp.Body, tmp); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, ".ions-complete"), []byte(sha+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, root); err != nil {
		if _, statErr := os.Stat(filepath.Join(root, ".ions-complete")); statErr == nil {
			return nil // another run of ions got there first
		}
		return err
	}
	return nil
}

// untar unpacks a .tar.gz into dir, without the folder all its files are in.
func untar(r io.Reader, dir string) error {
	return untarFrom(r, dir, true)
}

// untarFrom unpacks a .tar.gz into dir; with strip, without the folder all
// its files are in.
func untarFrom(r io.Reader, dir string, strip bool) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(filepath.ToSlash(h.Name), "./")
		if i := strings.Index(name, "/"); !strip {
			// The files are named from the folder itself.
		} else if i >= 0 {
			name = name[i+1:]
		} else {
			continue // the folder itself, or the header of the archive
		}
		if name == "" || name == "." {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if !within(dir, target) {
			return fmt.Errorf("the archive holds a file outside the folder: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if mode == 0o755 {
				// A program may be run at once, and from a container that
				// has the folder mounted: it must be whole there too.
				if err := f.Sync(); err != nil {
					f.Close()
					return err
				}
			}
			if err := f.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Only a link that stays inside the folder, and not where links
			// need a privilege.
			if runtime.GOOS == "windows" || filepath.IsAbs(h.Linkname) {
				continue
			}
			if !within(dir, filepath.Join(filepath.Dir(target), h.Linkname)) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Symlink(h.Linkname, target)
		}
	}
}
