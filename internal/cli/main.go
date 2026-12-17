package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
)

const (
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

func sortedKeys[V any](values map[string]V) []string {
	return slices.Sorted(maps.Keys(values))
}
