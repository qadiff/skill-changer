package cli

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

type tomlSettingsTable struct {
	key        string
	kind       unstable.Kind // Invalid for implicit tables, KeyValue for tables defined by dotted keys.
	offset     int
	hasEntries bool
	children   map[string]*tomlSettingsTable
}

type tomlSettingsEdit struct {
	offset      int
	header      string
	inline      bool
	hasEntries  bool
	assignments []string
}

func insertTOMLSettings(current []byte, missing map[string]any) ([]byte, error) {
	root, err := indexTOMLSettings(current)
	if err != nil {
		return nil, err
	}
	var edits []*tomlSettingsEdit
	if err := root.addSettings(missing, "", "", len(current), nil, &edits); err != nil {
		return nil, err
	}
	slices.SortStableFunc(edits, func(a, b *tomlSettingsEdit) int {
		if a.offset == b.offset {
			// An assignment at EOF belongs before any new table header.
			return cmp.Compare(a.header, b.header)
		}
		return cmp.Compare(a.offset, b.offset)
	})

	newline := "\n"
	if i := bytes.IndexByte(current, '\n'); i > 0 && current[i-1] == '\r' {
		newline = "\r\n"
	}
	var result bytes.Buffer
	previous := 0
	for _, edit := range edits {
		result.Write(current[previous:edit.offset])
		previous = edit.offset
		if edit.inline {
			result.WriteString(strings.Join(edit.assignments, ", "))
			if edit.hasEntries {
				result.WriteByte(',')
				if !strings.ContainsRune(" \t\r\n", rune(current[edit.offset])) {
					result.WriteByte(' ')
				}
			}
			continue
		}
		if data := result.Bytes(); len(data) > 0 && data[len(data)-1] != '\n' {
			result.WriteString(newline)
		}
		if edit.header != "" {
			result.WriteString("[" + edit.header + "]" + newline)
		}
		result.WriteString(strings.Join(edit.assignments, newline) + newline)
	}
	result.Write(current[previous:])

	merged := result.Bytes()
	if _, err := settingsTOML.decode(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

func indexTOMLSettings(current []byte) (*tomlSettingsTable, error) {
	root := &tomlSettingsTable{kind: unstable.Table}
	section := root
	parser := unstable.Parser{}
	parser.Reset(current)
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			section = root.descend(&parser, node.Key(), false)
			if section != nil {
				section.kind = node.Kind
				section.offset = tomlLineEnd(current, int(node.Child().Raw.Offset))
			}
		case unstable.KeyValue:
			// Defaults never merge into the individual elements of an array.
			if section != nil && section.kind != unstable.ArrayTable {
				section.indexValue(&parser, node)
				section.offset = tomlLineEnd(current, int(node.Raw.Offset+node.Raw.Length))
			}
		}
	}
	return root, parser.Error()
}

func tomlLineEnd(data []byte, offset int) int {
	lf := bytes.IndexByte(data[offset:], '\n')
	if lf == -1 {
		return len(data)
	}
	return offset + lf + 1
}

func (t *tomlSettingsTable) descend(parser *unstable.Parser, keys unstable.Iterator, dotted bool) *tomlSettingsTable {
	for keys.Next() {
		if t.kind == unstable.ArrayTable {
			return nil
		}
		node := keys.Node()
		key := string(node.Data)
		child := t.children[key]
		if child == nil {
			if t.children == nil {
				t.children = make(map[string]*tomlSettingsTable)
			}
			child = &tomlSettingsTable{key: string(parser.Raw(node.Raw))}
			t.children[key] = child
		}
		if dotted && child.kind == unstable.Invalid {
			child.kind = unstable.KeyValue
		}
		t = child
	}
	return t
}

func (t *tomlSettingsTable) indexValue(parser *unstable.Parser, node *unstable.Node) {
	table := t.descend(parser, node.Key(), true)
	value := node.Value()
	if value.Kind == unstable.InlineTable {
		table.kind = unstable.InlineTable
		// The parser's range for an inline table covers its opening brace.
		table.offset = int(value.Raw.Offset + value.Raw.Length)
		table.hasEntries = value.Child().Valid()
		for entry := value.Children(); entry.Next(); {
			table.indexValue(parser, entry.Node())
		}
	}
}

func (t *tomlSettingsTable) addSettings(missing map[string]any, fullPath, dottedPath string, eof int, edit *tomlSettingsEdit, edits *[]*tomlSettingsEdit) error {
	newEdit := t.kind != unstable.KeyValue
	if newEdit {
		edit = &tomlSettingsEdit{
			offset: t.offset, inline: t.kind == unstable.InlineTable, hasEntries: t.hasEntries,
		}
		if t.kind == unstable.Invalid {
			// A table created implicitly by a child header can be declared later.
			edit.offset = eof
			edit.header = strings.TrimSuffix(fullPath, ".")
		}
		dottedPath = ""
	}
	for _, key := range sortedKeys(missing) {
		value := missing[key]
		if child := t.children[key]; child != nil {
			children, ok := value.(map[string]any)
			if !ok || child.kind == unstable.ArrayTable {
				return fmt.Errorf("cannot add TOML settings at %s%s", fullPath, child.key)
			}
			if err := child.addSettings(children, fullPath+child.key+".", dottedPath+child.key+".", eof, edit, edits); err != nil {
				return err
			}
			continue
		}
		var assignment strings.Builder
		assignment.WriteString(dottedPath)
		if err := toml.NewEncoder(&assignment).SetTablesInline(true).Encode(map[string]any{key: value}); err != nil {
			return err
		}
		edit.assignments = append(edit.assignments, strings.TrimSuffix(assignment.String(), "\n"))
	}
	if newEdit && len(edit.assignments) != 0 {
		*edits = append(*edits, edit)
	}
	return nil
}
