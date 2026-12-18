package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"path/filepath"
	"unicode/utf8"
)

// Sync compares LF-normalized text. Targets also need the exact bytes for
// rollback and the CRLF variant for manifests written before normalization.
type syncDigests struct {
	portable string
	exact    string
	crlf     string
}

func (d syncDigests) matches(saved string) bool {
	return saved != "" && (saved == d.portable || saved == d.exact || saved == d.crlf)
}

func (view treeView) syncDigests(path string) (syncDigests, error) {
	portable := sha256.New()
	var exact, crlf hash.Hash
	var all io.Writer = portable
	switch view {
	case syncStagedTree:
		exact = sha256.New()
		all = io.MultiWriter(portable, exact)
	case syncTargetTree:
		exact, crlf = sha256.New(), sha256.New()
		all = io.MultiWriter(portable, exact, crlf)
	}
	var buf bytes.Buffer
	err := view.walk(path, func(relative string, info fs.FileInfo, file io.Reader) error {
		relative = filepath.ToSlash(relative)
		if info.IsDir() {
			fmt.Fprintf(all, "d %q 0\n", relative)
			return nil
		}
		complete, err := readSyncContents(&buf, file)
		if err != nil {
			return err
		}
		if !complete {
			// Hash the binary prefix, then reuse its storage for the rest.
			writeFileHeader(all, relative, 0, info.Size())
			all.Write(buf.Bytes())
			return hashFileContents(all, file, buf.Bytes())
		}
		data := buf.Bytes()
		lf := syncLFContents(data)
		if lf == nil {
			writeFileDigest(all, relative, 0, data)
			return nil
		}
		writeFileDigest(portable, relative, 0, lf)
		if exact != nil {
			writeFileDigest(exact, relative, 0, data)
		}
		if crlf != nil {
			writeFileDigest(crlf, relative, 0, bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n")))
		}
		return nil
	})
	if err != nil {
		return syncDigests{}, err
	}
	sum := func(h hash.Hash) string {
		if h == nil {
			return ""
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	return syncDigests{portable: sum(portable), exact: sum(exact), crlf: sum(crlf)}, nil
}

// Buffer text for normalization. When a binary prefix is enough to rule out
// normalization, leave the rest available to stream from file.
func readSyncContents(buf *bytes.Buffer, file io.Reader) (complete bool, err error) {
	buf.Reset()
	_, err = io.CopyN(buf, file, 8192)
	if err == io.EOF {
		return true, nil
	}
	if err != nil || bytes.IndexByte(buf.Bytes(), 0) >= 0 {
		return false, err
	}
	_, err = buf.ReadFrom(file)
	return true, err
}

func syncLFContents(data []byte) []byte {
	if bytes.IndexByte(data, '\n') < 0 || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil
	}
	if bytes.Contains(data, []byte("\r\n")) {
		return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	return data
}
