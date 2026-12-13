package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf8"
)

const (
	rolesUsage   = "skill-changer roles [--verbose] [--json]"
	statusUsage  = "skill-changer status [--all] [--json] [--verify]"
	unloadUsage  = "skill-changer unload"
	versionUsage = "skill-changer version"
)

const usage = "Usage:\n" +
	"  " + initUsage + "\n" +
	"  " + syncUsage + "\n" +
	"  " + rolesUsage + "\n" +
	"  skill-changer load <role> [<role> ...]\n" +
	"  " + unloadUsage + "\n" +
	"  " + worktreeUsage + "\n" +
	"  " + statusUsage + "\n" +
	"  " + versionUsage + `

List configured roles with roles. Inspect applied roles and skills with status.
Put skill-changer.toml at the project root. Skills are linked by default.
Set mode = "copy" under [defaults] for independent copies.
Override mode per skill or instruction file. Set agents and claude under
[roles.<name>] to override [instructions] per role. Only claude supports import.
`

func Main(version string) int {
	cwd, err := os.Getwd()
	if err == nil {
		err = run(cwd, os.Args[1:], os.Stdout, os.Stderr, version)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "skill-changer:", err)
		return 1
	}
	return 0
}

func resolvedVersion(version string) string {
	if version != "" && version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func run(cwd string, args []string, stdout, stderr io.Writer, version string) error {
	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	case "version", "--version", "-v":
		if len(args) != 0 {
			return errors.New("usage: " + versionUsage)
		}
		_, err := fmt.Fprintf(stdout, "skill-changer %s\n", resolvedVersion(version))
		return err
	case "init":
		return initCommand(cwd, args, stdout)
	case "sync":
		return syncCommand(cwd, args, stdout, stderr)
	case "roles":
		return rolesCommand(cwd, args, stdout)
	case "load":
		if len(args) == 0 {
			return errors.New("load requires at least one role")
		}
		root, err := projectRoot(cwd)
		if err != nil {
			return err
		}
		return changeRoles(root, args, stdout)
	case "unload":
		if len(args) != 0 {
			return errors.New("usage: " + unloadUsage)
		}
		root, err := unloadRoot(cwd)
		if err != nil {
			return err
		}
		return changeRoles(root, nil, stdout)
	case "status":
		return statusCommand(cwd, args, stdout)
	case "worktree":
		if len(args) == 0 || args[0] != "add" {
			return errors.New("usage: " + worktreeUsage)
		}
		return addWorktree(cwd, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q (see --help)", command)
	}
}

// parseCommandFlags returns false after printing help or rejecting arguments.
func parseCommandFlags(flags *flag.FlagSet, args []string, stdout io.Writer, synopsis string) (bool, error) {
	flags.SetOutput(io.Discard)
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		_, err := fmt.Fprintln(stdout, "usage: "+synopsis)
		return false, err
	case err != nil || flags.NArg() != 0:
		return false, errors.New("usage: " + synopsis)
	default:
		return true, nil
	}
}

func projectRoot(cwd string) (string, error) {
	return findRoot(cwd, configFilename)
}

func unloadRoot(cwd string) (string, error) {
	return findRoot(cwd, configFilename, stateFilename)
}

func findRoot(cwd string, markers ...string) (string, error) {
	if root, err := gitRevParsePath(cwd, "--show-toplevel"); err == nil {
		return root, nil
	}
	for dir := cwd; ; dir = filepath.Dir(dir) {
		for _, marker := range markers {
			_, err := os.Stat(filepath.Join(dir, marker))
			if err == nil {
				return dir, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		if dir == filepath.Dir(dir) {
			return "", fmt.Errorf("could not find %s from %q", configFilename, cwd)
		}
	}
}

type roleInfo struct {
	Name         string   `json:"name"`
	Skills       []string `json:"skills"`
	Instructions string   `json:"instructions,omitempty"`
	instructionConfig
}

func (r roleInfo) instructionSummary() string {
	var parts []string
	if r.Instructions != "" {
		parts = append(parts, r.Instructions)
	}
	add := func(name string, file *instructionFile) {
		if file != nil {
			parts = append(parts, fmt.Sprintf("%s = %s (%s)", name, file.Source, file.Mode))
		}
	}
	add(folderAgents, r.Agents)
	add(claudeFilename, r.Claude)
	return cmp.Or(strings.Join(parts, ", "), "-")
}

func rolesCommand(cwd string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("roles", flag.ContinueOnError)
	verbose := flags.Bool("verbose", false, "show skills and instructions for each role")
	asJSON := flags.Bool("json", false, "write JSON")
	if ok, err := parseCommandFlags(flags, args, stdout, rolesUsage); !ok {
		return err
	}
	if *verbose && *asJSON {
		return errors.New("usage: " + rolesUsage)
	}
	return listRoles(cwd, *verbose, *asJSON, stdout)
}

func listRoles(cwd string, verbose, asJSON bool, stdout io.Writer) error {
	path, err := projectRoot(cwd)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	cfg, err := decodeConfig(root)
	if err != nil {
		return err
	}
	names := sortedKeys(cfg.Roles)
	if !asJSON && !verbose {
		for _, name := range names {
			if _, err := fmt.Fprintln(stdout, statusCell(name)); err != nil {
				return err
			}
		}
		return nil
	}
	roles := make([]roleInfo, 0, len(names))
	for _, name := range names {
		r := cfg.Roles[name]
		roles = append(roles, roleInfo{
			Name:              name,
			Skills:            r.skillNames(),
			Instructions:      r.Instructions,
			instructionConfig: r.withDefaults(cfg.Instructions),
		})
	}
	if asJSON {
		return json.NewEncoder(stdout).Encode(roles)
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ROLE\tSKILLS\tINSTRUCTIONS")
	for _, r := range roles {
		skills := cmp.Or(strings.Join(r.Skills, ", "), "(none)")
		fmt.Fprintf(table, "%s\t%s\t%s\n", statusCell(r.Name), statusCell(skills), statusCell(r.instructionSummary()))
	}
	return table.Flush()
}

func statusCommand(cwd string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	all := flags.Bool("all", false, "include all Git worktrees")
	asJSON := flags.Bool("json", false, "write JSON")
	verify := flags.Bool("verify", false, "check managed files against the applied state")
	if ok, err := parseCommandFlags(flags, args, stdout, statusUsage); !ok {
		return err
	}
	return status(cwd, *all, *asJSON, *verify, stdout)
}

type worktreeStatus struct {
	Worktree     string              `json:"worktree"`
	Roles        []string            `json:"roles"`
	Skills       []string            `json:"skills"`
	Target       string              `json:"target"`
	Targets      []string            `json:"targets,omitempty"`
	Verification *statusVerification `json:"verification,omitempty"`
}

func (state loadState) status(path string) worktreeStatus {
	managed := state.managedTargets()
	targets := sortedKeys(managed)
	primaryTarget := state.Target
	if _, ok := managed[primaryTarget]; !ok && len(targets) > 0 {
		primaryTarget = targets[0]
	}
	return worktreeStatus{
		Worktree: path,
		Roles:    jsonStringArray(state.Roles),
		Skills:   jsonStringArray(managed.skillNames()),
		Target:   primaryTarget,
		Targets:  targets,
	}
}

func statusPaths(cwd string, all bool) ([]string, error) {
	if all {
		return gitWorktrees(cwd)
	}
	root, err := projectRoot(cwd)
	if err != nil {
		return nil, err
	}
	return []string{root}, nil
}

func status(cwd string, all, asJSON, verify bool, stdout io.Writer) error {
	paths, err := statusPaths(cwd, all)
	if err != nil {
		return err
	}
	rows := make([]worktreeStatus, 0, len(paths))
	failed := false
	for _, path := range paths {
		row, err := readAppliedState(path, verify)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		rows = append(rows, row)
		failed = failed || verify && !row.Verification.OK
	}
	if asJSON {
		err = json.NewEncoder(stdout).Encode(rows)
	} else {
		err = writeStatusTable(stdout, rows)
	}
	if err != nil {
		return err
	}
	if failed {
		return errors.New("status verification found discrepancies")
	}
	return nil
}

func writeStatusTable(stdout io.Writer, rows []worktreeStatus) error {
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "WORKTREE\tROLES\tSKILLS")
	for _, row := range rows {
		roles := cmp.Or(strings.Join(row.Roles, " "), "(none)")
		fmt.Fprintf(table, "%s\t%s\t%d\n", statusCell(row.Worktree), statusCell(roles), len(row.Skills))
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, row := range rows {
		if row.Verification != nil {
			if err := row.Verification.write(stdout, row.Worktree); err != nil {
				return err
			}
		}
	}
	return nil
}

func sortedKeys[V any](values map[string]V) []string {
	return slices.Sorted(maps.Keys(values))
}

func (managed targetSkills) skillNames() []string {
	unique := make(map[string]struct{})
	for _, items := range managed {
		for name := range items {
			unique[name] = struct{}{}
		}
	}
	return sortedKeys(unique)
}

func jsonStringArray(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func statusCell(value string) string {
	if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return strconv.Quote(value)
	}
	return value
}
