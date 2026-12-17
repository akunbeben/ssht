package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".ssht"), nil
}

func ConfigPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func ProfilesDir() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "profiles"), nil
}

func ValidateProfileName(name string) error {
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("profile name %q is not allowed", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.':
		default:
			return fmt.Errorf("profile name %q may only contain letters, numbers, '.', '_' and '-'", name)
		}
	}
	return nil
}

// Load reads config.json and every profile file. A profile file that cannot
// be read or parsed is an error: skipping it would let a later Save replace it.
func Load() (*Config, error) {
	cfgPath, pDir, err := ensureDirs()
	if err != nil {
		return nil, err
	}

	global, err := os.ReadFile(cfgPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config: %w", err)
	}

	entries, err := os.ReadDir(pDir)
	if err != nil {
		return nil, fmt.Errorf("read profiles dir: %w", err)
	}
	profiles := map[string][]byte{}
	for _, f := range entries {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(pDir, f.Name()))
		if err != nil {
			return nil, fmt.Errorf("read profile: %w", err)
		}
		profiles[strings.TrimSuffix(f.Name(), ".json")] = data
	}

	cfg, err := assemble(global, profiles)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Dir(cfgPath), err)
	}
	// Writes what is missing: a first config.json, the default profile, or
	// profiles that an old version kept inside config.json.
	if err := Save(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// assemble builds a Config from file contents. global is nil when config.json
// does not exist. profiles maps a profile name to the content of its file.
func assemble(global []byte, profiles map[string][]byte) (*Config, error) {
	cfg := &Config{saved: map[string][]byte{}}
	if global != nil {
		if err := json.Unmarshal(global, cfg); err != nil {
			return nil, fmt.Errorf("parse config.json: %w", err)
		}
	}
	// Old versions kept profiles inside config.json. Leaving its snapshot
	// empty makes Save rewrite it without them.
	legacy := len(cfg.Profiles) > 0
	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]Profile)
	}

	for name, data := range profiles {
		var p Profile
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("parse profiles/%s.json: %w", name, err)
		}
		if p.Name == "" {
			p.Name = name
		}
		cfg.Profiles[name] = p
	}

	normalize(cfg)

	// Snapshot what is on disk in the form Save writes, so a file that only
	// differs in formatting counts as unchanged.
	for name := range profiles {
		data, err := json.MarshalIndent(cfg.Profiles[name], "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal profile %q: %w", name, err)
		}
		cfg.saved[name] = data
	}
	if global != nil && !legacy {
		data, err := marshalGlobal(cfg)
		if err != nil {
			return nil, err
		}
		cfg.savedGlobal = data
	}
	return cfg, nil
}

// savePlan lists the files Save must touch.
type savePlan struct {
	global   []byte            // new config.json, or nil when it is unchanged
	profiles map[string][]byte // new content by profile name, changed ones only
	deleted  []string          // profiles that were loaded and then removed
}

// planSave compares cfg with its snapshot of the files on disk. Writing only
// the difference lets another running ssht keep its edits to other profiles.
func planSave(cfg *Config) (savePlan, error) {
	plan := savePlan{profiles: map[string][]byte{}}
	for name := range cfg.Profiles {
		if err := ValidateProfileName(name); err != nil {
			return plan, err
		}
	}

	global, err := marshalGlobal(cfg)
	if err != nil {
		return plan, err
	}
	if !bytes.Equal(global, cfg.savedGlobal) {
		plan.global = global
	}

	for name, p := range cfg.Profiles {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return plan, fmt.Errorf("marshal profile %q: %w", name, err)
		}
		if !bytes.Equal(data, cfg.saved[name]) {
			plan.profiles[name] = data
		}
	}
	for name := range cfg.saved {
		if _, ok := cfg.Profiles[name]; !ok {
			plan.deleted = append(plan.deleted, name)
		}
	}
	return plan, nil
}

// Save writes the files that changed since cfg was loaded or last saved, and
// removes the file of a profile that was loaded and then deleted from cfg.
func Save(cfg *Config) error {
	normalize(cfg)
	plan, err := planSave(cfg)
	if err != nil {
		return err
	}

	cfgPath, pDir, err := ensureDirs()
	if err != nil {
		return err
	}
	if cfg.saved == nil {
		cfg.saved = map[string][]byte{}
	}

	if plan.global != nil {
		if err := writeFileAtomic(cfgPath, plan.global); err != nil {
			return fmt.Errorf("write global config: %w", err)
		}
		cfg.savedGlobal = plan.global
	}
	for name, data := range plan.profiles {
		if err := writeFileAtomic(filepath.Join(pDir, name+".json"), data); err != nil {
			return fmt.Errorf("write profile %q: %w", name, err)
		}
		cfg.saved[name] = data
	}
	for _, name := range plan.deleted {
		if err := os.Remove(filepath.Join(pDir, name+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete profile %q: %w", name, err)
		}
		delete(cfg.saved, name)
	}
	return nil
}

func marshalGlobal(cfg *Config) ([]byte, error) {
	global := *cfg
	global.Profiles = nil
	data, err := json.MarshalIndent(global, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal global config: %w", err)
	}
	return data, nil
}

func ensureDirs() (cfgPath, profilesDir string, err error) {
	if cfgPath, err = ConfigPath(); err != nil {
		return "", "", err
	}
	if profilesDir, err = ProfilesDir(); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(profilesDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create config dir: %w", err)
	}
	return cfgPath, profilesDir, nil
}

// writeFileAtomic replaces path in one rename, so a crash never leaves a
// half-written file behind.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func normalize(cfg *Config) {
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	if cfg.LastProfile == "" {
		for name := range cfg.Profiles {
			cfg.LastProfile = name
			break
		}
	}
	if cfg.LastProfile == "" {
		cfg.LastProfile = "default"
	}
	if _, ok := cfg.Profiles[cfg.LastProfile]; !ok {
		cfg.Profiles[cfg.LastProfile] = Profile{Name: cfg.LastProfile, Servers: []Server{}}
	}
	for name, profile := range cfg.Profiles {
		if profile.Name == "" {
			profile.Name = name
		}
		if profile.Servers == nil {
			profile.Servers = []Server{}
		}
		cfg.Profiles[name] = profile
	}
}
