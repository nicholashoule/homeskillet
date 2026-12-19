// A pseudoterminal for tests on macOS (see onTerminal).

package setup

import (
	"bytes"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// onTerminal runs test with a terminal, and typed, which types on it and
// returns once the terminal holds what was typed.
func onTerminal(t *testing.T, test func(t *testing.T, terminal *os.File, typed func(string))) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudoterminals: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	var name [128]byte // the size TIOCPTYGNAME writes
	for _, request := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK, syscall.TIOCPTYGNAME} {
		if _, _, failed := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), request, uintptr(unsafe.Pointer(&name))); failed != 0 { //nolint:gosec // G103: TIOCPTYGNAME writes the name through this pointer
			t.Skipf("no pseudoterminals: ioctl %#x: %v", request, failed)
		}
	}
	path, _, _ := bytes.Cut(name[:], []byte{0})
	terminal, err := os.OpenFile(string(path), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudoterminals: %v", err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	test(t, terminal, func(text string) {
		if _, err := master.WriteString(text); err != nil {
			t.Error(err)
		}
		time.Sleep(50 * time.Millisecond) // for the kernel to hand it over
	})
}
