package config

import (
	"path/filepath"
	"testing"
)

func TestEffectiveMode(t *testing.T) {
	cases := []struct {
		pair Pair
		want string
	}{
		{Pair{}, ModeCopy},
		{Pair{Delete: true}, ModeMirror},
		{Pair{Mode: ModeTwoWay}, ModeTwoWay},
		{Pair{Mode: ModeCopy, Delete: true}, ModeCopy}, // el modo explícito manda
	}
	for _, c := range cases {
		if got := c.pair.EffectiveMode(); got != c.want {
			t.Errorf("%+v: modo = %q, quería %q", c.pair, got, c.want)
		}
	}
}

func TestValidateModeAndConflict(t *testing.T) {
	base := t.TempDir()
	mk := func(mode, conflict string) Config {
		cfg := Default()
		cfg.Pairs = []Pair{{Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d"), Mode: mode, Conflict: conflict}}
		return cfg
	}
	for _, c := range []struct {
		mode, conflict string
		bad            bool
	}{
		{"", "", false},
		{ModeTwoWay, ConflictKeepBoth, false},
		{ModeTwoWay, ConflictAsk, false},
		{ModeMirror, ConflictNewer, false},
		{ModeCopy, ConflictPreferA, false},
		{ModeTwoWay, ConflictPreferB, false},
		{"raro", "", true},
		{ModeTwoWay, "raro", true},
	} {
		err := mk(c.mode, c.conflict).Validate()
		if c.bad && err == nil {
			t.Errorf("modo %q con política %q debería dar error", c.mode, c.conflict)
		}
		if !c.bad && err != nil {
			t.Errorf("modo %q con política %q no debería dar error: %v", c.mode, c.conflict, err)
		}
	}
}
