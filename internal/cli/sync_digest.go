package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// Compare text with LF endings, but verify the exact bytes moved by a
// transaction. The CRLF variant recognizes manifests written before LF
// normalization when a checkout has converted those files to LF.
type syncDigests struct {
	portable string
	exact    string
	crlf     string
}

// Older manifests recorded the bytes before any checkout conversion.
func (d syncDigests) matches(saved string) bool {
	return saved == d.portable || saved == d.exact || saved == d.crlf
}

func (view treeView) syncDigests(path string) (syncDigests, error) {
	portable, exact, crlf := sha256.New(), sha256.New(), sha256.New()
	all := io.MultiWriter(portable, exact, crlf)
	err := view.walk(path, func(name, relative string, info fs.FileInfo) error {
		relative = filepath.ToSlash(relative)
		if info.IsDir() {
			fmt.Fprintf(all, "d %q 0\n", relative)
			return nil
		}
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		// Stream binary assets without buffering the entire file.
		var buf bytes.Buffer
		if _, err := io.CopyN(&buf, file, 8192); err != nil && err != io.EOF {
			return err
		}
		if bytes.IndexByte(buf.Bytes(), 0) >= 0 {
			writeFileHeader(all, relative, 0, info.Size())
			_, err = io.Copy(all, io.MultiReader(&buf, file))
			return err
		}
		if _, err := buf.ReadFrom(file); err != nil {
			return err
		}
		data := buf.Bytes()
		write := func(w io.Writer, body []byte) {
			writeFileHeader(w, relative, 0, int64(len(body)))
			w.Write(body)
		}
		if bytes.IndexByte(data, '\n') < 0 || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			write(all, data)
			return nil
		}
		write(exact, data)
		lf := data
		if bytes.Contains(data, []byte("\r\n")) {
			lf = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		}
		write(portable, lf)
		if view == syncTargetTree {
			write(crlf, bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n")))
		}
		return nil
	})
	return syncDigests{
		portable: hex.EncodeToString(portable.Sum(nil)),
		exact:    hex.EncodeToString(exact.Sum(nil)),
		crlf:     hex.EncodeToString(crlf.Sum(nil)),
	}, err
}
