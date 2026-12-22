package expr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// followLinksOption as the first argument of hashFiles makes it walk into
// folders behind symbolic links.
const followLinksOption = "--follow-symbolic-links"

// fnHashFiles is hashFiles: one SHA-256 over the SHA-256 of every file the
// patterns match in the workspace, and "" when they match none.
func fnHashFiles(c *Context, args []Value) (Value, error) {
	if c.Workspace == "" {
		return nil, errors.New("hashFiles cannot be used here: there is no workspace")
	}
	follow := false
	var lines []string
	for i, arg := range args {
		s := ToString(arg)
		if i == 0 && strings.HasPrefix(s, "--") {
			if !strings.EqualFold(s, followLinksOption) {
				return nil, fmt.Errorf("hashFiles: invalid glob option %s, available option: '%s'", s, followLinksOption)
			}
			follow = true
			continue
		}
		lines = append(lines, strings.Split(s, "\n")...)
	}
	files, err := matchFiles(c.Workspace, lines, follow)
	if err != nil {
		return nil, fmt.Errorf("hashFiles: %v", err)
	}
	if len(files) == 0 {
		return "", nil
	}
	all := sha256.New()
	for _, name := range files {
		sum, err := hashFile(c, name)
		if err != nil {
			return nil, fmt.Errorf("hashFiles: %v", err)
		}
		all.Write(sum)
	}
	return hex.EncodeToString(all.Sum(nil)), nil
}

func hashFile(c *Context, name string) ([]byte, error) {
	var f io.ReadCloser
	var err error
	if c.Open != nil {
		f, err = c.Open(name)
	} else {
		f, err = os.Open(name)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// A glob pattern matches files, folders or both.
const (
	matchFile = 1 << iota
	matchFolder
	matchAll = matchFile | matchFolder
)

// globSegment is one part of a pattern between slashes.
type globSegment struct {
	// literal is the name the segment stands for, when isLiteral.
	literal   string
	isLiteral bool
	// glob is the segment in the syntax of path.Match, when it is neither a
	// literal nor **.
	glob string
	// anyDepth is **: any number of folders, none included.
	anyDepth bool
}

func (s globSegment) matches(name string) bool {
	if runtime.GOOS == "windows" {
		// The file system of Windows ignores case, and so does the glob of
		// GitHub's runner there (fidelity-hashfiles-case.yml).
		name = strings.ToLower(name)
		s.literal, s.glob = strings.ToLower(s.literal), strings.ToLower(s.glob)
	}
	if s.isLiteral {
		return s.literal == name
	}
	ok, err := path.Match(s.glob, name)
	return err == nil && ok
}

type globPattern struct {
	negate   bool
	kind     int // what it matches: matchAll, or matchFolder when written with a trailing slash
	segments []globSegment
}

// searchPath is the folder or file the pattern can be looked for in: its
// leading segments that are plain names.
func (p globPattern) searchPath() string {
	var names []string
	for _, s := range p.segments {
		if !s.isLiteral {
			break
		}
		names = append(names, s.literal)
	}
	return joinSegments(names)
}

func (p globPattern) match(name []string) int {
	if matchSegments(p.segments, name) {
		return p.kind
	}
	return 0
}

func matchSegments(pattern []globSegment, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0].anyDepth {
			for skip := 0; skip <= len(name); skip++ {
				if matchSegments(pattern[1:], name[skip:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 || !pattern[0].matches(name[0]) {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

// splitPath gives the segments of an absolute path. The first one is what
// comes before the first slash: nothing, or a drive.
func splitPath(p string) []string {
	return strings.Split(strings.TrimSuffix(filepath.ToSlash(p), "/"), "/")
}

func joinSegments(names []string) string {
	p := strings.Join(names, "/")
	if len(names) == 1 {
		p += "/"
	}
	return filepath.FromSlash(p)
}

// literalSegment gives the name a segment stands for when it holds no
// wildcard. A set of one character, such as [a], is that character.
func literalSegment(seg string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c == '\\' && i+1 < len(seg):
			i++
			b.WriteByte(seg[i])
			continue
		case c == '*' || c == '?':
			return "", false
		case c == '[' && i+1 < len(seg):
			set, end := "", -1
			for j := i + 1; j < len(seg); j++ {
				if seg[j] == '\\' && j+1 < len(seg) {
					j++
					set += string(seg[j])
					continue
				}
				if seg[j] == ']' {
					end = j
					break
				}
				set += string(seg[j])
			}
			if end >= 0 {
				if len(set) > 1 {
					return "", false
				}
				if set != "" {
					b.WriteString(set)
					i = end
					continue
				}
			}
		}
		b.WriteByte(c)
	}
	return b.String(), true
}

// matchSyntax rewrites a segment for path.Match: [!x] becomes [^x], and a
// bracket that never closes becomes an ordinary character.
func matchSyntax(seg string) string {
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c == '\\' && i+1 < len(seg):
			b.WriteByte(c)
			i++
			b.WriteByte(seg[i])
		case c == '[':
			end := -1
			for j := i + 1; j < len(seg); j++ {
				if seg[j] == '\\' {
					j++
					continue
				}
				// A ] right after the opening is a member of the set.
				if seg[j] == ']' && j > i+1 {
					end = j
					break
				}
			}
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			set := seg[i+1 : end]
			if strings.HasPrefix(set, "!") {
				set = "^" + set[1:]
			}
			b.WriteString("[" + set + "]")
			i = end
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// parsePatterns reads the lines given to hashFiles. Empty lines and lines
// that start with # are skipped, a ! in front takes away what the lines
// before matched, and a pattern that names a folder also matches all that is
// in it.
func parsePatterns(workspace string, lines []string) ([]globPattern, error) {
	base := splitPath(workspace)
	var patterns []globPattern
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		p := globPattern{kind: matchAll}
		for strings.HasPrefix(text, "!") {
			p.negate = !p.negate
			text = strings.TrimSpace(text[1:])
		}
		if text == "" {
			return nil, fmt.Errorf("invalid pattern '%s': it is empty", strings.TrimSpace(line))
		}
		if filepath.Separator == '\\' {
			// On Windows a backslash parts folders and escapes nothing.
			text = strings.ReplaceAll(text, `\`, "/")
		}
		if strings.HasSuffix(text, "/") {
			p.kind = matchFolder
		}

		var names []string
		for _, name := range strings.Split(text, "/") {
			if name != "" {
				names = append(names, name)
			}
		}
		prefix := base
		switch {
		case len(names) > 0 && filepath.VolumeName(names[0]) == names[0] && names[0] != "":
			// A path with its drive, on Windows.
			prefix, names = names[:1], names[1:]
		case strings.HasPrefix(text, "/"):
			// From the root: of the drive of the workspace, where there
			// are drives.
			prefix = base[:1]
		case len(names) > 0 && names[0] == "~":
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			prefix, names = splitPath(home), names[1:]
		case len(names) > 0 && names[0] == ".":
			names = names[1:]
		}
		for _, name := range prefix {
			p.segments = append(p.segments, globSegment{literal: name, isLiteral: true})
		}
		for _, name := range names {
			seg := globSegment{}
			switch literal, ok := literalSegment(name); {
			case name == "**":
				seg.anyDepth = true
			case ok && (literal == "." || literal == ".."):
				return nil, fmt.Errorf("invalid pattern '%s': relative pathing '.' and '..' is not allowed", text)
			case ok:
				seg.literal, seg.isLiteral = literal, true
			default:
				seg.glob = matchSyntax(name)
			}
			p.segments = append(p.segments, seg)
		}
		patterns = append(patterns, p)

		// What is inside a matched folder is matched too.
		if last := p.segments[len(p.segments)-1]; p.kind == matchFolder || !last.anyDepth {
			inside := globPattern{negate: p.negate, kind: matchAll}
			inside.segments = append(inside.segments, p.segments...)
			inside.segments = append(inside.segments, globSegment{glob: "*"}, globSegment{anyDepth: true})
			patterns = append(patterns, inside)
		}
	}
	return patterns, nil
}

// searchPaths gives the places to walk, in the order of the patterns, leaving
// out the ones inside another.
func searchPaths(patterns []globPattern) []string {
	state := map[string]string{}
	for _, p := range patterns {
		if !p.negate {
			state[p.searchPath()] = "candidate"
		}
	}
	var paths []string
	for _, p := range patterns {
		if p.negate {
			continue
		}
		sp := p.searchPath()
		if state[sp] == "included" {
			continue
		}
		inside := false
		for dir, parent := sp, filepath.Dir(sp); parent != dir; dir, parent = parent, filepath.Dir(parent) {
			if state[parent] != "" {
				inside = true
				break
			}
		}
		if !inside {
			paths = append(paths, sp)
			state[sp] = "included"
		}
	}
	return paths
}

// matchFiles lists the files in the workspace that the patterns match, in
// the order hashFiles reads them: the search paths in the order of their
// patterns, each walked depth first with the names in a folder sorted.
// Folders and what lies outside the workspace are left out.
func matchFiles(workspace string, lines []string, follow bool) ([]string, error) {
	return glob(workspace, lines, follow, false)
}

// MatchFiles lists the files that glob patterns match, the way the actions
// that take paths read them (upload-artifact, cache): patterns are relative
// to the workspace, ! takes away, and a pattern for a folder takes what is in
// it. With outside, files beyond the workspace are listed too, for patterns
// such as ~/.cache.
func MatchFiles(workspace string, lines []string, follow, outside bool) ([]string, error) {
	return glob(workspace, lines, follow, outside)
}

func glob(workspace string, lines []string, follow, outside bool) ([]string, error) {
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	patterns, err := parsePatterns(workspace, lines)
	if err != nil {
		return nil, err
	}

	kindOf := func(name string) int {
		segments, kind := splitPath(name), 0
		for _, p := range patterns {
			if p.negate {
				kind &^= p.match(segments)
			} else {
				kind |= p.match(segments)
			}
		}
		return kind
	}

	var files []string
	var visit func(name string, chain []string) error
	visit = func(name string, chain []string) error {
		stat := os.Lstat
		if follow {
			stat = os.Stat
		}
		info, err := stat(name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // a search path that is not there, or a broken link
			}
			return err
		}
		if !info.IsDir() {
			if kindOf(name)&matchFile != 0 {
				files = append(files, name)
			}
			return nil
		}
		if follow {
			// Never walk into a folder from inside itself.
			realName, err := filepath.EvalSymlinks(name)
			if err != nil {
				return err
			}
			for _, seen := range chain {
				if seen == realName {
					return nil
				}
			}
			chain = append(chain[:len(chain):len(chain)], realName)
		}
		entries, err := os.ReadDir(name) // sorted by name
		if err != nil {
			return err
		}
		if runtime.GOOS == "windows" {
			// GitHub's runner on Windows sorts the names of a folder without
			// case (fidelity-on-windows.yml): a.txt before Z.txt.
			sort.SliceStable(entries, func(i, j int) bool {
				return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
			})
		}
		for _, entry := range entries {
			if err := visit(filepath.Join(name, entry.Name()), chain); err != nil {
				return err
			}
		}
		return nil
	}
	for _, sp := range searchPaths(patterns) {
		if err := visit(sp, nil); err != nil {
			return nil, err
		}
	}

	inside := files[:0]
	for _, name := range files {
		if !outside && !strings.HasPrefix(name, workspace+string(filepath.Separator)) {
			continue
		}
		// A matched link may lead to a folder, which has nothing to hash.
		info, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			inside = append(inside, name)
		}
	}
	return inside, nil
}
