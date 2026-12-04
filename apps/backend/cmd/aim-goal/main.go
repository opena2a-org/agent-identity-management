// Command aim-goal compares a goal with exported settings and prints what was
// asked, what is allowed and what is extra. It reads files only. It makes no
// network call and holds no credential.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource/file"
)

// exitUsage is the exit code for a command that could not run the check at
// all: wrong arguments, or a goal or a folder that cannot be used.
const exitUsage = 1

const helpText = `aim-goal compares a goal with exported settings.

Usage:
  aim-goal check GOAL.json --from FOLDER

  GOAL.json   the goal: a list of triples (agent kind, action, resource).
              "And nothing else" is part of every goal.
  FOLDER      a folder of exported settings: manifest.json and the source
              files it names. The form is described in
              apps/backend/internal/goalsource/file/README.md.

The command prints the goal, what was read, the counts ASKED, ALLOWED, EXTRA
and MISSING, one row per pair, and one line per finding.

Exit codes:
  0   MATCH. Allowed equals asked, and every source was read.
  2   EXTRA. At least one pair is allowed and was not asked.
  3   NOT READ. A source could not be read and no EXTRA exists.
      The result holds only for what was read.
  4   MISSING. Only missing pairs exist: asked and not allowed.
  1   The check did not run: wrong arguments, or a goal or a folder that
      cannot be used.

The command reads files only. It makes no network call and needs no
credential. It does not read a live system, and it does not test that an
agent really gets through.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole command. It returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, helpText)
		return exitUsage
	}
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			fmt.Fprint(stdout, helpText)
			return 0
		}
	}
	if args[0] != "check" {
		fmt.Fprintf(stderr, "aim-goal: unknown command %q. The only command is check.\n\n%s", args[0], helpText)
		return exitUsage
	}

	goalPath, folder, err := parseCheckArgs(args[1:])
	if err != nil {
		fmt.Fprintf(stderr, "aim-goal: %s\n\nUsage: aim-goal check GOAL.json --from FOLDER\n", err)
		return exitUsage
	}

	goal, err := readGoal(goalPath)
	if err != nil {
		fmt.Fprintf(stderr, "aim-goal: %s\n", err)
		return exitUsage
	}
	export, err := file.Load(folder)
	if err != nil {
		fmt.Fprintf(stderr, "aim-goal: %s\n", err)
		return exitUsage
	}

	result := application.CheckGoal(goal, export)
	fmt.Fprint(stdout, renderReport(result))
	return result.ExitCode()
}

// parseCheckArgs reads "GOAL.json --from FOLDER" with the flag in any place.
func parseCheckArgs(args []string) (goalPath, folder string, err error) {
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--from" || a == "-from":
			if i+1 >= len(args) {
				return "", "", errors.New("--from needs a folder")
			}
			i++
			folder = args[i]
		case strings.HasPrefix(a, "--from="):
			folder = strings.TrimPrefix(a, "--from=")
		case strings.HasPrefix(a, "-") && a != "-":
			return "", "", fmt.Errorf("unknown flag %s", a)
		default:
			rest = append(rest, a)
		}
	}
	switch {
	case len(rest) == 0:
		return "", "", errors.New("no goal file given")
	case len(rest) > 1:
		return "", "", fmt.Errorf("one goal file is expected, got %d", len(rest))
	case folder == "":
		return "", "", errors.New("no folder given: add --from FOLDER")
	}
	return rest[0], folder, nil
}

// readGoal reads the goal file the operator named and refuses a field it
// does not know.
func readGoal(path string) (domain.Goal, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.Goal{}, fmt.Errorf("cannot read the goal %s: %s", path, err)
	}
	var goal domain.Goal
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&goal); err != nil {
		return domain.Goal{}, fmt.Errorf("cannot use the goal %s: %s", path, err)
	}
	if err := goal.Validate(); err != nil {
		return domain.Goal{}, fmt.Errorf("cannot use the goal %s: %s", path, err)
	}
	return goal, nil
}
