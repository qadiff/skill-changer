package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf8"
)

const (
	rolesUsage  = "skill-changer roles [--verbose] [--json]"
	statusUsage = "skill-changer status [--all] [--json] [--verify]"
)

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
	if !*asJSON && !*verbose {
		for _, name := range names {
			if _, err := fmt.Fprintln(stdout, tableCell(name)); err != nil {
				return err
			}
		}
		return nil
	}
	roles := cfg.roleDetails(names)
	if *asJSON {
		return json.NewEncoder(stdout).Encode(roles)
	}
	table := newTable(stdout, "ROLE\tSKILLS\tINSTRUCTIONS")
	for _, r := range roles {
		skills := cmp.Or(strings.Join(r.Skills, ", "), "(none)")
		fmt.Fprintf(table, "%s\t%s\t%s\n", tableCell(r.Name), tableCell(skills), tableCell(r.instructionSummary()))
	}
	return table.Flush()
}

func (cfg config) roleDetails(names []string) []roleInfo {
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
	return roles
}

var errVerificationFailed = errors.New("status verification found discrepancies")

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

func readAppliedState(path string, verify bool) (worktreeStatus, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return worktreeStatus{}, err
	}
	defer root.Close()

	unlock, err := lockState(root, true)
	if err != nil {
		return worktreeStatus{}, err
	}
	defer unlock()
	state, err := readState(root)
	if err != nil {
		return worktreeStatus{}, err
	}
	row := state.status(path)
	if verify {
		row.Verification = verifyAppliedState(root, state)
	}
	return row, nil
}

func statusCommand(cwd string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	all := flags.Bool("all", false, "include all Git worktrees")
	asJSON := flags.Bool("json", false, "write JSON")
	verify := flags.Bool("verify", false, "check managed files against the applied state")
	if ok, err := parseCommandFlags(flags, args, stdout, statusUsage); !ok {
		return err
	}
	paths, err := statusPaths(cwd, *all)
	if err != nil {
		return err
	}
	rows := make([]worktreeStatus, 0, len(paths))
	var verificationErr error
	for _, path := range paths {
		row, err := readAppliedState(path, *verify)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		rows = append(rows, row)
		if row.Verification != nil && !row.Verification.OK {
			verificationErr = errVerificationFailed
		}
	}
	if *asJSON {
		err = json.NewEncoder(stdout).Encode(rows)
	} else {
		err = writeStatusTable(stdout, rows)
	}
	if err != nil {
		return err
	}
	return verificationErr
}

func writeStatusTable(stdout io.Writer, rows []worktreeStatus) error {
	table := newTable(stdout, "WORKTREE\tROLES\tSKILLS")
	for _, row := range rows {
		roles := cmp.Or(strings.Join(row.Roles, " "), "(none)")
		fmt.Fprintf(table, "%s\t%s\t%d\n", tableCell(row.Worktree), tableCell(roles), len(row.Skills))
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

func newTable(stdout io.Writer, header string) *tabwriter.Writer {
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, header)
	return table
}

func tableCell(value string) string {
	if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return strconv.Quote(value)
	}
	return value
}
