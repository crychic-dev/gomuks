package slidingsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Cursors is the connection state that must survive restarts.
type Cursors struct {
	Pos           string `json:"pos,omitzero"`
	ToDeviceSince string `json:"to_device_since,omitzero"`
}

// CursorStore persists Cursors. Callers save only after the matching response is
// committed to the database, so a crash leaves the cursors behind the data, never ahead.
type CursorStore interface {
	Load() (Cursors, error)
	Save(Cursors) error
	Clear() error
}

// FileCursorStore keeps cursors in a JSON file beside the database instead of a schema change.
type FileCursorStore struct {
	Path string
}

var _ CursorStore = (*FileCursorStore)(nil)

func (s *FileCursorStore) Load() (Cursors, error) {
	var c Cursors
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	} else if err != nil {
		return c, err
	}
	if err = json.Unmarshal(data, &c); err != nil {
		return Cursors{}, fmt.Errorf("failed to parse %s: %w", s.Path, err)
	}
	return c, nil
}

func (s *FileCursorStore) Save(c Cursors) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), filepath.Base(s.Path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path)
}

func (s *FileCursorStore) Clear() error {
	err := os.Remove(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
