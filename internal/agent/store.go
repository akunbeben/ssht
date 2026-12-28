package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/akunbeben/ssht/internal/config"
)

// Dir is where agent state of this device lives. It is created when missing.
// Sync leaves it out, so access given on one device stays there.
func Dir() (string, error) {
	base, err := config.ConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "agent")
	return dir, os.MkdirAll(dir, 0o700)
}

// LoadAccess reads the grants. An unreadable file is an error, so a damaged
// file never opens a server.
func LoadAccess() (Access, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "access.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Access{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read agent access: %w", err)
	}
	access := Access{}
	if err := json.Unmarshal(data, &access); err != nil {
		return nil, fmt.Errorf("parse agent access: %w", err)
	}
	return access, nil
}

// SaveAccess replaces the stored grants.
func SaveAccess(a Access) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(dir, "access.json"), data)
}

// Record appends r to the log of the month it started in.
func Record(r Run) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, logName(r.Time)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write agent log: %w", err)
	}
	// One write per line keeps lines of parallel runs whole. The line break
	// comes first, so a line cut off by a crash does not spoil this one.
	_, err = f.Write(append([]byte("\n"), line...))
	return errors.Join(err, f.Close())
}

// LoadRuns returns every logged run, oldest first.
func LoadRuns() ([]Run, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(dir, "log-*.jsonl"))
	if err != nil {
		return nil, err
	}
	var lines []Run
	for _, path := range paths { // Glob sorts, so months are in order
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read agent log: %w", err)
		}
		lines = append(lines, parseLog(data)...)
	}
	return mergeRuns(lines), nil
}
