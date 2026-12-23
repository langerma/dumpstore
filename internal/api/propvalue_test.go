package api

import "testing"

// TestValidPropertyValue covers the checks that moved from the playbooks'
// generated vars file into the handlers (#228), plus acltype and the PATCH
// mountpoint, which had only the character check.
func TestValidPropertyValue(t *testing.T) {
	for _, tc := range []struct {
		prop, val string
		ok        bool
	}{
		{"compression", "lz4", true},
		{"compression", "lz5", false},
		{"atime", "", true},
		{"acltype", "posix", true},
		{"acltype", "nfsv4", true},
		{"acltype", "off", true},
		{"acltype", "", true},
		{"acltype", "posixacl", false},
		{"mountpoint", "/tank/data", true},
		{"mountpoint", "none", true},
		{"mountpoint", "legacy", true},
		{"mountpoint", "", true}, // inherit
		{"mountpoint", "/tank/../etc", false},
		{"mountpoint", "tank/data", false},
		{"mountpoint", "/tank/data/", false},
		{"quota", "10G", true}, // sizes are checked by validZFSSize
	} {
		if err := validPropertyValue(tc.prop, tc.val); (err == nil) != tc.ok {
			t.Errorf("validPropertyValue(%q, %q) = %v, want ok=%v", tc.prop, tc.val, err, tc.ok)
		}
	}
}
