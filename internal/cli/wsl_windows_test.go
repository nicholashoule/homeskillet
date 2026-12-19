// Tests of the parts of wsl on Windows that need no WSL: reading a release's
// SHA256SUMS, saying how a copy differs from its clone, telling which clones are
// gone, and refusing a --from file that is not a Linux build.

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChecksum(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	sums := sum + "  homeskillet-linux-amd64\n" + strings.Repeat("cd", 32) + " *homeskillet-linux-arm64\n" +
		"short  homeskillet-darwin-amd64\n" + strings.Repeat("zz", 32) + "  homeskillet-windows-amd64.exe\n"
	for name, want := range map[string]string{
		"homeskillet-linux-amd64":       sum,
		"homeskillet-linux-arm64":       strings.Repeat("cd", 32),
		"homeskillet-darwin-amd64":      "",
		"homeskillet-windows-amd64.exe": "",
		"homeskillet-linux":             "",
	} {
		if got := checksum(sums, name); got != want {
			t.Errorf("checksum(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestExistingCopy checks what status and a dry run say of a copy that differs
// from its clone: how, which files, and what the output after it shows.
func TestExistingCopy(t *testing.T) {
	const copied = "/home/you/.local/share/homeskillet/mirrors/dotfiles-1"
	for _, test := range []struct {
		compared   string
		previewing bool
		want       string
	}{
		{"0 0 0 " + copied, true, ""},
		{"1 1 1 " + copied + "\nadded home/.new\nchanged home/.old name\nremoved home/.gone", false,
			"homeskillet: the copy of C:\\dotfiles in Ubuntu differs from it (1 added, 1 changed, 1 removed); homeskillet wsl link updates it\n" +
				"  added    home/.new\n  changed  home/.old name\n  removed  home/.gone\n"},
		{"3 0 0 " + copied + "\nadded home/.new", true,
			"homeskillet: the copy of C:\\dotfiles in Ubuntu differs from it (3 added, 0 changed, 0 removed); this shows what would happen once it is updated\n" +
				"  added    home/.new\n  and 2 more\n"},
	} {
		var said strings.Builder
		got, differs, err := existingCopy(test.compared, `C:\dotfiles`, "Ubuntu", test.previewing, &said)
		if err != nil || got != copied || differs != (test.want != "") || said.String() != test.want {
			t.Errorf("%q: %q, %v, %v, saying\n%swant\n%s", test.compared, got, differs, err, said.String(), test.want)
		}
	}
	if _, _, err := existingCopy("garbled", `C:\dotfiles`, "Ubuntu", false, new(strings.Builder)); err == nil {
		t.Error("garbled counts accepted")
	}
}

// TestGoneClones checks which copies count as left behind: those whose Windows
// clone is not there although its drive is, and no others.
func TestGoneClones(t *testing.T) {
	unplugged := ""
	for letter := 'Z'; letter > 'C' && unplugged == ""; letter-- {
		if _, err := os.Stat(string(letter) + `:\`); err != nil {
			unplugged = string(letter) + `:\dotfiles`
		}
	}
	there := t.TempDir()
	gone := filepath.Join(there, "moved away", "dotfiles")
	sources := "here-1 " + there + "\n" +
		"gone-2 " + gone + "\r\n" +
		"share-3 \\\\localhost\\nowhere\\dotfiles\n" +
		"unplugged-8 " + unplugged + "\n" +
		"relative-4 dotfiles\n" +
		"../up-5 " + gone + "\n" +
		"bare-6\n" +
		"gone-7 " + gone + "\n"
	if got := goneClones(sources); !slices.Equal(got, []string{"gone-2", "gone-7"}) {
		t.Errorf("got %q", got)
	}
	if got := goneClones(""); got != nil {
		t.Errorf("with no copies: %q", got)
	}
}

func TestReadLinuxBuild(t *testing.T) {
	dir := t.TempDir()
	windows := filepath.Join(dir, "homeskillet.exe")
	if err := os.WriteFile(windows, []byte("MZ\x90\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLinuxBuild(windows); err == nil || !strings.Contains(err.Error(), "not a Linux build") {
		t.Fatalf("Windows build: %v", err)
	}
	linux := filepath.Join(dir, "homeskillet-linux-amd64")
	if err := os.WriteFile(linux, []byte("\x7fELF\x02\x01"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readLinuxBuild(linux); err != nil || len(data) != 6 {
		t.Fatalf("Linux build: %d bytes, %v", len(data), err)
	}
	makeShared(t, linux)
	if _, err := readLinuxBuild(linux); err == nil {
		t.Fatal("a build others can change was read")
	}
}
