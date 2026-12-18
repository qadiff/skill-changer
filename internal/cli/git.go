package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/gofrs/flock"
)

const worktreeUsage = "skill-changer worktree add --role <role> [--role <role> ...] <git worktree add arguments>"

func gitCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Hooks can pass the parent worktree's Git paths down to this process.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	return cmd
}

func gitOutput(dir string, args ...string) ([]byte, error) {
	cmd := gitCommand(dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	if stderr.Len() > 0 {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil, fmt.Errorf("git %s: %w", args[0], err)
}

func gitRevParsePath(cwd string, args ...string) (string, error) {
	output, err := gitOutput(cwd, append([]string{"rev-parse"}, args...)...)
	if err != nil {
		return "", err
	}
	// Git prints the path verbatim before the platform's line ending.
	path := strings.TrimSuffix(string(output), "\n")
	if runtime.GOOS == "windows" {
		path = strings.TrimSuffix(path, "\r")
	}
	return filepath.FromSlash(path), nil
}

func gitWorktrees(cwd string) ([]string, error) {
	output, err := gitOutput(cwd, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for record := range strings.SplitSeq(string(output), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		path, ok := strings.CutPrefix(fields[0], "worktree ")
		if !ok || slices.Contains(fields, "bare") {
			continue
		}
		path = filepath.FromSlash(path)
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func addWorktree(cwd string, args []string, stdout, stderr io.Writer) error {
	roles, gitArgs, err := worktreeArguments(args)
	if err != nil {
		return err
	}
	created, err := createGitWorktree(cwd, gitArgs, stdout, stderr)
	if err != nil {
		return err
	}
	if err := changeRoles(created, roles, stdout); err != nil {
		return fmt.Errorf("worktree created at %q, but role setup failed: %w", created, err)
	}
	return nil
}

func createGitWorktree(cwd string, gitArgs []string, stdout, stderr io.Writer) (string, error) {
	common, err := gitRevParsePath(cwd, "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	// Keep creation and discovery together when skill-changer starts multiple
	// worktrees for the same repository.
	lock := flock.New(filepath.Join(common, "skill-changer-worktrees.lock"))
	if err := lock.Lock(); err != nil {
		return "", fmt.Errorf("lock worktree creation: %w", err)
	}
	defer lock.Close()

	before, err := gitWorktrees(cwd)
	if err != nil {
		return "", err
	}

	cmd := gitCommand(cwd, append([]string{"worktree", "add"}, gitArgs...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git worktree add: %w", err)
	}

	after, err := gitWorktrees(cwd)
	if err != nil {
		return "", fmt.Errorf("worktree created: %w", err)
	}
	return addedWorktree(before, after)
}

func addedWorktree(before, after []string) (string, error) {
	known := make(map[string]bool, len(before))
	for _, path := range before {
		known[path] = true
	}
	var created string
	count := 0
	for _, path := range after {
		if !known[path] {
			created = path
			count++
		}
	}
	if count != 1 {
		return "", fmt.Errorf("worktree created, but Git listed %d newly available worktrees; run load in the intended worktree", count)
	}
	return created, nil
}

func worktreeArguments(args []string) ([]string, []string, error) {
	var roles []string
	for len(args) > 0 {
		flag, value, equals := strings.Cut(args[0], "=")
		if flag != "--role" {
			break
		}
		args = args[1:]
		if !equals && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			value, args = args[0], args[1:]
		}
		if value == "" {
			return nil, nil, errors.New("--role requires a name")
		}
		roles = append(roles, value)
	}
	if len(roles) == 0 || len(args) == 0 {
		return nil, nil, errors.New("usage: " + worktreeUsage)
	}
	return roles, args, nil
}
