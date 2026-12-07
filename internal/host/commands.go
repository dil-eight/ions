// Package host runs the script of a run step on this machine and reads what
// the script tells the runner: workflow commands in its output and the files
// behind GITHUB_ENV, GITHUB_OUTPUT, GITHUB_PATH and GITHUB_STEP_SUMMARY.
package host

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
)

// Command is a workflow command from a line of output, such as
// "::error file=a.go,line=3::Something broke".
type Command struct {
	// Name is in lower case.
	Name    string
	Props   map[string]string
	Message string
}

// ParseCommand reads a line of output as a workflow command. It gives nil
// for a line that is not one. It also reads the older form that old versions
// of @actions/core print, "##[set-output name=time;]value", which GitHub's
// runner still acts on.
func ParseCommand(line string) *Command {
	line = strings.TrimLeft(line, " \t")
	var head, message, separator string
	switch {
	case strings.HasPrefix(line, "::"):
		end := strings.Index(line[2:], "::")
		if end < 0 {
			return nil
		}
		head, message, separator = line[2:2+end], line[2+end+2:], ","
	case strings.HasPrefix(line, "##["):
		end := strings.Index(line[3:], "]")
		if end < 0 {
			return nil
		}
		head, message, separator = line[3:3+end], line[3+end+1:], ";"
	default:
		return nil
	}
	// The name ends at the first space, so ":: error::" has none.
	name, props, _ := strings.Cut(head, " ")
	if name == "" {
		return nil
	}
	c := &Command{Name: strings.ToLower(name), Message: unescape(message, false)}
	for _, prop := range strings.Split(props, separator) {
		key, value, ok := strings.Cut(strings.TrimSpace(prop), "=")
		if !ok || key == "" || value == "" {
			continue
		}
		if c.Props == nil {
			c.Props = map[string]string{}
		}
		c.Props[key] = unescape(value, true)
	}
	return c
}

func unescape(s string, property bool) string {
	if !strings.Contains(s, "%") {
		return s
	}
	pairs := []string{"%0D", "\r", "%0d", "\r", "%0A", "\n", "%0a", "\n"}
	if property {
		pairs = append(pairs, "%3A", ":", "%3a", ":", "%2C", ",", "%2c", ",")
	}
	// %25 comes last so that "%250A" stays the text "%0A".
	pairs = append(pairs, "%25", "%")
	return strings.NewReplacer(pairs...).Replace(s)
}

// Pair is a name with its value.
type Pair struct {
	Name, Value string
}

// ParseEnvFile reads what a step wrote to GITHUB_ENV or GITHUB_OUTPUT: lines
// of NAME=value, and values of several lines as
//
//	NAME<<DELIMITER
//	...
//	DELIMITER
func ParseEnvFile(content string) ([]Pair, error) {
	var pairs []Pair
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			continue
		}
		eq, here := strings.Index(line, "="), strings.Index(line, "<<")
		switch {
		case eq >= 0 && (here < 0 || eq < here):
			if eq == 0 {
				return nil, fmt.Errorf("invalid format '%s': the name must not be empty", line)
			}
			pairs = append(pairs, Pair{line[:eq], line[eq+1:]})
		case here >= 0:
			name, delimiter := line[:here], line[here+2:]
			if name == "" || delimiter == "" {
				return nil, fmt.Errorf("invalid format '%s': the name and the delimiter must not be empty", line)
			}
			var value []string
			closed := false
			for i++; i < len(lines); i++ {
				if lines[i] == delimiter {
					closed = true
					break
				}
				value = append(value, lines[i])
			}
			if !closed {
				return nil, fmt.Errorf("invalid value: the matching delimiter '%s' was not found", delimiter)
			}
			pairs = append(pairs, Pair{name, strings.Join(value, "\n")})
		default:
			return nil, fmt.Errorf("invalid format '%s'", line)
		}
	}
	return pairs, nil
}

// ParsePathFile reads what a step wrote to GITHUB_PATH: a folder per line.
func ParsePathFile(content string) []string {
	var paths []string
	for _, line := range strings.Split(content, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			paths = append(paths, line)
		}
	}
	return paths
}

// Masker replaces secret values in output with ***.
type Masker struct {
	mu     sync.RWMutex
	values []string // longest first
}

// NewMasker makes a masker for these values. A value of several lines is
// masked line by line, and empty values are left out.
func NewMasker(values ...string) *Masker {
	m := &Masker{}
	for _, v := range values {
		m.Add(v)
	}
	return m
}

// Add makes the masker replace one more value.
func (m *Masker) Add(value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		known := false
		for _, v := range m.values {
			known = known || v == line
		}
		if !known {
			m.values = append(m.values, line)
		}
	}
	sort.SliceStable(m.values, func(i, j int) bool {
		return len(m.values[i]) > len(m.values[j])
	})
}

// Mask replaces every secret value in a line and says whether it found one.
func (m *Masker) Mask(line string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	masked := false
	for _, v := range m.values {
		if strings.Contains(line, v) {
			line = strings.ReplaceAll(line, v, "***")
			masked = true
		}
	}
	return line, masked
}

// Holds reports whether a text holds a secret value.
func (m *Masker) Holds(text string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.values {
		if strings.Contains(text, v) {
			return true
		}
	}
	return false
}

// DecodeText reads a file a step wrote for the runner. PowerShell on Windows
// writes such files as UTF-16 or with a mark in front; this gives the text
// either way.
func DecodeText(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		return string(data[3:])
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		big := data[0] == 0xFE
		data = data[2:]
		units := make([]uint16, 0, len(data)/2)
		for i := 0; i+1 < len(data); i += 2 {
			if big {
				units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
			} else {
				units = append(units, uint16(data[i+1])<<8|uint16(data[i]))
			}
		}
		return string(utf16.Decode(units))
	}
	return string(data)
}
