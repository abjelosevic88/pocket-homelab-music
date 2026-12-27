package config

import (
	"path/filepath"
	"testing"
)

func TestLibraryDriverResolution(t *testing.T) {
	cases := []struct {
		name     string
		driver   string
		profiles string
		ndURL    string
		ndBund   string
		want     string
		wantBund string
		wantURL  string
	}{
		{"fresh default is native", "", "", "", "", "native", "", ""},
		{"navidrome profile picks bundled", "", "navidrome", "", "", "navidrome-bundled", "auto", "http://navidrome:4533"},
		{"NAVIDROME_BUNDLED picks bundled", "", "", "http://nd:4533", "auto", "navidrome-bundled", "auto", "http://nd:4533"},
		{"NAVIDROME_URL alone picks external", "", "", "http://nd:4533", "", "navidrome-external", "", "http://nd:4533"},
		{"explicit native overrides profile", "native", "navidrome", "", "", "native", "", ""},
		{"explicit external", "navidrome-external", "", "http://nd:4533", "", "navidrome-external", "", "http://nd:4533"},
		{"explicit bundled fills defaults", "navidrome-bundled", "", "", "", "navidrome-bundled", "auto", "http://navidrome:4533"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("DATA_DIR", dir)
			t.Setenv("MUSIC_DIR", "")
			t.Setenv("LIBRARY_DRIVER", tc.driver)
			t.Setenv("COMPOSE_PROFILES", tc.profiles)
			t.Setenv("NAVIDROME_URL", tc.ndURL)
			t.Setenv("NAVIDROME_BUNDLED", tc.ndBund)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error: %v", err)
			}
			if cfg.LibraryDriver != tc.want {
				t.Fatalf("LibraryDriver = %q, want %q", cfg.LibraryDriver, tc.want)
			}
			if cfg.NavidromeBundled != tc.wantBund {
				t.Fatalf("NavidromeBundled = %q, want %q", cfg.NavidromeBundled, tc.wantBund)
			}
			if cfg.NavidromeURL != tc.wantURL {
				t.Fatalf("NavidromeURL = %q, want %q", cfg.NavidromeURL, tc.wantURL)
			}
			if tc.want == "native" && cfg.MusicDir != filepath.Join(dir, "music") {
				t.Fatalf("native default MusicDir = %q, want %q", cfg.MusicDir, filepath.Join(dir, "music"))
			}
		})
	}
}

func TestInvalidLibraryDriver(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("LIBRARY_DRIVER", "bogus")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid LIBRARY_DRIVER")
	}
}
