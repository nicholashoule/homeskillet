// A console for tests on Windows (see onTerminal).

package setup

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"unsafe"
)

// inConsole is set in the process onTerminal starts, which has the console.
const inConsole = "HOMESKILLET_TEST_CONSOLE"

// keyEvent is INPUT_RECORD holding a KEY_EVENT_RECORD, one key pressed.
type keyEvent struct {
	eventType, _      uint16
	down              int32
	repeat            uint16
	key, scan, letter uint16
	control           uint32
}

// onTerminal runs test with a terminal, and typed, which types on it. A test
// may run with no console, or with one a person is using, so it runs again in
// a process with a console of its own that has no window.
func onTerminal(t *testing.T, test func(t *testing.T, terminal *os.File, typed func(string))) {
	t.Helper()
	if os.Getenv(inConsole) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v") //nolint:gosec // G204: this test binary
		cmd.Env = append(os.Environ(), inConsole+"=1")
		const createNoWindow = 0x08000000
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("in a console: %v\n%s", err, output)
		}
		return
	}
	terminal, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	writeConsoleInput := kernel32.NewProc("WriteConsoleInputW")
	test(t, terminal, func(text string) {
		events := make([]keyEvent, 0, len(text))
		for _, letter := range text {
			event := keyEvent{eventType: 1, down: 1, repeat: 1, letter: uint16(letter)} //nolint:gosec // G115: the tests type ASCII
			if letter == '\n' {
				event.key, event.letter = 0x0D, '\r' // VK_RETURN
			}
			events = append(events, event)
		}
		var written uint32
		if succeeded, _, err := writeConsoleInput.Call(terminal.Fd(), uintptr(unsafe.Pointer(&events[0])), uintptr(len(events)), uintptr(unsafe.Pointer(&written))); succeeded == 0 { //nolint:gosec // G103: the API reads and writes through these pointers
			t.Errorf("typing %q: %v", text, err)
		}
	})
}
