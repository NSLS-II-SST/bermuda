package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	c := Default()
	if c.NChan != 4 || c.NSource != 1 || c.Port != 4000 {
		t.Errorf("unexpected sizes: nchan=%d nsource=%d port=%d", c.NChan, c.NSource, c.Port)
	}
	if c.Encoding != "phase" || c.PulseSign != 1 || c.UnwrapCheck != "error" {
		t.Errorf("unexpected modes: %q %d %q", c.Encoding, c.PulseSign, c.UnwrapCheck)
	}
	if c.Gain.Kind != "saturating" {
		t.Errorf("gain kind = %q", c.Gain.Kind)
	}
	if len(c.Lines) < 3 {
		t.Errorf("want >=3 lines, got %d", len(c.Lines))
	}
	if err := c.Validate(); err != nil {
		t.Errorf("defaults invalid: %v", err)
	}
}

func TestLoadOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.toml")
	body := "nchan = 8\n[gain]\nkind = \"table\"\ntable = [[0,0],[1000,3]]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	d := Default()
	if c.NChan != 8 {
		t.Errorf("NChan = %d", c.NChan)
	}
	if c.Gain.Kind != "table" || len(c.Gain.Table) != 2 || c.Gain.Table[1] != [2]float64{1000, 3} {
		t.Errorf("gain = %+v", c.Gain)
	}
	if c.Port != d.Port || c.RateHz != d.RateHz || len(c.Lines) != len(d.Lines) {
		t.Errorf("defaults not preserved: %+v", c)
	}
	if c.Gain.ScaleSpread != d.Gain.ScaleSpread {
		t.Errorf("gain defaults not preserved")
	}
}

func TestLoadErrors(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("missing file should error")
	}
	path := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(path, []byte("bogus_key = 1\n"), 0o644)
	if _, err := Load(path); err == nil {
		t.Error("unknown key should error")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name  string
		field string
		mod   func(*Config)
	}{
		{"nchan 0", "nchan", func(c *Config) { c.NChan = 0 }},
		{"nchan 513", "nchan", func(c *Config) { c.NChan = 513 }},
		{"nsource 0", "nsource", func(c *Config) { c.NSource = 0 }},
		{"nsource 5", "nsource", func(c *Config) { c.NSource = 5 }},
		{"rate 500", "rate_hz", func(c *Config) { c.RateHz = 500 }},
		{"rate 600000", "rate_hz", func(c *Config) { c.RateHz = 600000 }},
		{"pulse sign 0", "pulse_sign", func(c *Config) { c.PulseSign = 0 }},
		{"encoding", "encoding", func(c *Config) { c.Encoding = "bogus" }},
		{"gain kind", "gain.kind", func(c *Config) { c.Gain.Kind = "bogus" }},
		{"no lines", "lines", func(c *Config) { c.Lines = nil }},
		{"negative weight", "weight", func(c *Config) { c.Lines[0].Weight = -1 }},
		{"drop 101", "drop_pct", func(c *Config) { c.DropPct = 101 }},
		{"rise 0", "rise_s", func(c *Config) { c.RiseS = 0 }},
		{"fall 0", "fall_s", func(c *Config) { c.FallS = 0 }},
		{"rise >= fall", "rise_s", func(c *Config) { c.RiseS = c.FallS }},
		{"noise negative", "noise_sigma", func(c *Config) { c.NoiseSigma = -0.1 }},
		{"pulse rate negative", "pulse_rate_hz", func(c *Config) { c.PulseRateHz = -1 }},
		{"status every 0", "status_every", func(c *Config) { c.StatusEvery = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mod(&c)
			err := c.Validate()
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error %q does not name %q", err, tc.field)
			}
		})
	}
}

func TestDefaultFileMatchesDefault(t *testing.T) {
	c, err := Load("../../configs/default.toml")
	if err != nil {
		t.Fatal(err)
	}
	d := Default()
	if c.NChan != d.NChan || c.RateHz != d.RateHz || len(c.Lines) != len(d.Lines) ||
		c.Gain.ASat != d.Gain.ASat || c.RiseS != d.RiseS || c.FallS != d.FallS {
		t.Errorf("default.toml differs from Default(): %+v", c)
	}
	for i := range c.Lines {
		if c.Lines[i] != d.Lines[i] {
			t.Errorf("line %d: %+v vs %+v", i, c.Lines[i], d.Lines[i])
		}
	}
}
