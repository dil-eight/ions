package runner

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// artifactsOf asks GitHub for the artifacts of a run of a repository, by
// name. Of several with one name the newest counts. The token goes to the
// API of GitHub and nowhere else.
func (r *run) artifactsOf(ctx context.Context, repository, runID, token string) (map[string]*artifact, error) {
	store := r.store()
	if store.Offline {
		return nil, errors.New("ions is offline, and the artifacts of another run are on GitHub")
	}
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("Invalid repository: '%s'. Must be in format owner/repo", repository)
	}
	items := map[string]*artifact{}
	for page := 1; ; page++ {
		address := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%s/artifacts?per_page=100&page=%d",
			store.API(), url.PathEscape(owner), url.PathEscape(name), url.PathEscape(runID), page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := store.HTTP().Do(req)
		if err != nil {
			return nil, err
		}
		var list struct {
			Artifacts []struct {
				ID      int    `json:"id"`
				Name    string `json:"name"`
				Size    int64  `json:"size_in_bytes"`
				Digest  string `json:"digest"`
				URL     string `json:"archive_download_url"`
				Expired bool   `json:"expired"`
			} `json:"artifacts"`
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			// The words of the status are what the action reports.
			return nil, errors.New(http.StatusText(resp.StatusCode))
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&list)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, a := range list.Artifacts {
			if old := items[a.Name]; a.Expired || old != nil && old.id > a.ID {
				continue
			}
			items[a.Name] = &artifact{id: a.ID, name: a.Name, size: a.Size, digest: strings.TrimPrefix(a.Digest, "sha256:"), url: a.URL}
		}
		if len(list.Artifacts) < 100 {
			return items, nil
		}
	}
}

// fetchArtifact downloads the archive of an artifact of another run and
// unpacks it into a folder.
func (r *run) fetchArtifact(ctx context.Context, a *artifact, token, target string) error {
	store := r.store()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
	if err != nil {
		return err
	}
	// GitHub answers with the address of the archive in its storage; the
	// token is for the API only, and the client does not carry it along.
	if strings.HasPrefix(a.url, store.API()+"/") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := store.HTTP().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(http.StatusText(resp.StatusCode))
	}
	file, err := os.CreateTemp(r.temp, "artifact-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	size, err := io.Copy(file, resp.Body)
	if err != nil {
		return err
	}
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return err
	}
	for _, f := range archive.File {
		rel := filepath.FromSlash(f.Name)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("the archive of %s holds a path outside it: %s", a.name, f.Name)
		}
		to := filepath.Join(target, rel)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := unzipFile(f, to); err != nil {
			return err
		}
	}
	return nil
}

func unzipFile(f *zip.File, to string) error {
	from, err := f.Open()
	if err != nil {
		return err
	}
	defer from.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, from); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
