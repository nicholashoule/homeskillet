// A pseudoterminal for tests on Linux (see onTerminal).

package setup

import (
	"os"
	"strconv"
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
	number, unlocked := int32(0), int32(0)
	request(t, master, syscall.TIOCGPTN, &number)
	request(t, master, syscall.TIOCSPTLCK, &unlocked)
	terminal, err := os.OpenFile("/dev/pts/"+strconv.Itoa(int(number)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudoterminals: %v", err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	test(t, terminal, func(text string) {
		if _, err := master.WriteString(text); err != nil {
			t.Error(err)
			return
		}
		// The kernel hands what was typed over on its own time, and reports
		// only whole lines as waiting, so text without one gets a moment.
		for range 100 {
			waiting := int32(0)
			if request(t, terminal, syscall.TIOCINQ, &waiting); waiting > 0 {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
}

// request makes one ioctl request of file, which reads or writes value.
func request(t *testing.T, file *os.File, number uintptr, value *int32) {
	t.Helper()
	connection, err := file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var failed syscall.Errno
	if err := connection.Control(func(fd uintptr) {
		_, _, failed = syscall.Syscall(syscall.SYS_IOCTL, fd, number, uintptr(unsafe.Pointer(value))) //nolint:gosec // G103: the request reads or writes through this pointer
	}); err != nil || failed != 0 {
		t.Fatalf("ioctl %#x: %v, %v", number, err, failed)
	}
}
