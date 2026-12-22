package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestAddVdevArgv(t *testing.T) {
	devs := []string{"/dev/sdb", "/dev/sdc"}
	for _, tc := range []struct {
		kind, vdevType string
		want           string
	}{
		{"data", "single", "zpool add tank /dev/sdb /dev/sdc"},
		{"data", "", "zpool add tank /dev/sdb /dev/sdc"},
		{"data", "mirror", "zpool add tank mirror /dev/sdb /dev/sdc"},
		{"data", "raidz1", "zpool add tank raidz1 /dev/sdb /dev/sdc"},
		{"cache", "", "zpool add tank cache /dev/sdb /dev/sdc"},
		{"spare", "", "zpool add tank spare /dev/sdb /dev/sdc"},
	} {
		if got := strings.Join(addVdevArgv("tank", tc.kind, tc.vdevType, devs), " "); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.kind, tc.vdevType, got, tc.want)
		}
	}
}

func TestClassVdevArgs(t *testing.T) {
	for _, class := range []string{"log", "special", "dedup"} {
		got, err := classVdevArgs(class, ClassVdev{Devices: []string{"sdb"}})
		if err != nil || !slices.Equal(got, []string{class, "sdb"}) {
			t.Errorf("%s single: %v, %v", class, got, err)
		}
		got, err = classVdevArgs(class, ClassVdev{Devices: []string{"sdb", "sdc"}, Mirror: true})
		if err != nil || !slices.Equal(got, []string{class, "mirror", "sdb", "sdc"}) {
			t.Errorf("%s mirror: %v, %v", class, got, err)
		}
	}
	for name, v := range map[string]ClassVdev{
		"mirror of one": {Devices: []string{"sdb"}, Mirror: true},
		"no devices":    {},
		"bad device":    {Devices: []string{"sdb;reboot"}},
		"dot-dot":       {Devices: []string{"/dev/../etc/passwd"}},
	} {
		if _, err := classVdevArgs("special", v); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCreatePoolArgv(t *testing.T) {
	base := func() CreatePoolRequest {
		return CreatePoolRequest{Name: "tank", VdevType: "mirror", Devices: []string{"d0", "d1"}}
	}
	cases := []struct {
		name string
		mod  func(*CreatePoolRequest)
		want string
	}{
		{"data only", func(*CreatePoolRequest) {}, "zpool create tank mirror d0 d1"},
		{"single with options", func(r *CreatePoolRequest) {
			r.VdevType, r.Devices, r.Ashift, r.Compression = "single", []string{"d0"}, "12", "zstd"
		}, "zpool create -o ashift=12 -O compression=zstd tank d0"},
		{"special mirror", func(r *CreatePoolRequest) {
			r.Special = &ClassVdev{Devices: []string{"a", "b"}, Mirror: true}
		}, "zpool create tank mirror d0 d1 special mirror a b"},
		{"special + dedup", func(r *CreatePoolRequest) {
			r.Special = &ClassVdev{Devices: []string{"a", "b"}, Mirror: true}
			r.Dedup = &ClassVdev{Devices: []string{"c", "d"}, Mirror: true}
		}, "zpool create tank mirror d0 d1 special mirror a b dedup mirror c d"},
		{"unmirrored special", func(r *CreatePoolRequest) {
			r.Special = &ClassVdev{Devices: []string{"a"}}
		}, "zpool create tank mirror d0 d1 special a"},
		{"empty groups omitted", func(r *CreatePoolRequest) {
			r.Special, r.Cache = &ClassVdev{}, []string{}
		}, "zpool create tank mirror d0 d1"},
		{"log + cache + spare", func(r *CreatePoolRequest) {
			r.Log = &ClassVdev{Devices: []string{"e", "f"}, Mirror: true}
			r.Cache = []string{"g"}
			r.Spare = []string{"h"}
		}, "zpool create tank mirror d0 d1 log mirror e f cache g spare h"},
		{"all classes in zpool order", func(r *CreatePoolRequest) {
			r.Spare = []string{"h"}
			r.Cache = []string{"g"}
			r.Log = &ClassVdev{Devices: []string{"e"}}
			r.Dedup = &ClassVdev{Devices: []string{"c", "d"}, Mirror: true}
			r.Special = &ClassVdev{Devices: []string{"a", "b"}, Mirror: true}
		}, "zpool create tank mirror d0 d1 special mirror a b dedup mirror c d log e cache g spare h"},
	}
	for _, tc := range cases {
		req := base()
		tc.mod(&req)
		argv, err := createPoolArgv(req)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := strings.Join(argv, " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	bad := map[string]func(*CreatePoolRequest){
		"device in two groups": func(r *CreatePoolRequest) { r.Special = &ClassVdev{Devices: []string{"d1", "a"}, Mirror: true} },
		"cache reuses spare":   func(r *CreatePoolRequest) { r.Cache, r.Spare = []string{"g"}, []string{"g"} },
		"mirror of one":        func(r *CreatePoolRequest) { r.Dedup = &ClassVdev{Devices: []string{"c"}, Mirror: true} },
		"bad cache device":     func(r *CreatePoolRequest) { r.Cache = []string{"g h"} },
		"too few data":         func(r *CreatePoolRequest) { r.Devices = []string{"d0"} },
		"bad name":             func(r *CreatePoolRequest) { r.Name = "tank/x" },
		"bad ashift":           func(r *CreatePoolRequest) { r.Ashift = "20" },
	}
	for name, mod := range bad {
		req := base()
		mod(&req)
		if argv, err := createPoolArgv(req); err == nil {
			t.Errorf("%s: accepted as %v", name, argv)
		}
	}
}

// The class-vdev handlers reject bad input with 400 before running zpool.
func TestAddClassVdevRejects(t *testing.T) {
	h := &Handler{}
	for _, class := range []string{"log", "special", "dedup"} {
		_, err := h.addClassVdev(context.Background(), "tank", class, ClassVdev{Devices: []string{"sdb"}, Mirror: true})
		if statusOf(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "mirrored "+class) {
			t.Errorf("%s mirror of one: %v", class, err)
		}
		if _, err := h.addClassVdev(context.Background(), "tank", class, ClassVdev{Devices: []string{"$(id)"}}); statusOf(err) != http.StatusBadRequest {
			t.Errorf("%s bad device: %v", class, err)
		}
		if _, err := h.addClassVdev(context.Background(), "bad/pool", class, ClassVdev{Devices: []string{"sdb"}}); statusOf(err) != http.StatusBadRequest {
			t.Errorf("%s bad pool: %v", class, err)
		}
	}
}

func TestSpecialSmallBlocksValidation(t *testing.T) {
	for _, v := range []string{"0", "512", "4K", "64k", "1M", "65536", "3000"} {
		if !reSmallBlocks.MatchString(v) {
			t.Errorf("%q rejected", v)
		}
	}
	h := &Handler{}
	for _, v := range []string{"abc", "1;rm", "-1", "4G", "04K", "4 K"} {
		_, err := h.setDatasetProps(context.Background(), struct {
			datasetNameParam
			Body map[string]string `body:""`
		}{datasetNameParam{Name: "tank/data"}, map[string]string{"special_small_blocks": v}})
		if statusOf(err) != http.StatusBadRequest {
			t.Errorf("%q: got %v, want 400", v, err)
		}
	}
}
