package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/action"
)

// GitHub's API for the artifacts of the run 77 of octo/other, and the
// storage it sends a download to, which must not see the token.
func artifactAPI(t *testing.T) *httptest.Server {
	t.Helper()
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for name, text := range map[string]string{"a.txt": "from another run\n", "sub/b.txt": "deep\n"} {
		f, _ := z.Create(name)
		f.Write([]byte(text))
	}
	z.Close()
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to the storage")
		}
		w.Write(archive.Bytes())
	}))
	t.Cleanup(storage.Close)
	// The storage is another host than the API, as on GitHub.
	storageURL := strings.Replace(storage.URL, "127.0.0.1", "localhost", 1)
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer the-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/octo/other/actions/runs/77/artifacts":
			fmt.Fprintf(w, `{"artifacts": [
				{"id": 5, "name": "bundle", "size_in_bytes": 10, "digest": "sha256:abc", "archive_download_url": "%[1]s/zip/5"},
				{"id": 6, "name": "old", "expired": true, "archive_download_url": "%[1]s/zip/6"},
				{"id": 7, "name": "second", "archive_download_url": "%[1]s/zip/7"}]}`, api.URL)
		case "/zip/5", "/zip/7":
			http.Redirect(w, r, storageURL+"/blob", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)
	return api
}

func TestArtifactsOfAnotherRun(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo mine > mine.txt
      - uses: actions/upload-artifact@v4
        with:
          name: bundle
          path: mine.txt
      # Without a token the run and the repository are not looked at.
      - uses: actions/download-artifact@v4
        with:
          name: bundle
          path: no-token
          run-id: 77
          repository: octo/other
      - run: cat no-token/mine.txt
      - id: down
        uses: actions/download-artifact@v4
        with:
          name: bundle
          path: other
          run-id: 77
          repository: octo/other
          github-token: ${{ secrets.T }}
      - run: cat other/a.txt other/sub/b.txt
      - uses: actions/download-artifact@v4
        with:
          path: all
          run-id: 77
          repository: octo/other
          github-token: ${{ secrets.T }}
      - run: cat all/bundle/a.txt all/second/sub/b.txt; ls all | tr '\n' ' '
      # The run itself, asked for with a token, is not asked of GitHub.
      - uses: actions/download-artifact@v4
        with:
          name: bundle
          path: same
          run-id: ${{ github.run_id }}
          github-token: ${{ secrets.T }}
      - run: cat same/mine.txt
      - uses: actions/download-artifact@v4
        continue-on-error: true
        with:
          name: bundle
          run-id: 78
          repository: octo/other
          github-token: ${{ secrets.T }}
      - uses: actions/download-artifact@v4
        continue-on-error: true
        with:
          name: old
          run-id: 77
          repository: octo/other
          github-token: ${{ secrets.T }}
      - uses: actions/download-artifact@v4
        continue-on-error: true
        with:
          name: bundle
          run-id: 77
          repository: octo/other
          github-token: wrong
`)
	api := artifactAPI(t)
	h.o.Secrets = map[string]string{"T": "the-token"}
	h.o.Actions = &action.Store{Dir: t.TempDir(), APIURL: api.URL}
	r := h.run(context.Background())
	check(t, "steps", r.steps("a"), "success success success success success success success success success success failure>success failure>success failure>success")
	if log := r.lines("a"); strings.Count(log, "\nfrom another run\ndeep\n") != 2 || strings.Count(log, "\nmine\n") != 2 || !strings.Contains(log, "\nbundle second \n") {
		t.Errorf("the log:\n%s", log)
	}
	notes := r.annotations("a")
	for _, want := range []string{
		"error: Unable to download artifact(s): Not Found",
		"error: Unable to download artifact(s): Artifact not found for name: old\n        Please ensure that your artifact is not expired and the artifact was uploaded using a compatible version of toolkit/upload-artifact.",
		"error: Unable to download artifact(s): Unauthorized",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("annotations do not mention %q:\n%s", want, notes)
		}
	}
}
