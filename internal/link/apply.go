//go:build linux || darwin || windows

// Carrying out plans that Prepare has checked: making the missing symlinks for
// link, and removing for unlink only the symlinks that point where homeskillet
// pointed them.

package link

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Create removes every Orphaned link and links every Missing and Relink target
// to its source, writing one line per change to log, which may be nil to
// discard the lines. It refuses to start if any plan is blocked, so a caller
// cannot apply part of a set of entries that failed its checks. Callers then
// record the result with Save.
//
// A failed write to log stops Create with that error. The link it describes
// already exists, and rerunning finishes the rest, but a run that cannot report
// what it changed should not claim success.
func Create(plans []Plan, log io.Writer) error {
	log = orDiscard(log)
	if Blocked(plans) {
		return ErrBlocked
	}
	if err := removeOrphans(plans, log); err != nil {
		return err
	}
	for _, plan := range plans {
		if plan.State != Missing && plan.State != Relink {
			continue
		}
		// New parent directories are private. GnuPG warns unless ~/.gnupg is
		// 0700, ~/.ssh is expected to be, and no dotfile directory needs to be
		// listable by other users. Existing directories are left as they are.
		if err := os.MkdirAll(filepath.Dir(plan.Target), 0o700); err != nil {
			return err
		}
		// os.Symlink never replaces an existing file, so a target created after
		// Prepare ran makes this fail rather than be overwritten. The link
		// stores the absolute source path, so it stays valid wherever the
		// homeskillet binary is moved or rebuilt.
		symlink := os.Symlink
		if plan.State == Relink {
			symlink = relink
		}
		if err := symlink(plan.Source, plan.Target); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(log, "linked\t%s -> %s\n", plan.Target, plan.Source); err != nil {
			return err
		}
	}
	return nil
}

// relink points target, a link Prepare found to be homeskillet's own, at
// source. A link to a stale copy still works (see PrepareFrom), so it is put
// back should making the new one fail.
func relink(source, target string) error {
	old, err := os.Readlink(target)
	if err != nil {
		return err
	}
	if err := unlink(target); err != nil {
		return err
	}
	if err := os.Symlink(source, target); err != nil {
		return errors.Join(err, os.Symlink(old, target))
	}
	return nil
}

// Remove deletes every Linked, Relink, and Orphaned target and reports each
// Conflict as skipped, writing one line per target to log, which may be nil.
// Conflicts do not block it: it only deletes symlinks that point at their own
// source, so whatever else occupies a target is left alone while the other
// entries are still removed. A failed write to log stops it, as in Create.
// Callers then record the result with Save.
func Remove(plans []Plan, log io.Writer) error {
	log = orDiscard(log)
	for _, plan := range plans {
		var line string
		switch plan.State {
		case Linked, Relink, Orphaned:
			if err := unlink(plan.Target); err != nil {
				return err
			}
			line = "unlinked\t" + plan.Target
		case Conflict:
			line = "skipped\t" + plan.Target
		default:
			continue
		}
		if _, err := fmt.Fprintln(log, line); err != nil {
			return err
		}
	}
	return nil
}

// removeOrphans deletes every Orphaned link. Prepare found each to be a
// symlink naming its recorded source, and unlink deletes the link itself,
// never what it points to.
func removeOrphans(plans []Plan, log io.Writer) error {
	for _, plan := range plans {
		if plan.State != Orphaned {
			continue
		}
		if err := unlink(plan.Target); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(log, "unlinked\t%s\n", plan.Target); err != nil {
			return err
		}
	}
	return nil
}

// orDiscard returns w, or io.Discard when w is nil, so a caller that wants no
// output cannot make a write panic.
func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
