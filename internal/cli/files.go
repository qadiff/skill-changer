package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func openResolvedRoot(path string) (*os.Root, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(resolved)
}

// Inspect all components so a write or rollback can detect directory links.
func inspectPath(root *os.Root, path string) (fs.FileInfo, error) {
	return inspectItemPath(root, path, false)
}

func directoryExists(root *os.Root, path string) (bool, error) {
	info, err := inspectPath(root, path)
	if err != nil || info == nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("expected a directory at %q", path)
	}
	return true, nil
}

func inspectItemPath(root *os.Root, path string, allowLeafLink bool) (fs.FileInfo, error) {
	var resolved string
	remaining := filepath.ToSlash(path)
	for {
		part, rest, hasChild := strings.Cut(remaining, "/")
		resolved = filepath.Join(resolved, part)
		info, err := root.Lstat(resolved)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 && (hasChild || !allowLeafLink) {
			return nil, fmt.Errorf("path is a symbolic link: %q", resolved)
		}
		if !hasChild {
			return info, nil
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("expected a directory at %q", resolved)
		}
		remaining = rest
	}
}

// Keep the version of the bytes used for planning, even if the file changes
// before its replacement is staged.
type fileVersion struct {
	mode   fs.FileMode
	digest string
}

func readWorktreeFile(root *os.Root, path string) ([]byte, *fileVersion, error) {
	info, err := inspectPath(root, path)
	if err != nil || info == nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("expected a regular file at %q", path)
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return data, &fileVersion{info.Mode().Perm(), fileDigest(data, info.Mode().Perm())}, nil
}

func lineEndingForAppend(text string) string {
	if last := strings.LastIndexByte(text, '\n'); last > 0 && text[last-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

type treeView uint8

const (
	fullTree treeView = iota
	syncSourceTree
	syncStagedTree
	syncTargetTree
)

type copyContents func(relative string, input io.Reader) (io.Reader, error)

func (view treeView) copy(source, destination string, contents copyContents) error {
	return view.walk(source, func(relative string, info fs.FileInfo, input io.Reader) error {
		target := filepath.Join(destination, relative)
		if info.IsDir() {
			return os.Mkdir(target, info.Mode().Perm()|0o700)
		}
		if contents != nil {
			var err error
			input, err = contents(relative, input)
			if err != nil {
				return err
			}
		}
		output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(output, input)
		return errors.Join(err, output.Close())
	})
}

type digestScope uint8

const (
	digestContents digestScope = iota
	digestWithPermissions
)

func fileDigest(data []byte, mode fs.FileMode) string {
	hash := sha256.New()
	writeFileDigest(hash, ".", mode, data)
	return hex.EncodeToString(hash.Sum(nil))
}

func writeFileDigest(hash io.Writer, name string, permissions fs.FileMode, data []byte) {
	writeFileHeader(hash, name, permissions, int64(len(data)))
	hash.Write(data)
}

func writeFileHeader(hash io.Writer, name string, permissions fs.FileMode, size int64) {
	fmt.Fprintf(hash, "f %q %o %d\n", name, permissions, size)
}

func hashFileContents(hash io.Writer, file io.Reader, scratch []byte) error {
	// Hide os.File.WriteTo so CopyBuffer reuses scratch for every file.
	_, err := io.CopyBuffer(hash, struct{ io.Reader }{file}, scratch)
	return err
}

func itemDigest(path string, scope digestScope) (string, error) {
	hash := sha256.New()
	var scratch []byte
	err := fullTree.walk(path, func(relative string, info fs.FileInfo, file io.Reader) error {
		relative = filepath.ToSlash(relative)
		var permissions fs.FileMode
		if scope == digestWithPermissions {
			permissions = info.Mode().Perm()
		}
		if info.IsDir() {
			fmt.Fprintf(hash, "d %q %o\n", relative, permissions)
			return nil
		}
		writeFileHeader(hash, relative, permissions, info.Size())
		if scratch == nil {
			scratch = make([]byte, 32*1024)
		}
		return hashFileContents(hash, file, scratch)
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

// walk supplies a reader for each regular file and nil for directories.
// A nil visitor validates the tree for linking without opening files.
func (view treeView) walk(base string, visit func(relative string, info fs.FileInfo, file io.Reader) error) error {
	return filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != base && isMetadataName(entry.Name()) {
			switch view {
			case syncSourceTree:
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			case syncStagedTree, syncTargetTree:
				// Replacing the whole item would also discard local metadata.
				return fmt.Errorf("managed skill contains local metadata: %q", path)
			}
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular file or directory at %q", path)
		}
		if visit == nil {
			return nil
		}
		relative, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return visit(relative, info, nil)
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		return visit(relative, info, file)
	})
}
