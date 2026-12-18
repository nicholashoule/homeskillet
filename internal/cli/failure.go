//go:build linux || darwin || windows

// How a failure is shown: in brief, what failed and a hint where the cause is
// one homeskillet recognizes, or whole with --verbose. And the status main
// exits with for one.

package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/nicholashoule/homeskillet/internal/setup"
)

// usageError is an error in the command line itself, whatever the repository
// and the home hold: an unknown command or option, a value an option cannot
// take, or an argument too many or too few. A name that is only not there,
// such as a repository, a file, or a setup step, is not one, as the same
// command line can be right tomorrow.
type usageError struct{ error }

func (e usageError) Unwrap() error { return e.error }

// statusUsage is the exit status for a usageError, as is the convention.
const statusUsage = 2

// ExitStatus returns the status to exit with for err, as Run returned it: 0
// for none, 2 for incorrect use, so that a script can tell its own mistake
// from what it found, and 1 for anything else.
func ExitStatus(err error) int {
	var usage usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usage):
		return statusUsage
	}
	return 1
}

// tracked is a writer that remembers whether a write to it failed.
type tracked struct {
	io.Writer
	failed bool
}

func (w *tracked) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.failed = w.failed || err != nil
	return n, err
}

// failure is an error Run returns, shown for a person. homeskillet's own
// errors already say what to do, sometimes on indented lines after the
// first, such as each issue in a manifest, and those are kept. What is
// dropped in brief is the rest: further errors joined onto the first, as
// when cleaning up after a failure fails too, or a long chain of low-level
// causes. When a cause is one homeskillet recognizes, such as a permission
// it lacks or a step that failed, a hint says what to do. --verbose shows
// the error whole.
type failure struct {
	err     error
	verbose bool
}

func (f failure) Unwrap() error { return f.err }

func (f failure) Error() string {
	text := f.err.Error()
	hint := hintFor(f.err)
	if f.verbose {
		if hint != "" {
			text += "\n  " + hint
		}
		return text
	}
	lines := strings.Split(text, "\n")
	kept := lines[:1]
	omitted := false
	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "  ") {
			kept = append(kept, line)
		} else if line != "" {
			omitted = true
		}
	}
	if hint != "" {
		kept = append(kept, "  "+hint)
	}
	if omitted {
		kept = append(kept, "  run it again with --verbose to see the whole error")
	}
	return strings.Join(kept, "\n")
}

// hintFor returns what to do about err when its cause is one homeskillet
// recognizes, or "". Errors homeskillet words itself carry their own advice
// and get none.
func hintFor(err error) string {
	var step *setup.StepError
	if errors.As(err, &step) {
		again := "run setup again, naming " + step.Step + " to run only it"
		if step.Builtin {
			again = "run " + selfName() + " prepare again"
		} else if len(step.NotReached) > 0 {
			again += "\n  not reached: " + strings.Join(step.NotReached, ", ") + "\n  to go on without " + step.Step + ", run setup again naming those"
		}
		if errors.Is(err, setup.ErrNotFound) {
			return "install the program, or put its directory on PATH, then " + again
		}
		return "its output above says why; fix that, then " + again
	}
	switch {
	case diskFull(err):
		return "the disk is full; free some space, then run it again"
	case errors.Is(err, fs.ErrPermission):
		return "check its owner and permissions; homeskillet runs as you, not as root"
	}
	return ""
}

// PrintError writes err as main shows a failure, after "homeskillet:", in
// red at a terminal where colors are on (see colorFor). A nil w discards it.
func PrintError(w io.Writer, err error) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintln(w, paint(colorFor(w).on, styleError, "homeskillet:"), err) // a failed write of the error has nowhere left to go
}

// warnOpenProfile writes what --allow-open-profile let pass, err from
// trust.AllowOpenProfile, as PrintError writes a failure but after
// "homeskillet: warning:", in yellow, since a check did not stop the command.
func warnOpenProfile(w io.Writer, err error) {
	_, _ = fmt.Fprintln(w, paint(colorFor(w).on, styleAttention, "homeskillet: warning:"), err.Error()+"; going on because of --allow-open-profile") // as for PrintError, a failed write has nowhere left to go
}
