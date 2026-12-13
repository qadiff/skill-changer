package cli

import (
	"cmp"
	"fmt"
)

const modeImport = "import"

type defaults struct {
	Mode string `toml:"mode"`
}

type instructionConfig struct {
	Agents *instructionFile `toml:"agents"`
	Claude *instructionFile `toml:"claude"`
}

type instructionFile struct {
	Source string `toml:"source"`
	Mode   string `toml:"mode"`
}

func (file *instructionFile) resolve(name, defaultMode string) error {
	if file == nil {
		return nil
	}
	if file.Source == "" {
		return fmt.Errorf("instructions.%s.source is required", name)
	}
	file.Mode = cmp.Or(file.Mode, defaultMode)
	if name == "claude" && file.Mode == modeImport {
		return nil
	}
	return checkMode("instructions."+name+".mode", file.Mode)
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

func (cfg *config) resolveModes() error {
	if err := checkMode("defaults.mode", cfg.Defaults.Mode); err != nil {
		return err
	}
	if cfg.Instructions.Agents != nil && cfg.AgentsBase != "" {
		return fmt.Errorf("set either instructions.agents or agents_base, not both")
	}
	if cfg.Instructions.Claude != nil && cfg.Claude {
		return fmt.Errorf("set either instructions.claude or claude = true, not both")
	}
	if err := cfg.Instructions.Agents.resolve("agents", cfg.Defaults.Mode); err != nil {
		return err
	}
	if err := cfg.Instructions.Claude.resolve("claude", cfg.Defaults.Mode); err != nil {
		return err
	}
	skillMode := cfg.Defaults.Mode
	if cfg.LegacyMode != nil {
		if err := checkMode("skill_mode", *cfg.LegacyMode); err != nil {
			return err
		}
		skillMode = *cfg.LegacyMode
	}
	for _, name := range sortedKeys(cfg.Roles) {
		r := cfg.Roles[name]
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
