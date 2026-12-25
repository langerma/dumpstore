package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/langerma/dumpstore/internal/ansible"
	"github.com/langerma/dumpstore/internal/ops"
	"github.com/langerma/dumpstore/internal/zfs"
)

// vdevTypeMinDevices maps the accepted pool topologies to the minimum number
// of devices zpool requires for them (parity + 1 for raidz, data + parity for
// draid).
var vdevTypeMinDevices = map[string]int{
	"single": 1,
	"mirror": 2,
	"raidz1": 2,
	"raidz2": 3,
	"raidz3": 4,
	"draid":  2,
	"draid2": 3,
	"draid3": 4,
}

// CreatePoolRequest is the POST /api/v1/pools body.
type CreatePoolRequest struct {
	Name        string     `json:"name"`
	VdevType    string     `json:"vdev_type" enum:"single,mirror,raidz1,raidz2,raidz3,draid,draid2,draid3"`
	Devices     []string   `json:"devices"`
	Ashift      string     `json:"ashift,omitempty" doc:"9–16; empty for the zpool default"`
	Compression string     `json:"compression,omitempty" doc:"Root dataset compression; empty for the default"`
	Special     *ClassVdev `json:"special,omitempty" doc:"Optional special (metadata / small blocks) vdev"`
	Dedup       *ClassVdev `json:"dedup,omitempty" doc:"Optional dedup-table vdev"`
	Log         *ClassVdev `json:"log,omitempty" doc:"Optional log (SLOG) vdev"`
	Cache       []string   `json:"cache,omitempty" doc:"Optional cache (L2ARC) devices"`
	Spare       []string   `json:"spare,omitempty" doc:"Optional hot spares"`
}

// AddVdevRequest is the POST /api/v1/pools/{pool}/vdevs body.
type AddVdevRequest struct {
	VdevType string   `json:"vdev_type" enum:"single,mirror,raidz1,raidz2,raidz3"`
	Devices  []string `json:"devices"`
}

// AddDevicesRequest is the body for adding cache or spare devices.
type AddDevicesRequest struct {
	Devices []string `json:"devices"`
}

// ClassVdev is a vdev of an allocation class that may be mirrored: log,
// special or dedup. It is the body of POST /api/v1/pools/{pool}/{log,special,dedup}
// and an optional group of POST /api/v1/pools.
type ClassVdev struct {
	Devices []string `json:"devices"`
	Mirror  bool     `json:"mirror,omitempty"`
}

// ImportPoolRequest is the POST /api/v1/pools/import body.
type ImportPoolRequest struct {
	Pool  string `json:"pool"`
	Force bool   `json:"force,omitempty"`
}

// PoolResult is the result of a write on one pool: its name and the
// op-log steps.
type PoolResult struct {
	Pool  string             `json:"pool"`
	Tasks []ansible.TaskStep `json:"tasks"`
}

// createPool handles POST /api/v1/pools
// Body: { "name": "tank", "vdev_type": "mirror", "devices": ["/dev/sdb", ...],
//
//	"ashift": "12", "compression": "zstd" }
//
// Creates a new pool via `zpool create`.
func (h *Handler) createPool(ctx context.Context, in struct {
	Body CreatePoolRequest `body:""`
}) (PoolResult, error) {
	req := in.Body
	argv, err := createPoolArgv(req)
	if err != nil {
		return PoolResult{}, errStatus(http.StatusBadRequest, err)
	}
	// Refuse to overwrite an existing pool of the same name.
	pools, err := zfs.ListPools()
	if err != nil {
		return PoolResult{}, err
	}
	for _, p := range pools {
		if p.Name == req.Name {
			return PoolResult{}, errStatus(http.StatusConflict, fmt.Errorf("pool %q already exists", req.Name))
		}
	}

	out, err := h.runLocal(ctx, ops.Step{Name: "Create pool " + req.Name, Argv: argv})
	auditLog(ctx, "pool.create", strings.Join(argv[2:], " "), err)
	if err != nil {
		return PoolResult{}, localError(err, out)
	}
	h.publishPools()
	h.publishDatasets()
	return PoolResult{Pool: req.Name, Tasks: out.Steps()}, nil
}

// createPoolArgv validates a create request and builds its `zpool create`
// argv: the data vdev, then the optional special, dedup, log, cache and spare
// groups. A device may appear in only one group. Layout rules (e.g. a
// single-disk special on a mirror pool) are left to zpool, which refuses
// them because dumpstore never passes -f.
func createPoolArgv(req CreatePoolRequest) ([]string, error) {
	if !validPoolName(req.Name) {
		return nil, fmt.Errorf("invalid pool name")
	}
	minDevs, ok := vdevTypeMinDevices[req.VdevType]
	if !ok {
		return nil, fmt.Errorf("invalid vdev_type (single, mirror, raidz1-3, draid, draid2, draid3)")
	}
	if len(req.Devices) < minDevs {
		return nil, fmt.Errorf("%s requires at least %d devices", req.VdevType, minDevs)
	}
	if err := validDevices(req.Devices); err != nil {
		return nil, err
	}
	if req.Ashift != "" {
		if v, err := strconv.Atoi(req.Ashift); err != nil || v < 9 || v > 16 {
			return nil, fmt.Errorf("ashift must be between 9 and 16")
		}
	}
	if req.Compression != "" && !reCompressionValue.MatchString(req.Compression) {
		return nil, fmt.Errorf("invalid compression value")
	}

	// "single" (striped, no redundancy) passes devices without a vdev
	// keyword; every other accepted type is a valid zpool keyword as-is.
	argv := []string{"zpool", "create"}
	if req.Ashift != "" {
		argv = append(argv, "-o", "ashift="+req.Ashift)
	}
	if req.Compression != "" {
		argv = append(argv, "-O", "compression="+req.Compression)
	}
	argv = append(argv, req.Name)
	if req.VdevType != "single" {
		argv = append(argv, req.VdevType)
	}
	argv = append(argv, req.Devices...)

	seen := map[string]bool{}
	all := append([]string{}, req.Devices...)
	for _, g := range []struct {
		class string
		vdev  *ClassVdev
	}{{"special", req.Special}, {"dedup", req.Dedup}, {"log", req.Log}} {
		if g.vdev == nil || len(g.vdev.Devices) == 0 {
			continue
		}
		args, err := classVdevArgs(g.class, *g.vdev)
		if err != nil {
			return nil, err
		}
		argv = append(argv, args...)
		all = append(all, g.vdev.Devices...)
	}
	for _, g := range []struct {
		class   string
		devices []string
	}{{"cache", req.Cache}, {"spare", req.Spare}} {
		if len(g.devices) == 0 {
			continue
		}
		if err := validDevices(g.devices); err != nil {
			return nil, err
		}
		argv = append(append(argv, g.class), g.devices...)
		all = append(all, g.devices...)
	}
	for _, d := range all {
		if seen[d] {
			return nil, fmt.Errorf("device %q is used twice", d)
		}
		seen[d] = true
	}
	return argv, nil
}

// validDevices checks every device identifier.
func validDevices(devices []string) error {
	for _, d := range devices {
		if !validVdevName(d) {
			return fmt.Errorf("invalid device %q", d)
		}
	}
	return nil
}

// classVdevArgs validates a log/special/dedup vdev and returns its zpool
// arguments: the class keyword, "mirror" if mirrored, then the devices.
func classVdevArgs(class string, v ClassVdev) ([]string, error) {
	if len(v.Devices) == 0 {
		return nil, fmt.Errorf("at least one %s device required", class)
	}
	if err := validDevices(v.Devices); err != nil {
		return nil, err
	}
	args := []string{class}
	if v.Mirror {
		if len(v.Devices) < 2 {
			return nil, fmt.Errorf("a mirrored %s vdev requires at least 2 devices", class)
		}
		args = append(args, "mirror")
	}
	return append(args, v.Devices...), nil
}

// addDataVdev handles POST /api/v1/pools/{pool}/vdevs
// Body: { "vdev_type": "mirror", "devices": ["/dev/sdd", "/dev/sde"] }
// Adding a data vdev is irreversible on most pool layouts — the UI gates this
// behind confirm-by-typing.
func (h *Handler) addDataVdev(ctx context.Context, in struct {
	poolParam
	Body AddVdevRequest `body:""`
}) (PoolResult, error) {
	minDevs, ok := vdevTypeMinDevices[in.Body.VdevType]
	if !ok || strings.HasPrefix(in.Body.VdevType, "draid") {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid vdev_type (single, mirror, raidz1-3)"))
	}
	if len(in.Body.Devices) < minDevs {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("%s requires at least %d devices", in.Body.VdevType, minDevs))
	}
	return h.addPoolDevices(ctx, in.Pool, "data", in.Body.VdevType, in.Body.Devices)
}

// addCacheDevice handles POST /api/v1/pools/{pool}/cache — body { "devices": [...] }.
func (h *Handler) addCacheDevice(ctx context.Context, in struct {
	poolParam
	Body AddDevicesRequest `body:""`
}) (PoolResult, error) {
	return h.addPoolDevices(ctx, in.Pool, "cache", "", in.Body.Devices)
}

// addSpareDevice handles POST /api/v1/pools/{pool}/spare — body { "devices": [...] }.
func (h *Handler) addSpareDevice(ctx context.Context, in struct {
	poolParam
	Body AddDevicesRequest `body:""`
}) (PoolResult, error) {
	return h.addPoolDevices(ctx, in.Pool, "spare", "", in.Body.Devices)
}

// addLogDevice handles POST /api/v1/pools/{pool}/log
// Body: { "devices": [...], "mirror": bool }
func (h *Handler) addLogDevice(ctx context.Context, in struct {
	poolParam
	Body ClassVdev `body:""`
}) (PoolResult, error) {
	return h.addClassVdev(ctx, in.Pool, "log", in.Body)
}

// addSpecialVdev handles POST /api/v1/pools/{pool}/special
// Body: { "devices": [...], "mirror": bool }. Losing the special vdev loses
// the pool; the UI mirrors it by default.
func (h *Handler) addSpecialVdev(ctx context.Context, in struct {
	poolParam
	Body ClassVdev `body:""`
}) (PoolResult, error) {
	return h.addClassVdev(ctx, in.Pool, "special", in.Body)
}

// addDedupVdev handles POST /api/v1/pools/{pool}/dedup
// Body: { "devices": [...], "mirror": bool }
func (h *Handler) addDedupVdev(ctx context.Context, in struct {
	poolParam
	Body ClassVdev `body:""`
}) (PoolResult, error) {
	return h.addClassVdev(ctx, in.Pool, "dedup", in.Body)
}

// addClassVdev adds a log, special or dedup vdev via `zpool add`.
func (h *Handler) addClassVdev(ctx context.Context, pool, class string, v ClassVdev) (PoolResult, error) {
	if !validPoolName(pool) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid pool name"))
	}
	args, err := classVdevArgs(class, v)
	if err != nil {
		return PoolResult{}, errStatus(http.StatusBadRequest, err)
	}
	return h.runAdd(ctx, pool, class, v.Devices, append([]string{"zpool", "add", pool}, args...))
}

// addPoolDevices validates and dispatches a `zpool add` of a data vdev
// (optional topology keyword) or cache/spare devices (class keyword).
func (h *Handler) addPoolDevices(ctx context.Context, pool, kind, vdevType string, devices []string) (PoolResult, error) {
	if !validPoolName(pool) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid pool name"))
	}
	if len(devices) == 0 {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("at least one device required"))
	}
	if err := validDevices(devices); err != nil {
		return PoolResult{}, errStatus(http.StatusBadRequest, err)
	}
	return h.runAdd(ctx, pool, kind, devices, addVdevArgv(pool, kind, vdevType, devices))
}

// addVdevArgv builds `zpool add` for a data vdev or cache/spare devices.
func addVdevArgv(pool, kind, vdevType string, devices []string) []string {
	argv := []string{"zpool", "add", pool}
	if kind != "data" {
		argv = append(argv, kind)
	} else if vdevType != "" && vdevType != "single" {
		argv = append(argv, vdevType)
	}
	return append(argv, devices...)
}

// runAdd runs a built `zpool add`, audits it and publishes the pool update.
func (h *Handler) runAdd(ctx context.Context, pool, kind string, devices, argv []string) (PoolResult, error) {
	out, err := h.runLocal(ctx, ops.Step{Name: "Add " + kind + " devices to " + pool, Argv: argv})
	auditLog(ctx, "pool.add_"+kind, pool+" ["+strings.Join(devices, " ")+"]", err)
	if err != nil {
		return PoolResult{}, localError(err, out)
	}
	h.publishPools()
	return PoolResult{Pool: pool, Tasks: out.Steps()}, nil
}

// removePoolDevice handles DELETE /api/v1/pools/{pool}/devices/{device}
// Removes a cache, log or spare device, or a special/dedup/data top-level
// vdev (e.g. mirror-1), via `zpool remove`. (zpool itself
// decides whether the removal is legal for the given vdev.)
func (h *Handler) removePoolDevice(ctx context.Context, in poolDeviceParam) (PoolResult, error) {
	if !validPoolName(in.Pool) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid pool name"))
	}
	if !validVdevName(in.Device) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid device identifier"))
	}
	out, err := h.runLocal(ctx, ops.Step{
		Name: "Remove " + in.Device + " from " + in.Pool,
		Argv: []string{"zpool", "remove", in.Pool, in.Device},
	})
	auditLog(ctx, "pool.remove_device", in.Pool+" "+in.Device, err)
	if err != nil {
		return PoolResult{}, localError(err, out)
	}
	h.publishPools()
	return PoolResult{Pool: in.Pool, Tasks: out.Steps()}, nil
}

// getImportablePools handles GET /api/v1/pools/importable
func (h *Handler) getImportablePools(context.Context, struct{}) ([]zfs.ImportablePool, error) {
	return zfs.ImportablePools()
}

// importPool handles POST /api/v1/pools/import
// Body: { "pool": "tank", "force": false }
func (h *Handler) importPool(ctx context.Context, in struct {
	Body ImportPoolRequest `body:""`
}) (PoolResult, error) {
	req := in.Body
	if !validPoolName(req.Pool) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid pool name"))
	}
	argv := []string{"zpool", "import"}
	if req.Force {
		argv = append(argv, "-f")
	}
	argv = append(argv, req.Pool)
	out, err := h.runLocal(ctx, ops.Step{Name: "Import pool " + req.Pool, Argv: argv})
	auditLog(ctx, "pool.import", req.Pool, err)
	if err != nil {
		return PoolResult{}, localError(err, out)
	}
	h.publishPools()
	h.publishDatasets()
	return PoolResult{Pool: req.Pool, Tasks: out.Steps()}, nil
}

// exportPool handles POST /api/v1/pools/{pool}/export
// Fails (surfaced via the op-log) when the pool is busy.
func (h *Handler) exportPool(ctx context.Context, in poolParam) (PoolResult, error) {
	if !validPoolName(in.Pool) {
		return PoolResult{}, errStatus(http.StatusBadRequest, fmt.Errorf("invalid pool name"))
	}
	out, err := h.runLocal(ctx, ops.Step{Name: "Export pool " + in.Pool, Argv: []string{"zpool", "export", in.Pool}})
	auditLog(ctx, "pool.export", in.Pool, err)
	if err != nil {
		return PoolResult{}, localError(err, out)
	}
	h.publishPools()
	h.publishDatasets()
	return PoolResult{Pool: in.Pool, Tasks: out.Steps()}, nil
}
