package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cloudDeployPages are the two pages that show the command lines of the three
// cloud deployment scripts.
var cloudDeployPages = []string{
	"infrastructure/DEPLOYMENT.md",
	"infrastructure/deployment/README.md",
}

// cloudDeployScripts are the three scripts. None is ready: the steps that
// create a paid database and a paid Redis stand before the step that builds
// the images, and no run gets past that step.
var cloudDeployScripts = []string{
	"infrastructure/deployment/aws/deploy.sh",
	"infrastructure/deployment/azure/deploy.sh",
	"infrastructure/deployment/gcp/deploy.sh",
}

const (
	// cloudDeployNoteWindow is how many lines above a command line the note
	// may stand.
	cloudDeployNoteWindow = 5
	// cloudDeployWorkingInstall is the page of the install that works, which
	// the note names.
	cloudDeployWorkingInstall = "docs/DEPLOYMENT.md"
)

var (
	cloudDeployNotReady   = regexp.MustCompile(`(?i)\bnot ready\b`)
	cloudDeployScriptPath = regexp.MustCompile(`infrastructure/deployment/(?:aws|azure|gcp)/deploy\.sh`)
)

// cloudDeployIsNote reports whether a line is the not-ready note: it says the
// script is not ready and names the install that works.
func cloudDeployIsNote(line string) bool {
	return cloudDeployNotReady.MatchString(line) && strings.Contains(line, cloudDeployWorkingInstall)
}

// cloudDeployCommandLines returns the lines of a page that run one of the
// three scripts: a command the page scan resolves to the script (which follows
// a `cd` into the script's folder), and any line of a code block that writes
// the script's path outside a comment.
func cloudDeployCommandLines(t *testing.T, root, file string) []int {
	t.Helper()
	found := map[int]bool{}
	for _, ref := range deploymentDocReferences(t, root, file) {
		if ref.how == "runs" && cloudDeployScriptPath.MatchString(ref.path) {
			found[ref.line] = true
		}
	}
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))) //nolint:gosec // G304: a fixed page list under the repository root
	require.NoError(t, err, "read %s", file)
	inFence := false
	for i, line := range strings.Split(string(src), "\n") {
		if deploymentDocFence.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence && cloudDeployScriptPath.MatchString(deploymentDocComment.ReplaceAllString(line, "")) {
			found[i+1] = true
		}
	}
	lines := make([]int, 0, len(found))
	for n := range found {
		lines = append(lines, n)
	}
	sort.Ints(lines)
	return lines
}

// cloudDeployUnmarked returns the command lines of a page that have no
// not-ready note in the five lines above them, and whether the page carries
// the note before its first section.
func cloudDeployUnmarked(t *testing.T, root, file string) (commands, unmarked []int, noteAtTop bool) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))) //nolint:gosec // G304: a fixed page list under the repository root
	require.NoError(t, err, "read %s", file)
	lines := strings.Split(string(src), "\n")

	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			break
		}
		if cloudDeployIsNote(line) {
			noteAtTop = true
			break
		}
	}

	commands = cloudDeployCommandLines(t, root, file)
	for _, n := range commands {
		marked := false
		for above := n - 1; above >= 1 && above >= n-cloudDeployNoteWindow; above-- {
			if cloudDeployIsNote(lines[above-1]) {
				marked = true
				break
			}
		}
		if !marked {
			unmarked = append(unmarked, n)
		}
	}
	return commands, unmarked, noteAtTop
}

// TestCloudDeployPagesSayTheScriptsAreNotReady reads the two cloud deployment
// pages as text and fails on a command line of one of the three deploy.sh
// scripts that has no not-ready note in the five lines above it. The pages
// told a reader to run the scripts with no warning. The scripts are not
// ready: the steps that create a paid database and a paid Redis stand before
// the step that builds the images; that step builds inside apps/backend and
// apps/web and needs a Dockerfile neither folder holds, so no run gets past
// it; the server does not accept the settings handed over (it never reads
// DATABASE_URL); and a run that stops can leave paid resources behind. Each
// script carries the same note before its first command.
func TestCloudDeployPagesSayTheScriptsAreNotReady(t *testing.T) {
	requirePublicRepositoryFiles(t)

	root := aim03RepoRoot(t)
	for _, file := range cloudDeployPages {
		commands, unmarked, noteAtTop := cloudDeployUnmarked(t, root, file)
		require.GreaterOrEqual(t, len(commands), len(cloudDeployScripts),
			"%s shows a command line for each of the three scripts; the scan found %d, so the scan is broken or a command line was removed", file, len(commands))
		if !noteAtTop {
			t.Errorf("%s has no not-ready note naming %s above its first section", file, cloudDeployWorkingInstall)
		}
		for _, n := range unmarked {
			t.Errorf("%s:%d runs a cloud deploy.sh with no not-ready note naming %s in the %d lines above it",
				file, n, cloudDeployWorkingInstall, cloudDeployNoteWindow)
		}
	}

	for _, script := range cloudDeployScripts {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(script))) //nolint:gosec // G304: a fixed script list under the repository root
		require.NoError(t, err, "read %s", script)
		noted := false
		for _, line := range strings.Split(string(src), "\n") {
			if line != "" && !strings.HasPrefix(line, "#") {
				break
			}
			if cloudDeployIsNote(line) {
				noted = true
				break
			}
		}
		if !noted {
			t.Errorf("%s has no not-ready note naming %s in its first comment block", script, cloudDeployWorkingInstall)
		}
	}
}

// TestCloudDeployUnmarkedFindsACommandLineWithoutItsNote pins the scan on a
// page written for it: a note within five lines marks a command line, a note
// six lines above does not, a command reached through `cd` counts, and a
// comment or a sentence that names a script is not a command line.
func TestCloudDeployUnmarkedFindsACommandLineWithoutItsNote(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "infrastructure", "deployment", "aws"), 0o750))
	note := "> **Not ready.** The step that builds the images needs a Dockerfile the folders do not hold, so no run gets past it. What works today is the [compose install](../docs/DEPLOYMENT.md)."
	page := strings.Join([]string{
		"# Cloud",
		"",
		note,
		"",
		"## Azure",
		"",
		note,
		"",
		"```bash",
		"# Run from the repository root",
		"./infrastructure/deployment/azure/deploy.sh",
		"```",
		"",
		"## GCP",
		"",
		note,
		"```bash",
		"export GCP_PROJECT_ID=\"your-project-id\"",
		"export GCP_REGION=\"us-central1\"",
		"",
		"# Run from the repository root",
		"./infrastructure/deployment/gcp/deploy.sh",
		"```",
		"",
		"## AWS",
		"",
		"The script is `infrastructure/deployment/aws/deploy.sh`.",
		"",
		"```bash",
		"# ./infrastructure/deployment/aws/deploy.sh is not ready",
		"cd infrastructure/deployment/aws",
		"./deploy.sh",
		"```",
		"",
		"This one is not ready either, and says so without the page that works:",
		"```bash",
		"AWS_REGION=us-east-1 bash infrastructure/deployment/aws/deploy.sh",
		"```",
	}, "\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "infrastructure", "PAGE.md"), []byte(page), 0o600))

	commands, unmarked, noteAtTop := cloudDeployUnmarked(t, root, "infrastructure/PAGE.md")
	require.True(t, noteAtTop)
	require.Equal(t, []int{11, 22, 32, 37}, commands)
	require.Equal(t, []int{22, 32, 37}, unmarked, fmt.Sprintf("the note at line 16 is %d lines above line 22", 22-16))

	bare := strings.Join([]string{"# Cloud", "", "## Azure", "", note}, "\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "infrastructure", "BARE.md"), []byte(bare), 0o600))
	commands, unmarked, noteAtTop = cloudDeployUnmarked(t, root, "infrastructure/BARE.md")
	require.False(t, noteAtTop, "a note under the first section is not at the top of the page")
	require.Empty(t, commands)
	require.Empty(t, unmarked)
}
