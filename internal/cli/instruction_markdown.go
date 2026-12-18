package cli

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	markerPrefix    = "<!-- skill-changer:"
	markerSuffix    = " -->"
	generatedHeader = markerPrefix + "generated-v1" + markerSuffix
	commonMarker    = markerPrefix + "common" + markerSuffix
	roleMarker      = markerPrefix + "role "
	endMarker       = markerPrefix + "end" + markerSuffix
)

// The empty section name represents common instructions, ahead of all roles.
func instructionOrder(roles []string) []string {
	return append([]string{""}, roles...)
}

// An empty digest records that no override was generated.
func overrideDigest(text string) string {
	if text == "" {
		return ""
	}
	return fileDigest([]byte(text), 0)
}

func renderInstructions(sections map[string]instructionSection, order []string) string {
	var body strings.Builder
	body.WriteString(generatedHeader + "\n")
	hasInstructions := false
	for _, name := range order {
		section, exists := sections[name]
		if !exists {
			continue
		}
		marker := commonMarker
		if name != "" {
			marker = roleMarker + base64.RawURLEncoding.EncodeToString([]byte(name)) + markerSuffix
		}
		body.WriteString("\n" + marker + "\n")
		body.WriteString(section.Applied)
		body.WriteString(endMarker + "\n")
		hasInstructions = hasInstructions || strings.TrimSpace(section.Applied) != ""
	}
	if hasInstructions {
		return body.String()
	}
	return ""
}

// A nil map means the document is unmanaged. A generated document can
// have a header but no sections, in which case the map is empty.
func parseInstructions(text string) (map[string]string, error) {
	text, ok := strings.CutPrefix(text, generatedHeader+"\n")
	if !ok {
		return nil, nil
	}
	sections := make(map[string]string)
	var unmarked strings.Builder
	var name string
	sectionStart, offset := -1, 0
	for line := range strings.Lines(text) {
		lineStart := offset
		offset += len(line)
		marker := strings.TrimSuffix(line, "\n")
		switch {
		case marker == endMarker:
			if sectionStart < 0 {
				return nil, errors.New("unexpected end of instruction section")
			}
			sections[name] = text[sectionStart:lineStart]
			sectionStart = -1
		case marker == commonMarker || strings.HasPrefix(marker, roleMarker):
			if sectionStart >= 0 {
				return nil, errors.New("nested instruction sections")
			}
			name = ""
			if marker != commonMarker {
				encoded, closed := strings.CutSuffix(strings.TrimPrefix(marker, roleMarker), markerSuffix)
				decoded, err := base64.RawURLEncoding.DecodeString(encoded)
				if !closed || err != nil || len(decoded) == 0 {
					return nil, errors.New("invalid role section marker")
				}
				name = string(decoded)
			}
			if _, duplicate := sections[name]; duplicate {
				return nil, fmt.Errorf("duplicate instruction section %q", name)
			}
			sectionStart = offset
		default:
			if sectionStart < 0 {
				unmarked.WriteString(line)
			}
		}
	}
	if sectionStart >= 0 {
		return nil, errors.New("unterminated instruction section")
	}
	if trailing := strings.Trim(unmarked.String(), "\n"); strings.TrimSpace(trailing) != "" {
		sections[""] += "\n" + trailing + "\n"
	}
	return sections, nil
}

// The common section has an empty name. Report the first unknown name
// consistently, even when multiple markers have changed.
func unexpectedSection(sections map[string]string, known map[string]instructionSection) (string, bool) {
	var first string
	found := false
	for name := range sections {
		if _, ok := known[name]; !ok && (!found || name < first) {
			first, found = name, true
		}
	}
	return first, found
}

func normalizeMarkdown(path string, data []byte) (string, error) {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("%s: instructions must be UTF-8 text", path)
	}
	content := strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content, nil
}
