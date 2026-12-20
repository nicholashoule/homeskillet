//go:build linux || darwin || windows

// Checking a build's attestation: the statement, signed as the release workflow
// runs and kept by GitHub, of which workflow built a file, from which tag.
// SHA256SUMS, which comes from the same place as the binary, cannot say that:
// whoever could replace one could replace the other.

package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nicholashoule/homeskillet/internal/config"
	"github.com/nicholashoule/homeskillet/internal/install"
	"github.com/nicholashoule/homeskillet/internal/safefile"
	"github.com/nicholashoule/homeskillet/internal/trust"
	"github.com/nicholashoule/homeskillet/internal/version"
)

const (
	// projectName is project as GitHub's API and gh name it.
	projectName = "nicholashoule/homeskillet"
	// attestationsAPI lists, as JSON, the attestations of the file whose
	// SHA-256 follows. A public repository's need no sign-in.
	attestationsAPI = "https://api.github.com/repos/" + projectName + "/attestations/sha256:"
	// releaseWorkflow is the only workflow whose attestation counts, so every
	// release must be built by a file of this name.
	releaseWorkflow = projectName + "/.github/workflows/release.yml"
	// firstAttested is the first release with attestations.
	firstAttested = "v0.3.0"
	// ghNeeded is the first version of gh whose attestation verify can require
	// the tag, with --source-ref.
	ghNeeded = "2.68"

	maxAttestations = 4 << 20
	// attestationTimeout bounds fetching the attestation, and each run of gh, so
	// a check that can be skipped never holds an update up for long.
	attestationTimeout = time.Minute
)

// build is a homeskillet to check: version's file, whose SHA-256 is sum, and
// the private directory that what the check needs goes in. installed says that
// it is already an installed version, rather than just downloaded.
type build struct {
	version, sum, file, dir string
	installed               bool
}

func (b build) String() string {
	if b.installed {
		return "the installed " + b.version
	}
	return "the downloaded " + filepath.Base(b.file)
}

// refused ends an error that says why b cannot be trusted.
func (b build) refused() string {
	if b.installed {
		return "\n  A build of your own, as from make install, has no attestation. Nothing was changed"
	}
	return "\n  It was not used. Nothing was installed"
}

// uncheckedError is why an attestation was not checked, which says nothing
// against the build, unlike any other error of checkAttestation. The reason is
// never empty, which would read as checked (see attested and cannotCheck).
type uncheckedError struct{ reason string }

func (e uncheckedError) Error() string { return e.reason }

// ghCommand runs the GitHub CLI with args, writing what it prints to output.
type ghCommand func(ctx context.Context, output io.Writer, args ...string) error

// newGH returns the GitHub CLI, to run with a configuration and a cache of its
// own under dir. It is found on PATH, since no system includes it at one place,
// and nobody else may be able to change it (see trust.CheckCommand). It is a
// variable for tests.
var newGH = func(dir string) (ghCommand, error) {
	name, err := exec.LookPath("gh")
	if err != nil {
		return nil, uncheckedError{"the GitHub CLI, gh, is not installed"}
	}
	program, err := trust.CheckCommand(name)
	if err != nil {
		return nil, uncheckedError{"gh is not run: " + firstLine(err.Error())}
	}
	return func(ctx context.Context, output io.Writer, args ...string) error {
		return runGH(ctx, program, dir, output, args)
	}, nil
}

// runGH runs the gh at program. Its settings and cache are its own, under dir,
// so nothing the user has set up changes its answer, and it leaves nothing
// behind; only those move, since a version manager's gh looks for the real one
// in the user's other directories. What it is asked needs no sign-in, so it gets
// no token from the environment. It would not see that the user turned its
// telemetry off, so that is off too.
func runGH(ctx context.Context, program, dir string, output io.Writer, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, attestationTimeout)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: the GitHub CLI, checked by newGH, given fixed options and files in a private directory
	// A link on PATH can lead to a program that goes by the name it is run by.
	// Windows has no such programs, and would look a gh.cmd up by that name
	// again, past the check.
	if runtime.GOOS != "windows" {
		cmd.Args[0] = "gh"
	}
	// A gh that starts another would otherwise be waited for past the limit,
	// since that one holds its output open.
	cmd.WaitDelay = 2 * time.Second
	own := filepath.Join(dir, "gh")
	cmd.Env = append(os.Environ(), "GH_HOST=github.com", "GH_TOKEN=", "GITHUB_TOKEN=", "GH_ENTERPRISE_TOKEN=", "GITHUB_ENTERPRISE_TOKEN=",
		"GH_TELEMETRY=false", "DO_NOT_TRACK=1", "GH_DEBUG=", "GH_FORCE_TTY=", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1",
		"GH_CONFIG_DIR="+own, "XDG_CACHE_HOME="+own)
	cmd.Stdout, cmd.Stderr = output, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("gh: %w%s", err, lastWords(stderr.String()))
	}
	return nil
}

// lastWords returns the last line of stderr, what gh ends on when it fails, in
// parentheses, or "" when there is none. It may quote the attestation, so it
// is escaped if it could rewrite the terminal.
func lastWords(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	last := strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "Error: ")
	if last == "" {
		return ""
	}
	return " (" + displayPath(last) + ")"
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// checkAttestation checks that the release workflow built b from its version's
// tag.
//
// An uncheckedError says only that it could not be checked, as without gh or
// the network. The steps keep that apart from an attestation that is wrong,
// without reading what gh prints: the attestation is fetched here, where GitHub
// answers 404 when there is none; then gh fetches the keys to check it with; and
// then it verifies with those two files and no network. A gh that fails then
// for a reason of its own cannot be told from one that says no, so either
// refuses b.
func checkAttestation(ctx context.Context, from downloader, b build) error {
	if version.Compare(b.version, firstAttested) < 0 {
		return uncheckedError{"releases before " + firstAttested + " have none"}
	}
	gh, err := newGH(b.dir)
	if err != nil {
		return err
	}
	var options strings.Builder
	if err := gh(ctx, &options, "attestation", "verify", "--help"); err != nil || !strings.Contains(options.String(), "--source-ref") {
		return cannotCheck(ctx, "the GitHub CLI here cannot; it takes gh "+ghNeeded+" or later")
	}
	bundles := filepath.Join(b.dir, "attestations.jsonl")
	if err := fetchAttestations(ctx, from, b, bundles); err != nil {
		return err
	}
	var keys bytes.Buffer
	if err := gh(ctx, &keys, "attestation", "trusted-root"); err != nil {
		return cannotCheck(ctx, "gh could not get the keys to check it with: "+firstLine(err.Error()))
	}
	trusted := filepath.Join(b.dir, "trusted-root.jsonl")
	if err := os.WriteFile(trusted, keys.Bytes(), 0o600); err != nil { //nolint:gosec // G703: in the private directory the check keeps its files in
		return err
	}
	args := append([]string{"attestation", "verify", b.file}, attestedBy(b.version)...)
	err = gh(ctx, io.Discard, append(args, "--bundle", bundles, "--custom-trusted-root", trusted)...)
	// Only an exit status is an answer: running out of time, or being killed,
	// is none.
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &exit) || !exit.Exited():
		return cannotCheck(ctx, firstLine(err.Error()))
	}
	return fmt.Errorf("gh did not confirm that homeskillet's release workflow built %s from the tag %s: %w%s", b, b.version, err, b.refused())
}

// attestedBy returns the options of gh attestation verify that say what an
// attestation of version v must name: this project, its release workflow, and
// v's own tag.
func attestedBy(v string) []string {
	return []string{"--repo", projectName, "--signer-workflow", releaseWorkflow, "--source-ref", "refs/tags/" + v}
}

// cannotCheck returns reason as an uncheckedError, or the error that stopped
// ctx, as when the user interrupted the command.
func cannotCheck(ctx context.Context, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return uncheckedError{cmp.Or(strings.TrimSpace(reason), "it failed without saying why")}
}

// unreadable is why an answer of GitHub's that makes no sense checks nothing.
const unreadable = "GitHub answered with something homeskillet does not read as attestations"

// fetchAttestations downloads the attestations GitHub keeps of b, and writes
// them to bundles, one on each line, as gh reads them. It fails when GitHub has
// none: every release from firstAttested on has them, so b is not a file one
// published.
func fetchAttestations(ctx context.Context, from downloader, b build, bundles string) error {
	limited, cancel := context.WithTimeout(ctx, attestationTimeout)
	defer cancel()
	// fetch returns what url gives, or why that cannot be had.
	fetch := func(url string) ([]byte, error) {
		file := filepath.Join(b.dir, "attestation.download")
		err := from.get(limited, url, file)
		var answered downloadError
		switch {
		case err == nil:
			return safefile.Read(file, maxAttestations)
		case errors.As(err, &answered) && answered.notFound:
			return nil, err
		case limited.Err() != nil:
			return nil, cannotCheck(ctx, "GitHub did not answer in time")
		}
		return nil, cannotCheck(ctx, strings.TrimPrefix(firstLine(err.Error()), "downloading "+url+": "))
	}
	none := fmt.Errorf("GitHub has no attestation of %s, so nothing says that homeskillet's release workflow built it%s", b, b.refused())
	data, err := fetch(attestationsAPI + b.sum)
	var missing downloadError
	if errors.As(err, &missing) {
		return none
	}
	if err != nil {
		return err
	}
	var listed struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
			URL    string          `json:"bundle_url"`
		} `json:"attestations"`
	}
	if json.Unmarshal(data, &listed) != nil || listed.Attestations == nil {
		return uncheckedError{unreadable}
	}
	if len(listed.Attestations) == 0 {
		return none
	}
	var lines bytes.Buffer
	for _, attestation := range listed.Attestations {
		bundle := []byte(attestation.Bundle)
		if len(bundle) == 0 || bundle[0] != '{' {
			if bundle, err = fetchBundle(fetch, attestation.URL); err != nil {
				return err
			}
		}
		if json.Compact(&lines, bundle) != nil {
			return uncheckedError{unreadable}
		}
		lines.WriteByte('\n')
	}
	return os.WriteFile(bundles, lines.Bytes(), 0o600) //nolint:gosec // G703: in the private directory the check keeps its files in
}

// fetchBundle returns the attestation kept at url, compressed, which is all
// GitHub gives for some repositories. Nothing there is believed until gh has
// checked it, so where it is does not matter, only that it is over HTTPS.
func fetchBundle(fetch func(url string) ([]byte, error), url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") || !config.Printable(url) {
		return nil, uncheckedError{unreadable}
	}
	packed, err := fetch(url)
	var missing downloadError
	if errors.As(err, &missing) {
		return nil, uncheckedError{"GitHub names an attestation it does not have"}
	}
	if err != nil {
		return nil, err
	}
	bundle, ok := unsnappy(packed, maxAttestations)
	if !ok {
		return nil, uncheckedError{unreadable}
	}
	return bundle, nil
}

// unsnappy decompresses data, in Snappy's block format, to at most limit bytes,
// and reports whether it is that: the size, and then pieces that each either
// hold bytes or repeat earlier ones.
// https://github.com/google/snappy/blob/main/format_description.txt
func unsnappy(data []byte, limit uint64) (out []byte, ok bool) {
	size, read := binary.Uvarint(data)
	if read <= 0 || size > limit {
		return nil, false
	}
	data = data[read:]
	out = make([]byte, 0, size)
	// number takes the next n bytes as a number, its lowest byte first.
	number := func(n uint64) (value uint64, ok bool) {
		if uint64(len(data)) < n {
			return 0, false
		}
		for i, b := range data[:n] {
			value |= uint64(b) << (8 * i)
		}
		data = data[n:]
		return value, true
	}
	for len(data) > 0 {
		tag := uint64(data[0])
		data = data[1:]
		length, offset, whole := tag>>2+1, uint64(0), true
		switch tag & 3 {
		case 0:
			if length > 60 {
				length, whole = number(length - 60)
				length++
			}
			if !whole || length > uint64(len(data)) || uint64(len(out))+length > size {
				return nil, false
			}
			out, data = append(out, data[:length]...), data[length:]
			continue
		case 1:
			length = tag>>2&7 + 4
			offset, whole = number(1)
			offset |= tag >> 5 << 8
		case 2:
			offset, whole = number(2)
		case 3:
			offset, whole = number(4)
		}
		if !whole || offset == 0 || offset > uint64(len(out)) || uint64(len(out))+length > size {
			return nil, false
		}
		// One byte at a time, since a piece can repeat what it is adding.
		for range length {
			out = append(out, out[uint64(len(out))-offset])
		}
	}
	return out, uint64(len(out)) == size
}

// checkDownload checks b, just downloaded, against its SHA-256 (see
// verifyDownload) and then its attestation (see attested).
func checkDownload(ctx context.Context, from downloader, b build, inv invocation, diagnostics io.Writer) (unchecked string, err error) {
	if err := verifyDownload(ctx, b.file, b.sum); err != nil {
		return "", err
	}
	return attested(ctx, from, b, inv, diagnostics)
}

// checkInstalled checks the attestation of version v, which is installed, for
// --require-attestation: it may have been installed unchecked.
func checkInstalled(ctx context.Context, from downloader, layout install.Layout, v string, inv invocation) error {
	dir, err := stagingDir(layout, inv.dryRun)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary directory; failing to remove it changes nothing
	sum, err := fileSum(ctx, layout.Program(v))
	if err != nil {
		return err
	}
	_, err = attested(ctx, from, build{version: v, sum: sum, file: layout.Program(v), dir: dir, installed: true}, inv, io.Discard)
	return err
}

// attested checks b as checkAttestation does, and returns why it was not
// checked, or "" once it was. --require-attestation makes not checking it an
// error. --quiet hides the note about it, so diagnostics says it then: that a
// check was skipped is no result.
func attested(ctx context.Context, from downloader, b build, inv invocation, diagnostics io.Writer) (unchecked string, err error) {
	err = checkAttestation(ctx, from, b)
	var could uncheckedError
	if !errors.As(err, &could) {
		return "", err
	}
	if inv.requireAttestation {
		done := "installed"
		if b.installed {
			done = "changed"
		}
		return "", fmt.Errorf("the attestation of %s was not checked: %s\n  --require-attestation takes no build without that. Nothing was %s", b, could.reason, done)
	}
	err = nil
	if inv.quiet {
		_, err = fmt.Fprintf(diagnostics, "homeskillet: the attestation of %s was not checked: %s\n", b.version, could.reason)
	}
	return could.reason, err
}

// checkedAgainst names what a download was checked against, for what update
// prints: unchecked is why its attestation was not, or "".
func checkedAgainst(unchecked string) string {
	if unchecked != "" {
		return "its SHA256SUMS"
	}
	return "its SHA256SUMS and its attestation"
}

// uncheckedNote returns the note that the attestation of version v was not
// checked, why, and what follows from that or can be done about it, or "" when
// it was.
func uncheckedNote(v, unchecked, advice string) string {
	if unchecked == "" {
		return ""
	}
	if advice != "" {
		advice = "; " + advice
	}
	return "note\tthe attestation of " + v + ", which says who built it, was not checked: " + unchecked + advice + "\n"
}

// wouldInstall is uncheckedNote's advice for a dry run.
const wouldInstall = "without --dry-run, it would be installed all the same"

// checkYourself is uncheckedNote's advice when v goes on to be installed as
// program: the command that checks it there as strictly as update does, unless
// v has no attestation.
func checkYourself(v, program string) string {
	if version.Compare(v, firstAttested) < 0 {
		return ""
	}
	return "to check it yourself afterward, with gh signed in: gh attestation verify " + shellWord(program) + " " + strings.Join(attestedBy(v), " ")
}
