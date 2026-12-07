package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// LookPathIn finds a program the way a shell would for a process that has this
// environment: in the folders of its PATH, and on Windows with the endings of
// its PATHEXT. A name with a folder in it is taken as it is.
func LookPathIn(program string, env []string) (string, error) {
	if strings.ContainsAny(program, `/\`) && (runtime.GOOS == "windows" || strings.Contains(program, "/")) {
		return exec.LookPath(program)
	}
	get := func(name string) string {
		value := ""
		for _, kv := range env {
			k, v, ok := strings.Cut(kv, "=")
			if ok && (k == name || (runtime.GOOS == "windows" && strings.EqualFold(k, name))) {
				value = v
			}
		}
		return value
	}
	path := get("PATH")
	if path == "" {
		return exec.LookPath(program)
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		pathExt := get("PATHEXT")
		if pathExt == "" {
			pathExt = ".COM;.EXE;.BAT;.CMD"
		}
		if filepath.Ext(program) == "" {
			exts = strings.Split(strings.ToLower(pathExt), ";")
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, program+ext)
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}
