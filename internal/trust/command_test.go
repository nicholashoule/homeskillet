//go:build linux || darwin

package trust

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// TestCheckCommand checks that a program found on PATH is resolved, and refused
// when another user could change it or swap it, or a directory it is in, for
// another.
func TestCheckCommand(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	links, programs := filepath.Join(root, "links"), filepath.Join(root, "programs")
	program, link := filepath.Join(programs, "tool-1.0"), filepath.Join(links, "tool")
	for _, dir := range []string{links, programs} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(program, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	mode := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	// Not left to the umask.
	mode(filepath.Dir(root), 0o755)
	mode(root, 0o755)
	if got, err := CheckCommand(link); err != nil || got != program {
		t.Fatalf("got %q, %v, want %q", got, err, program)
	}
	// Who can change the link does not matter: where it led is what runs.
	mode(links, 0o777)
	if got, err := CheckCommand(link); err != nil || got != program {
		t.Errorf("through a link in a shared directory: %q, %v", got, err)
	}
	for _, shared := range []string{program, programs, root} {
		mode(shared, 0o777)
		if _, err := CheckCommand(link); err == nil || !strings.HasPrefix(err.Error(), shared+": ") {
			t.Errorf("%s writable by others: %v", shared, err)
		}
		mode(shared, 0o755)
	}
	for _, path := range []string{"tool", filepath.Join(links, "none"), programs} {
		if got, err := CheckCommand(path); err == nil {
			t.Errorf("%s accepted as %s", path, got)
		}
	}
	// Homebrew lets macOS's administrators, who can become root, write to its
	// directories; nobody else's group may.
	info, err := os.Stat(programs)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		group uint32
		mode  os.FileMode
		want  bool
	}{{macOSAdmin, 0o775, runtime.GOOS == "darwin"}, {macOSAdmin, 0o777, false}, {12345, 0o775, false}, {12345, 0o755, true}} {
		if err := checkCommandDir(programs, grouped{info, test.group, test.mode}); (err == nil) != test.want {
			t.Errorf("group %d, mode %o: %v", test.group, test.mode, err)
		}
	}
}

// grouped is the information of a directory of the user's, with another group
// and mode.
type grouped struct {
	os.FileInfo
	group uint32
	mode  os.FileMode
}

func (g grouped) Mode() os.FileMode { return os.ModeDir | g.mode }

func (g grouped) Sys() any { return &syscall.Stat_t{Uid: uint32(os.Geteuid()), Gid: g.group} } //nolint:gosec // G115: a user ID is not negative
