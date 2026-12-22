import { state, storeSet, storeBatch } from './store.js';
import { api, delegate, esc, refetch, startOp, toast, v1 } from './utils.js';

// ── Protected account denylists (must match handlers.go) ─────────────────────
const PROTECTED_USERS  = new Set(['nobody', 'nfsnobody']);
const PROTECTED_GROUPS = new Set(['nogroup', 'nobody', 'nfsnobody']);

// ── Render: Users ─────────────────────────────────────────────────────────────
export function renderUsers() {
  const btn = document.getElementById('toggleSystemUsersBtn');
  if (btn) btn.textContent = state.hideSystemUsers ? 'Show system' : 'Hide system';

  const wrap = document.getElementById('users-table-wrap');
  const users = state.hideSystemUsers
    ? state.users.filter(u => u.uid >= 1000 && !PROTECTED_USERS.has(u.username))
    : state.users;
  if (!users.length) {
    wrap.innerHTML = '<div class="loading">No users found.</div>';
    return;
  }
  const rows = users.map(u => {
    const isSystem = u.uid < 1000 || PROTECTED_USERS.has(u.username);
    return `
      <tr class="${isSystem ? 'row-muted' : ''}">
        <td class="mono">${esc(u.username)}</td>
        <td>${u.uid}</td>
        <td>${u.gid}</td>
        <td class="muted">${esc(u.shell)}</td>
        <td class="muted">${esc(u.home)}</td>
        <td>
          ${!isSystem ? `<button class="btn-edit" data-action="edit" data-user="${esc(u.username)}">Edit</button>` : ''}
          ${!isSystem ? `<button class="btn-del" data-action="del" data-user="${esc(u.username)}">Delete</button>` : ''}
        </td>
      </tr>`;
  }).join('');
  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr>
          <th>Username</th><th>UID</th><th>GID</th><th>Shell</th><th>Home</th><th></th>
        </tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

// One delegated listener per stable wrapper; survives renders.
delegate(document.getElementById('users-table-wrap'), {
  edit: ({ user }) => openEditUserDialog(user),
  del:  ({ user }) => openDeleteUserDialog(user),
});

// ── Render: Groups ────────────────────────────────────────────────────────────
export function renderGroups() {
  const btn = document.getElementById('toggleSystemGroupsBtn');
  if (btn) btn.textContent = state.hideSystemGroups ? 'Show system' : 'Hide system';

  const wrap = document.getElementById('groups-table-wrap');
  const groups = state.hideSystemGroups
    ? state.groups.filter(g => g.gid >= 1000 && !PROTECTED_GROUPS.has(g.name))
    : state.groups;
  if (!groups.length) {
    wrap.innerHTML = '<div class="loading">No groups found.</div>';
    return;
  }
  const rows = groups.map(g => {
    const isSystem = g.gid < 1000 || PROTECTED_GROUPS.has(g.name);
    return `
      <tr class="${isSystem ? 'row-muted' : ''}">
        <td class="mono">${esc(g.name)}</td>
        <td>${g.gid}</td>
        <td class="muted">${(g.members || []).map(esc).join(', ') || '—'}</td>
        <td>
          ${!isSystem ? `<button class="btn-edit" data-action="edit" data-group="${esc(g.name)}">Edit</button>` : ''}
          ${!isSystem ? `<button class="btn-del" data-action="del" data-group="${esc(g.name)}">Delete</button>` : ''}
        </td>
      </tr>`;
  }).join('');
  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr>
          <th>Group</th><th>GID</th><th>Members</th><th></th>
        </tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

delegate(document.getElementById('groups-table-wrap'), {
  edit: ({ group }) => openEditGroupDialog(group),
  del:  ({ group }) => openDeleteGroupDialog(group),
});

// ── System user/group toggles ─────────────────────────────────────────────────
document.getElementById('toggleSystemUsersBtn').addEventListener('click', () => {
  storeSet('hideSystemUsers', !state.hideSystemUsers); // subscribers re-render (#285)
});
document.getElementById('toggleSystemGroupsBtn').addEventListener('click', () => {
  storeSet('hideSystemGroups', !state.hideSystemGroups);
});

// ── New User dialog ───────────────────────────────────────────────────────────
const newUserDialog = document.getElementById('newUserDialog');
document.getElementById('newUserBtn').addEventListener('click', () => {
  document.getElementById('newUserForm').reset();
  document.getElementById('user-create-group').checked = true;
  newUserDialog.showModal();
});
document.getElementById('userCancelBtn').addEventListener('click', () => newUserDialog.close());

document.getElementById('newUserForm').addEventListener('submit', async e => {
  e.preventDefault();
  const username    = document.getElementById('user-name').value.trim();
  const shell       = document.getElementById('user-shell').value;
  const uid         = document.getElementById('user-uid').value.trim();
  const group       = document.getElementById('user-group').value.trim();
  const groups      = document.getElementById('user-groups').value.trim();
  const password    = document.getElementById('user-password').value;
  const createGroup = document.getElementById('user-create-group').checked;
  const smb_user    = document.getElementById('user-smb').checked;
  newUserDialog.close();
  const op = startOp('Creating user…');
  try {
    const result = await op.api('POST', v1`/users`, { username, shell, uid, group, groups, password, create_group: createGroup, smb_user });
    op.done(`User created: ${username}`, result.tasks, null);
    const users = await refetch(api('GET', v1`/users`));
    if (users !== undefined) storeSet('users', users || []);
    await refreshSambaUsers();
  } catch (err) {
    op.done('User creation failed', err.tasks, err.message);
  }
});

// ── Delete User dialog ────────────────────────────────────────────────────────
const deleteUserDialog = document.getElementById('deleteUserDialog');
const deleteUserConfirmInput = document.getElementById('deleteUserConfirmInput');
const deleteUserConfirmBtn   = document.getElementById('deleteUserConfirmBtn');
let _deleteUserTarget = '';

function openDeleteUserDialog(username) {
  _deleteUserTarget = username;
  document.getElementById('deleteUserDisplayName').textContent = username;
  document.getElementById('deleteUserConfirmHint').textContent = username;
  deleteUserConfirmInput.value = '';
  deleteUserConfirmBtn.disabled = true;
  deleteUserDialog.showModal();
  deleteUserConfirmInput.focus();
}

deleteUserConfirmInput.addEventListener('input', () => {
  deleteUserConfirmBtn.disabled = deleteUserConfirmInput.value !== _deleteUserTarget;
});

document.getElementById('deleteUserCancelBtn').addEventListener('click', () => deleteUserDialog.close());

deleteUserConfirmBtn.addEventListener('click', async () => {
  if (deleteUserConfirmInput.value !== _deleteUserTarget) return;
  const username = _deleteUserTarget;
  deleteUserDialog.close();
  const op = startOp('Deleting user…');
  try {
    const result = await op.api('DELETE', v1`/users/${username}`);
    op.done(`Deleted user: ${username}`, result.tasks, null);
    const users = await refetch(api('GET', v1`/users`));
    if (users !== undefined) storeSet('users', users || []);
  } catch (e) {
    op.done(`Failed to delete user: ${username}`, e.tasks, e.message);
  }
});

// ── New Group dialog ──────────────────────────────────────────────────────────
const newGroupDialog = document.getElementById('newGroupDialog');
document.getElementById('newGroupBtn').addEventListener('click', () => {
  document.getElementById('newGroupForm').reset();
  newGroupDialog.showModal();
});
document.getElementById('groupCancelBtn').addEventListener('click', () => newGroupDialog.close());

document.getElementById('newGroupForm').addEventListener('submit', async e => {
  e.preventDefault();
  const groupname = document.getElementById('group-name').value.trim();
  const gid       = document.getElementById('group-gid').value.trim();
  newGroupDialog.close();
  const op = startOp('Creating group…');
  try {
    const result = await op.api('POST', v1`/groups`, { groupname, gid });
    op.done(`Group created: ${groupname}`, result.tasks, null);
    const groups = await refetch(api('GET', v1`/groups`));
    if (groups !== undefined) storeSet('groups', groups || []);
  } catch (e) {
    op.done('Group creation failed', e.tasks, e.message);
  }
});

// ── Delete Group dialog ───────────────────────────────────────────────────────
const deleteGroupDialog = document.getElementById('deleteGroupDialog');
const deleteGroupConfirmInput = document.getElementById('deleteGroupConfirmInput');
const deleteGroupConfirmBtn   = document.getElementById('deleteGroupConfirmBtn');
let _deleteGroupTarget = '';

function openDeleteGroupDialog(groupname) {
  _deleteGroupTarget = groupname;
  document.getElementById('deleteGroupDisplayName').textContent = groupname;
  document.getElementById('deleteGroupConfirmHint').textContent = groupname;
  deleteGroupConfirmInput.value = '';
  deleteGroupConfirmBtn.disabled = true;
  deleteGroupDialog.showModal();
  deleteGroupConfirmInput.focus();
}

deleteGroupConfirmInput.addEventListener('input', () => {
  deleteGroupConfirmBtn.disabled = deleteGroupConfirmInput.value !== _deleteGroupTarget;
});

document.getElementById('deleteGroupCancelBtn').addEventListener('click', () => deleteGroupDialog.close());

deleteGroupConfirmBtn.addEventListener('click', async () => {
  if (deleteGroupConfirmInput.value !== _deleteGroupTarget) return;
  const groupname = _deleteGroupTarget;
  deleteGroupDialog.close();
  const op = startOp('Deleting group…');
  try {
    const result = await op.api('DELETE', v1`/groups/${groupname}`);
    op.done(`Deleted group: ${groupname}`, result.tasks, null);
    const groups = await refetch(api('GET', v1`/groups`));
    if (groups !== undefined) storeSet('groups', groups || []);
  } catch (e) {
    op.done(`Failed to delete group: ${groupname}`, e.tasks, e.message);
  }
});

// ── Edit User dialog ──────────────────────────────────────────────────────────
const editUserDialog = document.getElementById('editUserDialog');
let _editUserTarget = '';
let _editUserCurrentKeys = [];
let _editUserRemovedKeys = new Set();

function renderEditUserSSHKeys() {
  const list = document.getElementById('edit-user-sshkeys-list');
  if (!_editUserCurrentKeys.length) {
    list.innerHTML = '<span class="muted" style="font-size:12px">No authorized keys</span>';
    return;
  }
  // Keys are identified by fingerprint (_editUserRemovedKeys holds the staged
  // ones). A line the server could not parse has no fingerprint: it is shown
  // raw and cannot be removed from here.
  list.innerHTML = _editUserCurrentKeys.map(k => {
    const fp = k.fingerprint;
    const staged = !!fp && _editUserRemovedKeys.has(fp);
    const label = fp ? [k.type, fp, k.comment].filter(Boolean).join(' ') : k.key;
    const btn = fp
      ? `<button type="button" class="btn-small btn-secondary" data-action="toggle-remove" data-fp="${esc(fp)}">${staged ? 'Undo' : '×'}</button>`
      : '';
    return `<div class="sshkey-entry${staged ? ' staged-remove' : ''}">
      <span class="sshkey-text" title="${esc(k.key)}">${esc(label)}</span>
      ${btn}
    </div>`;
  }).join('');
}

delegate(document.getElementById('edit-user-sshkeys-list'), {
  'toggle-remove': ({ fp }) => {
    if (_editUserRemovedKeys.has(fp)) _editUserRemovedKeys.delete(fp);
    else _editUserRemovedKeys.add(fp);
    renderEditUserSSHKeys();
  },
});

async function openEditUserDialog(username) {
  const user = state.users.find(u => u.username === username);
  if (!user) return;
  _editUserTarget = username;
  _editUserRemovedKeys = new Set();
  _editUserCurrentKeys = [];
  document.getElementById('editUserDisplayName').textContent = username;

  const shellSel = document.getElementById('edit-user-shell');
  // Drop the previous user's temporary option, or every unusual shell ever
  // opened stays in the list (#285).
  shellSel.querySelectorAll('option[data-temp]').forEach(o => o.remove());
  shellSel.value = user.shell;
  // If shell isn't in the list, add it as a temporary option
  if (shellSel.value !== user.shell) {
    const opt = document.createElement('option');
    opt.value = user.shell;
    opt.textContent = user.shell;
    opt.dataset.temp = '1';
    shellSel.appendChild(opt);
    shellSel.value = user.shell;
  }

  document.getElementById('edit-user-home').value = user.home || '';
  document.getElementById('edit-user-move-home').checked = false;

  // Primary group: find group whose gid matches user's gid
  const primaryGroup = state.groups.find(g => g.gid === user.gid);
  document.getElementById('edit-user-group').value = primaryGroup ? primaryGroup.name : '';

  // Supplementary groups: groups where user is in members, excluding primary
  const suppGroups = state.groups
    .filter(g => g.gid !== user.gid && (g.members || []).includes(username))
    .map(g => g.name)
    .join(',');
  document.getElementById('edit-user-groups').value = suppGroups;

  document.getElementById('edit-user-password').value = '';
  document.getElementById('edit-user-smb-sync').checked = false;
  const isSambaUser = (state.sambaUsers || []).includes(username);
  document.getElementById('edit-user-smb-sync-row').style.display = isSambaUser ? '' : 'none';
  document.getElementById('edit-user-sshkey-new').value = '';

  // Show dialog immediately, load SSH keys async
  document.getElementById('edit-user-sshkeys-list').innerHTML =
    '<span class="muted" style="font-size:12px">Loading…</span>';
  editUserDialog.showModal();

  try {
    const data = await api('GET', v1`/users/${username}/ssh-keys`);
    _editUserCurrentKeys = data.keys || [];
  } catch (_) {
    _editUserCurrentKeys = [];
  }
  renderEditUserSSHKeys();
}

document.getElementById('editUserCancelBtn').addEventListener('click', () => editUserDialog.close());

document.getElementById('editUserForm').addEventListener('submit', async e => {
  e.preventDefault();
  const username    = _editUserTarget;
  const shell       = document.getElementById('edit-user-shell').value;
  const group       = document.getElementById('edit-user-group').value.trim();
  const user_groups = document.getElementById('edit-user-groups').value.trim();
  const password    = document.getElementById('edit-user-password').value;
  const smb_sync    = document.getElementById('edit-user-smb-sync').checked;
  const home        = document.getElementById('edit-user-home').value.trim();
  const move_home   = document.getElementById('edit-user-move-home').checked;
  const newKey      = document.getElementById('edit-user-sshkey-new').value.trim();
  const removedFps  = [..._editUserRemovedKeys];
  editUserDialog.close();
  const op = startOp('Updating user…');

  const allTasks = [];
  try {
    const result = await op.api('PUT', v1`/users/${username}`,
      { shell, group, user_groups, password, home, move_home, smb_sync });
    allTasks.push(...(result.tasks || []));

    for (const fp of removedFps) {
      const r = await op.api('DELETE', v1`/users/${username}/ssh-keys/${fp}`);
      allTasks.push(...(r.tasks || []));
    }

    if (newKey) {
      const r = await op.api('POST', v1`/users/${username}/ssh-keys`, { key: newKey });
      allTasks.push(...(r.tasks || []));
    }

    op.done(`User updated: ${username}`, allTasks, null);
    const fresh = await refetch(Promise.all([api('GET', v1`/users`), api('GET', v1`/groups`)]));
    if (fresh) {
      const [users, groups] = fresh;
      storeBatch(() => {
        storeSet('users', users || []);
        storeSet('groups', groups || []);
      });
    }
  } catch (err) {
    op.done(`Failed to update user: ${username}`, [...allTasks, ...(err.tasks || [])], err.message);
  }
});

// ── Edit Group dialog ─────────────────────────────────────────────────────────
const editGroupDialog = document.getElementById('editGroupDialog');
let _editGroupTarget = '';

function openEditGroupDialog(groupname) {
  const group = state.groups.find(g => g.name === groupname);
  if (!group) return;
  _editGroupTarget = groupname;
  document.getElementById('editGroupDisplayName').textContent = groupname;
  document.getElementById('edit-group-name').value = groupname;
  document.getElementById('edit-group-gid').value = '';
  document.getElementById('edit-group-members').value = (group.members || []).join(',');
  editGroupDialog.showModal();
}

document.getElementById('editGroupCancelBtn').addEventListener('click', () => editGroupDialog.close());

document.getElementById('editGroupForm').addEventListener('submit', async e => {
  e.preventDefault();
  const groupname = _editGroupTarget;
  const new_name  = document.getElementById('edit-group-name').value.trim();
  const gid       = document.getElementById('edit-group-gid').value.trim();
  const members   = document.getElementById('edit-group-members').value.trim();
  editGroupDialog.close();
  const op = startOp('Updating group…');
  try {
    const result = await op.api('PUT', v1`/groups/${groupname}`, { new_name, gid, members });
    op.done(`Group updated: ${result.groupname}`, result.tasks, null);
    const fresh = await refetch(Promise.all([api('GET', v1`/users`), api('GET', v1`/groups`)]));
    if (fresh) {
      const [users, groups] = fresh;
      storeBatch(() => {
        storeSet('users', users || []);
        storeSet('groups', groups || []);
      });
    }
  } catch (err) {
    op.done(`Failed to update group: ${groupname}`, err.tasks, err.message);
  }
});

// ── Render: SMB init status badge ────────────────────────────────────────────
export function renderSMBInitStatus() {
  const el = document.getElementById('smb-init-status');
  if (!el) return;
  if (!state.smbInitialized) {
    el.innerHTML = '<span class="health-badge health-UNAVAIL">Not initialised</span>';
    return;
  }
  const mtime = state.smbConfMtime
    ? new Date(state.smbConfMtime).toLocaleString()
    : '';
  el.innerHTML = `<span class="health-badge health-ONLINE">Initialised</span>`
    + (mtime ? `<span class="muted entry-meta">${esc(mtime)}</span>` : '');
}

// ── Render: SMB Home Shares ───────────────────────────────────────────────────
export function renderSMBHomes() {
  const wrap = document.getElementById('smb-homes-wrap');
  if (!state.smbInitialized) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">Samba not initialised — click <strong>Initialize Samba</strong> above to get started.</div>';
    return;
  }
  const cfg = state.smbHomes;
  if (!cfg.enabled) {
    wrap.innerHTML = `
      <div style="display:flex;align-items:center;gap:1rem;padding:0.5rem 0">
        <span class="muted">Home shares are disabled.</span>
        <button class="btn-primary btn-small" data-action="homes-edit">Enable</button>
      </div>`;
  } else {
    wrap.innerHTML = `
      <div class="table-wrap">
        <table>
          <thead><tr><th>Path</th><th>Browseable</th><th>Read Only</th><th>Create Mask</th><th>Dir Mask</th><th></th></tr></thead>
          <tbody>
            <tr>
              <td class="mono">${esc(cfg.path)}</td>
              <td>${esc(cfg.browseable)}</td>
              <td>${esc(cfg.read_only)}</td>
              <td class="mono">${esc(cfg.create_mask)}</td>
              <td class="mono">${esc(cfg.directory_mask)}</td>
              <td><button class="btn-secondary btn-small" data-action="homes-edit">Edit</button></td>
            </tr>
          </tbody>
        </table>
      </div>`;
  }
}

delegate(document.getElementById('smb-homes-wrap'), {
  'homes-edit': () => openSMBHomesDialog(),
});

// ── SMB Home Shares dialog ───────────────────────────────────────────────────
const smbHomesDialog = document.getElementById('smbHomesDialog');

function openSMBHomesDialog() {
  const cfg = state.smbHomes;

  // Populate dataset picker
  const sel = document.getElementById('smb-homes-dataset');
  sel.innerHTML = '<option value="">— custom path —</option>';
  const fsList = (state.datasets || []).filter(d => d.type === 'filesystem' && d.mountpoint && d.mountpoint !== '-' && d.mountpoint !== 'none');
  fsList.forEach(d => {
    const opt = document.createElement('option');
    opt.value = d.mountpoint;
    opt.textContent = d.name + ' (' + d.mountpoint + ')';
    sel.appendChild(opt);
  });

  // Pre-fill from current config
  const pathInput = document.getElementById('smb-homes-path');
  if (cfg.enabled && cfg.path) {
    pathInput.value = cfg.path;
    // Try to match dataset
    const base = cfg.path.replace(/\/%U$/, '');
    const matchOpt = Array.from(sel.options).find(o => o.value === base);
    if (matchOpt) sel.value = base;
  } else {
    pathInput.value = '';
    sel.value = '';
  }

  document.getElementById('smb-homes-browseable').value = cfg.browseable || 'no';
  document.getElementById('smb-homes-readonly').value = cfg.read_only || 'no';
  document.getElementById('smb-homes-create-mask').value = cfg.create_mask || '0644';
  document.getElementById('smb-homes-directory-mask').value = cfg.directory_mask || '0755';

  // Show/hide disable button
  const disableBtn = document.getElementById('smbHomesDisableBtn');
  const applyBtn = document.getElementById('smbHomesApplyBtn');
  disableBtn.style.display = cfg.enabled ? '' : 'none';
  applyBtn.textContent = cfg.enabled ? 'Apply' : 'Enable';

  smbHomesDialog.showModal();
}

// Dataset picker → auto-fill path
document.getElementById('smb-homes-dataset').addEventListener('change', function() {
  const pathInput = document.getElementById('smb-homes-path');
  if (this.value) {
    pathInput.value = this.value + '/%U';
  } else {
    pathInput.value = '';
  }
});

document.getElementById('smbHomesCancelBtn').addEventListener('click', () => smbHomesDialog.close());

document.getElementById('smbHomesApplyBtn').addEventListener('click', async () => {
  const path = document.getElementById('smb-homes-path').value.trim();
  if (!path) { toast('Path is required', 'err'); return; }
  const body = {
    path,
    browseable: document.getElementById('smb-homes-browseable').value,
    read_only: document.getElementById('smb-homes-readonly').value,
    create_mask: document.getElementById('smb-homes-create-mask').value.trim(),
    directory_mask: document.getElementById('smb-homes-directory-mask').value.trim(),
  };
  smbHomesDialog.close();
  const op = startOp('Configuring home shares…');
  try {
    const result = await op.api('PUT', v1`/smb/homes`, body);
    op.done('Home shares enabled', result.tasks, null);
    // The result is GET /smb/homes's shape plus `tasks` (#231).
    const { tasks, ...homes } = result;
    storeSet('smbHomes', homes);
  } catch (err) {
    op.done('Failed to enable home shares', err.tasks, err.message);
  }
});

document.getElementById('smbHomesDisableBtn').addEventListener('click', async () => {
  smbHomesDialog.close();
  const op = startOp('Disabling home shares…');
  try {
    const result = await op.api('DELETE', v1`/smb/homes`);
    op.done('Home shares disabled', result.tasks, null);
    storeSet('smbHomes', { enabled: false, path: '', browseable: 'no', read_only: 'no', create_mask: '0644', directory_mask: '0755' });
  } catch (err) {
    op.done('Failed to disable home shares', err.tasks, err.message);
  }
});

// ── Render: Time Machine Shares ───────────────────────────────────────────────
export function renderTimeMachine() {
  const wrap = document.getElementById('tm-shares-wrap');
  if (!state.smbInitialized) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">Samba not initialised — click <strong>Initialize Samba</strong> above to get started.</div>';
    return;
  }
  const shares = state.timeMachineShares || [];
  if (!shares.length) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">No Time Machine shares configured.</div>';
    return;
  }
  const rows = shares.map(s => `
    <tr>
      <td class="mono">${esc(s.name)}</td>
      <td class="mono">${esc(s.path)}</td>
      <td>${s.max_size ? esc(s.max_size) : '<span class="muted">no limit</span>'}</td>
      <td>${s.valid_users ? esc(s.valid_users) : '<span class="muted">all</span>'}</td>
      <td><button class="btn-del btn-small" data-action="del" data-name="${esc(s.name)}">Delete</button></td>
    </tr>`).join('');
  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr><th>Share</th><th>Path</th><th>Max Size</th><th>Valid Users</th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

delegate(document.getElementById('tm-shares-wrap'), {
  del: ({ name }) => deleteTimeMachineShare(name),
});

async function deleteTimeMachineShare(name) {
  if (!confirm(`Delete Time Machine share "${name}"?`)) return;
  const op = startOp('Removing Time Machine share…');
  try {
    const result = await op.api('DELETE', v1`/smb/timemachine/${name}`);
    op.done(`Time Machine share deleted: ${name}`, result.tasks, null);
    // A failed refresh keeps the list; it used to blank it until the next
    // safety-net poll — no SSE topic covers Time Machine shares (#278).
    const shares = await refetch(api('GET', v1`/smb/timemachine`));
    if (shares !== undefined) storeSet('timeMachineShares', shares || []);
  } catch (err) {
    op.done(`Failed to delete Time Machine share: ${name}`, err.tasks, err.message);
  }
}

// ── Render: stale SMB usershares (#183) ──────────────────────────────────────
// Usershares whose path no longer exists. Samba hides them, but re-activates
// them — with their old ACL — as soon as something appears at the path again.
export function renderStaleSMBShares() {
  const wrap = document.getElementById('smb-stale-wrap');
  const stale = state.smbInitialized ? (state.smbShares || []).filter(s => s.path_missing) : [];
  if (!stale.length) {
    wrap.innerHTML = '';
    return;
  }
  const rows = stale.map(s => `
    <tr>
      <td class="mono">${esc(s.name)}</td>
      <td class="mono">${esc(s.path)}</td>
      <td class="muted">path no longer exists — this share would reappear if a dataset is created here</td>
      <td><button class="btn-del btn-small" data-action="del" data-name="${esc(s.name)}" data-path="${esc(s.path)}">Remove</button></td>
    </tr>`).join('');
  wrap.innerHTML = `
    <div class="section-header" style="margin-top:2rem">
      <h2>Stale SMB Shares</h2>
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>Share</th><th>Path</th><th></th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

delegate(document.getElementById('smb-stale-wrap'), {
  del: ({ name, path }) => removeStaleSMBShare(name, path),
});

async function removeStaleSMBShare(name, path) {
  if (!confirm(`Remove stale SMB share "${name}" (${path})?`)) return;
  const op = startOp('Removing SMB share…');
  try {
    const result = await op.api('DELETE', v1`/smb/shares/${name}`);
    op.done(`SMB share removed: ${name}`, result.tasks, null);
  } catch (err) {
    op.done(`Failed to remove SMB share: ${name}`, err.tasks, err.message);
  }
  const shares = await api('GET', v1`/smb/shares`).catch(() => null);
  if (shares) storeSet('smbShares', shares);
}

// ── Time Machine dialog ──────────────────────────────────────────────────────
const timeMachineDialog = document.getElementById('timeMachineDialog');

function openTimeMachineDialog() {
  document.getElementById('tm-sharename').value = '';
  document.getElementById('tm-path').value = '';
  document.getElementById('tm-max-size').value = '';
  document.getElementById('tm-valid-users').value = '';

  // Populate dataset picker
  const sel = document.getElementById('tm-dataset');
  sel.innerHTML = '<option value="">— custom path —</option>';
  const fsList = (state.datasets || []).filter(d => d.type === 'filesystem' && d.mountpoint && d.mountpoint !== '-' && d.mountpoint !== 'none');
  fsList.forEach(d => {
    const opt = document.createElement('option');
    opt.value = d.mountpoint;
    opt.textContent = d.name + ' (' + d.mountpoint + ')';
    sel.appendChild(opt);
  });
  sel.value = '';

  timeMachineDialog.showModal();
  document.getElementById('tm-sharename').focus();
}

document.getElementById('tmAddBtn').addEventListener('click', openTimeMachineDialog);

document.getElementById('tm-dataset').addEventListener('change', function() {
  const pathInput = document.getElementById('tm-path');
  if (this.value) {
    pathInput.value = this.value;
  } else {
    pathInput.value = '';
  }
});

document.getElementById('tmCancelBtn').addEventListener('click', () => timeMachineDialog.close());

document.getElementById('tmCreateBtn').addEventListener('click', async () => {
  const sharename = document.getElementById('tm-sharename').value.trim();
  const path = document.getElementById('tm-path').value.trim();
  if (!sharename) { toast('Share name is required', 'err'); return; }
  if (!path) { toast('Path is required', 'err'); return; }
  const body = {
    path,
    max_size: document.getElementById('tm-max-size').value.trim(),
    valid_users: document.getElementById('tm-valid-users').value.trim(),
  };
  timeMachineDialog.close();
  const op = startOp('Creating Time Machine share…');
  try {
    const result = await op.api('PUT', v1`/smb/timemachine/${sharename}`, body);
    op.done('Time Machine share created', result.tasks, null);
    storeSet('timeMachineShares', result.shares || []);
  } catch (err) {
    op.done('Failed to create Time Machine share', err.tasks, err.message);
  }
});

// ── Render: SMB Users ─────────────────────────────────────────────────────────
export function renderSambaUsers() {
  const wrap = document.getElementById('smb-users-wrap');
  if (!state.smbInitialized) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">Samba not initialised — click <strong>Initialize Samba</strong> above to get started.</div>';
    return;
  }
  if (!state.sambaAvailable) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">Samba (pdbedit) not available on this system.</div>';
    return;
  }
  const smbSet = new Set(state.sambaUsers);
  const regularUsers = state.users.filter(u => u.uid >= 1000 && !PROTECTED_USERS.has(u.username));
  if (!regularUsers.length) {
    wrap.innerHTML = '<div class="loading">No regular users found.</div>';
    return;
  }
  const rows = regularUsers.map(u => {
    const registered = smbSet.has(u.username);
    const statusHtml = registered
      ? '<span class="smb-status smb-yes">● registered</span>'
      : '<span class="smb-status smb-no">○ not registered</span>';
    const actionBtn = registered
      ? `<button class="btn-del" data-action="remove" data-user="${esc(u.username)}">Remove from SMB</button>`
      : `<button class="btn-secondary" data-action="add" data-user="${esc(u.username)}">Add to SMB</button>`;
    return `
      <tr>
        <td class="mono">${esc(u.username)}</td>
        <td>${u.uid}</td>
        <td>${statusHtml}</td>
        <td>${actionBtn}</td>
      </tr>`;
  }).join('');
  wrap.innerHTML = `
    <div class="table-wrap">
      <table>
        <thead><tr>
          <th>Username</th><th>UID</th><th>SMB Status</th><th></th>
        </tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
}

delegate(document.getElementById('smb-users-wrap'), {
  add:    ({ user }) => openAddSmbUserDialog(user),
  remove: ({ user }) => removeSmbUser(user),
});

// ── Add SMB User dialog ───────────────────────────────────────────────────────
const addSmbUserDialog = document.getElementById('addSmbUserDialog');
let _addSmbUserTarget = '';

function openAddSmbUserDialog(username) {
  _addSmbUserTarget = username;
  document.getElementById('addSmbUserDisplayName').textContent = username;
  document.getElementById('smb-user-password').value = '';
  addSmbUserDialog.showModal();
  document.getElementById('smb-user-password').focus();
}

document.getElementById('addSmbUserCancelBtn').addEventListener('click', () => addSmbUserDialog.close());

document.getElementById('addSmbUserForm').addEventListener('submit', async e => {
  e.preventDefault();
  const username = _addSmbUserTarget;
  const password = document.getElementById('smb-user-password').value;
  addSmbUserDialog.close();
  const op = startOp('Adding SMB user…');
  try {
    const result = await op.api('PUT', v1`/smb/users/${username}`, { password });
    op.done(`SMB access added: ${username}`, result.tasks, null);
    await refreshSambaUsers();
  } catch (err) {
    op.done(`Failed to add SMB access: ${username}`, err.tasks, err.message);
  }
});

// refreshSambaUsers re-reads the Samba user list after a write. A missing
// Samba answers 200 {available:false}, so a failed GET is transient: keep
// the last known state instead of flipping the tab to "Samba not available"
// with an empty list (#278).
async function refreshSambaUsers() {
  const smbData = await refetch(api('GET', v1`/smb/users`));
  if (smbData === undefined) return;
  storeBatch(() => {
    storeSet('sambaAvailable', smbData?.available ?? false);
    storeSet('sambaUsers', smbData?.users || []);
  });
}

// ── Remove SMB User dialog ────────────────────────────────────────────────────
const removeSmbUserDialog = document.getElementById('removeSmbUserDialog');
let _removeSmbUserTarget = '';

function removeSmbUser(username) {
  _removeSmbUserTarget = username;
  document.getElementById('removeSmbUserDisplayName').textContent = username;
  removeSmbUserDialog.showModal();
}

document.getElementById('removeSmbUserCancelBtn').addEventListener('click', () => removeSmbUserDialog.close());

document.getElementById('removeSmbUserConfirmBtn').addEventListener('click', async () => {
  const username = _removeSmbUserTarget;
  removeSmbUserDialog.close();
  const op = startOp('Removing SMB user…');
  try {
    const result = await op.api('DELETE', v1`/smb/users/${username}`);
    op.done(`SMB access removed: ${username}`, result.tasks, null);
    await refreshSambaUsers();
  } catch (err) {
    op.done(`Failed to remove SMB access: ${username}`, err.tasks, err.message);
  }
});

// ── Configure Samba dialog ────────────────────────────────────────────────────
const configureSambaDialog = document.getElementById('configureSambaDialog');
document.getElementById('smbConfigPamBtn').addEventListener('click', () => configureSambaDialog.showModal());
document.getElementById('configureSambaCancelBtn').addEventListener('click', () => configureSambaDialog.close());

document.getElementById('configureSambaConfirmBtn').addEventListener('click', async () => {
  configureSambaDialog.close();
  const op = startOp('Initialising Samba…');
  try {
    const result = await op.api('POST', v1`/smb/init`);
    op.done('Samba initialised', result.tasks, null);
    await refreshSMBStatus();
  } catch (err) {
    op.done('Failed to initialise Samba', err.tasks, err.message);
  }
});

async function refreshSMBStatus() {
  const status = await api('GET', v1`/smb/status`).catch(() => null);
  if (status === null) return;
  storeBatch(() => {
    storeSet('smbInitialized', status?.initialized ?? false);
    storeSet('smbConfPath', status?.conf_path ?? '');
    storeSet('smbOs', status?.os ?? '');
    storeSet('smbConfMtime', status?.conf_mtime ?? '');
    storeSet('smbWsdd', status?.wsdd ?? null);
  });
}

// ── Render: Windows discovery (wsdd) ──────────────────────────────────────────
// wsdd announces the host to Windows' Network view under Samba's workgroup.
// dumpstore renders its options from smb.conf; start/stop lives in Services.
export function renderSMBWsdd() {
  const wrap = document.getElementById('smb-wsdd-wrap');
  if (!wrap) return;
  const w = state.smbWsdd;
  if (!state.smbInitialized) {
    wrap.innerHTML = '<div class="muted" style="padding:0.5rem 0">Samba not initialised.</div>';
    return;
  }
  if (!w) {
    wrap.innerHTML = '';
    return;
  }
  if (!w.installed) {
    wrap.innerHTML = `
      <div class="muted" style="padding:0.5rem 0">
        <span class="svc-badge unknown">not installed</span>
        Windows clients won't list this host under Network. Install wsdd: <code>${esc(w.install_hint)}</code>
      </div>`;
    return;
  }
  let config;
  if (!w.manageable) {
    config = `<span class="muted">The <code>${esc(w.unit)}</code> unit does not read <code>$WSDD_PARAMS</code> — dumpstore leaves its config alone.</span>`;
  } else if (!w.managed) {
    config = `<span class="muted">Options not managed yet (announces as <code>WORKGROUP</code>).</span>
      <button class="btn-primary btn-small" data-action="apply">Manage</button>`;
  } else {
    const wg = w.workgroup || 'WORKGROUP';
    config = `<span class="muted">Announces workgroup <code>${esc(wg)}</code> from smb.conf${
      w.conf_path ? ` → <code>${esc(w.conf_path)}</code>` : ''}.</span>`;
  }
  wrap.innerHTML = `
    <div style="display:flex;align-items:center;gap:0.75rem;flex-wrap:wrap;padding:0.5rem 0">
      <span class="svc-badge ${esc(w.state)}">${esc(w.state)}</span>
      <span class="mono">${esc(w.unit)}</span>
      ${config}
      <span class="muted">Start/stop in the Services tab.</span>
    </div>`;
}

async function applySMBWsdd() {
  const op = startOp('Applying wsdd options…');
  try {
    const result = await op.api('POST', v1`/smb/wsdd/apply`);
    op.done('wsdd options applied', result.tasks, null);
    await refreshSMBStatus();
  } catch (err) {
    op.done('Failed to apply wsdd options', err.tasks, err.message);
  }
}

delegate(document.getElementById('smb-wsdd-wrap'), { apply: applySMBWsdd });
