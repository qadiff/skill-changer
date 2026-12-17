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

type tomlSettingsPlan struct {
	current []byte
	edits   []tomlSettingsEdit
}

type tomlSettingsEdit struct {
	prefix      string // Already supplied by the enclosing table or inline table.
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
	plan := tomlSettingsPlan{current: current}
	if err := plan.add(root, missing, "", nil); err != nil {
		return nil, err
	}
	merged := plan.apply()
	if _, err := settingsTOML.decode(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

func (plan tomlSettingsPlan) apply() []byte {
	current := plan.current
	slices.SortStableFunc(plan.edits, func(a, b tomlSettingsEdit) int {
		// An assignment at EOF belongs before any new table header.
		return cmp.Or(cmp.Compare(a.offset, b.offset), cmp.Compare(a.header, b.header))
	})
	newline := "\n"
	if i := bytes.IndexByte(current, '\n'); i > 0 && current[i-1] == '\r' {
		newline = "\r\n"
	}
	var result bytes.Buffer
	previous := 0
	for _, edit := range plan.edits {
		result.Write(current[previous:edit.offset])
		previous = edit.offset
		edit.writeTo(&result, current, newline)
	}
	result.Write(current[previous:])
	return result.Bytes()
}

func (edit tomlSettingsEdit) writeTo(result *bytes.Buffer, current []byte, newline string) {
	if edit.inline {
		result.WriteString(strings.Join(edit.assignments, ", "))
		if edit.hasEntries {
			result.WriteByte(',')
			if !strings.ContainsRune(" \t\r\n", rune(current[edit.offset])) {
				result.WriteByte(' ')
			}
		}
		return
	}
	if data := result.Bytes(); len(data) > 0 && data[len(data)-1] != '\n' {
		result.WriteString(newline)
	}
	if edit.header != "" {
		result.WriteString("[" + edit.header + "]" + newline)
	}
	result.WriteString(strings.Join(edit.assignments, newline) + newline)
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

// Dotted keys share their parent's insertion point. All other tables
// collect a separate edit at their own position in the original document.
func (plan *tomlSettingsPlan) add(t *tomlSettingsTable, missing map[string]any, path string, edit *tomlSettingsEdit) error {
	newEdit := t.kind != unstable.KeyValue
	if newEdit {
		edit = &tomlSettingsEdit{
			prefix: path, offset: t.offset,
			inline: t.kind == unstable.InlineTable, hasEntries: t.hasEntries,
		}
		if t.kind == unstable.Invalid {
			// A table created implicitly by a child header can be declared later.
			edit.offset = len(plan.current)
			edit.header = strings.TrimSuffix(path, ".")
		}
	}
	for _, key := range sortedKeys(missing) {
		value := missing[key]
		if child := t.children[key]; child != nil {
			children, ok := value.(map[string]any)
			if !ok || child.kind == unstable.ArrayTable {
				return fmt.Errorf("cannot add TOML settings at %s%s", path, child.key)
			}
			if err := plan.add(child, children, path+child.key+".", edit); err != nil {
				return err
			}
			continue
		}
		var assignment strings.Builder
		assignment.WriteString(strings.TrimPrefix(path, edit.prefix))
		if err := toml.NewEncoder(&assignment).SetTablesInline(true).Encode(map[string]any{key: value}); err != nil {
			return err
		}
		edit.assignments = append(edit.assignments, strings.TrimSuffix(assignment.String(), "\n"))
	}
	if newEdit && len(edit.assignments) != 0 {
		plan.edits = append(plan.edits, *edit)
	}
	return nil
}
