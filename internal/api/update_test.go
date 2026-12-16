package api

import "testing"

// TestVersionLess guards the new-release notice: a false positive ("0.9.9" >
// "0.10.0", or a dev build nagging) is worse than no notice at all.
func TestVersionLess(t *testing.T) {
	cases := []struct {
		running, latest string
		want            bool
	}{
		{"0.10.0", "v0.11.0", true},
		{"0.10.0", "0.11.0", true},
		{"0.10.0", "v0.10.0", false},
		{"0.10.0", "v0.10.1", true},
		// numeric comparison, not lexicographic
		{"0.9.9", "v0.10.0", true},
		{"0.10.10", "v0.10.9", false},
		{"1.0.0", "v0.99.99", false},
		// a missing segment counts as 0
		{"0.10", "v0.10.1", true},
		// pre-release suffix is ignored
		{"0.10.0", "v0.10.0-rc1", false},
		// unparsable builds never nag
		{"dev", "v9.9.9", false},
		{"", "v1.0.0", false},
		{"0.10.0", "main", false},
	}
	for _, c := range cases {
		if got := versionLess(c.running, c.latest); got != c.want {
			t.Errorf("versionLess(%q, %q) = %v, want %v", c.running, c.latest, got, c.want)
		}
	}
}

func TestUpdateCheckDisabled(t *testing.T) {
	for _, v := range []string{"0", "false", "off", "no", "OFF", " false "} {
		t.Setenv("FT_UPDATE_CHECK", v)
		if !updateCheckDisabled() {
			t.Errorf("FT_UPDATE_CHECK=%q should disable the check", v)
		}
	}
	for _, v := range []string{"", "1", "true", "on", "yes"} {
		t.Setenv("FT_UPDATE_CHECK", v)
		if updateCheckDisabled() {
			t.Errorf("FT_UPDATE_CHECK=%q should keep the check on", v)
		}
	}
}
