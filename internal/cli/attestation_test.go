//go:build linux || darwin || windows

// Tests of checking a download's attestation, with a stand-in for gh and a
// downloader that serves GitHub's answers.

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// useGH makes run the GitHub CLI for the test, or with nil leaves none to find.
func useGH(t *testing.T, run ghCommand) {
	t.Helper()
	saved := newGH
	newGH = func(string) (ghCommand, error) {
		if run == nil {
			return nil, uncheckedError{"the GitHub CLI, gh, is not installed"}
		}
		return run, nil
	}
	t.Cleanup(func() { newGH = saved })
}

// stubGH answers as a gh with every option checkAttestation needs: keys is what
// fetching the keys fails with, and verify what verifying does.
func stubGH(keys, verify error) ghCommand {
	return func(_ context.Context, output io.Writer, args ...string) error {
		switch {
		case slices.Contains(args, "--help"):
			_, err := io.WriteString(output, "  --source-ref string")
			return err
		case slices.Contains(args, "trusted-root"):
			_, err := io.WriteString(output, "the keys\n")
			return errors.Join(err, keys)
		}
		return verify
	}
}

// answering is a downloader that answers for an attestation with data or err,
// and for the address an attestation is kept at with packed.
type answering struct {
	data, packed string
	err          error
}

func (a answering) get(_ context.Context, url, file string) error {
	if a.err != nil {
		return a.err
	}
	if url == "https://example.com/bundle" {
		return os.WriteFile(file, []byte(a.packed), 0o600)
	}
	return os.WriteFile(file, []byte(a.data), 0o600)
}

func (answering) redirect(context.Context, string) (string, error) { return "", nil }

// oneAttestation is GitHub's answer for a file with one, indented as GitHub
// indents it.
const oneAttestation = "{\n  \"attestations\": [\n    {\n      \"bundle\": {\n        \"mediaType\": \"a > b\"\n      },\n      \"repository_id\": 1\n    }\n  ]\n}\n"

// TestCheckAttestation checks which outcomes refuse a download, and which only
// say that it was not checked.
func TestCheckAttestation(t *testing.T) {
	refused := func(status string) error {
		return describeFailure("downloading "+attestationsAPI+"abc", exitStatus22(), "curl: (22) The requested URL returned error: "+status)
	}
	wrong := fmt.Errorf("gh: %w (expected SourceRepositoryRef to be refs/tags/v0.7.0, got refs/tags/v0.6.1)", exitStatus22())
	old := func(_ context.Context, _ io.Writer, _ ...string) error { return exitStatus22() }
	for name, test := range map[string]struct {
		version   string
		gh        ghCommand
		from      answering
		unchecked string // the reason, when it was not checked
		refused   string // what the error says, when the build is refused
	}{
		"verified":              {gh: stubGH(nil, nil), from: answering{data: oneAttestation}},
		"too old a release":     {version: "v0.2.0", gh: stubGH(nil, nil), unchecked: "releases before v0.3.0 have none"},
		"no gh":                 {unchecked: "the GitHub CLI, gh, is not installed"},
		"too old a gh":          {gh: old, unchecked: "the GitHub CLI here cannot; it takes gh 2.68 or later"},
		"no attestation":        {gh: stubGH(nil, nil), from: answering{err: refused("404")}, refused: "GitHub has no attestation"},
		"an empty list":         {gh: stubGH(nil, nil), from: answering{data: `{"attestations":[]}`}, refused: "GitHub has no attestation"},
		"GitHub's rate limit":   {gh: stubGH(nil, nil), from: answering{err: refused("403")}, unchecked: "GitHub answered 403"},
		"not an answer":         {gh: stubGH(nil, nil), from: answering{data: "<html>"}, unchecked: "GitHub answered with something homeskillet does not read as attestations"},
		"another answer":        {gh: stubGH(nil, nil), from: answering{data: `{"message":"hello"}`}, unchecked: "GitHub answered with something homeskillet does not read as attestations"},
		"by address":            {gh: stubGH(nil, nil), from: answering{data: byAddress("https://example.com/bundle"), packed: "\x02\x04{}"}},
		"by address, plain":     {gh: stubGH(nil, nil), from: answering{data: byAddress("http://example.com/bundle"), packed: "\x02\x04{}"}, unchecked: unreadable},
		"by address, damaged":   {gh: stubGH(nil, nil), from: answering{data: byAddress("https://example.com/bundle"), packed: "\x09\x04{}"}, unchecked: unreadable},
		"by address, no JSON":   {gh: stubGH(nil, nil), from: answering{data: byAddress("https://example.com/bundle"), packed: "\x02\x04{{"}, unchecked: unreadable},
		"by no address":         {gh: stubGH(nil, nil), from: answering{data: `{"attestations":[{"bundle":null}]}`}, unchecked: unreadable},
		"no keys":               {gh: stubGH(errors.New("gh: exit status 1 (no network)"), nil), from: answering{data: oneAttestation}, unchecked: "gh could not get the keys to check it with: gh: exit status 1 (no network)"},
		"a wrong attestation":   {gh: stubGH(nil, wrong), from: answering{data: oneAttestation}, refused: "got refs/tags/v0.6.1"},
		"gh ran out of time":    {gh: stubGH(nil, context.DeadlineExceeded), from: answering{data: oneAttestation}, unchecked: "context deadline exceeded"},
		"gh stopped by itself":  {gh: stubGH(nil, errors.New("gh: cannot run")), from: answering{data: oneAttestation}, unchecked: "gh: cannot run"},
		"a silent failure":      {gh: stubGH(nil, nil), from: answering{err: describeFailure("downloading "+attestationsAPI+"abc", errors.New(""), "")}, unchecked: "it failed without saying why"},
		"the network timed out": {gh: stubGH(nil, nil), from: answering{err: errors.New("downloading " + attestationsAPI + "abc: timed out\n  The network may be slow or down.")}, unchecked: "timed out"},
	} {
		t.Run(name, func(t *testing.T) {
			if test.version == "" {
				test.version = "v0.7.0"
			}
			useGH(t, test.gh)
			dir := t.TempDir()
			b := build{version: test.version, sum: "abc", file: filepath.Join(dir, "homeskillet-linux-amd64"), dir: dir}
			err := checkAttestation(context.Background(), test.from, b)
			var unchecked uncheckedError
			switch {
			case test.unchecked != "":
				if !errors.As(err, &unchecked) || unchecked.reason != test.unchecked {
					t.Errorf("got %v, want unchecked: %s", err, test.unchecked)
				}
			case test.refused != "":
				if err == nil || errors.As(err, &unchecked) || !strings.Contains(err.Error(), test.refused) || !strings.HasSuffix(err.Error(), "Nothing was installed") {
					t.Errorf("got %v, want it refused: %s", err, test.refused)
				}
			case err != nil:
				t.Error(err)
			}
			// What could not be checked is installed, with a note, which with
			// --quiet goes to diagnostics, unless the check is required; what is
			// refused is refused either way.
			for _, quiet := range []bool{false, true} {
				var diagnostics bytes.Buffer
				reason, err := attested(context.Background(), test.from, b, invocation{quiet: quiet}, &diagnostics)
				if reason != test.unchecked || (err != nil) != (test.refused != "") || (diagnostics.Len() > 0) != (quiet && test.unchecked != "") {
					t.Errorf("not required, quiet %v: %q, %v, saying %q", quiet, reason, err, diagnostics.String())
				}
			}
			for installed, ending := range map[bool]string{false: "Nothing was installed", true: "Nothing was changed"} {
				b.installed = installed
				_, err = attested(context.Background(), test.from, b, invocation{requireAttestation: true}, io.Discard)
				if want := test.unchecked != "" || test.refused != ""; (err != nil) != want || err != nil && !strings.HasSuffix(err.Error(), ending) {
					t.Errorf("required, installed %v: %v", installed, err)
				}
			}
		})
	}
	// Interrupting the command stops it, rather than go on unchecked.
	ctx, cancel := context.WithCancel(context.Background())
	useGH(t, func(context.Context, io.Writer, ...string) error { cancel(); return ctx.Err() })
	if _, err := attested(ctx, answering{}, build{version: "v0.7.0", dir: t.TempDir()}, invocation{}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted: %v", err)
	}
}

// byAddress is GitHub's answer when it gives only where the attestation is.
func byAddress(url string) string {
	return `{"attestations":[{"bundle":null,"bundle_url":` + strconv.Quote(url) + `}]}`
}

// TestUnsnappy decompresses each kind of piece, and refuses what is cut short,
// points outside itself, or is larger than it says or than the limit.
func TestUnsnappy(t *testing.T) {
	long := strings.Repeat("x", 70)
	for name, test := range map[string]struct{ packed, want string }{
		"nothing":            {"\x00", ""},
		"bytes":              {"\x05\x10hello", "hello"},
		"a length of a byte": {"\x46\xf0\x45" + long, long},
		"a repeat":           {"\x0a\x10hello\x05\x05", "hellohello"[:10]},
		"a repeat of itself": {"\x08\x00a\x0d\x01", "aaaaaaaa"},
		"a far repeat":       {"\x0a\x10hello\x12\x05\x00", "hellohello"},
		"a farther one":      {"\x0a\x10hello\x13\x05\x00\x00\x00", "hellohello"},
	} {
		if got, ok := unsnappy([]byte(test.packed), 100); !ok || string(got) != test.want {
			t.Errorf("%s: %q, %v, want %q", name, got, ok, test.want)
		}
	}
	for name, packed := range map[string]string{
		"empty": "", "no pieces": "\x05", "cut short": "\x05\x10hel", "no length": "\x46\xf0", "too long": "\x04\x10hello", "too short": "\x06\x10hello",
		"a repeat of nothing": "\x04\x01\x01", "from before the start": "\x0a\x10hello\x05\x06", "from here": "\x0a\x10hello\x05\x00", "a cut repeat": "\x0a\x10hello\x12\x05",
		"past the size": "\x06\x10hello\x05\x05", "over the limit": "\x65\x10hello", "a huge length": "\x05\xfc\xff\xff\xff\xffhello",
	} {
		if got, ok := unsnappy([]byte(packed), 100); ok {
			t.Errorf("%s: accepted as %q", name, got)
		}
	}
}

// TestVerifyArguments checks what gh is asked: to verify the file offline, with
// the attestation and the keys just fetched, for the project's own release
// workflow and the version's own tag.
func TestVerifyArguments(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "homeskillet-linux-amd64")
	var asked []string
	inner := stubGH(nil, nil)
	useGH(t, func(ctx context.Context, output io.Writer, args ...string) error {
		if slices.Contains(args, "--bundle") {
			asked = args
			for option, want := range map[string]string{"--bundle": "{\"mediaType\":\"a > b\"}\n", "--custom-trusted-root": "the keys\n"} {
				data, err := os.ReadFile(args[slices.Index(args, option)+1]) //nolint:gosec // G703: a file the code under test wrote
				if err != nil || string(data) != want {
					t.Errorf("%s holds %q, %v; want %q", option, data, err, want)
				}
			}
		}
		return inner(ctx, output, args...)
	})
	var url string
	from := urlDownloader{answering{data: oneAttestation}, &url}
	if err := checkAttestation(context.Background(), from, build{version: "v0.7.0", sum: "abc", file: file, dir: dir}); err != nil {
		t.Fatal(err)
	}
	if want := "https://api.github.com/repos/nicholashoule/homeskillet/attestations/sha256:abc"; url != want {
		t.Errorf("asked %s, want %s", url, want)
	}
	want := []string{"attestation", "verify", file, "--repo", "nicholashoule/homeskillet",
		"--signer-workflow", "nicholashoule/homeskillet/.github/workflows/release.yml", "--source-ref", "refs/tags/v0.7.0",
		"--bundle", filepath.Join(dir, "attestations.jsonl"), "--custom-trusted-root", filepath.Join(dir, "trusted-root.jsonl")}
	if !slices.Equal(asked, want) {
		t.Errorf("gh got %q\nwant %q", asked, want)
	}
	// The workflow is named in this repository, or no release would pass.
	if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(strings.TrimPrefix(releaseWorkflow, projectName+"/")))); err != nil {
		t.Errorf("the release workflow: %v", err)
	}
}

// urlDownloader records the last URL asked for.
type urlDownloader struct {
	answering
	url *string
}

func (d urlDownloader) get(ctx context.Context, url, file string) error {
	*d.url = url
	return d.answering.get(ctx, url, file)
}

// TestRunGH checks that gh gets none of the user's settings or tokens, that a
// failure ends with the last thing it said, that being killed is no answer, and
// that a gh others could change is not run.
func TestRunGH(t *testing.T) {
	requireUnix(t)
	dir := t.TempDir()
	// Not left to the umask: the rules need the directories not writable by
	// others.
	for _, private := range []string{filepath.Dir(dir), dir} {
		if err := os.Chmod(private, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nif [ \"$1\" = wrap ]; then sleep 60 & wait; fi\nif [ \"$1\" = fail ]; then printf 'working\\nError: no \\033[2Jgood\\n' >&2; exit 3; fi\n" +
		"if [ \"$2\" = verify ] && [ \"$3\" != --help ]; then kill -KILL $$; fi\nif [ \"$3\" = --help ]; then echo --source-ref; exit 0; fi\n" +
		"echo \"$GH_HOST|$GH_TOKEN|$GITHUB_TOKEN|$GH_ENTERPRISE_TOKEN|$GITHUB_ENTERPRISE_TOKEN|$GH_TELEMETRY|$GH_CONFIG_DIR|$XDG_CACHE_HOME|$XDG_DATA_HOME|$1\"\n"
	if err := os.WriteFile(name, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// The script's sleep is found after it.
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_TOKEN", "secret")
	for _, token := range []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(token, "secret")
	}
	t.Setenv("GH_TELEMETRY", "enabled")
	t.Setenv("XDG_DATA_HOME", "/mine")
	gh, err := newGH("/private")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := gh(context.Background(), &output, "word"); err != nil || output.String() != "github.com|||||false|/private/gh|/private/gh|/mine|word\n" {
		t.Errorf("gh ran with %q, %v", output.String(), err)
	}
	if err := gh(context.Background(), &output, "fail"); err == nil || err.Error() != `gh: exit status 3 ("no \x1b[2Jgood")` {
		t.Errorf("a failure: %v", err)
	}
	// One that is a wrapper, whose child holds the output open, is not waited
	// for past the limit.
	limited, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := gh(limited, &output, "wrap"); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 30*time.Second {
		t.Errorf("a wrapper past the limit: %v after %v", err, time.Since(began))
	}
	var unchecked uncheckedError
	b := build{version: "v0.7.0", sum: "abc", file: name, dir: t.TempDir()}
	if err := checkAttestation(context.Background(), answering{data: oneAttestation}, b); !errors.As(err, &unchecked) || !strings.Contains(unchecked.reason, "killed") {
		t.Errorf("a gh that was killed: %v", err)
	}
	for _, path := range []string{name, dir} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o777); err != nil {
			t.Fatal(err)
		}
		if _, err := newGH("/private"); !errors.As(err, &unchecked) || !strings.HasPrefix(unchecked.reason, "gh is not run: "+filepath.Dir(dir)) && !strings.Contains(unchecked.reason, "can write to it") {
			t.Errorf("a gh others can change through %s: %v", path, err)
		}
		if err := os.Chmod(path, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := newGH("/private"); !errors.As(err, &unchecked) || unchecked.reason != "the GitHub CLI, gh, is not installed" {
		t.Errorf("no gh: %v", err)
	}
}

// TestUpdateAttestation updates with each outcome: checked, not checked, with
// the command to check it by hand, and refused, which runs nothing.
func TestUpdateAttestation(t *testing.T) {
	requireUnix(t)
	_, home := repository(t)
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	log := filepath.Join(t.TempDir(), "install.log")
	release := stubRelease(t, "v9.9.9", log)
	sums := string(release.files[releases+"v9.9.9/SHA256SUMS"])
	release.files[attestationsAPI+checksum(sums, releaseFile(runtime.GOOS, runtime.GOARCH))] = []byte(oneAttestation)
	useDownloader(t, release)

	if output, err := invoke("self", "", home, "update", "--require-attestation"); err == nil || !strings.Contains(err.Error(), "--require-attestation takes no build without that") {
		t.Errorf("required, without gh: %q, %v", output, err)
	}
	useGH(t, stubGH(nil, exitStatus22()))
	if output, err := invoke("self", "", home, "update"); err == nil || !strings.Contains(err.Error(), "did not confirm that homeskillet's release workflow built the downloaded ") {
		t.Errorf("a wrong attestation: %q, %v", output, err)
	}
	if _, err := os.Lstat(log); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused download ran: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(home, ".local", "share", "homeskillet")); err != nil || len(entries) != 0 {
		t.Errorf("a refused download left %v, %v", entries, err)
	}

	useGH(t, stubGH(nil, nil))
	for _, args := range [][]string{{"update", "--dry-run"}, {"update"}, {"install", "9.9.9", "--require-attestation"}} {
		output, err := invoke("self", "", home, args...)
		if err != nil || !strings.Contains(output, ", checked against its SHA256SUMS and its attestation\n") || strings.Contains(output, "not checked") {
			t.Errorf("%q, checked: %q, %v", args, output, err)
		}
	}
	// The note comes before the install, so one that fails does not hide it.
	useGH(t, nil)
	broken := stubRelease(t, "v9.9.9", filepath.Join(t.TempDir(), "none", "install.log"))
	broken.files[releases+"v9.9.9/"+releaseFile(runtime.GOOS, runtime.GOARCH)] = []byte("#!/bin/sh\n[ \"$1\" = version ] && echo 'homeskillet v9.9.9' && exit\nexit 1\n")
	useDownloader(t, broken)
	failing := filepath.Join(t.TempDir(), "build")
	if err := os.WriteFile(failing, broken.files[releases+"v9.9.9/"+releaseFile(runtime.GOOS, runtime.GOARCH)], 0o600); err != nil {
		t.Fatal(err)
	}
	failingSum, err := fileSum(context.Background(), failing)
	if err != nil {
		t.Fatal(err)
	}
	broken.files[releases+"v9.9.9/SHA256SUMS"] = []byte(failingSum + "  " + releaseFile(runtime.GOOS, runtime.GOARCH) + "\n")
	if output, err := invoke("self", "", home, "update"); err == nil || !strings.Contains(output, "was not checked: the GitHub CLI, gh, is not installed") {
		t.Errorf("an install that fails: %q, %v", output, err)
	}
	useDownloader(t, release)
	program := filepath.Join(home, ".local", "share", "homeskillet", "versions", "v9.9.9", "homeskillet")
	output, err := invoke("self", "", home, "update")
	if err != nil || !strings.Contains(output, ", checked against its SHA256SUMS\n") ||
		!strings.Contains(output, "note\tthe attestation of v9.9.9, which says who built it, was not checked: the GitHub CLI, gh, is not installed; "+
			"to check it yourself afterward, with gh signed in: gh attestation verify "+program+" --repo nicholashoule/homeskillet "+
			"--signer-workflow nicholashoule/homeskillet/.github/workflows/release.yml --source-ref refs/tags/v9.9.9\n") {
		t.Errorf("not checked: %q, %v", output, err)
	}

	// Once installed, only --require-attestation looks at it again: it may have
	// been installed unchecked.
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := invoke("self", "", home, "update"); err != nil || !strings.HasPrefix(output, "unchanged\tv9.9.9") {
		t.Errorf("installed: %q, %v", output, err)
	}
	if output, err := invoke("self", "", home, "update", "--require-attestation"); err == nil || !strings.Contains(err.Error(), "the attestation of the installed v9.9.9 was not checked") || output != "" {
		t.Errorf("installed, required, without gh: %q, %v", output, err)
	}
	useGH(t, stubGH(nil, nil))
	sum, err := fileSum(context.Background(), program)
	if err != nil {
		t.Fatal(err)
	}
	release.files[attestationsAPI+sum] = []byte(`{"attestations":[]}`)
	if output, err := invoke("self", "", home, "update", "--require-attestation"); err == nil || !strings.Contains(err.Error(), "GitHub has no attestation of the installed v9.9.9") {
		t.Errorf("installed, required, another build: %q, %v", output, err)
	}
	release.files[attestationsAPI+sum] = []byte(oneAttestation)
	if output, err := invoke("self", "", home, "update", "--require-attestation"); err != nil || !strings.HasPrefix(output, "unchanged\tv9.9.9") {
		t.Errorf("installed, required, checked: %q, %v", output, err)
	}
	if got := uncheckedNote("v0.2.0", "releases before v0.3.0 have none", checkYourself("v0.2.0", program)); strings.Contains(got, "gh attestation") {
		t.Errorf("a release without one: %q", got)
	}
}
