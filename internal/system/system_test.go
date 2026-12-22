package system

import (
	"reflect"
	"testing"
	"time"
)

// TestCachedProbes asserts the software/warning probes run once per probeTTL
// rather than on every sysinfo request (#139).
func TestCachedProbes(t *testing.T) {
	calls := 0
	orig := collectProbes
	collectProbes = func() ([]SoftwareTool, []string) {
		calls++
		return []SoftwareTool{{Name: "ZFS", Version: "zfs-2.2", Required: true}}, []string{"w"}
	}
	t.Cleanup(func() {
		collectProbes = orig
		probeCache.at = time.Time{}
	})
	probeCache.at = time.Time{}

	for range 3 {
		sw, w := cachedProbes()
		if len(sw) != 1 || sw[0].Name != "ZFS" || len(w) != 1 {
			t.Fatalf("unexpected probe results: %+v %v", sw, w)
		}
	}
	if calls != 1 {
		t.Fatalf("probes ran %d times within TTL, want 1", calls)
	}

	// Expire the cache: the next call must re-probe.
	probeCache.at = time.Now().Add(-probeTTL)
	cachedProbes()
	if calls != 2 {
		t.Fatalf("probes ran %d times after TTL expiry, want 2", calls)
	}
}

// TestParsePasswd covers the passwd parser behind the users list and the
// UID guards (#235). A line with a non-numeric UID or GID is skipped; it
// used to come out as UID 0, i.e. root.
func TestParsePasswd(t *testing.T) {
	got := parsePasswd(`root:x:0:0:root:/root:/bin/bash
# comment
alice:x:1000:1000:Alice,,,:/home/alice:/bin/zsh
bob:x:1001:100::/home/bob:/usr/sbin/nologin  
broken:x:notanumber:1000::/home/broken:/bin/sh
badgid:x:1002:gid::/home/badgid:/bin/sh
short:x:1003

`)
	want := []User{
		{Username: "root", UID: 0, GID: 0, Home: "/root", Shell: "/bin/bash"},
		{Username: "alice", UID: 1000, GID: 1000, Home: "/home/alice", Shell: "/bin/zsh"},
		{Username: "bob", UID: 1001, GID: 100, Home: "/home/bob", Shell: "/usr/sbin/nologin"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsePasswd =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseGroup(t *testing.T) {
	got := parseGroup(`root:x:0:
sambashare:x:999:alice,bob
staff:x:50: alice ,
broken:x:abc:alice
short:x:5
`)
	want := []Group{
		{Name: "root", GID: 0, Members: []string{}},
		{Name: "sambashare", GID: 999, Members: []string{"alice", "bob"}},
		{Name: "staff", GID: 50, Members: []string{"alice"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseGroup =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseUIDMin(t *testing.T) {
	for in, want := range map[string]int{
		"UID_MIN\t\t\t 1000\nUID_MAX 60000\n": 1000,
		"# UID_MIN 500\nUID_MIN 2000\n":       2000,
		"UID_MIN_EXTRA 5\n":                   1000, // not the UID_MIN key
		"UID_MIN abc\n":                       1000,
		"UID_MIN 1 2\n":                       1000,
		"":                                    1000,
	} {
		if got := parseUIDMin(in); got != want {
			t.Errorf("parseUIDMin(%q) = %d, want %d", in, got, want)
		}
	}
}
