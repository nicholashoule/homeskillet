//go:build linux || darwin || windows

// Tests of the wsl command's arguments and helpers, and of receiving a copy
// of a repository through the hidden command wsl runs in a distribution.

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nicholashoule/homeskillet/internal/config"
	"github.com/nicholashoule/homeskillet/internal/mirror"
)

func TestParseWSL(t *testing.T) {
	for _, test := range []struct {
		args    []string
		sub     string
		repo    string
		forward []string
		err     string
	}{
		{args: []string{"wsl"}, err: "'wsl' needs a command: install, status, link, unlink, or setup"},
		{args: []string{"wsl", "bogus"}, err: "'wsl bogus' is not a command; 'wsl' takes"},
		{args: []string{"wsl", "install", "--from", "bin/x", "--distribution", "Ubuntu", "--home", "~/scratch"},
			sub: "install", repo: ".", forward: []string{"--home=./scratch"}},
		{args: []string{"wsl", "install", "extra"}, err: "unexpected arguments"},
		{args: []string{"wsl", "link", ".", ".bashrc", "--force"}, sub: "link", repo: ".", forward: []string{"--force", ".bashrc"}},
		{args: []string{"wsl", "link", "~/dotfiles-wsl"}, sub: "link", repo: "~/dotfiles-wsl"},
		{args: []string{"wsl", "status", "/home/you/dotfiles", "--dry-run"}, sub: "status", repo: "/home/you/dotfiles", forward: []string{"--dry-run"}},
		// After setup, a word that is not plainly a path names a step.
		{args: []string{"wsl", "setup", "fonts"}, sub: "setup", repo: ".", forward: []string{"fonts"}},
		{args: []string{"wsl", "setup", "./dotfiles", "fonts", "--yes"}, sub: "setup", repo: "./dotfiles", forward: []string{"--yes", "fonts"}},
		{args: []string{"wsl", "link", ".", "--", "-odd"}, sub: "link", repo: ".", forward: []string{"--", "-odd"}},
		{args: []string{"wsl", "link", "--data-dir", "/tmp/data"}, sub: "link", repo: ".", forward: []string{"--data-dir=/tmp/data"}},
		{args: []string{"wsl", "setup", ".", "--data-dir", "/tmp/data", "--dry-run"}, sub: "setup", repo: ".", forward: []string{"--data-dir=/tmp/data", "--dry-run"}},
		{args: []string{"wsl", "link", "--from", "x"}, err: "--from applies only to wsl install"},
		{args: []string{"wsl", "link", "--prefix", "x"}, err: "--prefix applies only to wsl install"},
		{args: []string{"wsl", "install", "--require-attestation", "--quiet"}, sub: "install", repo: ".", forward: []string{"--quiet"}},
		{args: []string{"wsl", "link", "--require-attestation"}, err: "--require-attestation applies only to wsl install"},
		{args: []string{"wsl", "link", "--dry-run=yes"}, err: "--dry-run takes true or false, not \"yes\""},
		{args: []string{"wsl", "install", "--from", "x", "--require-attestation"}, err: "not a build --from names"},
		{args: []string{"wsl", "install", "--require-attestation", "--from", "x"}, err: "not a build --from names"},
		{args: []string{"wsl", "link", "--repo", "x"}, err: "name the repository after the command"},
		{args: []string{"wsl", "link", "--home"}, err: "needs a value"},
		{args: []string{"wsl", "link", "--home="}, err: "--home is empty"},
		{args: []string{"wsl", "link", "--bogus"}, err: "unknown option --bogus"},
		{args: []string{"wsl", "link", "--distribution", "-x"}, err: "--distribution must name a distribution"},
		{args: []string{"wsl", "link", ""}, err: "an argument is empty"},
	} {
		inv, err := parse(test.args, new(bytes.Buffer))
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) {
				t.Errorf("%q: got %v, want %q", test.args, err, test.err)
			}
			continue
		}
		if err != nil || inv.command != "wsl" || inv.sub != test.sub || inv.repo != test.repo || !slices.Equal(inv.wsl.forward, test.forward) {
			t.Errorf("%q: got %s %s %q %q, %v", test.args, inv.command, inv.sub, inv.repo, inv.wsl.forward, err)
		}
	}
	inv, err := parse([]string{"wsl", "install", "--from", "bin/x", "--distribution", "Ubuntu", "--dry-run", "--allow-root"}, new(bytes.Buffer))
	if err != nil || inv.wsl.from != "bin/x" || inv.wsl.distribution != "Ubuntu" || !inv.dryRun || !inv.root {
		t.Fatalf("wsl's own options: %+v, %v", inv, err)
	}
	// Each way of writing true or false that other commands take.
	for value, want := range map[string]bool{"1": true, "t": true, "TRUE": true, "true": true, "0": false, "false": false} {
		inv, err := parse([]string{"wsl", "install", "--require-attestation=" + value, "--dry-run=" + value}, new(bytes.Buffer))
		if err != nil || inv.requireAttestation != want || inv.dryRun != want {
			t.Errorf("=%s: required %v, dry run %v, %v", value, inv.requireAttestation, inv.dryRun, err)
		}
	}
	if inv, err = parse([]string{"wsl", "setup", ".", "--data-dir", "/tmp/data"}, new(bytes.Buffer)); err != nil || inv.data != "/tmp/data" {
		t.Fatalf("setup's data directory, for the copy and the record: %q, %v", inv.data, err)
	}
}

func TestWSLHelpers(t *testing.T) {
	for p, want := range map[string]string{"~": ".", "~/x": "./x", "/home/you/x": "/home/you/x"} {
		if got := inDistribution(p); got != want || !linuxPath(p) {
			t.Errorf("inDistribution(%q) = %q, want %q", p, got, want)
		}
	}
	for _, p := range []string{".", "dotfiles", `C:\dotfiles`, "~user/x"} {
		if linuxPath(p) {
			t.Errorf("%q taken for a path in the distribution", p)
		}
	}
	for home, want := range map[string]string{"": ".local/bin/homeskillet", "/tmp/h": "/tmp/h/.local/bin/homeskillet", "./scratch": "scratch/.local/bin/homeskillet"} {
		if got := linuxCommand(home); got != want {
			t.Errorf("linuxCommand(%q) = %q, want %q", home, got, want)
		}
	}
	a, b := mirrorName(filepath.FromSlash("/Users/you/dotfiles-windows")), mirrorName(filepath.FromSlash("/Users/you/src/dotfiles-windows"))
	if !strings.HasPrefix(a, "dotfiles-windows-") || a == b || a != mirrorName(filepath.FromSlash("/users/YOU/dotfiles-windows")) {
		t.Errorf("mirror names %q and %q", a, b)
	}
	if name := mirrorName(filepath.FromSlash("/Users/you/My Dotfiles!")); !strings.HasPrefix(name, "my-dotfiles--") {
		t.Errorf("unsafe characters kept: %q", name)
	}
	if v := versionOf("homeskillet v0.2.0\n  commit: abc\n"); v != "v0.2.0" {
		t.Errorf("versionOf: %q", v)
	}
	for v, want := range map[string]bool{"v0.2.0": true, "v0.2.0-rc.1": false, "v0.1.2-0.20261026184039-6b31e005a8b2+dirty": false, "devel": false} {
		if release(v) != want {
			t.Errorf("release(%q) = %v", v, !want)
		}
	}
}

// TestUnchangedProgram checks which of self install's lines say that the version
// was there already, and where.
func TestUnchangedProgram(t *testing.T) {
	const program = "/home/you/.local/share/homeskillet/versions/v0.7.0/homeskillet"
	for output, want := range map[string]string{
		"unchanged\tv0.7.0\t" + program + "\ncurrent\tlatest\n": program,
		"unchanged\tv0.7.0\t" + program + "\r\n":                program,
		"installed\tv0.7.0\t" + program + "\nlatest\tv0.7.0\n":  "",
		"unchanged\tv0.7.0\talready installed\n":                "",
		"":                                                      "",
	} {
		if got := unchangedProgram(output); got != want {
			t.Errorf("%q: %q, want %q", output, got, want)
		}
	}
}

// TestInstallNotes checks what wsl install shows of self install's output:
// the line about which version runs is left out, as wsl install chooses that
// itself, and the note about PATH no longer claims a directory is missing,
// since wsl.exe's PATH is not a shell's.
func TestInstallNotes(t *testing.T) {
	bin := "/home/you/.local/bin"
	installed := "installed\tv0.2.0\n" +
		"note\tv0.2.0+dirty still runs because it is latest; homeskillet self use v0.2.0 runs v0.2.0\n" +
		fmt.Sprintf(notOnPathLine, bin, "add it in your shell startup file") +
		"note\tsomething else\n"
	want := "installed\tv0.2.0\n" +
		"note\tif a new shell in Ubuntu cannot run homeskillet, add " + bin + " to PATH in your shell startup file\n" +
		"note\tsomething else\n"
	asked := ""
	if got := installNotes(installed, "Ubuntu", func(dir string) bool { asked = dir; return false }); got != want || asked != bin {
		t.Errorf("installNotes, asking about %q:\n%s\nwant:\n%s", asked, got, want)
	}
	want = "installed\tv0.2.0\nnote\tsomething else\n"
	if got := installNotes(installed, "Ubuntu", func(string) bool { return true }); got != want {
		t.Errorf("installNotes with the directory on PATH:\n%s\nwant:\n%s", got, want)
	}
	for output, has := range map[string]bool{
		bin + ":/usr/bin\n":                         true,
		"Welcome back\n/usr/bin:" + bin + "\nbye\n": true,
		"/usr/bin:" + bin + "/more:/x" + bin + "\n": false,
		"add " + bin + " to PATH\n/usr/bin:/bin\n":  false,
		"": false,
	} {
		if hasDirectory(output, bin) != has {
			t.Errorf("hasDirectory(%q) = %v", output, !has)
		}
	}
	for _, line := range []string{"note\t is not on PATH; x", "note\t/x is on PATH", "installed\t/x is not on PATH; x"} {
		if dir, missing := missingFromPath(line); missing {
			t.Errorf("missingFromPath(%q) = %q", line, dir)
		}
	}
}

// TestWindowsBuildRecord runs the hidden command wsl install records the
// Windows build through, as wsl install runs it in a distribution, and reads
// the record back as homeskillet wsl does there.
func TestWindowsBuildRecord(t *testing.T) {
	_, home := repository(t)
	data := filepath.Join(home, ".local", "share", "homeskillet")
	if _, err := readWindowsBuild(data); err == nil || !strings.Contains(err.Error(), "run homeskillet wsl install from Windows") {
		t.Fatalf("with no record: %v", err)
	}
	windows, seen := `C:\Users\you\.local\bin\homeskillet.exe`, "/mnt/c/Users/you/.local/bin/homeskillet.exe"
	record := func(args ...string) error {
		return Run(context.Background(), append([]string{windowsBuildCommand}, args...), nil, new(bytes.Buffer), new(bytes.Buffer))
	}
	if err := record(windows, seen, "--home", home); err != nil {
		t.Fatal(err)
	}
	if build, err := readWindowsBuild(data); err != nil || build != (windowsBuild{Windows: windows, Path: seen}) {
		t.Fatalf("read back: %+v, %v", build, err)
	}
	for _, args := range [][]string{
		{windows},
		{windows, "relative/homeskillet.exe", "--home", home},
		{windows, "/mnt/c/Users/you/homeskillet", "--home", home},
		{`C:\Users\you\homeskillet`, seen, "--home", home},
		{windows, "/mnt/c/bad\x1b[2K.exe", "--home", home},
		{windows, seen, "--home", home, "--force"},
	} {
		if err := record(args...); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
	if err := os.WriteFile(filepath.Join(data, windowsBuildFile), []byte(`{"windows":"x","path":"y"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readWindowsBuild(data); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("with a damaged record: %v", err)
	}
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"~": home, "~/dotfiles": filepath.Join(home, "dotfiles"), "~user/x": "~user/x", "x~": "x~", "./~": "./~"}
	if runtime.GOOS == "windows" {
		cases[`~\dotfiles`] = filepath.Join(home, "dotfiles")
	}
	for path, want := range cases {
		if got, err := expandHome(path); err != nil || got != want {
			t.Errorf("expandHome(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
}

// TestPreview checks that the hidden command a dry run uses when the clone and
// its copy differ shows exactly what a dry run on the copy shows once it is
// updated, for links and for a step whose inputs changed, and changes nothing.
func TestPreview(t *testing.T) {
	requireSymlinks(t)
	repo, home := repository(t, "home/.changed", "home/.kept", "home/.removed", "packages.txt")
	manifest := config.Manifest{Setup: []config.Step{{Name: "packages", Run: config.Commands{touchCommand("ran")}, Inputs: []string{"packages.txt"}}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(config.FileName, string(data))
	run := func(args ...string) string {
		t.Helper()
		var stream, output bytes.Buffer
		if args[0] == mirrorCommand {
			if err := mirror.Send(context.Background(), &stream, repo); err != nil {
				t.Fatal(err)
			}
		}
		if err := Run(context.Background(), append(args, "--home", home), &stream, &output, &output); err != nil {
			t.Fatalf("%q: %v\n%s", args, err, output.String())
		}
		return output.String()
	}
	copied := strings.TrimPrefix(strings.TrimSpace(run(mirrorCommand, "update", "dotfiles-1")), "new ")
	run("link", copied)
	run("setup", copied, "--yes")

	if err := os.Remove(filepath.Join(repo, "home", ".removed")); err != nil {
		t.Fatal(err)
	}
	write("home/.changed", "changed\n")
	write("home/.new", "new\n")
	write("packages.txt", "jq\n")
	compared := run(mirrorCommand, "compare", "dotfiles-1")
	if want := "1 2 1 " + copied + "\nchanged home/.changed\nadded home/.new\nchanged packages.txt\nremoved home/.removed\n"; compared != want {
		t.Fatalf("compare:\n%swant:\n%s", compared, want)
	}

	temporary := strings.TrimSpace(run(mirrorCommand, "temporary", "dotfiles-1"))
	defer os.RemoveAll(filepath.Dir(temporary)) //nolint:errcheck // a temporary directory the test made
	commands := [][]string{{"link", "--dry-run"}, {"link", ".new", "--dry-run"}, {"link", "home/.new", "--dry-run"}, {"unlink", "--dry-run"}, {"setup", "--dry-run"}}
	on := func(repo string, command []string) []string {
		return append([]string{command[0], repo}, command[1:]...)
	}
	var previews []string
	for _, command := range commands {
		previews = append(previews, run(append([]string{previewCommand, copied}, on(temporary, command)...)...))
	}
	if !strings.Contains(previews[0], "missing\t"+filepath.Join(home, ".new")+" -> "+filepath.Join(copied, "home", ".new")+"\n") ||
		!strings.Contains(previews[0], "orphaned\t"+filepath.Join(home, ".removed")) || !strings.Contains(previews[4], "pending\tpackages") {
		t.Errorf("link preview:\n%s\nsetup preview:\n%s", previews[0], previews[4])
	}
	if after := run(mirrorCommand, "compare", "dotfiles-1"); after != compared {
		t.Fatalf("a preview changed the copy:\n%s", after)
	}
	run(mirrorCommand, "update", "dotfiles-1")
	for i, command := range commands {
		if got := run(on(copied, command)...); got != previews[i] {
			t.Errorf("%q: the preview showed\n%s\nand the updated copy\n%s", command, previews[i], got)
		}
	}

	for _, args := range [][]string{
		{},
		{copied},
		{copied, "link", temporary},
		{copied, "link", "--dry-run"},
		{copied, "status", temporary, "--dry-run"},
		{"relative", "link", temporary, "--dry-run"},
		{copied + "\x1b[2K", "link", temporary, "--dry-run"},
	} {
		if _, err := parsePreview(args); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

// TestMovedClone links a copy of a Windows clone, as wsl does in a
// distribution, then a copy of the same clone under another name, as after it
// moved, through movedCommand, which says the first one's clone is gone. The
// links to the first are relinked or unlinked, and the copy itself is left, and
// named once nothing leads to it.
func TestMovedClone(t *testing.T) {
	requireSymlinks(t)
	const before, after = `C:\before`, `C:\after`
	repo, home := repository(t, "home/.one", "home/.two")
	run := func(args ...string) (string, string, error) {
		t.Helper()
		var stream, output, diagnostics bytes.Buffer
		if slices.Contains(args, "update") || slices.Contains(args, "temporary") {
			if err := mirror.Send(context.Background(), &stream, repo); err != nil {
				t.Fatal(err)
			}
		}
		err := Run(context.Background(), append(args, "--home", home), &stream, &output, &diagnostics)
		return output.String(), diagnostics.String(), err
	}
	must := func(args ...string) (string, string) {
		t.Helper()
		output, diagnostics, err := run(args...)
		if err != nil {
			t.Fatalf("%q: %v\n%s%s", args, err, output, diagnostics)
		}
		return output, diagnostics
	}
	update := func(name, clone string) string {
		t.Helper()
		output, _ := must(mirrorCommand, "update", name, clone)
		return strings.TrimSpace(output[strings.LastIndex(output, " ")+1:])
	}
	sources := func(want string) {
		t.Helper()
		if got, _ := must(mirrorCommand, "sources"); got != want {
			t.Fatalf("sources: %q, want %q", got, want)
		}
	}
	sources("")
	old := update("r-1", before)
	// A copy nothing leads to is not listed: whether its clone is gone changes
	// nothing.
	sources("")
	must("link", old)
	sources("r-1 " + before + "\n")

	copied := update("r-2", after)
	if output, _, err := run("status", copied); err == nil || strings.Count(output, "conflict\t") != 2 {
		t.Fatalf("status with nothing said of the old copy: %v\n%s", err, output)
	}
	relinked := func(output string) bool {
		return strings.Count(output, "relink\t") == 2 && strings.Contains(output, filepath.Join(copied, "home", ".one")+"\n")
	}
	temporary, _ := must(mirrorCommand, "temporary", "r-2")
	temporary = strings.TrimSpace(temporary)
	defer os.RemoveAll(filepath.Dir(temporary)) //nolint:errcheck // a temporary directory the test made
	for _, args := range [][]string{
		{movedCommand, "r-1", "status", copied},
		{movedCommand, "r-0,r-1", "link", copied, "--dry-run"},
		{movedCommand, "r-1", previewCommand, copied, "link", temporary, "--dry-run"},
	} {
		if output, diagnostics := must(args...); !relinked(output) || diagnostics != "" {
			t.Errorf("%q:\n%s%s", args, output, diagnostics)
		}
	}

	// One file at a time, the old copy is named only once its last link went.
	if output, diagnostics := must(movedCommand, "r-1", "link", copied, ".one"); !strings.HasPrefix(output, "linked\t") || diagnostics != "" {
		t.Fatalf("linking one file:\n%s%s", output, diagnostics)
	}
	sources("r-1 " + before + "\nr-2 " + after + "\n")
	left := "homeskillet: no link leads to the old copy of " + before + " now; homeskillet leaves it, and you can delete it: " + displayPath(old) + "\n"
	if _, diagnostics := must(movedCommand, "r-1", "link", copied); diagnostics != left {
		t.Fatalf("linking the rest said %q, want %q", diagnostics, left)
	}
	sources("r-2 " + after + "\n")
	if destination, err := os.Readlink(filepath.Join(home, ".two")); err != nil || destination != filepath.Join(copied, "home", ".two") {
		t.Fatalf("linked to %q, %v", destination, err)
	}

	// Back at the first place, unlinking removes the links to the second copy.
	if output, diagnostics := must(movedCommand, "r-2", "unlink", old, "--quiet"); output != "" || diagnostics != "" {
		t.Fatalf("unlink --quiet:\n%s%s", output, diagnostics)
	}
	if _, err := os.Lstat(filepath.Join(home, ".one")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("not unlinked: %v", err)
	}
	sources("")
	for _, place := range []string{old, copied} {
		if _, err := os.Stat(filepath.Join(place, "home", ".one")); err != nil {
			t.Errorf("a copy was changed: %v", err)
		}
	}

	for _, args := range [][]string{
		{},
		{"r-1"},
		{"r-1", "link"},
		{"", "link", copied},
		{"../r-1", "link", copied},
		{"r-1,", "link", copied},
		{"r-1", "setup", copied},
		{"r-1", "check", copied},
		{"r-1", mirrorCommand, "sources"},
	} {
		if _, err := parseMoved(args); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

// TestStaleCopyInUse checks what is said of an old copy something still uses: a
// link the clone has no file for now is named, also by status, and a copy
// another home sharing the data directory is linked to is never called free to
// delete.
func TestStaleCopyInUse(t *testing.T) {
	requireSymlinks(t)
	repo, home := repository(t, "home/.one", "home/.two")
	data := filepath.Join(home, ".local", "share", "homeskillet")
	second := filepath.Join(home, "second")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(home string, args ...string) string {
		t.Helper()
		var stream, output, diagnostics bytes.Buffer
		if args[0] == mirrorCommand {
			if err := mirror.Send(context.Background(), &stream, repo); err != nil {
				t.Fatal(err)
			}
		}
		if err := Run(context.Background(), append(args, "--home", home, "--data-dir", data), &stream, &output, &diagnostics); err != nil {
			t.Fatalf("%q: %v\n%s%s", args, err, output.String(), diagnostics.String())
		}
		return diagnostics.String()
	}
	old, copied := filepath.Join(data, mirrorsDir, "r-1"), filepath.Join(data, mirrorsDir, "r-2")
	run(home, mirrorCommand, "update", "r-1", `C:\before`)
	run(home, "link", old)
	run(second, "link", old)
	if err := os.Remove(filepath.Join(repo, "home", ".two")); err != nil {
		t.Fatal(err)
	}
	run(home, mirrorCommand, "update", "r-2", `C:\after`)

	two := filepath.Join(home, ".two")
	left := "homeskillet: these links lead to the old copy of C:\\before, and this repository has no file for them; remove any you do not need:\n" +
		"  " + displayPath(two) + "\n"
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"status", copied}, left},
		{[]string{"link", copied, "--dry-run"}, left},
		{[]string{"link", copied, ".one"}, ""},
		{[]string{"status", copied, "--quiet"}, ""},
		{[]string{"status", copied}, left},
	} {
		if got := run(home, append([]string{movedCommand, "r-1"}, test.args...)...); got != test.want {
			t.Errorf("%q said %q, want %q", test.args, got, test.want)
		}
	}
	if err := os.Remove(two); err != nil {
		t.Fatal(err)
	}
	if got := run(home, movedCommand, "r-1", "link", copied); strings.Contains(got, "delete") {
		t.Fatalf("with the second home linked to it: %q", got)
	}
	if err := os.Remove(filepath.Join(second, ".two")); err != nil {
		t.Fatal(err)
	}
	if got := run(second, movedCommand, "r-1", "link", copied); !strings.Contains(got, "you can delete it: "+displayPath(old)+"\n") {
		t.Fatalf("with no link left in either home: %q", got)
	}
}

// TestReceiveMirror runs the hidden command a distribution receives a copy
// through, as wsl runs it there: update writes the copy into the data
// directory, compare reports how a stream differs from it and changes
// nothing, and temporary writes a copy of its own.
func TestReceiveMirror(t *testing.T) {
	repo, home := repository(t, "home/wsl/.bashrc", "bootstrap.json")
	send := func() *bytes.Buffer {
		var b bytes.Buffer
		if err := mirror.Send(context.Background(), &b, repo); err != nil {
			t.Fatal(err)
		}
		return &b
	}
	receive := func(mode string, operands ...string) string {
		t.Helper()
		var output bytes.Buffer
		args := append(append([]string{mirrorCommand, mode, "dotfiles-1"}, operands...), "--home", home)
		if err := Run(context.Background(), args, send(), &output, new(bytes.Buffer)); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		return strings.TrimSpace(output.String())
	}
	if got := receive("compare"); got != "none" {
		t.Fatalf("compare with no copy: %q", got)
	}
	copied := filepath.Join(home, ".local", "share", "homeskillet", mirrorsDir, "dotfiles-1")
	source := `C:\Users\you\dotfiles`
	if got := receive("update", source); got != "new "+copied {
		t.Fatalf("first update: %q, want the new copy at %q", got, copied)
	}
	if data, err := os.ReadFile(filepath.Join(copied, "home", "wsl", ".bashrc")); err != nil || string(data) != "config\n" {
		t.Fatalf("copied file: %q, %v", data, err)
	}
	if got := receive("compare"); got != "0 0 0 "+copied {
		t.Fatalf("compare with the copy: %q", got)
	}
	if got := receive("update", source); got != "0 0 0 "+copied {
		t.Fatalf("update with nothing new: %q", got)
	}
	// The copy says whose it is, for the Linux build's header.
	if note := describeCopy(invocation{}, home, copied); !strings.HasPrefix(note, source+", updated ") ||
		!strings.HasSuffix(note, "homeskillet wsl link updates it from Windows") {
		t.Fatalf("describeCopy: %q", note)
	}
	if note := describeCopy(invocation{}, home, repo); note != "" {
		t.Fatalf("describeCopy of a repository that is no copy: %q", note)
	}
	temporary := receive("temporary")
	defer os.RemoveAll(filepath.Dir(temporary)) //nolint:errcheck // a temporary directory the test made
	if !strings.HasPrefix(filepath.Base(filepath.Dir(temporary)), "homeskillet-mirror-") {
		t.Fatalf("temporary copy at %q", temporary)
	}
	for _, args := range [][]string{
		{mirrorCommand, "update"},
		{mirrorCommand, "erase", "x"},
		{mirrorCommand, "sources", "x"},
		{mirrorCommand, "update", "x", "--force"},
		{mirrorCommand, "compare", "x", `C:\source`},
		{mirrorCommand, "update", "x", "bad\x1b[2Ksource"},
	} {
		if err := Run(context.Background(), args, send(), new(bytes.Buffer), new(bytes.Buffer)); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

// TestHomeNamesTheClone names the home as the repository, and then none, where
// what is linked into it is homeskillet's copy of a Windows clone. Linking the
// copy would bring no change across, so the advice names the clone, for wsl;
// for a command wsl does not have, and for any other repository, it names what
// is linked.
func TestHomeNamesTheClone(t *testing.T) {
	requireSymlinks(t)
	repo, home := repository(t, "home/.vimrc")
	copied := filepath.Join(home, ".local", "share", "homeskillet", mirrorsDir, "dotfiles-1")
	if err := os.MkdirAll(filepath.Join(copied, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copied, "home", ".bashrc"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke("link", copied, home); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	advice := func(args ...string) string {
		t.Helper()
		err := Run(context.Background(), append(args, "--home", home), nil, new(bytes.Buffer), new(bytes.Buffer))
		if !errors.Is(err, config.ErrNothingToManage) {
			t.Fatalf("%q: %v", args, err)
		}
		return err.Error()
	}
	// Without a record of its clone, the copy is all there is to name.
	asCopy := "homeskillet link " + shellWord(copied)
	if got := advice("link", home); !strings.Contains(got, asCopy) {
		t.Errorf("a copy of no known clone: %q, want %q", got, asCopy)
	}
	record := `{"source":"C:\\Users\\you\\dot files","updated":"2026-01-02T03:04:05Z"}`
	if err := os.WriteFile(copied+".json", []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	clone := `'C:\Users\you\dot files'`
	for _, command := range []string{"status", "link", "unlink", "setup"} {
		if got, want := advice(command, home), "    homeskillet wsl "+command+" "+clone; !strings.Contains(got, want) || strings.Contains(got, mirrorsDir) {
			t.Errorf("%s: %q, want %q and not the copy", command, got, want)
		}
	}
	data := filepath.Dir(filepath.Dir(copied))
	if got, want := commandsNaming(invocation{command: "check"}, data, []string{copied}), "homeskillet check "+shellWord(copied); !strings.Contains(got, want) {
		t.Errorf("check, which wsl does not have: %q, want %q", got, want)
	}
	if _, err := invoke("link", repo, home); err != nil {
		t.Fatal(err)
	}
	got := advice("link")
	for _, want := range []string{"several repositories", "    homeskillet link " + shellWord(repo), "    homeskillet wsl link " + clone} {
		if !strings.Contains(got, want) {
			t.Errorf("a clone's copy and another repository: %q, want %q", got, want)
		}
	}
}

// TestWindowsWord quotes paths as Windows names them so that bash and
// PowerShell read each alike, and where no word does that, as bash reads it.
func TestWindowsWord(t *testing.T) {
	for _, test := range []struct{ path, want string }{
		{`C:\Users\you\dot files`, `'C:\Users\you\dot files'`},
		{"C:\\Users\\you\\$x`y", "'C:\\Users\\you\\$x`y'"},
		{`\\server\share\dotfiles`, `'\\server\share\dotfiles'`},
		// A quote ends either single-quoted string, so double quotes it is.
		{`C:\Users\O'Brien\dot files`, `"C:\Users\O'Brien\dot files"`},
		{"C:\\Users\\O\u2019Brien\\dotfiles", "\"C:\\Users\\O\u2019Brien\\dotfiles\""},
		// Each of these reads differently in double quotes in one of them.
		{`C:\Users\O'Brien\$x`, `'C:\Users\O'\''Brien\$x'`},
		{`C:\Users\O'Brien!`, `'C:\Users\O'\''Brien!'`},
		{`\\server\O'Brien`, `'\\server\O'\''Brien'`},
		{"C:\\Users\\O\u2019Brien\\\u201cdotfiles\u201d", "'C:\\Users\\O\u2019Brien\\\u201cdotfiles\u201d'"},
		{"C:\\Users\\you\x1b[2J", displayPath("C:\\Users\\you\x1b[2J")},
	} {
		if got := windowsWord(test.path); got != test.want {
			t.Errorf("windowsWord(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}
