package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/langerma/dumpstore/internal/ansible"
	"github.com/langerma/dumpstore/internal/auth"
	"github.com/langerma/dumpstore/internal/autosnap"
	"github.com/langerma/dumpstore/internal/broker"
	"github.com/langerma/dumpstore/internal/jobs"
	"github.com/langerma/dumpstore/internal/operations"
	"github.com/langerma/dumpstore/internal/ops"
	"github.com/langerma/dumpstore/internal/replication"
	"github.com/langerma/dumpstore/internal/schema"
	"github.com/langerma/dumpstore/internal/scrub"
	"github.com/langerma/dumpstore/internal/system"
	"github.com/langerma/dumpstore/internal/zfs"
)

// Input validation: whitelist regexes are stricter than a denylist and eliminate
// entire classes of injection (newlines, glob expansion, shell metacharacters, etc.).

var (
	// reZFSName matches a valid ZFS dataset/pool path: pool or pool/a/b/c
	// Components: letters, digits, underscore, hyphen, period, colon.
	// Each component must begin with a letter — ZFS rejects numeric-only components like "pool/123".
	reZFSName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.:-]*(/[a-zA-Z][a-zA-Z0-9_.:-]*)*$`)

	// reSnapLabel matches the label part of a snapshot name (after the '@').
	reSnapLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]*$`)

	// reUnixName matches a valid POSIX username or group name.
	reUnixName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9._-]{0,31}$`)

	// reSMBShare matches a valid SMB share name (max 80 chars).
	reSMBShare = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,80}$`)

	// reTMMaxSize matches a Time Machine size limit, e.g. 500G (#217).
	reTMMaxSize = regexp.MustCompile(`^[1-9][0-9]{0,17}[KMGTP]?$`)

	// reSMBValidUsers matches a Samba "valid users" list: user and group
	// names (group prefixes @, +, &), separated by commas and/or spaces (#217).
	reSMBValidUsers = regexp.MustCompile(`^[@+&]*[A-Za-z0-9._-]+(?:[ ,]+[@+&]*[A-Za-z0-9._-]+)*$`)

	// reZFSSize matches a valid ZFS size value: a positive integer with an
	// optional K/M/G/T/P/E suffix (case-insensitive), optionally followed by B.
	// Capped at 18 digits to reject values that are astronomically large.
	reZFSSize = regexp.MustCompile(`(?i)^[1-9][0-9]{0,17}[KMGTPE]?B?$`)

	// reShellPath matches a safe absolute filesystem path.
	reShellPath = regexp.MustCompile(`^/[a-zA-Z0-9/_.-]+$`)

	// reIQN matches a valid iSCSI Qualified Name (RFC 3720).
	reIQN = regexp.MustCompile(`^iqn\.\d{4}-\d{2}\.[a-z0-9.-]+:[a-zA-Z0-9._:-]+$`)

	// reOctalMask matches a 3- or 4-digit octal permission mask.
	reOctalMask = regexp.MustCompile(`^[0-7]{3,4}$`)

	// reSSHKeyType matches the key-type prefix of an SSH public key.
	reSSHKeyType = regexp.MustCompile(`^(ssh-|ecdsa-sha2-|sk-)`)

	// reRemoteSpec matches a `user@host` SSH destination. Host may be a
	// hostname or IPv4 literal; IPv6 in brackets is not supported.
	reRemoteSpec = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9._-]*@[a-zA-Z0-9.-]+$`)

	// reVdevName matches a vdev identifier as accepted by zpool commands:
	// a device path (/dev/sdb), a short device name (sdb, gpt/data,
	// ata-FOO_BAR-part1) or a numeric guid printed by `zpool status` for
	// missing devices.
	reVdevName = regexp.MustCompile(`^/?[a-zA-Z0-9][a-zA-Z0-9/_.:-]*$`)

	// reCompressionValue matches a ZFS compression property value
	// (off, on, lz4, zstd, zstd-fast, gzip-9, …).
	reCompressionValue = regexp.MustCompile(`^[a-z0-9-]+$`)

	// reSmallBlocks matches a special_small_blocks value: 0 or a byte count
	// with an optional K/M suffix. Power-of-2 and range rules differ by
	// OpenZFS version and are left to zfs set (#180).
	reSmallBlocks = regexp.MustCompile(`^(0|[1-9][0-9]*[KkMm]?)$`)
)

// validZFSName returns true if s is a safe ZFS dataset/pool path (no snapshot suffix).
func validZFSName(s string) bool { return reZFSName.MatchString(s) }

// validSnapLabel returns true if s is a safe snapshot label (the part after '@').
func validSnapLabel(s string) bool { return reSnapLabel.MatchString(s) }

// validUnixName returns true if s is a valid POSIX username or group name.
func validUnixName(s string) bool { return reUnixName.MatchString(s) }

// validSMBShare returns true if s is a valid SMB share name.
func validSMBShare(s string) bool { return reSMBShare.MatchString(s) }

// validSMBPath reports whether p may be written as an smb.conf share path
// (#217): absolute and clean, with no control character (a newline would
// start a new parameter) and no backslash (a trailing one continues the line).
// allowSubst permits Samba's %-substitutions (the [homes] path uses %U).
func validSMBPath(p string, allowSubst bool) bool {
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p ||
		strings.ContainsFunc(p, unicode.IsControl) || strings.Contains(p, `\`) {
		return false
	}
	return allowSubst || !strings.Contains(p, "%")
}

// validShellPath returns true if s is a safe absolute path.
func validShellPath(s string) bool { return reShellPath.MatchString(s) }

// validPropertyValue checks a dataset property value the playbooks used to
// re-check from a generated vars file (#228): select properties against
// their schema options, acltype against the values the ACL dialog sends,
// and a mountpoint as none, legacy or a clean absolute path. "" (inherit)
// passes where the property offers it. Other properties keep their own
// validators (sizes, special_small_blocks) or the character check.
func validPropertyValue(prop, val string) error {
	switch prop {
	case "acltype":
		if !slices.Contains([]string{"", "off", "posix", "nfsv4"}, val) {
			return fmt.Errorf("invalid value %q for acltype: off, posix or nfsv4", val)
		}
	case "mountpoint":
		if val != "" && val != "none" && val != "legacy" && !validHomePath(val) {
			return fmt.Errorf("invalid mountpoint %q: none, legacy or a clean absolute path", val)
		}
	default:
		if !schema.ValidValue(prop, val) {
			return fmt.Errorf("invalid value %q for %s", val, prop)
		}
	}
	return nil
}

// validHomePath returns true if s is a safe absolute path in clean form: no
// "." or ".." segments, no doubled or trailing slash (#315). /home/../etc
// passes reShellPath but isn't where anyone means a home to be.
func validHomePath(s string) bool { return validShellPath(s) && path.Clean(s) == s }

// validRemoteSpec returns true if s is a safe `user@host` SSH destination.
func validRemoteSpec(s string) bool { return reRemoteSpec.MatchString(s) }

// validVdevName returns true if s is a safe vdev identifier (device path,
// short device name, or guid). A ".." segment is refused: no device path
// needs one, and /dev/../<file> would hand zpool an arbitrary file (#235).
func validVdevName(s string) bool {
	return reVdevName.MatchString(s) && !slices.Contains(strings.Split(s, "/"), "..")
}

// validPoolName returns true if s is a safe pool name (no dataset path).
func validPoolName(s string) bool { return validZFSName(s) && !strings.Contains(s, "/") }

// validSSHKey returns true if s looks like an SSH public key (single line, known prefix).
func validSSHKey(s string) bool {
	return !strings.ContainsAny(s, "\n\r") && reSSHKeyType.MatchString(s)
}

// safePropertyValue returns true if s contains no shell-dangerous or control
// characters. Used for dataset property values which are legitimately complex
// (e.g. sharenfs="rw=@10.0.0.0/24") and cannot be matched with a simple whitelist.
func safePropertyValue(s string) bool {
	return !strings.ContainsAny(s, ";\n\r`|&$*()?!~{}\\\"'")
}

// safePassword returns true if s contains no newline or carriage-return characters.
// Newlines corrupt the chpasswd and smbpasswd stdin input which is line-delimited.
func safePassword(s string) bool {
	return !strings.ContainsAny(s, "\n\r")
}

// validZFSSize returns true if s is a valid ZFS size string (e.g. "10G", "500M", "1TB")
// or the special value "none" (which clears quota/reservation properties).
func validZFSSize(s string) bool {
	return s == "none" || reZFSSize.MatchString(s)
}

// validUnixNameList returns true if s is empty or a comma-separated list of valid POSIX names.
func validUnixNameList(s string) bool {
	if s == "" {
		return true
	}
	for _, name := range strings.Split(s, ",") {
		if !validUnixName(strings.TrimSpace(name)) {
			return false
		}
	}
	return true
}

// decodeJSON decodes a single JSON value from r.Body into v.
// It rejects requests with trailing non-whitespace data after the JSON value.
func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("request body must contain a single JSON value")
	}
	return nil
}

// safeMountpoint vets mp, dataset name's mountpoint, before a root chown or
// setfacl runs on it (#220). The dataset must be mounted there: an unmounted
// dataset's mountpoint is just a path in the parent's filesystem, and whoever
// owns that directory can replace it with a symlink — root's chown or setfacl
// then follows it to any file on the system. A mounted filesystem's root
// can't be replaced (EBUSY), and the path is checked not to be a symlink.
// datasetMounted and statMountpoint are variables for tests.
func safeMountpoint(name, mp string) error {
	if !zfs.HasMountpoint(mp) {
		return errStatus(http.StatusBadRequest, fmt.Errorf("dataset %s has no mountpoint", name))
	}
	mounted, err := datasetMounted(name)
	if err != nil {
		return err
	}
	if !mounted {
		return errStatus(http.StatusConflict, fmt.Errorf("dataset %s is not mounted; mount it first", name))
	}
	fi, err := statMountpoint(mp)
	if err != nil {
		return errStatus(http.StatusConflict, fmt.Errorf("mountpoint %s of %s: %w", mp, name, err))
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errStatus(http.StatusConflict, fmt.Errorf("mountpoint %s of %s is not a plain directory; refusing to follow it as root", mp, name))
	}
	return nil
}

var (
	datasetMounted = zfs.DatasetMounted
	statMountpoint = os.Lstat
)

// datasetExists reports whether a dataset with the given name exists.
func datasetExists(name string) (bool, error) {
	datasets, err := zfs.ListDatasets()
	if err != nil {
		return false, err
	}
	for _, d := range datasets {
		if d.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// snapshotExists reports whether a snapshot with the given name exists.
func snapshotExists(name string) (bool, error) {
	snaps, err := zfs.ListSnapshots()
	if err != nil {
		return false, err
	}
	for _, s := range snaps {
		if s.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// apiError is returned as JSON for all non-2xx responses.
// Tasks is populated for Ansible-backed operations so the UI can show the op-log
// even when the request fails. Conflicts is populated for 409s from the
// dataset reference guard (#183).
type apiError struct {
	Error     string             `json:"error"`
	Tasks     []ansible.TaskStep `json:"tasks,omitempty"`
	Conflicts []refConflict      `json:"conflicts,omitempty"`
}

// Handler holds dependencies for the HTTP API.
type Handler struct {
	runner     *ansible.Runner
	ops        *ops.Runner
	operations *operations.Registry // write-operation records + tagged progress (#184)
	version    string
	broker     *broker.Broker
	jobs       *jobs.Manager
	repl       *replication.Runner
	autosnap   *autosnap.Runner
	scrub      *scrub.Runner
	userMu     sync.Mutex // serialises user/group write ops to avoid /etc/group lock contention
	smbMu      sync.Mutex // serialises smb.conf read-modify-write cycles
	refMu      sync.Mutex // serialises dataset destroy/rename/re-mount against adding references to datasets (#183); taken before smbMu and iscsiMu
	iscsiMu    sync.Mutex // serialises iSCSI writes: ctl.conf read-modify-write cycles (#186), targetcli changes and saveconfig (#230)
	authCfg    *auth.Config
	authStore  *auth.SessionStore
	configPath string
	otelInfo   any          // effective OTEL status for sysinfo; injected via SetOtelInfo
	metrics    http.Handler // Prometheus exposition for /metrics; injected via SetMetricsHandler
}

// NewHandler creates a Handler with the given dependencies.
func NewHandler(runner *ansible.Runner, version string, b *broker.Broker, jm *jobs.Manager, repl *replication.Runner, autosnap *autosnap.Runner, scrubRunner *scrub.Runner, authCfg *auth.Config, authStore *auth.SessionStore, configPath string) *Handler {
	registerRuntimeMetrics(version)
	return &Handler{
		runner:     runner,
		ops:        ops.NewRunner(),
		operations: operations.New(b.PublishNoCache),
		version:    version,
		broker:     b,
		jobs:       jm,
		repl:       repl,
		autosnap:   autosnap,
		scrub:      scrubRunner,
		authCfg:    authCfg,
		authStore:  authStore,
		configPath: configPath,
	}
}

// auditLog emits a structured audit log line for every mutating API operation.
// req_id is injected automatically by the journalHandler middleware.
// Writes require the admin login (or a trusted proxy's auth); there is a
// single admin account, so the line records the client IP to tell sessions
// apart rather than a user name.
func auditLog(ctx context.Context, action, target string, err error) {
	args := []any{"remote_ip", remoteAddr(ctx), "action", action, "target", target, "outcome", "ok"}
	if err != nil {
		args[7] = "err"
		args = append(args, "error", err.Error())
	}
	slog.InfoContext(ctx, "audit", args...)
}

// runOp executes a playbook and records each task step under the request's
// operation (#184), which publishes it to the ansible.progress SSE topic
// tagged with the operation ID and seq so the frontend can show live
// progress. ctx is used for trace-span parenting and the operation ID only;
// the runner drops its cancellation.
func (h *Handler) runOp(ctx context.Context, playbook string, vars map[string]string) (*ansible.PlaybookOutput, error) {
	id := operations.IDFromContext(ctx)
	return h.runner.RunStreaming(ctx, playbook, vars, func(step ansible.TaskStep) {
		h.operations.Step(id, step)
	})
}

// runLocal executes argv steps through the in-process ops layer (#115),
// recording/publishing each step exactly like runOp so the frontend's live
// op-log works identically to playbook-backed writes.
// persistAuthConfig applies mutate to the shared auth config and writes
// dumpstore.conf whole, under the config's lock (#227), and reports the
// write as op-log step name. On failure the in-memory config is unchanged
// and the error is a 500 carrying the steps so far plus this one.
func (h *Handler) persistAuthConfig(ctx context.Context, name string, prior []ansible.TaskStep, mutate func(*auth.Config)) ([]ansible.TaskStep, error) {
	err := h.authCfg.Persist(h.configPath, mutate)
	steps := append(append([]ansible.TaskStep(nil), prior...), h.recordStep(ctx, name, err))
	if err != nil {
		return steps, opError(err, steps)
	}
	return steps, nil
}

// recordStep reports a step done in Go (not by a playbook or a command) in
// the op-log: "changed", or "failed" with err.
func (h *Handler) recordStep(ctx context.Context, name string, err error) ansible.TaskStep {
	step := ansible.TaskStep{Name: name, Status: "changed"}
	if err != nil {
		step.Status, step.Msg = "failed", err.Error()
	}
	if h.operations != nil {
		h.operations.Step(operations.IDFromContext(ctx), step)
	}
	return step
}

// poolExists reports whether a pool of that name is imported.
func poolExists(name string) (bool, error) {
	pools, err := zfs.ListPools()
	if err != nil {
		return false, err
	}
	for _, p := range pools {
		if p.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (h *Handler) runLocal(ctx context.Context, steps ...ops.Step) (*ops.Result, error) {
	id := operations.IDFromContext(ctx)
	return h.ops.Run(ctx, steps, func(step ansible.TaskStep) {
		h.operations.Step(id, step)
	})
}

// SetOtelInfo injects the effective OpenTelemetry status for the sysinfo
// response. Set once at startup by main; this package cannot import
// internal/otel (cycle via internal/logging).
func (h *Handler) SetOtelInfo(v any) { h.otelInfo = v }

// SysInfo is the GET /api/v1/system/info response.
type SysInfo struct {
	AppVersion string `json:"app_version"`
	Otel       any    `json:"otel,omitempty"`
	system.Info
}

func (h *Handler) getSysInfo(context.Context, struct{}) (SysInfo, error) {
	return SysInfo{AppVersion: h.version, Otel: h.otelInfo, Info: system.Get()}, nil
}

func (h *Handler) getNetwork(context.Context, struct{}) ([]system.NetworkInterface, error) {
	return system.GetNetworkInterfaces()
}

func (h *Handler) getVersion(ctx context.Context, _ struct{}) (VersionInfo, error) {
	v, err := zfs.Version()
	if err != nil {
		slog.WarnContext(ctx, "zpool version failed", "err", err)
		v = ""
	}
	return VersionInfo{Version: v}, nil
}

// VersionInfo is the GET /api/v1/system/version response.
type VersionInfo struct {
	Version string `json:"version" doc:"OpenZFS version; empty when it cannot be determined"`
}

// getEvents handles GET /api/v1/events?topics=pool.query,dataset.query,...
// It streams Server-Sent Events to the client until the connection is closed.
func (h *Handler) getEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(r.Context(), w, http.StatusInternalServerError, fmt.Errorf("streaming not supported by this transport"), nil)
		return
	}

	// Parse and validate requested topics; unknown names are silently ignored,
	// repeats collapse: each topic maps to one channel below, so a second
	// subscription for the same name was overwritten in the map — never read,
	// never unsubscribed, leaked for the life of the process (#280).
	var topics []string
	seen := make(map[string]bool)
	for _, t := range strings.Split(r.URL.Query().Get("topics"), ",") {
		t = strings.TrimSpace(t)
		if broker.ValidTopics[t] && !seen[t] {
			seen[t] = true
			topics = append(topics, t)
		}
	}
	if len(topics) == 0 {
		writeError(r.Context(), w, http.StatusBadRequest, fmt.Errorf("no valid topics requested"), nil)
		return
	}

	// Subscribe before the headers go out: a client that sees the 200 must
	// not miss an event published right after. Flushing first left a window
	// in which events were dropped, which clients could only cover with a
	// sleep (#235).
	channels := make(map[string]chan []byte, len(topics))
	for _, t := range topics {
		channels[t] = h.broker.Subscribe(t)
	}
	defer func() {
		for t, ch := range channels {
			h.broker.Unsubscribe(t, ch)
		}
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // tell Nginx not to buffer this stream
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Fan-in: one goroutine per topic forwards messages into a single merged channel.
	// This avoids reflect.Select while keeping the main loop simple.
	type sseEvent struct {
		topic string
		data  []byte
	}
	merged := make(chan sseEvent, 16)
	var wg sync.WaitGroup

	// cancel lets any goroutine terminate the whole SSE connection (e.g. when
	// the broker closes a subscriber channel because the client is too slow).
	// The client's EventSource will auto-reconnect and get fresh cached state.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	for topic, ch := range channels {
		wg.Add(1)
		go func(topic string, ch chan []byte) {
			defer wg.Done()
			for {
				select {
				case data, ok := <-ch:
					if !ok {
						// Broker dropped this subscriber (lagging client).
						// Cancel the whole connection so EventSource reconnects.
						cancel()
						return
					}
					select {
					case merged <- sseEvent{topic, data}:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}(topic, ch)
	}
	go func() { wg.Wait(); close(merged) }()

	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-merged:
			if !ok {
				return
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.topic, ev.data)
			flusher.Flush()
		case <-heartbeat.C:
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func writeJSON(ctx context.Context, w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.ErrorContext(ctx, "writeJSON encode failed", "err", err)
	}
}

// writeRunOpError is a convenience wrapper for the common pattern of returning
// an error from runOp. It extracts task steps from out (if non-nil) and writes
// a 500 response.
func writeRunOpError(ctx context.Context, w http.ResponseWriter, err error, out *ansible.PlaybookOutput) {
	var steps []ansible.TaskStep
	if out != nil {
		steps = out.Steps()
	}
	writeError(ctx, w, http.StatusInternalServerError, err, steps)
}

// writeOpsError is writeRunOpError for the in-process ops layer.
func writeOpsError(ctx context.Context, w http.ResponseWriter, err error, res *ops.Result) {
	var steps []ansible.TaskStep
	if res != nil {
		steps = res.Steps()
	}
	writeError(ctx, w, http.StatusInternalServerError, err, steps)
}

func writeError(ctx context.Context, w http.ResponseWriter, code int, err error, steps []ansible.TaskStep) {
	writeAPIError(ctx, w, code, apiError{Error: err.Error(), Tasks: steps})
}

// writeAPIError logs and writes a fully populated apiError body.
func writeAPIError(ctx context.Context, w http.ResponseWriter, code int, e apiError) {
	slog.ErrorContext(ctx, "api error", "status", code, "err", e.Error)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(e)
}

// getSchema handles GET /api/v1/system/schema
// Returns property definitions and system metadata filtered for the current OS.
func (h *Handler) getSchema(context.Context, struct{}) (SchemaInfo, error) {
	return SchemaInfo{
		OS:                runtime.GOOS,
		DatasetProperties: schema.ForOS(runtime.GOOS),
		UserShells:        system.ListShells(),
		Capabilities:      zfs.Caps(),
	}, nil
}

// SchemaInfo is the GET /api/v1/system/schema response: what the UI needs to render
// dataset and user forms for this host.
type SchemaInfo struct {
	OS                string            `json:"os"`
	DatasetProperties []schema.Property `json:"dataset_properties"`
	UserShells        []string          `json:"user_shells"`
	Capabilities      zfs.Capabilities  `json:"capabilities"`
}
