package cli

import (
	"cmp"
	"fmt"
	"os"
)

const modeImport = "import"

type defaults struct {
	Mode string `toml:"mode"`
}

type instructionConfig struct {
	Agents *instructionFile `toml:"agents" json:"agents,omitempty"`
	Claude *instructionFile `toml:"claude" json:"claude,omitempty"`
}

type instructionFile struct {
	Source string `toml:"source" json:"source"`
	Mode   string `toml:"mode" json:"mode"`
}

func (files instructionConfig) resolve(prefix, defaultMode string) error {
	if err := files.Agents.resolve(prefix, "agents", defaultMode); err != nil {
		return err
	}
	return files.Claude.resolve(prefix, "claude", defaultMode)
}

func (file *instructionFile) resolve(prefix, name, defaultMode string) error {
	if file == nil {
		return nil
	}
	key := prefix + "." + name
	if file.Source == "" {
		return fmt.Errorf("%s.source is required", key)
	}
	file.Mode = cmp.Or(file.Mode, defaultMode)
	if name == "claude" && file.Mode == modeImport {
		return nil
	}
	return checkMode(key+".mode", file.Mode)
}

func (files instructionConfig) withDefaults(shared instructionConfig) instructionConfig {
	return instructionConfig{
		Agents: cmp.Or(files.Agents, shared.Agents),
		Claude: cmp.Or(files.Claude, shared.Claude),
	}
}

type skillSpec struct {
	name string
	mode string
}

func (r role) skillNames() []string {
	names := make([]string, len(r.skills))
	for i, skill := range r.skills {
		names[i] = skill.name
	}
	return names
}

func checkMode(key, mode string) error {
	if mode != skillModeLink && mode != skillModeCopy {
		return fmt.Errorf("%s must be %q or %q, got %q", key, skillModeLink, skillModeCopy, mode)
	}
	return nil
}

func (cfg *config) resolveDefaults() (string, error) {
	if err := checkMode("defaults.mode", cfg.Defaults.Mode); err != nil {
		return "", err
	}
	if cfg.Instructions.Agents != nil && cfg.AgentsBase != "" {
		return "", fmt.Errorf("set either instructions.agents or agents_base, not both")
	}
	if cfg.Instructions.Claude != nil && cfg.Claude {
		return "", fmt.Errorf("set either instructions.claude or claude = true, not both")
	}
	if err := cfg.Instructions.resolve("instructions", cfg.Defaults.Mode); err != nil {
		return "", err
	}
	if cfg.LegacyMode == nil {
		return cfg.Defaults.Mode, nil
	}
	return *cfg.LegacyMode, checkMode("skill_mode", *cfg.LegacyMode)
}

func (cfg *config) resolveRoles(root *os.Root) error {
	skillMode, err := cfg.resolveDefaults()
	if err != nil {
		return err
	}
	hasDir, err := directoryExists(root, stateDirectory)
	if err != nil {
		return err
	}
	for _, name := range sortedKeys(cfg.Roles) {
		r := cfg.Roles[name]
		// A mode-only entry gets its source from the role directory.
		if hasDir && validRoleDirectory(name) {
			if err := r.discoverFiles(root, name); err != nil {
				return err
			}
		}
		if err := r.resolve("roles."+name, cfg.Defaults.Mode); err != nil {
			return err
		}
		for i, entry := range r.Entries {
			skill, err := parseSkill(entry, skillMode)
			if err != nil {
				return fmt.Errorf("roles.%s.skills[%d]: %w", name, i, err)
			}
			r.skills = append(r.skills, skill)
		}
		r.Entries = nil
		cfg.Roles[name] = r
	}
	return nil
}

// TOML allows mixing bare names with inline tables in the same array.
func parseSkill(entry any, defaultMode string) (skillSpec, error) {
	switch v := entry.(type) {
	case string:
		return skillSpec{v, defaultMode}, nil
	case map[string]any:
		name, ok := v["name"].(string)
		if !ok || name == "" {
			return skillSpec{}, fmt.Errorf("expected a nonempty skill name")
		}
		for _, key := range sortedKeys(v) {
			if key != "name" && key != "mode" {
				return skillSpec{}, fmt.Errorf("unknown skill field %q", key)
			}
		}
		mode := defaultMode
		if raw, exists := v["mode"]; exists {
			mode, _ = raw.(string)
			if err := checkMode("mode", mode); err != nil {
				return skillSpec{}, err
			}
		}
		return skillSpec{name, mode}, nil
	default:
		return skillSpec{}, fmt.Errorf("expected a skill name or inline table")
	}
}
