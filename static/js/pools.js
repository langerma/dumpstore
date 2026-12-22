import { state, storeSet, storeBatch } from './store.js';
import { api, delegate, esc, fmtBytes, fmtPct, fmtNum, fmtHours, fmtUptime, fmtSpeed, refetch, startOp, toast, v1 } from './utils.js';
import { loadAll } from './loader.js';

// ── Render: System info ────────────────────────────────────────────────────────
export function renderSysInfo() {
  const wrap = document.getElementById('sysinfo-wrap');
  if (!wrap) return;
  const s = state.sysinfo;
  if (!s) { wrap.innerHTML = ''; return; }

  const loadClass = s.load1 > s.cpu_count * 0.9 ? 'load-high'
                  : s.load1 > s.cpu_count * 0.6 ? 'load-mid' : '';

  // Header version badge
  const verBadge = document.getElementById('appVersion');
  if (verBadge && s.app_version) verBadge.textContent = s.app_version;

  const warningsHtml = s.warnings?.length ? `
    <div class="sysinfo-warnings">
      ${s.warnings.map(w => `<div class="sysinfo-warning">⚠ ${esc(w)}</div>`).join('')}
    </div>` : '';

  wrap.innerHTML = warningsHtml + `
    <div class="sysinfo-card">
      <div class="sysinfo-section-label">Host</div>
      <div class="sysinfo-grid">
        <div class="si-item"><div class="si-label">Hostname</div><div class="si-value">${esc(s.hostname)}</div></div>
        <div class="si-item"><div class="si-label">OS</div><div class="si-value">${esc(s.os)}/${esc(s.arch)}</div></div>
        <div class="si-item"><div class="si-label">Kernel</div><div class="si-value">${esc(s.kernel)}</div></div>
        <div class="si-item"><div class="si-label">Uptime</div><div class="si-value">${s.uptime_secs ? fmtUptime(s.uptime_secs) : '—'}</div></div>
        <div class="si-item"><div class="si-label">CPUs</div><div class="si-value">${s.cpu_count}</div></div>
        <div class="si-item"><div class="si-label">Load 1m/5m/15m</div><div class="si-value ${loadClass}">${s.load1.toFixed(2)} / ${s.load5.toFixed(2)} / ${s.load15.toFixed(2)}</div></div>
      </div>
      <div class="sysinfo-section-label" style="margin-top:0.75rem">Process</div>
      <div class="sysinfo-grid">
        <div class="si-item"><div class="si-label">PID</div><div class="si-value">${s.pid}</div></div>
        <div class="si-item"><div class="si-label">Uptime</div><div class="si-value">${fmtUptime(s.proc_uptime_secs)}</div></div>
        <div class="si-item"><div class="si-label">Heap</div><div class="si-value">${s.heap_alloc_mb.toFixed(1)} MB</div></div>
        <div class="si-item"><div class="si-label">Sys mem</div><div class="si-value">${s.sys_mb.toFixed(1)} MB</div></div>
        <div class="si-item"><div class="si-label">Goroutines</div><div class="si-value">${s.goroutines}</div></div>
        <div class="si-item"><div class="si-label">GC cycles</div><div class="si-value">${s.num_gc}</div></div>
      </div>
      ${zfsInfoHtml()}
      ${otelInfoHtml(s.otel)}
    </div>`;
}

// otelInfoHtml renders the OpenTelemetry export status inside the sysinfo
// card. Configuration is env-driven (OTEL_EXPORTER_OTLP_*), so this is
// read-only status display — see the Observability section of the README.
function otelInfoHtml(otel) {
  const enabled = !!otel?.enabled;
  const badge = `<span class="type-badge ${enabled ? 'net-up' : 'sw-na'}">${enabled ? 'enabled' : 'disabled'}</span>`;
  const items = enabled ? `
        <div class="si-item"><div class="si-label">Endpoint</div><div class="si-value">${esc(otel.endpoint || '—')}</div></div>
        <div class="si-item"><div class="si-label">Protocol</div><div class="si-value">${esc(otel.protocol || '—')}</div></div>
        <div class="si-item"><div class="si-label">Service name</div><div class="si-value">${esc(otel.service_name || '—')}</div></div>` : '';
  return `
      <div class="sysinfo-section-label" style="margin-top:0.75rem">OpenTelemetry</div>
      <div class="sysinfo-grid">
        <div class="si-item"><div class="si-label">Export (OTLP)</div><div class="si-value">${badge}</div></div>${items}
      </div>`;
}

// zfsInfoHtml renders the ZFS version and detected capabilities (#119)
// inside the sysinfo card. Empty until /api/v1/system/version and /api/v1/system/schema load.
function zfsInfoHtml() {
  const caps = state.schema?.capabilities;
  if (!state.version && !caps) return '';
  const capBadge = ok => `<span class="type-badge ${ok ? 'net-up' : 'net-down'}">${ok ? 'supported' : 'unsupported'}</span>`;
  const capItems = caps ? `
        <div class="si-item"><div class="si-label">zfs rewrite (≥ 2.3)</div><div class="si-value">${capBadge(caps.rewrite)}</div></div>
        <div class="si-item"><div class="si-label">draid (≥ 2.1)</div><div class="si-value">${capBadge(caps.draid)}</div></div>` : '';
  return `
      <div class="sysinfo-section-label" style="margin-top:0.75rem">ZFS</div>
      <div class="sysinfo-grid">
        <div class="si-item"><div class="si-label">Version</div><div class="si-value">${esc(state.version || '—')}</div></div>${capItems}
      </div>`;
}

// ── Render: Software ──────────────────────────────────────────────────────────
export function renderSoftware() {
  const wrap = document.getElementById('software-wrap');
  if (!wrap) return;
  const tools = state.sysinfo?.software;
  if (!tools?.length) { wrap.innerHTML = ''; return; }

  const rows = tools.map(t => {
    const na = !t.version;
    const status = na
      ? (t.required ? '<span class="type-badge sw-missing">missing</span>' : 'N/A')
      : esc(t.version);
    return `<tr>
      <td class="mono">${esc(t.name)}</td>
      <td class="${na && !t.required ? 'sw-na' : 'mono'}">${status}</td>
      <td class="${t.required ? '' : 'sw-na'}">${t.required ? 'Core (required)' : esc(t.feature || '—')}</td>
    </tr>`;
  }).join('');

  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr><th>Tool</th><th>Version / Status</th><th>Needed for</th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

// ── Render: Network ───────────────────────────────────────────────────────────
export function renderNetwork() {
  const wrap = document.getElementById('network-wrap');
  if (!wrap) return;
  const ifaces = state.network;
  if (!ifaces) { wrap.innerHTML = ''; return; }
  if (!ifaces.length) { wrap.innerHTML = '<div class="loading">No interfaces found.</div>'; return; }

  const rows = ifaces.map(iface => {
    const muted = iface.virtual ? ' class="row-muted"' : '';
    const stateClass = iface.state === 'up' ? 'net-up' : 'net-down';
    const addrs = iface.addrs?.length ? iface.addrs.map(a => esc(a)).join('<br>') : '—';
    const rx = fmtBytes(iface.rx_bytes);
    const tx = fmtBytes(iface.tx_bytes);
    return `<tr${muted}>
      <td class="mono">${esc(iface.name)}</td>
      <td><span class="type-badge ${stateClass}">${esc(iface.state)}</span></td>
      <td class="mono">${iface.mac ? esc(iface.mac) : '—'}</td>
      <td>${iface.mtu}</td>
      <td class="mono">${addrs}</td>
      <td>${fmtSpeed(iface.speed_mbps)}</td>
      <td>${rx}</td>
      <td>${tx}</td>
    </tr>`;
  }).join('');

  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr><th>Interface</th><th>State</th><th>MAC</th><th>MTU</th><th>Addresses</th><th>Speed</th><th>RX</th><th>TX</th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

// ── Render: Pools ─────────────────────────────────────────────────────────────
export function renderPools() {
  const grid = document.getElementById('pools-grid');

  if (!state.pools.length) {
    grid.innerHTML = '<div class="loading">No pools found.</div>';
    return;
  }

  // Build a lookup map: pool name → PoolDetail
  const statusMap = {};
  for (const d of state.poolStatuses) statusMap[d.name] = d;

  grid.innerHTML = state.pools.map(p => {
    const pct = p.used_percent;
    const barClass = pct > 90 ? 'crit' : pct > 75 ? 'warn' : '';
    const detail = statusMap[p.name];

    const scrubState = detail?.scan ? scrubStateOf(detail.scan) : 'idle';
    const scanLine = detail?.scan
      ? `<div class="pool-scan">${esc(detail.scan)}</div>`
      : '';

    const badgeText = fmtScrubScheduleBadge(p.name);
    const schedBadge = badgeText
      ? `<span class="scrub-schedule-badge">${esc(badgeText)}</span>`
      : `<span class="scrub-schedule-badge muted">No schedule</span>`;

    const scrubActions = `
      <div class="pool-scrub-actions">
        ${scrubState === 'in_progress' || scrubState === 'paused'
          ? `<button class="btn-secondary btn-sm" data-action="cancel-scrub" data-pool="${esc(p.name)}">Cancel Scrub</button>`
          : `<button class="btn-secondary btn-sm" data-action="start-scrub" data-pool="${esc(p.name)}">Start Scrub</button>`
        }
        <button class="btn-secondary btn-sm" data-action="scrub-schedule" data-pool="${esc(p.name)}">Schedule&hellip;</button>
        <button class="btn-secondary btn-sm" data-action="expand" data-pool="${esc(p.name)}">Expand&hellip;</button>
        <button class="btn-secondary btn-sm" data-action="export" data-pool="${esc(p.name)}">Export</button>
        ${schedBadge}
      </div>`;

    const statusLine = detail?.status
      ? `<div class="pool-status-msg">${esc(detail.status)}</div>`
      : '';

    const errLine = detail?.errors && detail.errors !== 'No known data errors'
      ? `<div class="pool-errors">${esc(detail.errors)}</div>`
      : '';

    const resilver = detail?.scan ? resilverInfoOf(detail.scan) : null;
    _trackResilver(p.name, resilver);
    const resilverLine = resilver?.state === 'in_progress' ? `
      <div class="resilver-label">Resilver in progress${resilver.pct != null ? ` — ${resilver.pct.toFixed(1)}%` : ''}</div>
      <div class="pool-bar-wrap"><div class="pool-bar warn" style="width:${Math.min(resilver.pct ?? 0, 100).toFixed(1)}%"></div></div>`
      : '';

    // Walk the flat vdev list tracking which zpool-status section we are in:
    // depth-0 rows are either the pool root (data section) or an auxiliary
    // section header (logs / cache / spares / special / dedup). Devices in
    // logs/cache/spares get a Remove action; data, special and dedup disks
    // get Replace/Offline/Online. The top-level vdev of a special/dedup
    // section (mirror-N, or the disk itself) also gets Remove (#180).
    let vdevSectionName = 'data';
    const vdevRows = (detail?.vdevs || [])
      .map(v => {
        if (v.depth === 0) {
          if (['logs', 'cache', 'spares', 'special', 'dedup'].includes(v.name)) {
            vdevSectionName = v.name;
            return `<div class="vdev-row vdev-section-label">${esc(v.name)}</div>`;
          }
          vdevSectionName = 'data'; // pool root row — not rendered
          return '';
        }
        const indent = v.depth - 1;
        const errs = v.read || v.write || v.cksum
          ? `<span class="vdev-errs">${v.read}/${v.write}/${v.cksum}</span>`
          : '';
        // Grouping vdevs (mirror-0, raidz1-0, …) take no device actions.
        const isLeaf = !/^(mirror|raidz|draid|spare|replacing|logs|cache|special|dedup)/.test(v.name);
        const classSection = ['special', 'dedup'].includes(vdevSectionName);
        const btn = (action, label) =>
          `<button class="btn-vdev" data-action="${action}" data-pool="${esc(p.name)}" data-device="${esc(v.name)}" data-section="${esc(vdevSectionName)}">${label}</button>`;
        const buttons = [];
        if (isLeaf && (vdevSectionName === 'data' || classSection)) {
          buttons.push(btn('replace', 'Replace'));
          buttons.push(v.state === 'OFFLINE' ? btn('online', 'Online') : btn('offline', 'Offline'));
        }
        if ((isLeaf && ['logs', 'cache', 'spares'].includes(vdevSectionName)) || (classSection && v.depth === 1)) {
          buttons.push(btn('remove-device', 'Remove'));
        }
        const actions = buttons.length ? `
          <span class="vdev-actions">${buttons.join('')}</span>` : '';
        return `
          <div class="vdev-row" style="--vdepth:${indent}">
            <span class="vdev-name">${esc(v.name)}</span>
            <span class="vdev-state state-${esc(v.state || 'UNKNOWN')}">${esc(v.state || '—')}</span>
            ${errs}${actions}
          </div>`;
      }).join('');

    const vdevSection = vdevRows
      ? `<div class="pool-vdevs"><div class="pool-vdevs-label">Devices</div>${vdevRows}</div>`
      : '';

    return `
      <div class="pool-card">
        <div class="pool-card-header">
          <span class="pool-name">${esc(p.name)}</span>
          <span class="health-badge health-${esc(p.health)}">${esc(p.health)}</span>
        </div>
        <div class="pool-bar-wrap">
          <div class="pool-bar ${barClass}" style="width:${Math.min(pct,100).toFixed(1)}%"></div>
        </div>
        <div class="pool-stats">
          <div class="stat-item">
            <div class="stat-label">Total</div>
            <div class="stat-value">${fmtBytes(p.size)}</div>
          </div>
          <div class="stat-item">
            <div class="stat-label">Used</div>
            <div class="stat-value">${fmtBytes(p.alloc)}</div>
          </div>
          <div class="stat-item">
            <div class="stat-label">Free</div>
            <div class="stat-value">${fmtBytes(p.free)}</div>
          </div>
          <div class="stat-item">
            <div class="stat-label">Used%</div>
            <div class="stat-value">${fmtPct(pct)}</div>
          </div>
          <div class="stat-item">
            <div class="stat-label">Frag</div>
            <div class="stat-value">${esc(p.frag)}</div>
          </div>
          <div class="stat-item">
            <div class="stat-label">Dedup</div>
            <div class="stat-value">${esc(p.dedup)}</div>
          </div>
        </div>
        ${resilverLine}${scanLine}${scrubActions}${statusLine}${errLine}${vdevSection}
      </div>`;
  }).join('');
}

// One delegated listener on the stable grid; survives every render.
delegate(document.getElementById('pools-grid'), {
  'start-scrub':    ({ pool }) => startScrub(pool),
  'cancel-scrub':   ({ pool }) => cancelScrub(pool),
  'scrub-schedule': ({ pool }) => openScrubScheduleDialog(pool),
  'expand':         ({ pool }) => openExpandPoolDialog(pool),
  'export':         ({ pool }) => exportPool(pool),
  'replace':        ({ pool, device }) => openReplaceDeviceDialog(pool, device),
  'offline':        ({ pool, device }) => offlineDevice(pool, device),
  'online':         ({ pool, device }) => onlineDevice(pool, device),
  'remove-device':  ({ pool, device, section }) => removePoolDevice(pool, device, section),
});

// ── Resilver helpers ──────────────────────────────────────────────────────────
// Parses the raw scan string from `zpool status`. Returns
// { state: 'in_progress', pct } while a resilver runs, { state: 'done' } right
// after one finished, or null when the scan line is about something else.
function resilverInfoOf(scan) {
  if (!scan) return null;
  if (scan.startsWith('resilver in progress')) {
    const m = scan.match(/([\d.]+)% done/);
    return { state: 'in_progress', pct: m ? parseFloat(m[1]) : null };
  }
  if (scan.startsWith('resilvered')) return { state: 'done' };
  return null;
}

// Tracks pools with an active resilver so completion can be announced when a
// poolstatus SSE update flips the scan line from in-progress to resilvered.
const _resilveringPools = new Set();

function _trackResilver(pool, resilver) {
  if (resilver?.state === 'in_progress') {
    _resilveringPools.add(pool);
  } else if (_resilveringPools.has(pool)) {
    _resilveringPools.delete(pool);
    toast(`Resilver finished on ${pool}`, 'ok');
  }
}

// ── Device actions (replace / offline / online) ───────────────────────────────
let _replaceCtx = { pool: '', old: '' };

// Disks a picker offers: not in a pool and not used by the OS (#320).
function freeDevices(devs) {
  return (devs || []).filter(d => !d.in_use_by && !d.system_use);
}

// A note naming the disks held back because the OS uses them (mounted,
// swap, LVM, …), so a missing disk isn't a mystery. Pool members are left
// out: the pool card already shows them.
function systemUseNote(devs) {
  const held = (devs || []).filter(d => !d.in_use_by && d.system_use);
  if (!held.length) return '';
  return `<span class="field-note">Not offered, in use by the system: ${
    held.map(d => `${esc(d.path)} (${esc(d.system_use)})`).join('; ')}</span>`;
}

async function openReplaceDeviceDialog(pool, oldDev) {
  _replaceCtx = { pool, old: oldDev };
  document.getElementById('replaceDevicePool').textContent = pool;
  document.getElementById('replaceDeviceOld').textContent = oldDev;
  document.getElementById('replaceDeviceManual').value = '';
  const sel = document.getElementById('replaceDeviceNew');
  sel.innerHTML = '<option value="">Loading devices&hellip;</option>';
  const note = document.getElementById('replaceDeviceSystemNote');
  note.innerHTML = '';
  document.getElementById('replaceDeviceDialog').showModal();
  try {
    const devs = await api('GET', v1`/devices`);
    const free = freeDevices(devs);
    note.innerHTML = systemUseNote(devs);
    sel.innerHTML = free.length
      ? '<option value="">— select a device —</option>' + free.map(d =>
          `<option value="${esc(d.path)}">${esc(d.path)} · ${fmtBytes(d.size_bytes)}${d.model ? ' · ' + esc(d.model) : ''}</option>`).join('')
      : '<option value="">No unused devices found</option>';
  } catch (err) {
    sel.innerHTML = '<option value="">Failed to list devices</option>';
  }
}

async function confirmReplaceDevice() {
  const manual = document.getElementById('replaceDeviceManual').value.trim();
  const newDev = manual || document.getElementById('replaceDeviceNew').value;
  if (!newDev) { toast('Choose a replacement device', 'err'); return; }
  const { pool, old } = _replaceCtx;
  document.getElementById('replaceDeviceDialog').close();
  const op = startOp(`Replace ${old} in ${pool}`);
  try {
    const data = await op.api('POST', v1`/pools/${pool}/devices/${old}/replace`,
      { new_device: newDev });
    op.done(`Replace ${old} in ${pool}`, data.tasks, null);
    toast(`Replace started on ${pool} — resilver running`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Replace ${old} in ${pool}`, err.tasks, err.message);
  }
}

async function offlineDevice(pool, device) {
  if (!confirm(`Take ${device} offline?\n\nPool ${pool} will run without this device — redundancy is reduced until it is brought back online.`)) return;
  await _deviceStateOp(pool, device, 'offline');
}

async function onlineDevice(pool, device) {
  await _deviceStateOp(pool, device, 'online');
}

async function _deviceStateOp(pool, device, action) {
  const title = `${action === 'offline' ? 'Offline' : 'Online'} ${device} (${pool})`;
  const op = startOp(title);
  try {
    const data = action === 'offline'
      ? await op.api('POST', v1`/pools/${pool}/devices/${device}/offline`)
      : await op.api('POST', v1`/pools/${pool}/devices/${device}/online`);
    op.done(title, data.tasks, null);
    toast(`${device} is now ${action}`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(title, err.tasks, err.message);
  }
}

// ── Replace-device dialog wiring ──────────────────────────────────────────────
document.getElementById('replaceDeviceConfirmBtn').addEventListener('click', confirmReplaceDevice);
document.getElementById('replaceDeviceCancelBtn').addEventListener('click', () => document.getElementById('replaceDeviceDialog').close());

// ── Pool lifecycle (create / import / export) ─────────────────────────────────
const reZFSPoolName = /^[a-zA-Z][a-zA-Z0-9_.:-]*$/;

const _vdevMinDevices = {
  single: 1, mirror: 2, raidz1: 2, raidz2: 3, raidz3: 4, draid: 2, draid2: 3, draid3: 4,
};

async function openCreatePoolDialog() {
  document.getElementById('createPoolName').value = '';
  document.getElementById('createPoolType').value = 'mirror';
  document.getElementById('createPoolAshift').value = '';
  document.getElementById('createPoolCompression').value = '';
  document.getElementById('createPoolConfirmInput').value = '';
  document.getElementById('createPoolConfirmBtn').disabled = true;
  document.getElementById('createPoolMirrorSpecial').checked = true;
  document.getElementById('createPoolMirrorDedup').checked = true;
  document.getElementById('createPoolMirrorLog').checked = false;
  _syncCreatePoolRoles();
  const picker = document.getElementById('createPoolDevices');
  picker.innerHTML = '<div class="loading">Loading devices&hellip;</div>';
  document.getElementById('createPoolDialog').showModal();
  try {
    const devs = await api('GET', v1`/devices`);
    const free = freeDevices(devs);
    picker.innerHTML = (free.length
      ? free.map(d => `
          <label class="checkbox-label">
            <select class="create-pool-role" data-device="${esc(d.path)}">${_createPoolRoleOptions}</select>
            <span class="mono">${esc(d.path)}</span> · ${fmtBytes(d.size_bytes)}${d.model ? ' · ' + esc(d.model) : ''}
          </label>`).join('')
      : '<div class="loading">No unused devices found.</div>') + systemUseNote(devs);
  } catch (err) {
    picker.innerHTML = '<div class="loading">Failed to list devices.</div>';
  }
}

// Every disk gets one role, so a disk can't land in two groups (#180).
const _createPoolRoles = [
  ['', '—'], ['data', 'data'], ['special', 'special'], ['dedup', 'dedup'],
  ['log', 'log'], ['cache', 'cache'], ['spare', 'spare'],
];
const _createPoolRoleOptions = _createPoolRoles.map(([v, l]) => `<option value="${v}">${l}</option>`).join('');

// Devices per role from the picker: { data: [...], special: [...], … }.
function _createPoolGroups() {
  const groups = {};
  for (const sel of document.querySelectorAll('.create-pool-role')) {
    if (sel.value) (groups[sel.value] ||= []).push(sel.dataset.device);
  }
  return groups;
}

// Mirror toggles show only for roles that have disks; the pool-loss warning
// only while a special/dedup group is unmirrored.
function _syncCreatePoolRoles() {
  const g = _createPoolGroups();
  const show = (id, on) => { document.getElementById(id).style.display = on ? '' : 'none'; };
  show('createPoolMirrorSpecialRow', g.special);
  show('createPoolMirrorDedupRow', g.dedup);
  show('createPoolMirrorLogRow', g.log);
  show('createPoolClassWarning',
    (g.special && !document.getElementById('createPoolMirrorSpecial').checked) ||
    (g.dedup && !document.getElementById('createPoolMirrorDedup').checked));
}
document.getElementById('createPoolDevices').addEventListener('change', _syncCreatePoolRoles);
for (const id of ['createPoolMirrorSpecial', 'createPoolMirrorDedup', 'createPoolMirrorLog']) {
  document.getElementById(id).addEventListener('change', _syncCreatePoolRoles);
}

function _syncCreatePoolConfirm() {
  const name = document.getElementById('createPoolName').value.trim();
  const typed = document.getElementById('createPoolConfirmInput').value.trim();
  document.getElementById('createPoolConfirmBtn').disabled = !(name && typed === name);
}
document.getElementById('createPoolName').addEventListener('input', _syncCreatePoolConfirm);
document.getElementById('createPoolConfirmInput').addEventListener('input', _syncCreatePoolConfirm);

async function confirmCreatePool() {
  const name = document.getElementById('createPoolName').value.trim();
  const vdevType = document.getElementById('createPoolType').value;
  const groups = _createPoolGroups();
  const devices = groups.data || [];
  if (!reZFSPoolName.test(name)) { toast('Invalid pool name', 'err'); return; }
  const min = _vdevMinDevices[vdevType] || 1;
  if (devices.length < min) { toast(`${vdevType} needs at least ${min} data device${min === 1 ? '' : 's'}`, 'err'); return; }
  const classVdevs = {};
  for (const [kind, box] of [['special', 'createPoolMirrorSpecial'], ['dedup', 'createPoolMirrorDedup'], ['log', 'createPoolMirrorLog']]) {
    if (!groups[kind]) continue;
    const mirror = document.getElementById(box).checked;
    if (mirror && groups[kind].length < 2) { toast(`A mirrored ${kind} vdev needs at least 2 devices`, 'err'); return; }
    classVdevs[kind] = { devices: groups[kind], mirror };
  }
  document.getElementById('createPoolDialog').close();
  const op = startOp(`Create pool: ${name}`);
  try {
    const data = await op.api('POST', v1`/pools`, {
      name,
      vdev_type: vdevType,
      devices,
      ashift: document.getElementById('createPoolAshift').value,
      compression: document.getElementById('createPoolCompression').value,
      ...classVdevs,
      ...(groups.cache ? { cache: groups.cache } : {}),
      ...(groups.spare ? { spare: groups.spare } : {}),
    });
    op.done(`Create pool: ${name}`, data.tasks, null);
    toast(`Pool ${name} created`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Create pool: ${name}`, err.tasks, err.message);
  }
}

document.getElementById('createPoolBtn').addEventListener('click', openCreatePoolDialog);
document.getElementById('createPoolConfirmBtn').addEventListener('click', confirmCreatePool);
document.getElementById('createPoolCancelBtn').addEventListener('click', () => document.getElementById('createPoolDialog').close());

let _importPoolSelected = '';

async function openImportPoolDialog() {
  _importPoolSelected = '';
  document.getElementById('importPoolForce').checked = false;
  document.getElementById('importPoolConfirmBtn').disabled = true;
  const list = document.getElementById('importPoolList');
  list.innerHTML = '<div class="loading">Scanning for importable pools&hellip;</div>';
  document.getElementById('importPoolDialog').showModal();
  try {
    const pools = await api('GET', v1`/pools/importable`);
    if (!pools?.length) {
      list.innerHTML = '<div class="loading">No importable pools found.</div>';
      return;
    }
    list.innerHTML = `
      <table>
        <thead><tr><th></th><th>Pool</th><th>State</th><th>ID</th></tr></thead>
        <tbody>${pools.map(p => `
          <tr>
            <td><input type="radio" name="importPoolPick" value="${esc(p.name)}" data-action="pick"></td>
            <td class="mono">${esc(p.name)}</td>
            <td><span class="health-badge health-${esc(p.state)}">${esc(p.state)}</span></td>
            <td class="muted mono">${esc(p.id)}</td>
          </tr>${p.status ? `<tr><td></td><td colspan="3" class="muted">${esc(p.status)}</td></tr>` : ''}`).join('')}
        </tbody>
      </table>`;
  } catch (err) {
    list.innerHTML = `<div class="loading">Scan failed: ${esc(err.message)}</div>`;
  }
}

async function confirmImportPool() {
  const pool = _importPoolSelected;
  if (!pool) return;
  const force = document.getElementById('importPoolForce').checked;
  document.getElementById('importPoolDialog').close();
  const op = startOp(`Import pool: ${pool}`);
  try {
    const data = await op.api('POST', v1`/pools/import`, { pool, force });
    op.done(`Import pool: ${pool}`, data.tasks, null);
    toast(`Pool ${pool} imported`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Import pool: ${pool}`, err.tasks, err.message);
  }
}

delegate(document.getElementById('importPoolList'), {
  pick: (_, rb) => {
    _importPoolSelected = rb.value;
    document.getElementById('importPoolConfirmBtn').disabled = false;
  },
}, 'change');
document.getElementById('importPoolBtn').addEventListener('click', openImportPoolDialog);
document.getElementById('importPoolConfirmBtn').addEventListener('click', confirmImportPool);
document.getElementById('importPoolCancelBtn').addEventListener('click', () => document.getElementById('importPoolDialog').close());

async function exportPool(pool) {
  if (!confirm(`Export pool ${pool}?\n\nAll datasets are unmounted and the pool disappears from this host until it is re-imported. The export fails if the pool is busy (open files, active shares, running jobs).`)) return;
  const op = startOp(`Export pool: ${pool}`);
  try {
    const data = await op.api('POST', v1`/pools/${pool}/export`);
    op.done(`Export pool: ${pool}`, data.tasks, null);
    toast(`Pool ${pool} exported`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Export pool: ${pool}`, err.tasks, err.message);
  }
}

// ── Pool expansion (add vdev / cache / log / spare / special / dedup, remove) ─
let _expandPool = '';

async function openExpandPoolDialog(pool) {
  _expandPool = pool;
  document.getElementById('expandPoolName').textContent = pool;
  document.getElementById('expandPoolKind').value = 'data';
  document.getElementById('expandPoolVdevType').value = 'mirror';
  document.getElementById('expandPoolConfirmInput').value = '';
  _onExpandPoolKind();
  const picker = document.getElementById('expandPoolDevices');
  picker.innerHTML = '<div class="loading">Loading devices&hellip;</div>';
  document.getElementById('expandPoolDialog').showModal();
  try {
    const devs = await api('GET', v1`/devices`);
    const free = freeDevices(devs);
    picker.innerHTML = (free.length
      ? free.map(d => `
          <label class="checkbox-label">
            <input type="checkbox" class="expand-pool-dev" value="${esc(d.path)}">
            <span class="mono">${esc(d.path)}</span> · ${fmtBytes(d.size_bytes)}${d.model ? ' · ' + esc(d.model) : ''}
          </label>`).join('')
      : '<div class="loading">No unused devices found.</div>') + systemUseNote(devs);
  } catch (err) {
    picker.innerHTML = '<div class="loading">Failed to list devices.</div>';
  }
}

// Classes that take an optional mirror keyword, and the ones whose loss
// loses the pool (mirrored by default, #180).
const _mirrorableKinds = ['log', 'special', 'dedup'];
const _poolCriticalKinds = ['special', 'dedup'];

// A new kind re-applies its mirror default: on for special/dedup, off for log.
function _onExpandPoolKind() {
  const kind = document.getElementById('expandPoolKind').value;
  document.getElementById('expandPoolMirror').checked = _poolCriticalKinds.includes(kind);
  _syncExpandPoolUI();
}

// Data, special and dedup additions are irreversible on most layouts — they
// need the typed confirmation. The vdev-type select only applies to data; the
// mirror checkbox to log/special/dedup.
function _syncExpandPoolUI() {
  const kind = document.getElementById('expandPoolKind').value;
  const critical = _poolCriticalKinds.includes(kind);
  const show = (id, on) => { document.getElementById(id).style.display = on ? '' : 'none'; };
  show('expandPoolVdevTypeRow', kind === 'data');
  show('expandPoolMirrorRow', _mirrorableKinds.includes(kind));
  show('expandPoolDataWarning', kind === 'data');
  show('expandPoolClassWarning', critical);
  show('expandPoolUnmirroredWarning', critical && !document.getElementById('expandPoolMirror').checked);
  show('expandPoolConfirmRow', kind === 'data' || critical);
  _syncExpandPoolConfirm();
}

function _syncExpandPoolConfirm() {
  const kind = document.getElementById('expandPoolKind').value;
  const typed = document.getElementById('expandPoolConfirmInput').value.trim();
  const needsConfirm = kind === 'data' || _poolCriticalKinds.includes(kind);
  document.getElementById('expandPoolConfirmBtn').disabled = needsConfirm && typed !== _expandPool;
}

document.getElementById('expandPoolKind').addEventListener('change', _onExpandPoolKind);
document.getElementById('expandPoolMirror').addEventListener('change', _syncExpandPoolUI);
document.getElementById('expandPoolConfirmInput').addEventListener('input', _syncExpandPoolConfirm);

async function confirmExpandPool() {
  const kind = document.getElementById('expandPoolKind').value;
  const devices = [...document.querySelectorAll('.expand-pool-dev:checked')].map(cb => cb.value);
  if (!devices.length) { toast('Select at least one device', 'err'); return; }

  const pool = _expandPool;
  let path, body;
  if (kind === 'data') {
    const vdevType = document.getElementById('expandPoolVdevType').value;
    const min = _vdevMinDevices[vdevType] || 1;
    if (devices.length < min) { toast(`${vdevType} needs at least ${min} device${min === 1 ? '' : 's'}`, 'err'); return; }
    path = v1`/pools/${pool}/vdevs`;
    body = { vdev_type: vdevType, devices };
  } else if (_mirrorableKinds.includes(kind)) {
    const mirror = document.getElementById('expandPoolMirror').checked;
    if (mirror && devices.length < 2) { toast(`A mirrored ${kind} vdev needs at least 2 devices`, 'err'); return; }
    path = { log: v1`/pools/${pool}/log`, special: v1`/pools/${pool}/special`, dedup: v1`/pools/${pool}/dedup` }[kind];
    body = { devices, mirror };
  } else {
    path = kind === 'cache' ? v1`/pools/${pool}/cache` : v1`/pools/${pool}/spare`;
    body = { devices };
  }

  document.getElementById('expandPoolDialog').close();
  const title = `Add ${kind} to ${_expandPool}`;
  const op = startOp(title);
  try {
    const data = await op.api('POST', path, body);
    op.done(title, data.tasks, null);
    toast(`Devices added to ${_expandPool}`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(title, err.tasks, err.message);
  }
}

document.getElementById('expandPoolConfirmBtn').addEventListener('click', confirmExpandPool);
document.getElementById('expandPoolCancelBtn').addEventListener('click', () => document.getElementById('expandPoolDialog').close());

// Removing a special/dedup vdev first copies its data to the data vdevs;
// ZFS refuses it on pools with raidz data vdevs, and the op-log shows why.
async function removePoolDevice(pool, device, section) {
  const note = ['special', 'dedup'].includes(section)
    ? `\n\nIts ${section === 'special' ? 'metadata' : 'dedup table'} is copied to the data vdevs first. ZFS refuses this on pools with raidz data vdevs.`
    : '';
  if (!confirm(`Remove ${device} (${section}) from pool ${pool}?${note}`)) return;
  const title = `Remove ${device} from ${pool}`;
  const op = startOp(title);
  try {
    const data = await op.api('DELETE', v1`/pools/${pool}/devices/${device}`);
    op.done(title, data.tasks, null);
    toast(`${device} removed from ${pool}`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(title, err.tasks, err.message);
  }
}

// ── Pool scrub helpers ────────────────────────────────────────────────────────
// Returns 'in_progress', 'paused', or 'idle' based on the raw scan string.
function scrubStateOf(scan) {
  if (!scan) return 'idle';
  if (scan.startsWith('scrub in progress')) return 'in_progress';
  if (scan.startsWith('scrub paused')) return 'paused';
  return 'idle';
}

async function startScrub(pool) {
  const op = startOp(`Start scrub: ${pool}`);
  try {
    const data = await op.api('POST', v1`/pools/${pool}/scrub`);
    op.done(`Start scrub: ${pool}`, data.tasks, null);
    toast(`Scrub started on ${pool}`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Start scrub: ${pool}`, err.tasks, err.message);
  }
}

async function cancelScrub(pool) {
  const op = startOp(`Cancel scrub: ${pool}`);
  try {
    const data = await op.api('DELETE', v1`/pools/${pool}/scrub`);
    op.done(`Cancel scrub: ${pool}`, data.tasks, null);
    toast(`Scrub cancelled on ${pool}`, 'ok');
    await loadAll();
  } catch (err) {
    op.done(`Cancel scrub: ${pool}`, err.tasks, err.message);
  }
}

// ── Scrub schedule helpers ────────────────────────────────────────────────────
// Returns badge text, or null if pool has no schedule.
// allDefault = the pools list is empty (platform scrubs all pools by default).
// Scrub schedules run on dumpstore's scheduler (#223). Presets cover the
// usual cadences; anything else is a cron expression in the server's local
// time.
const SCRUB_PRESETS = {
  '0 3 * * 0': 'weekly, Sundays 03:00',
  '0 3 1 * *': 'monthly, 1st at 03:00',
};

function describeScrubCron(cron) {
  return SCRUB_PRESETS[cron] || `cron ${cron}`;
}

// Badge text: dumpstore's own schedule, else the OS job if it covers the
// pool, else null ("No schedule").
function fmtScrubScheduleBadge(pool) {
  const sched = state.scrubSchedules[pool];
  if (sched) return `Scrub: ${describeScrubCron(sched.schedule)}`;
  const os = state.scrubOS;
  if (os?.active && (os.pools || []).includes(pool)) {
    return os.mechanism === 'zfsutils' ? 'Scrub: OS job, 2nd Sun monthly' : 'Scrub: OS job (periodic)';
  }
  return null;
}

let _scrubSchedulePool = '';

function openScrubScheduleDialog(pool) {
  _scrubSchedulePool = pool;
  const sched = state.scrubSchedules[pool];
  document.getElementById('scrubSchedulePool').textContent = pool;

  const preset = document.getElementById('scrubSchedulePreset');
  const cronInput = document.getElementById('scrubScheduleCron');
  const current = sched?.schedule || '0 3 * * 0';
  preset.value = SCRUB_PRESETS[current] ? current : 'custom';
  cronInput.value = current;
  _syncScrubCustomRow();

  const last = document.getElementById('scrubLastRun');
  if (sched?.last_run) {
    const when = new Date(sched.last_run).toLocaleString();
    last.textContent = `Last run ${when}: ${sched.last_status}${sched.last_error ? ' — ' + sched.last_error : ''}`;
  } else {
    last.textContent = sched ? 'Not run yet.' : '';
  }

  const os = state.scrubOS;
  const osNote = document.getElementById('scrubOSNote');
  if (os?.active) {
    const covers = (os.pools || []).includes(pool);
    osNote.textContent = os.description + (covers
      ? ` It currently scrubs ${pool}${os.mechanism === 'zfsutils' ? '; saving a schedule here excludes the pool from it, so it is not scrubbed twice.' : '.'}`
      : ` It does not scrub ${pool}.`);
  } else {
    osNote.textContent = os?.description || 'The operating system runs no scrub job of its own.';
  }

  document.getElementById('scrubScheduleSaveBtn').textContent = sched ? 'Update' : 'Enable';
  document.getElementById('scrubScheduleRemoveBtn').style.display = sched ? '' : 'none';
  document.getElementById('scrubScheduleDialog').showModal();
}

function _syncScrubCustomRow() {
  const custom = document.getElementById('scrubSchedulePreset').value === 'custom';
  document.getElementById('scrubCustomRow').style.display = custom ? '' : 'none';
}

async function _refreshScrubSchedules() {
  const data = await refetch(api('GET', v1`/pools/scrub-schedules`));
  if (data !== undefined) {
    storeBatch(() => {
      storeSet('scrubOS', data.os || null);
      storeSet('scrubSchedules', Object.fromEntries((data.schedules || []).map(s => [s.pool, s])));
    });
  }
}

async function saveScrubSchedule() {
  const preset = document.getElementById('scrubSchedulePreset').value;
  const schedule = preset === 'custom' ? document.getElementById('scrubScheduleCron').value.trim() : preset;
  if (!schedule) { toast('Enter a cron expression.', 'err'); return; }
  document.getElementById('scrubScheduleDialog').close();
  const op = startOp(`Scrub schedule: ${_scrubSchedulePool}`);
  try {
    const data = await op.api('PUT', v1`/pools/${_scrubSchedulePool}/scrub-schedule`, { schedule });
    op.done(`Scrub schedule set: ${_scrubSchedulePool} (${describeScrubCron(schedule)})`, data.tasks, null);
    await _refreshScrubSchedules();
  } catch (err) {
    op.done(`Scrub schedule: ${_scrubSchedulePool}`, err.tasks, err.message);
  }
}

async function removeScrubSchedule() {
  document.getElementById('scrubScheduleDialog').close();
  const op = startOp(`Remove scrub schedule: ${_scrubSchedulePool}`);
  try {
    const data = await op.api('DELETE', v1`/pools/${_scrubSchedulePool}/scrub-schedule`);
    op.done(`Scrub schedule removed: ${_scrubSchedulePool}`, data.tasks, null);
    await _refreshScrubSchedules();
  } catch (err) {
    op.done(`Remove scrub schedule: ${_scrubSchedulePool}`, err.tasks, err.message);
  }
}

// ── Scrub schedule dialog wiring ──────────────────────────────────────────────
document.getElementById('scrubScheduleSaveBtn').addEventListener('click', saveScrubSchedule);
document.getElementById('scrubScheduleRemoveBtn').addEventListener('click', removeScrubSchedule);
document.getElementById('scrubScheduleCancelBtn').addEventListener('click', () => document.getElementById('scrubScheduleDialog').close());
document.getElementById('scrubSchedulePreset').addEventListener('change', _syncScrubCustomRow);

// ── Auto-snapshot schedule helpers ────────────────────────────────────────────
const _autoSnapPeriods = [
  { prop: 'com.sun:auto-snapshot:frequent', label: 'Frequent (15 min)', id: 'autosnap-frequent' },
  { prop: 'com.sun:auto-snapshot:hourly',   label: 'Hourly',            id: 'autosnap-hourly'   },
  { prop: 'com.sun:auto-snapshot:daily',    label: 'Daily',             id: 'autosnap-daily'    },
  { prop: 'com.sun:auto-snapshot:weekly',   label: 'Weekly',            id: 'autosnap-weekly'   },
  { prop: 'com.sun:auto-snapshot:monthly',  label: 'Monthly',           id: 'autosnap-monthly'  },
];

let _autoSnapDataset = '';

export async function openAutoSnapDialog(name) {
  _autoSnapDataset = name;
  document.getElementById('autoSnapDatasetName').textContent = name;
  // Reset to blank while loading
  document.getElementById('autosnap-master').value = '';
  _autoSnapPeriods.forEach(p => {
    document.getElementById(p.id).value = '';
    const hint = document.getElementById(p.id + '-hint');
    if (hint) hint.textContent = '';
  });
  document.getElementById('autoSnapDialog').showModal();
  try {
    const props = await api('GET', v1`/datasets/${name}/auto-snapshot`);
    // Through storeSet so subscribers (the dataset row's snap chip, the
    // drawer badge) see it; a direct write left them stale (#278).
    storeSet('autoSnapshot', { ...state.autoSnapshot, [name]: props });
    _populateAutoSnapDialog(props);
  } catch (e) {
    document.getElementById('autoSnapDialog').close();
    toast('Failed to load auto-snapshot config: ' + e.message, 'err');
  }
}

function _populateAutoSnapDialog(props) {
  const master = props['com.sun:auto-snapshot'];
  const masterEl = document.getElementById('autosnap-master');
  masterEl.value = master?.source === 'local' ? master.value : '';

  _autoSnapPeriods.forEach(p => {
    const dp = props[p.prop];
    const el = document.getElementById(p.id);
    const hint = document.getElementById(p.id + '-hint');
    const isLocal = dp?.source === 'local';
    el.value = isLocal && dp.value !== '-' ? dp.value : '';
    if (hint) {
      if (!isLocal && dp?.value && dp.value !== '-') {
        hint.textContent = 'inherited: ' + dp.value;
      } else if (!isLocal) {
        hint.textContent = 'not set';
      } else {
        hint.textContent = '';
      }
    }
  });
}

async function saveAutoSnapSchedule() {
  const body = {};
  body['com.sun:auto-snapshot'] = document.getElementById('autosnap-master').value.trim();
  _autoSnapPeriods.forEach(p => {
    body[p.prop] = document.getElementById(p.id).value.trim();
  });
  document.getElementById('autoSnapDialog').close();
  const op = startOp(`Auto-snapshot: ${_autoSnapDataset}`);
  try {
    const result = await op.api('PUT', v1`/datasets/${_autoSnapDataset}/auto-snapshot`, body);
    op.done(`Auto-snapshot saved: ${_autoSnapDataset}`, result.tasks, null);
    toast('Auto-snapshot config saved', 'ok');
  } catch (err) {
    op.done(`Auto-snapshot save failed`, err.tasks, err.message);
  }
}

async function removeAutoSnapSchedule() {
  const body = {};
  body['com.sun:auto-snapshot'] = '';
  _autoSnapPeriods.forEach(p => { body[p.prop] = ''; });
  document.getElementById('autoSnapDialog').close();
  const op = startOp(`Remove auto-snapshot: ${_autoSnapDataset}`);
  try {
    const result = await op.api('PUT', v1`/datasets/${_autoSnapDataset}/auto-snapshot`, body);
    op.done(`Auto-snapshot removed: ${_autoSnapDataset}`, result.tasks, null);
    toast('Auto-snapshot config removed', 'ok');
  } catch (err) {
    op.done(`Auto-snapshot remove failed`, err.tasks, err.message);
  }
}

// ── Auto-snapshot dialog wiring ───────────────────────────────────────────────
document.getElementById('autoSnapSaveBtn').addEventListener('click', saveAutoSnapSchedule);
document.getElementById('autoSnapRemoveBtn').addEventListener('click', removeAutoSnapSchedule);
document.getElementById('autoSnapCancelBtn').addEventListener('click', () => document.getElementById('autoSnapDialog').close());

// ── Render: I/O Stats ─────────────────────────────────────────────────────────
export function renderIOStat() {
  const wrap = document.getElementById('iostat-table-wrap');
  if (!state.iostat.length) {
    wrap.innerHTML = '<div class="loading">No I/O data.</div>';
    return;
  }
  const rows = state.iostat.map(s => `
    <tr>
      <td class="mono">${esc(s.pool)}</td>
      <td>${fmtNum(s.read_ops)}</td>
      <td>${fmtNum(s.write_ops)}</td>
      <td>${fmtBytes(s.read_bw)}/s</td>
      <td>${fmtBytes(s.write_bw)}/s</td>
    </tr>`).join('');
  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr>
          <th>Pool</th><th>Read IOPS</th><th>Write IOPS</th>
          <th>Read BW</th><th>Write BW</th>
        </tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

// ── Render: Disk Health (SMART) ───────────────────────────────────────────────
export function renderSMART() {
  const wrap = document.getElementById('smart-wrap');
  const result = state.smart;
  if (!result || !result.available) {
    wrap.innerHTML = '<div class="loading">smartctl not installed — install smartmontools for disk health data.</div>';
    return;
  }
  if (!result.drives || !result.drives.length) {
    wrap.innerHTML = '<div class="loading">No drives found.</div>';
    return;
  }
  wrap.innerHTML = `<div class="smart-grid">${result.drives.map(renderDriveCard).join('')}</div>`;
}

// The overall SMART verdict. null: smartctl reports none (USB bridges,
// VMs) — unknown, not failed (#236).
function smartVerdictBadge(passed) {
  if (passed === true) return '<span class="health-badge health-ONLINE">PASSED</span>';
  if (passed === false) return '<span class="health-badge health-FAULTED">FAILED</span>';
  return '<span class="health-badge badge-yellow" title="smartctl reports no overall health verdict for this device">UNKNOWN</span>';
}

function renderDriveCard(d) {
  const tempClass = d.temp_c > 60 ? 'temp-crit' : d.temp_c > 50 ? 'temp-warn' : '';
  const errCount = d.reallocated_sectors + d.pending_sectors + d.uncorrectable_errors
    + d.grown_defects + d.media_errors;
  const errClass = errCount > 0 ? ' text-crit' : '';

  let errLine = '';
  if (d.protocol === 'SCSI') {
    errLine = `Grown defects: ${d.grown_defects}`;
  } else if (d.protocol === 'NVMe') {
    errLine = `Media errors: ${d.media_errors}`;
  } else {
    errLine = `Reallocated: ${d.reallocated_sectors} &nbsp;·&nbsp; Pending: ${d.pending_sectors} &nbsp;·&nbsp; Uncorrectable: ${d.uncorrectable_errors}`;
  }

  return `
    <div class="smart-card">
      <div class="smart-card-header">
        <span class="smart-device">${esc(d.device)}</span>
        ${d.protocol ? `<span class="proto-badge">${esc(d.protocol)}</span>` : ''}
        ${smartVerdictBadge(d.passed)}
      </div>
      <div class="smart-model">${esc(d.model || '—')}</div>
      ${d.serial ? `<div class="smart-serial">S/N: ${esc(d.serial)}</div>` : ''}
      <div class="smart-stats">
        <div class="stat-item">
          <div class="stat-label">Capacity</div>
          <div class="stat-value">${d.capacity_bytes ? fmtBytes(d.capacity_bytes) : '—'}</div>
        </div>
        <div class="stat-item">
          <div class="stat-label">Temp</div>
          <div class="stat-value ${tempClass}">${d.temp_c ? d.temp_c + '°C' : '—'}</div>
        </div>
        <div class="stat-item">
          <div class="stat-label">Power-on</div>
          <div class="stat-value">${fmtHours(d.power_on_hours)}</div>
        </div>
      </div>
      <div class="smart-errors${errClass}">${errLine}</div>
    </div>`;
}
