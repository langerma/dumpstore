package schema

import "testing"

// TestValidValue: select properties accept exactly their options (#228);
// properties that aren't selects here are the caller's to validate.
func TestValidValue(t *testing.T) {
	for _, tc := range []struct {
		prop, val string
		want      bool
	}{
		{"compression", "zstd", true},
		{"compression", "", true}, // inherit
		{"compression", "zstd-19", false},
		{"recordsize", "128K", true},
		{"recordsize", "100K", false},
		{"sync", "disabled", true},
		{"sync", "sometimes", false},
		{"volblocksize", "16K", true},
		{"copies", "4", false},
		{"quota", "anything", true},    // text property: validated elsewhere
		{"sharenfs", "rw=@10/8", true}, // not in the schema
		{"no_such_prop", "x", true},
	} {
		if got := ValidValue(tc.prop, tc.val); got != tc.want {
			t.Errorf("ValidValue(%q, %q) = %v, want %v", tc.prop, tc.val, got, tc.want)
		}
	}
}
