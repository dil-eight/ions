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

func TestOnSystemWindows(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"on: push\njobs:\n  j:\n    runs-on: ubuntu-latest\n",
			"on: push\ndefaults:\n  run:\n    shell: bash\njobs:\n  j:\n    runs-on: windows-latest\n"},
		// Defaults of its own are kept.
		{"on: push\ndefaults:\n  run:\n    shell: sh\njobs:\n  j:\n    runs-on: ubuntu-latest\n",
			"on: push\ndefaults:\n  run:\n    shell: sh\njobs:\n  j:\n    runs-on: windows-latest\n"},
		// A workflow with no job for Ubuntu is left as it is.
		{"on: push\njobs:\n  j:\n    runs-on: windows-latest\n",
			"on: push\njobs:\n  j:\n    runs-on: windows-latest\n"},
	} {
		if got := OnSystem(c.in, "windows-latest"); got != c.want {
			t.Errorf("OnSystem(%q) =\n%s\nwant\n%s", c.in, got, c.want)
		}
	}
}
