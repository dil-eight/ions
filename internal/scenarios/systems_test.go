package scenarios

import "testing"

func TestOnSystem(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"runs-on: ubuntu-latest", "runs-on: macos-latest"},
		{"runs-on: ubuntu-22.04", "runs-on: macos-latest"},
		{"runs-on: [ubuntu-latest]", "runs-on: [macos-latest]"},
		{"runs-on: ${{ 'ubuntu-latest' }}", "runs-on: ${{ 'macos-latest' }}"},
		{`os: '["ubuntu-latest"]'`, `os: '["macos-latest"]'`},
		{"runs-on: windows-latest", "runs-on: windows-latest"},
		{"runs-on: self-hosted", "runs-on: self-hosted"},
	} {
		if got := OnSystem(c.in, "macos-latest"); got != c.want {
			t.Errorf("OnSystem(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
