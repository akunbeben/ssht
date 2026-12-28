package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// LocalFiles are the paths in the config dir that belong to this device
// only. Sync must leave them out.
var LocalFiles = []string{"/state.json", "/sync-error", "/sessions/", "/agent/"}

type localState struct {
	LastUsed map[string]int64 `json:"last_used"` // server ID to unix seconds
}

func statePath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state.json"), nil
}

// LoadUsage returns when each server was last connected to, by server ID.
// A missing or unreadable file is an empty history, not an error.
func LoadUsage() map[string]int64 {
	state := localState{}
	if path, err := statePath(); err == nil {
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &state)
		}
	}
	if state.LastUsed == nil {
		state.LastUsed = map[string]int64{}
	}
	return state.LastUsed
}

// RecordUse stores that the server was used at the given time and returns the
// updated history.
func RecordUse(id string, at time.Time) (map[string]int64, error) {
	used := LoadUsage()
	used[id] = at.Unix()
	path, err := statePath()
	if err != nil {
		return used, err
	}
	data, err := json.MarshalIndent(localState{LastUsed: used}, "", "  ")
	if err != nil {
		return used, err
	}
	return used, WriteFileAtomic(path, data)
}
