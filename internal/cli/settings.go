package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/pelletier/go-toml/v2"
)

type settingsFormat uint8

const (
	settingsJSON settingsFormat = iota
	settingsTOML
)

// Settings are opt-in defaults: existing project values always win.
func prepareSettings(tx *transaction, cfg config, skillTargets []string, instructions preparedInstructions) error {
	if len(cfg.Settings) == 0 {
		return nil
	}
	root := tx.root.Name()
	destinations := sortedKeys(cfg.Settings)
	// Current and previous target directories cover every staged skill change.
	outputs := slices.Concat(skillTargets, []string{stateDirectory}, destinations, instructions.outputs)
	firstSetting := len(tx.changes)
	for _, destination := range destinations {
		var format settingsFormat
		switch destination {
		case ".mcp.json", ".claude/settings.json":
			format = settingsJSON
		case ".codex/config.toml":
			format = settingsTOML
		default:
			return fmt.Errorf("unsupported settings destination %q", destination)
		}
		absolute := pathFrom(root, destination)
		if overlapsAnyPath(root, absolute, skillTargets) {
			return fmt.Errorf("settings destination %q overlaps skill target", destination)
		}
		if pathsOverlap(absolute, cfg.Source) {
			return fmt.Errorf("settings destination %q overlaps skill source", destination)
		}

		source, err := resolveInput(root, cfg.Settings[destination])
		if err != nil {
			return fmt.Errorf("settings source for %q: %w", destination, err)
		}
		if overlapsAnyPath(root, source, outputs) {
			return fmt.Errorf("settings source for %q overlaps managed output", destination)
		}
		if err := stageSettingDefaults(tx, destination, source, format); err != nil {
			return err
		}
	}
	for _, item := range tx.changes[firstSetting:] {
		if overlapsAnyPath(root, pathFrom(root, item.Path), instructions.sources) {
			return fmt.Errorf("settings destination %q overlaps instruction source", item.Path)
		}
	}
	return nil
}

func stageSettingDefaults(tx *transaction, destination, source string, format settingsFormat) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("settings source for %q must be a regular file", destination)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	defaults, err := format.decode(data)
	if err != nil {
		return fmt.Errorf("invalid settings source for %q: %w", destination, err)
	}
	current, destinationInfo, err := readWorktreeFile(tx.root, destination)
	if err != nil {
		return err
	}
	if destinationInfo != nil {
		data, err = format.mergeDefaults(destination, current, defaults)
		if err != nil || data == nil {
			return err
		}
	}
	return tx.stageFileWithExistingMode(destination, data, 0o600, destinationInfo)
}

// A nil result leaves the original file untouched, including its formatting.
func (format settingsFormat) mergeDefaults(destination string, current []byte, defaults map[string]any) ([]byte, error) {
	existing, err := format.decode(current)
	if err != nil {
		return nil, fmt.Errorf("invalid settings destination %q: %w", destination, err)
	}
	missing := fillSettings(existing, defaults, "")
	if len(missing) == 0 {
		return nil, nil
	}
	var merged []byte
	if format == settingsTOML {
		merged, err = insertTOMLSettings(current, missing)
	} else {
		merged, err = marshalJSONFile(existing)
	}
	if err != nil {
		return nil, fmt.Errorf("merge settings for %q: %w", destination, err)
	}
	return merged, nil
}

func (format settingsFormat) decode(data []byte) (map[string]any, error) {
	var value map[string]any
	if format == settingsTOML {
		if err := toml.Unmarshal(data, &value); err != nil {
			return nil, err
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		trailing := data[decoder.InputOffset():]
		if len(bytes.Trim(trailing, " \t\r\n")) != 0 {
			return nil, errors.New("expected one JSON object")
		}
	}
	if value == nil {
		return nil, errors.New("expected a settings object")
	}
	return value, nil
}

func fillSettings(existing, defaults map[string]any, objectKey string) map[string]any {
	// Each MCP server has its own transport settings. Fill missing server
	// entries while keeping existing definitions whole.
	mergeChildren := objectKey != "mcpServers" && objectKey != "mcp_servers"
	missing := make(map[string]any)
	for key, value := range defaults {
		current, exists := existing[key]
		if !exists {
			existing[key] = value
			missing[key] = value
			continue
		}
		currentMap, currentOK := current.(map[string]any)
		defaultMap, defaultOK := value.(map[string]any)
		if mergeChildren && currentOK && defaultOK {
			if children := fillSettings(currentMap, defaultMap, key); len(children) != 0 {
				missing[key] = children
			}
		}
	}
	return missing
}
