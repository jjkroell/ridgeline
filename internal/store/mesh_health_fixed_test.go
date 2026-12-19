package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHealthFixedPersistsUndoesAndExpires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("AB", 32)
	now := time.Now()
	if err := s.SetHealthFixed(strings.ToLower(key), true, 1, now); err != nil {
		t.Fatal(err)
	}
	if at, ok := s.HealthFixed(now)[key]; !ok || now.Sub(at) > time.Second {
		t.Fatalf("not marked: %v", s.HealthFixed(now))
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok := s.HealthFixed(now)[key]; !ok {
		t.Fatal("mark lost on reopen")
	}
	if _, ok := s.HealthFixed(now.Add(HealthFixedKeep + time.Minute))[key]; ok {
		t.Fatal("mark still reported past HealthFixedKeep")
	}
	if err := s.SetHealthFixed(key, false, 1, now); err != nil {
		t.Fatal(err)
	}
	if len(s.HealthFixed(now)) != 0 {
		t.Fatal("undo left the mark")
	}
}
