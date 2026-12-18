// Discarding what was typed before a question, on Windows.

package setup

import (
	"fmt"
	"os"
	"syscall"
)

var flushConsoleInputBuffer = kernel32.NewProc("FlushConsoleInputBuffer")

// discardTyped discards what was typed on file, when it is a console, and has
// not been read. Anything else, such as a pipe or NUL, keeps what it holds, so
// answers a script sends all count.
func discardTyped(file *os.File) error {
	console := syscall.Handle(file.Fd())
	var mode uint32
	if syscall.GetConsoleMode(console, &mode) != nil {
		return nil //nolint:nilerr // not a console, as GetConsoleMode alone accepts one
	}
	if succeeded, _, err := flushConsoleInputBuffer.Call(uintptr(console)); succeeded == 0 {
		return fmt.Errorf("discarding what was typed before the question: %w", err)
	}
	return nil
}
