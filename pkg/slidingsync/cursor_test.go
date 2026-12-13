package slidingsync

import (
	"path/filepath"
	"testing"
)

func TestFileCursorStore(t *testing.T) {
	s := &FileCursorStore{Path: filepath.Join(t.TempDir(), "sliding.json")}
	if c, err := s.Load(); err != nil || c != (Cursors{}) {
		t.Fatalf("missing file: %v %v", c, err)
	}
	want := Cursors{Pos: "p2", ToDeviceSince: "t9"}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(); err != nil || got != want {
		t.Fatalf("got %v %v", got, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Load(); c != (Cursors{}) {
		t.Fatal("cursors survived Clear")
	}
}
