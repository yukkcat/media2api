package selfupdate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// State is the small durable handoff shared by the running application and
// its supervisor. It deliberately contains no user credentials or raw errors.
type State struct {
	Supported      bool      `json:"supported"`
	Phase          string    `json:"phase"`
	CurrentVersion string    `json:"current_version"`
	TargetVersion  string    `json:"target_version"`
	ErrorCode      string    `json:"error_code"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func readState(directory string) (State, error) {
	var state State
	content, err := os.ReadFile(filepath.Join(directory, "state.json"))
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(content, &state); err != nil {
		return State{}, err
	}
	return state, nil
}

func writeState(directory string, state State) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	content, err := json.Marshal(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".state-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(directory, "state.json")); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func stateOrEmpty(directory string) (State, error) {
	state, err := readState(directory)
	if errors.Is(err, os.ErrNotExist) {
		return State{Phase: "IDLE"}, nil
	}
	return state, err
}
