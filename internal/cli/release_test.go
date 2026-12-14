package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestExportCanRetryAfterExtractionFails(t *testing.T) {
	requireReleaseShellTools(t, "bash", "git", "tar", "sed")
	script, err := filepath.Abs("../../tools/export-oss.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); errors.Is(err, os.ErrNotExist) {
		t.Skip("the exporter is only included in the internal checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	output := filepath.Join(root, "public source")
	failing := exec.Command("bash", script, output)
	stubReleaseTool(t, failing, root, "tar", `#!/bin/sh
printf 'partially extracted\n' > "$4/README.md"
exit 37
`)
	before := treeSnapshot(t, root)
	log, err := failing.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Fatalf("expected the simulated extraction failure, got %v\n%s", err, log)
	}
	requireTreeUnchanged(t, root, before)

	if log, err := exec.Command("bash", script, output).CombinedOutput(); err != nil {
		t.Fatalf("export retry: %v\n%s", err, log)
	}
	assertIncludes(t, readTestFile(t, output, "README.md"), "# skill-changer")
	absent(t, output, "skill-library")
	assertExcludes(t, readTestFile(t, output, ".gitignore"), "/skill-library/")
	before = treeSnapshot(t, root)
	if log, err := exec.Command("bash", script, output).CombinedOutput(); err == nil {
		t.Fatalf("export unexpectedly accepted an existing destination\n%s", log)
	}
	requireTreeUnchanged(t, root, before)
}

func requireReleaseShellTools(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("release tests need an executable shell stub")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is required for this release test", tool)
		}
	}
}

func stubReleaseTool(t *testing.T, cmd *exec.Cmd, root, name, script string) {
	t.Helper()
	bin := filepath.Join(root, "bin")
	writeTestFile(t, bin, name, script)
	if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(cmd.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const testReleaseVersion = "v0.0.0-test"

func testPackageReleaseCommand(t *testing.T) (*exec.Cmd, string) {
	t.Helper()
	script, err := filepath.Abs("../../.github/scripts/package-release.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, path := range []string{
		"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES", "README.md", "README.ja.md", "SECURITY.md",
		"examples/quickstart/project/skill-changer.toml", "examples/quickstart/project/.gitignore",
		"examples/quickstart/project/.skill-changer/review/instructions.md",
		"docs/media/skill-changer-demo.mp4", "docs/media/skill-changer-demo.gif",
		"docs/media/too-many-skills.jpg", "skills/skill-changer/SKILL.md",
	} {
		writeTestFile(t, root, path, "fixture\n")
	}
	output := filepath.Join(root, "release assets")
	cmd := exec.Command("bash", script, testReleaseVersion, output)
	cmd.Dir = root
	stubReleaseTool(t, cmd, root, "go", `#!/bin/sh
if [ "$GOOS/$GOARCH" = "$SKILL_CHANGER_TEST_FAIL_BUILD" ]; then
    exit 37
fi
while [ "$#" -gt 1 ]; do
    if [ "$1" = "-o" ]; then
        printf 'test binary\n' > "$2"
        exit
    fi
    shift
done
exit 2
`)
	cmd.Env = append(cmd.Env, "SKILL_CHANGER_TEST_FAIL_BUILD=")
	return cmd, output
}

func TestPackageReleaseKeepsPreviousArtifactsOnBuildFailure(t *testing.T) {
	requireReleaseShellTools(t, "bash", "tar")
	cmd, output := testPackageReleaseCommand(t)
	cmd.Env = append(cmd.Env, "SKILL_CHANGER_TEST_FAIL_BUILD=linux/amd64")
	writeTestFile(t, output, "skill-changer-"+testReleaseVersion+"-darwin-amd64.tar.gz", "previous archive\n")
	writeTestFile(t, output, "SHA256SUMS", "previous checksums\n")
	before := treeSnapshot(t, output)

	log, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Fatalf("expected the simulated build failure, got %v\n%s", err, log)
	}
	requireTreeUnchanged(t, output, before)
}

func TestPackageReleaseIncludesDocumentationAndChecksums(t *testing.T) {
	requireReleaseShellTools(t, "bash", "tar", "zip", "unzip", "shasum")
	cmd, output := testPackageReleaseCommand(t)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package release: %v\n%s", err, log)
	}
	verify := exec.Command("shasum", "-a", "256", "-c", "SHA256SUMS")
	verify.Dir = output
	if log, err := verify.CombinedOutput(); err != nil {
		t.Fatalf("verify checksums: %v\n%s", err, log)
	}
	checksums := readTestFile(t, output, "SHA256SUMS")
	assertIncludes(t, checksums, "  skill-changer-demo.mp4\n")
	requireContents(t, output, "skill-changer-demo.mp4", "fixture\n")

	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			name := strings.Join([]string{"skill-changer", testReleaseVersion, platform, arch}, "-")
			archive, executable := name+".tar.gz", "skill-changer"
			list := exec.Command("tar", "-tzf", filepath.Join(output, archive))
			if platform == "windows" {
				archive, executable = name+".zip", "skill-changer.exe"
				list = exec.Command("unzip", "-Z1", filepath.Join(output, archive))
			}
			assertIncludes(t, checksums, "  "+archive+"\n")
			data, err := list.CombinedOutput()
			if err != nil {
				t.Fatalf("list %s: %v\n%s", archive, err, data)
			}
			entries := strings.Split(string(data), "\n")
			for _, binary := range []string{"skill-changer", "skill-changer.exe"} {
				if slices.Contains(entries, name+"/"+binary) != (binary == executable) {
					t.Errorf("%s should contain only the %s executable", archive, executable)
				}
			}
			for _, path := range []string{
				"README.md", "README.ja.md", "docs/media/skill-changer-demo.gif",
				"docs/media/too-many-skills.jpg", "examples/quickstart/project/.gitignore",
				"examples/quickstart/project/.skill-changer/review/instructions.md", "skills/skill-changer/SKILL.md",
			} {
				if !slices.Contains(entries, name+"/"+path) {
					t.Errorf("%s is missing from %s", path, archive)
				}
			}
		}
	}
}
