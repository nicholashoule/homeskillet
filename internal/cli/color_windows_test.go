// A test of colors on a real console, which no buffer can stand in for: help
// goes to one in color.

package cli

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// consoleCommand is set, to the command to run there, in the process
// TestHelpColor starts, which has a console of its own.
const consoleCommand = "HOMESKILLET_TEST_CONSOLE"

// TestHelpColor checks that help is in color at a terminal. Anything put
// between help and the console, such as a writer that watches for errors,
// would turn its colors off (see colorFor). The test may run with no console,
// or with one a person is using, so it runs again in a process with a console
// that has no window.
func TestHelpColor(t *testing.T) {
	if command := os.Getenv(consoleCommand); command != "" {
		helpOnConsole(t, strings.Fields(command))
		return
	}
	for _, command := range []string{"help", "help wsl", "link --help"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelpColor$", "-test.v") //nolint:gosec // G204: this test binary
		cmd.Env = append(os.Environ(), consoleCommand+"="+command, "NO_COLOR=", "TERM=")
		const createNoWindow = 0x08000000
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", command, err, output)
		}
	}
}

// helpOnConsole runs args with this process's console as the output, and
// fails unless some of what is then on the screen has a color of its own.
func helpOnConsole(t *testing.T, args []string) {
	t.Helper()
	console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = console.Close() })
	if choice := colorFor(console); !choice.on {
		t.Skipf("no color on this console: %s", choice.reason)
	}
	readAttributes := syscall.NewLazyDLL("kernel32.dll").NewProc("ReadConsoleOutputAttribute")
	screen := func() []uint16 {
		// From the top left, enough to hold headings and names.
		attributes, read := make([]uint16, 2000), uint32(0)
		if succeeded, _, err := readAttributes.Call(console.Fd(), uintptr(unsafe.Pointer(&attributes[0])), uintptr(len(attributes)), 0, uintptr(unsafe.Pointer(&read))); succeeded == 0 { //nolint:gosec // G103: the API writes through these pointers
			t.Fatal(err)
		}
		return attributes[:read]
	}
	plain := screen()[0]
	if err := Run(context.Background(), args, nil, console, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(screen(), func(attribute uint16) bool { return attribute != plain }) {
		t.Errorf("%q: no color", args)
	}
}
