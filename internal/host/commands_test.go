package host

import (
	"reflect"
	"testing"
)

func TestParseCommand(t *testing.T) {
	cases := []struct {
		line string
		want *Command
	}{
		{"plain output", nil},
		{"::error::Something broke", &Command{Name: "error", Message: "Something broke"}},
		{"::warning file=app.js,line=1,col=5,endColumn=7,title=A title::Missing semicolon", &Command{
			Name:    "warning",
			Props:   map[string]string{"file": "app.js", "line": "1", "col": "5", "endColumn": "7", "title": "A title"},
			Message: "Missing semicolon",
		}},
		{"::notice::", &Command{Name: "notice"}},
		{"##[set-output name=time;]07:22:19 GMT", &Command{Name: "set-output", Props: map[string]string{"name": "time"}, Message: "07:22:19 GMT"}},
		{"##[save-state name=a;other=b;]v", &Command{Name: "save-state", Props: map[string]string{"name": "a", "other": "b"}, Message: "v"}},
		{"##[no end", nil},
		{"::group::My title", &Command{Name: "group", Message: "My title"}},
		{"::endgroup::", &Command{Name: "endgroup"}},
		{"::add-mask::s3cret", &Command{Name: "add-mask", Message: "s3cret"}},
		{"::set-output name=key::the value", &Command{Name: "set-output", Props: map[string]string{"name": "key"}, Message: "the value"}},
		// The name is read without regard to case, and a line may be indented.
		{"   ::ERROR::loud", &Command{Name: "error", Message: "loud"}},
		// Escapes: %25 %0D %0A everywhere, %3A and %2C in properties.
		{"::error::50%25 done%0Anext%0D", &Command{Name: "error", Message: "50% done\nnext\r"}},
		{"::error file=a%3Ab%2Cc,title=x%25y::m", &Command{Name: "error", Props: map[string]string{"file": "a:b,c", "title": "x%y"}, Message: "m"}},
		{"::error::a::b", &Command{Name: "error", Message: "a::b"}},
		// A property without = or without a value is dropped.
		{"::error file,line=,col=3::m", &Command{Name: "error", Props: map[string]string{"col": "3"}, Message: "m"}},
		// Not commands.
		{"::", nil},
		{"::error", nil},
		{":: error::m", nil},
		{"text ::error::m", nil},
		{"::::m", nil},
	}
	for _, c := range cases {
		got := ParseCommand(c.line)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseCommand(%q) = %+v, want %+v", c.line, got, c.want)
		}
	}
}

func TestParseEnvFile(t *testing.T) {
	cases := []struct {
		name, content string
		want          []Pair
	}{
		{"empty", "", nil},
		{"simple", "A=1\nB=two words\n", []Pair{{"A", "1"}, {"B", "two words"}}},
		{"the value may hold = and be empty", "A=b=c\nB=\n", []Pair{{"A", "b=c"}, {"B", ""}}},
		{"no newline at the end", "A=1", []Pair{{"A", "1"}}},
		{"windows line ends", "A=1\r\nB=2\r\n", []Pair{{"A", "1"}, {"B", "2"}}},
		{"empty lines are skipped", "\nA=1\n\n\nB=2\n", []Pair{{"A", "1"}, {"B", "2"}}},
		{"heredoc", "TEXT<<EOF\nline one\n\nline = three\nEOF\nB=2\n", []Pair{{"TEXT", "line one\n\nline = three"}, {"B", "2"}}},
		{"an empty heredoc", "TEXT<<EOF\nEOF\n", []Pair{{"TEXT", ""}}},
		{"the first of = and << decides", "A=x<<y\nB<<E=F\nv\nE=F\n", []Pair{{"A", "x<<y"}, {"B", "v"}}},
		{"a later value comes later", "A=1\nA=2\n", []Pair{{"A", "1"}, {"A", "2"}}},
	}
	for _, c := range cases {
		got, err := ParseEnvFile(c.content)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestParseEnvFileErrors(t *testing.T) {
	for name, content := range map[string]string{
		"no = and no <<":         "JUST_A_NAME\n",
		"no name":                "=value\n",
		"no name in a heredoc":   "<<EOF\nx\nEOF\n",
		"no delimiter":           "A<<\nx\n",
		"the heredoc never ends": "A<<EOF\nx\n",
	} {
		if _, err := ParseEnvFile(content); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParsePathFile(t *testing.T) {
	got := ParsePathFile("/a/bin\n\n/b c/bin\r\n")
	if !reflect.DeepEqual(got, []string{"/a/bin", "/b c/bin"}) {
		t.Errorf("ParsePathFile = %q", got)
	}
}

func TestMasker(t *testing.T) {
	m := NewMasker("s3cret", "", "two\nlines", "ab")
	cases := []struct {
		line   string
		want   string
		masked bool
	}{
		{"nothing here", "nothing here", false},
		{"the s3cret is s3cret", "the *** is ***", true},
		{"two", "***", true},
		{"lines and ab", "*** and ***", true},
	}
	for _, c := range cases {
		got, masked := m.Mask(c.line)
		if got != c.want || masked != c.masked {
			t.Errorf("Mask(%q) = %q, %v; want %q, %v", c.line, got, masked, c.want, c.masked)
		}
	}

	m.Add("later")
	if got, _ := m.Mask("sooner or later"); got != "sooner or ***" {
		t.Errorf("after Add: %q", got)
	}
	// The longest value wins where two overlap.
	m.Add("s3cret-and-more")
	if got, _ := m.Mask("x s3cret-and-more y"); got != "x *** y" {
		t.Errorf("overlap: %q", got)
	}
	if !m.Holds("it is later now") || m.Holds("clean") {
		t.Error("Holds")
	}
}
