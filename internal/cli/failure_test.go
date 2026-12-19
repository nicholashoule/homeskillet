//go:build linux || darwin || windows

// Tests of how a failure is shown: in brief, keeping homeskillet's own
// indented lines and adding a hint for causes it recognizes, or whole with
// --verbose.

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicholashoule/homeskillet/internal/config"
	"github.com/nicholashoule/homeskillet/internal/setup"
)

func TestFailure(t *testing.T) {
	joined := errors.Join(errors.New("linking .bashrc: something broke"), errors.New("removing the temporary file: it was busy"))
	for _, test := range []struct {
		name    string
		err     error
		brief   string
		verbose string
	}{
		{"own advice kept", errors.New("manifest: 2 issues\n  files[0]: no source\n  setup[1]: no name"),
			"manifest: 2 issues\n  files[0]: no source\n  setup[1]: no name", ""},
		{"joined error dropped", joined,
			"linking .bashrc: something broke\n  run it again with --verbose to see the whole error",
			"linking .bashrc: something broke\nremoving the temporary file: it was busy"},
		{"failed step", &setup.StepError{Step: "uv", Err: errors.New("exit status 1")},
			"setup step uv: exit status 1\n  its output above says why; fix that, then run setup again, naming uv to run only it", ""},
		{"failed step before others", &setup.StepError{Step: "uv", NotReached: []string{"go", "fonts"}, Err: errors.New("exit status 1")},
			"setup step uv: exit status 1\n  its output above says why; fix that, then run setup again, naming uv to run only it\n" +
				"  not reached: go, fonts\n  to go on without uv, run setup again naming those", ""},
		{"failed built-in step", &setup.StepError{Step: "git", Builtin: true, Err: errors.New("exit status 2")},
			"step git: exit status 2\n  its output above says why; fix that, then run homeskillet prepare again", ""},
		{"program not found", &setup.StepError{Step: "fonts", Err: fmt.Errorf("%q %w", "fc-cache", setup.ErrNotFound)},
			"setup step fonts: \"fc-cache\" not found on PATH\n  install the program, or put its directory on PATH, then run setup again, naming fonts to run only it", ""},
		{"permission", fmt.Errorf("data directory: %w", &fs.PathError{Op: "mkdir", Path: "/home/you/.local/share", Err: fs.ErrPermission}),
			"data directory: mkdir /home/you/.local/share: permission denied\n  check its owner and permissions; homeskillet runs as you, not as root", ""},
		{"nothing recognized", errors.New("'lnk' is not a command; did you mean 'link'?"), "'lnk' is not a command; did you mean 'link'?", ""},
	} {
		if got := (failure{err: test.err}).Error(); got != test.brief {
			t.Errorf("%s, in brief:\n%s\nwant:\n%s", test.name, got, test.brief)
		}
		// Verbose is the whole error, and the hint still.
		want := test.verbose
		if want == "" {
			want = test.err.Error()
		}
		if hint := hintFor(test.err); hint != "" {
			want += "\n  " + hint
		}
		if got := (failure{err: test.err, verbose: true}).Error(); got != want {
			t.Errorf("%s, verbose:\n%s\nwant:\n%s", test.name, got, want)
		}
	}
	// The cause is still there for errors.Is and errors.As.
	var step *setup.StepError
	if f := (failure{err: &setup.StepError{Step: "uv", Err: setup.ErrNotFound}}); !errors.As(f, &step) || !errors.Is(f, setup.ErrNotFound) {
		t.Error("a failure hides its cause")
	}
}

// failingWriter fails every write, as a closed pipe does.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestExitStatus checks that a mistake in the command line exits with 2, and
// what depends on the files there are with 1.
func TestExitStatus(t *testing.T) {
	repo, home := repository(t, "home/.bashrc")
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, config.FileName), []byte(`{"setup": [{"name": "uv", "run": ["true"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		want int
		args []string
	}{
		{0, []string{"check", repo}},
		{0, []string{"link", "--help"}},
		{2, []string{"frobnicate"}},
		{2, []string{"link", repo, "--bogus"}},
		{2, []string{"link", repo, "--home"}},
		{2, []string{"link", repo, "--home", ""}},
		{2, []string{"status", repo, "--force"}},
		{2, []string{"check", repo, "more"}},
		{2, []string{"use"}},
		{2, []string{"self", "frobnicate"}},
		{2, []string{"completion", "fish"}},
		{2, []string{"status", repo, "--home", home, "--platform", "beos"}},
		{2, []string{"init", repo, "--quiet"}},
		{2, []string{"init", repo, "--yes", "--platform", "beos"}},
		{2, []string{"link", filepath.Join(repo, "none"), "--platform", "beos"}},
		{2, []string{"backups", "--home", home, "--older-than", "soon"}},
		{2, []string{"update", "0.3", "--home", home}},
		{2, []string{"wsl", "link", "--bogus"}},
		{1, []string{"link", filepath.Join(repo, "none")}},
		{1, []string{"status", repo, "--home", filepath.Join(home, "none")}},
		{1, []string{"link", repo, "--home", home}},
		{1, []string{"link", repo, "none", "--home", home}},
		{1, []string{"setup", repo, "vu", "--home", home}},
		{1, []string{"use", "v9.9.9", "--home", home}},
	} {
		err := Run(context.Background(), test.args, nil, nil, nil)
		if got := ExitStatus(err); got != test.want {
			t.Errorf("%q: exits with %d, want %d: %v", test.args, got, test.want, err)
		}
	}
	if err := Run(context.Background(), []string{"help"}, nil, failingWriter{}, nil); ExitStatus(err) != 1 {
		t.Errorf("help that cannot be written: %v", err)
	}
	// A setup step that exits with 2 is a failure like any other.
	step := &setup.StepError{Step: "uv", Err: errors.New("exit status 2")}
	if got := ExitStatus(failure{err: step}); got != 1 {
		t.Errorf("a failed step: exits with %d", got)
	}
}

func TestVerboseOption(t *testing.T) {
	// Run presents what fails; --verbose shows it whole, anywhere on the
	// command line, and a view's own report is left alone.
	_, home := repository(t)
	var output bytes.Buffer
	err := Run(context.Background(), []string{"self", "use", "v9.9.9", "--home", home}, strings.NewReader(""), &output, &output)
	var f failure
	if !errors.As(err, &f) || f.verbose {
		t.Errorf("a failure: %#v", err)
	}
	err = Run(context.Background(), []string{"--verbose", "self", "use", "v9.9.9", "--home", home}, strings.NewReader(""), &output, &output)
	if !errors.As(err, &f) || !f.verbose {
		t.Errorf("a failure with --verbose: %#v", err)
	}
	if err := Run(context.Background(), []string{"version"}, nil, &output, &output); err != nil {
		t.Error(err)
	}
	// wsl passes --verbose on to the Linux build it runs.
	inv, err := parse([]string{"wsl", "link", "--verbose"}, new(bytes.Buffer))
	if err != nil || !strings.Contains(strings.Join(inv.wsl.forward, " "), "--verbose") {
		t.Errorf("wsl link --verbose: %+v, %v", inv.wsl, err)
	}
}
