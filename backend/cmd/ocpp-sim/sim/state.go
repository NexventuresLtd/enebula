package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// stateFile is what --state-file keeps between runs: only the meter
// registers, so Energy.Active.Import.Register continues instead of starting
// over. A transaction that was running is not restored (the charger "lost"
// it, as after a power cut), so the CSMS sees it as interrupted.
type stateFile struct {
	Version int `json:"version"`
	// RegisterWh holds the Energy.Active.Import.Register of connector 1, 2, ...
	RegisterWh []int64 `json:"register_wh"`
}

const stateVersion = 1

// loadState reads the state file. A missing file is not an error (first run).
func loadState(path string) ([]int64, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the state file: %w", err)
	}
	var st stateFile
	if err := json.Unmarshal(b, &st); err != nil || st.Version != stateVersion {
		return nil, errors.New("the state file is not valid: delete it to start the meter registers over")
	}
	for _, v := range st.RegisterWh {
		if v < 0 {
			return nil, errors.New("the state file is not valid: delete it to start the meter registers over")
		}
	}
	return st.RegisterWh, nil
}

// saveState writes the registers atomically (temp file, then rename), readable
// only by the owner.
func saveState(path string, registers []int64) error {
	b, err := json.Marshal(stateFile{Version: stateVersion, RegisterWh: registers})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ocpp-sim-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
