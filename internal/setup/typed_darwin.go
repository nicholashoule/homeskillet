// The request that discards a terminal's unread input on macOS (see
// discardTyped).

package setup

import (
	"syscall"
	"unsafe"
)

// flushInput asks the kernel to discard the unread input of the terminal fd,
// as tcflush does in C.
func flushInput(fd uintptr) {
	reading := int32(1)                                                                                    // FREAD: the input alone, not output still to be shown
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCFLUSH, uintptr(unsafe.Pointer(&reading))) //nolint:gosec // G103: the request reads which side to discard through this pointer
}
