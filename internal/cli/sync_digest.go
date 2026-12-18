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

const syncProbeSize = 8 * 1024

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
		lf, complete, err := readSyncContents(&buf, file)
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

// Buffer the original bytes and return LF-normalized text when applicable.
// A binary prefix leaves the remaining bytes available to stream from file.
func readSyncContents(buf *bytes.Buffer, file io.Reader) (lf []byte, complete bool, err error) {
	buf.Reset()
	if _, err := io.CopyN(buf, file, syncProbeSize); err != io.EOF {
		if err != nil || bytes.IndexByte(buf.Bytes(), 0) >= 0 {
			return nil, false, err
		}
		if _, err := buf.ReadFrom(file); err != nil {
			return nil, false, err
		}
	}
	data := buf.Bytes()
	if bytes.IndexByte(data, '\n') < 0 || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, true, nil
	}
	if bytes.Contains(data, []byte("\r\n")) {
		return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), true, nil
	}
	return data, true, nil
}
