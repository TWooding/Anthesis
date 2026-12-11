(function () {
  'use strict';

  const root = document.getElementById('inventory-page');
  if (!root) return;

  const canWrite = root.dataset.canWrite === 'true';

  let hostMode = 'single'; // 'single' | 'range'
  let editingId = null;
  let editingGroupId = null;
  let sshHops = [];
  let hostGroups = [];
  let availableSSHKeys = [];
  let availableInventoryHosts = [];
  let currentHosts = [];
  let currentGroups = [];
  let searchTimer = null;

  function normalizeAuthMethod(method, fallback) {
    if (!method) return fallback;
    const lower = String(method).toLowerCase();
    return lower === 'ssh_key' ? 'key' : lower;
  }

  function findInventoryJumpHost(hostRef, excludeId) {
    const ref = (hostRef || '').trim();
    if (!ref) return null;
    const exact = availableInventoryHosts.find((h) => h.id === ref && h.id !== excludeId);
    if (exact) return exact;
    const lower = ref.toLowerCase();
    return availableInventoryHosts.find((h) => (h.id || '').toLowerCase() === lower && h.id !== excludeId) || null;
  }

  async function refreshSSHKeys(selectedValue) {
    try {
      const data = await App.api('/api/v1/ssh-keys');
      availableSSHKeys = Array.isArray(data.keys) ? data.keys : [];
      const select = document.getElementById('host-key-file-select');
      const input = document.getElementById('host-key-file');
      if (select) {
        const target = selectedValue !== undefined ? selectedValue : (input ? input.value : '');
        select.innerHTML = '<option value="">Select a key...</option>';
        availableSSHKeys.forEach((key) => {
          const opt = document.createElement('option');
          opt.value = key;
          opt.textContent = key.split(/[\\/]/).pop();
          select.appendChild(opt);
        });
        if (target && availableSSHKeys.includes(target)) {
          select.value = target;
        }
      }
      if (sshHops.length > 0) renderJumpHops();
    } catch (err) {
      console.error('Failed to load SSH keys:', err);
    }
  }

  async function refreshJumpHostOptions() {
    try {
      const data = await App.api('/api/v1/inventory');
      const hosts = Array.isArray(data.hosts) ? data.hosts : [];
      availableInventoryHosts = hosts
        .filter((h) => h.type === 'host' && (!h.connector_type || h.connector_type.toLowerCase() === 'ssh'))
        .sort((a, b) => (a.id || '').localeCompare(b.id || '', undefined, { numeric: true, sensitivity: 'base' }));
      if (sshHops.length > 0) renderJumpHops();
    } catch (err) {
      console.error('Failed to load inventory hosts:', err);
    }
  }

  /* ---------- Inventory Table ---------- */

  function statusInfo(host) {
    const raw = host.status || 'unknown';
    let cls = 'unknown';
    if (raw === 'reachable') cls = 'reachable';
    else if (raw === 'unreachable') cls = 'unreachable';
    else if (raw.includes('reachable')) {
      const m = raw.match(/^(\d+)/);
      cls = (m && parseInt(m[1], 10) === 0) ? 'unreachable' : 'partial';
    }
    return { cls, label: raw };
  }

  function jumpSummary(host) {
    if (!host.ssh_jump || host.ssh_jump === '[]') return '';
    try {
      const hops = JSON.parse(host.ssh_jump);
      if (!Array.isArray(hops) || hops.length === 0) return '';
      return hops.map((h) => h.host).filter(Boolean).join(' → ');
    } catch (_) {
      return '';
    }
  }

  function renderSummary(hosts, apiGroups) {
    const summary = document.getElementById('inv-summary');
    if (!summary) return;
    let reachable = 0;
    let unreachable = 0;
    let unknown = 0;
    hosts.forEach((h) => {
      const s = h.status || 'unknown';
      if (s === 'reachable') reachable++;
      else if (s === 'unreachable') unreachable++;
      else if (s.includes('/')) {
        const m = s.match(/(\d+)\/(\d+)/);
        if (m) {
          reachable += parseInt(m[1], 10);
          unreachable += parseInt(m[2], 10) - parseInt(m[1], 10);
        }
      } else {
        unknown++;
      }
    });
    const groupCount = (apiGroups || []).filter((g) => g.name !== '_ungrouped').length;
    summary.innerHTML =
      '<span class="summary-stat"><strong>' + hosts.length + '</strong> items</span>' +
      '<span class="summary-stat"><strong>' + groupCount + '</strong> groups</span>' +
      '<span class="summary-stat"><span class="status-dot reachable"></span> <strong>' + reachable + '</strong> reachable</span>' +
      '<span class="summary-stat"><span class="status-dot unreachable"></span> <strong>' + unreachable + '</strong> unreachable</span>' +
      (unknown > 0 ? '<span class="summary-stat"><span class="status-dot unknown"></span> <strong>' + unknown + '</strong> unknown</span>' : '');
  }

  function populateGroupFilter(apiGroups) {
    const select = document.getElementById('inv-filter-group');
    if (!select) return;
    const prev = select.value;
    select.innerHTML = '<option value="">All Groups</option>';
    (apiGroups || []).forEach((g) => {
      const opt = document.createElement('option');
      opt.value = g.name;
      opt.textContent = (g.name === '_ungrouped' ? 'Ungrouped' : g.name) + ' (' + g.count + ')';
      select.appendChild(opt);
    });
    if (prev) select.value = prev;
    updateEditGroupButton(apiGroups);
  }

  function updateEditGroupButton(apiGroups) {
    const btn = document.getElementById('inv-edit-group-btn');
    const select = document.getElementById('inv-filter-group');
    if (!btn || !select) return;
    const group = (apiGroups || []).find((g) => g.name === select.value);
    btn.hidden = !(canWrite && group && group.source === 'database');
  }

  function renderTable(hosts) {
    const tbody = document.getElementById('inventory-tbody');
    if (hosts.length === 0) {
      tbody.innerHTML = '<tr><td colspan="6" class="empty-state">No hosts match the current filters.</td></tr>';
      return;
    }

    const activeGroup = document.getElementById('inv-filter-group').value;
    const sorted = hosts.slice().sort((a, b) =>
      (a.id || '').localeCompare(b.id || '', undefined, { numeric: true, sensitivity: 'base' })
    );

    tbody.innerHTML = sorted.map((host) => {
      const isRange = host.type === 'range';
      const isYaml = host.source === 'yaml';
      const st = statusInfo(host);
      const connType = host.connector_type || 'ssh';
      const auth = host.auth_method || (host.key_file ? 'key' : 'password');
      const jump = jumpSummary(host);

      let endpoint = '';
      if (isRange) {
        endpoint = 'Range · port ' + (host.port || 22);
      } else if (connType === 'local') {
        endpoint = 'localhost';
      } else {
        endpoint = (host.address || '—') + (host.port ? ':' + host.port : '');
      }

      const metaLine = [
        connType.toUpperCase(),
        host.user ? host.user : null,
        auth
      ].filter(Boolean).join(' · ');

      const chips = (host.groups || '').split(',').map((g) => g.trim()).filter(Boolean).map((g) =>
        '<button type="button" class="chip' + (g === activeGroup ? ' active' : '') + '" data-action="filter-group" data-group="' + App.escapeHtml(g) + '">' + App.escapeHtml(g) + '</button>'
      ).join('');

      const actions = [];
      if (!isYaml && canWrite) {
        actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="edit" data-type="' + (isRange ? 'range' : 'host') + '" data-id="' + App.escapeHtml(host.id) + '">Edit</button>');
        actions.push('<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete" data-type="' + (isRange ? 'range' : 'host') + '" data-id="' + App.escapeHtml(host.id) + '">Delete</button>');
      }

      return '<tr>' +
        '<td>' +
        '<div class="host-cell">' +
        '<span class="status-dot ' + st.cls + '" title="' + App.escapeHtml(st.label) + '"></span>' +
        '<div><div class="cell-primary">' + App.escapeHtml(host.id) +
        (isRange ? ' <span class="badge badge-info">' + App.escapeHtml(host.count) + ' hosts</span>' : '') +
        '</div>' +
        (isRange && st.label !== 'reachable' && st.label !== 'unreachable' && st.label !== 'unknown'
          ? '<div class="cell-secondary">' + App.escapeHtml(st.label) + '</div>' : '') +
        '</div></div></td>' +
        '<td><div class="cell-mono">' + App.escapeHtml(endpoint) + '</div>' +
        (jump ? '<div class="cell-secondary">via ' + App.escapeHtml(jump) + '</div>' : '') +
        '</td>' +
        '<td><div class="cell-secondary">' + App.escapeHtml(metaLine) + '</div></td>' +
        '<td><div class="chip-list">' + (chips || '<span class="cell-secondary">—</span>') + '</div></td>' +
        '<td><span class="badge ' + (isYaml ? 'badge-neutral' : 'badge-info') + '">' + App.escapeHtml(host.source || 'yaml') + '</span></td>' +
        '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
        '</tr>';
    }).join('');
  }

  async function loadInventory() {
    const q = (document.getElementById('inv-search').value || '').trim().toLowerCase();
    const groupVal = document.getElementById('inv-filter-group').value;
    const statusVal = document.getElementById('inv-filter-status').value;
    const sourceVal = document.getElementById('inv-filter-source').value;
    const selectorVal = (document.getElementById('selector-filter').value || '').trim();

    const params = new URLSearchParams();
    if (selectorVal) params.set('selector', selectorVal);
    if (groupVal) params.set('group', groupVal);
    if (statusVal) params.set('status', statusVal);
    if (sourceVal) params.set('source', sourceVal);

    const url = '/api/v1/inventory' + (params.toString() ? '?' + params.toString() : '');
    try {
      const data = await App.api(url);
      currentHosts = Array.isArray(data.hosts) ? data.hosts : [];
      currentGroups = Array.isArray(data.groups) ? data.groups : [];

      let hosts = currentHosts;
      if (q) {
        hosts = hosts.filter((h) => [
          h.id, h.address, h.user, h.groups, h.connector_type,
          h.source, h.status, h.auth_method, h.metadata, h.tags, h.ssh_jump
        ].some((v) => String(v || '').toLowerCase().includes(q)));
      }

      populateGroupFilter(currentGroups);
      renderSummary(hosts, currentGroups);
      renderTable(hosts);
    } catch (err) {
      document.getElementById('inventory-tbody').innerHTML =
        '<tr><td colspan="6" class="empty-state">Failed to load inventory.</td></tr>';
      App.toast(err.message, 'error');
    }
  }

  /* ---------- Unified Host / Host Range Modal ---------- */

  function setHostMode(mode) {
    hostMode = mode;
    document.querySelectorAll('#host-mode-switch [data-mode]').forEach((btn) => {
      btn.classList.toggle('active', btn.dataset.mode === mode);
    });
    const isRange = mode === 'range';
    document.getElementById('single-identity-fields').hidden = isRange;
    document.getElementById('range-identity-fields').hidden = !isRange;

    const connSelect = document.getElementById('host-connector-type');
    const localOpt = connSelect.querySelector('option[value="local"]');
    if (localOpt) localOpt.hidden = isRange;
    if (isRange && connSelect.value === 'local') {
      connSelect.value = 'ssh';
    }

    document.getElementById('host-save-btn').textContent = isRange ? 'Save Host Range' : 'Save Host';
    syncHostFormFields();
  }

  function syncHostFormFields() {
    const isRange = hostMode === 'range';
    const conn = document.getElementById('host-connector-type').value;
    const isLocal = !isRange && conn === 'local';
    const isWinRM = conn === 'winrm';
    const isSSH = !isLocal && !isWinRM;

    document.getElementById('host-id').required = !isRange && !isLocal;
    document.getElementById('host-address').required = !isRange && !isLocal;
    document.getElementById('range-prefix').required = isRange;
    document.getElementById('range-start').required = isRange;
    document.getElementById('range-end').required = isRange;

    document.getElementById('single-identity-fields').hidden = isRange || isLocal;
    document.getElementById('host-conn-fields').hidden = isLocal;
    document.getElementById('host-jump-section').hidden = !isSSH;
    document.getElementById('host-sudo-section').hidden = !isSSH;

    const portInput = document.getElementById('host-port');
    const authGroup = document.getElementById('host-auth-method-group');
    const authSelect = document.getElementById('host-auth-method');
    const pwGroup = document.getElementById('host-password-group');
    const pwLabel = document.getElementById('host-password-label');
    const keyGroup = document.getElementById('host-key-file-group');

    if (isLocal) {
      if (!document.getElementById('host-id').value) document.getElementById('host-id').value = 'localhost';
      document.getElementById('host-address').value = '127.0.0.1';
      portInput.value = '';
      return;
    }

    if (isWinRM) {
      if (!portInput.value || portInput.value === '22' || portInput.value === '0') portInput.value = '5985';
      authSelect.value = 'password';
      authGroup.hidden = true;
      pwLabel.textContent = 'WinRM Password';
      pwGroup.hidden = false;
      keyGroup.hidden = true;
      return;
    }

    // SSH
    if (!portInput.value || portInput.value === '5985' || portInput.value === '0') portInput.value = '22';
    authGroup.hidden = false;
    pwLabel.textContent = 'SSH Password';
    const auth = authSelect.value;
    pwGroup.hidden = auth !== 'password' && auth !== 'key+password';
    keyGroup.hidden = auth !== 'key' && auth !== 'key+password';
  }

  function renderJumpHops() {
    const container = document.getElementById('ssh-jump-list');
    const hidden = document.getElementById('host-ssh-jump');
    if (sshHops.length === 0) {
      container.innerHTML = '<div class="form-help">No jump hosts configured. Connection will be direct.</div>';
      hidden.value = '';
      return;
    }

    const excludeId = hostMode === 'single'
      ? (editingId || (document.getElementById('host-id').value || '').trim())
      : '';

    container.innerHTML = sshHops.map((hop, idx) => {
      const invHost = findInventoryJumpHost(hop.host, excludeId);
      const rawAuth = hop.auth_method ? normalizeAuthMethod(hop.auth_method, 'key') : '';
      const effectiveAuth = invHost ? rawAuth : (rawAuth || 'key');
      const keyFile = hop.key_file || '';

      let invOpts = '<option value=""' + (!invHost ? ' selected' : '') + '>-- Custom hostname or IP --</option>';
      availableInventoryHosts.forEach((h) => {
        if (h.id === excludeId) return;
        const label = h.address ? h.id + ' (' + h.address + ')' : h.id;
        invOpts += '<option value="' + App.escapeHtml(h.id) + '"' + (invHost && invHost.id === h.id ? ' selected' : '') + '>' + App.escapeHtml(label) + '</option>';
      });

      const invSummary = invHost
        ? '<small class="form-help form-help-info">From inventory: ' + App.escapeHtml(invHost.address || invHost.id) + ':' + App.escapeHtml(invHost.port || 22) +
          (invHost.user ? ', user: ' + App.escapeHtml(invHost.user) : '') +
          ', auth: ' + App.escapeHtml(normalizeAuthMethod(invHost.auth_method, 'password')) + '. Leave fields blank to inherit.</small>'
        : '';

      const authOpts = invHost
        ? '<option value=""' + (effectiveAuth === '' ? ' selected' : '') + '>Inherit from inventory (' + App.escapeHtml(normalizeAuthMethod(invHost.auth_method, 'password')) + ')</option>' +
          '<option value="key"' + (effectiveAuth === 'key' ? ' selected' : '') + '>Key (override)</option>' +
          '<option value="password"' + (effectiveAuth === 'password' ? ' selected' : '') + '>Password (override)</option>' +
          '<option value="agent"' + (effectiveAuth === 'agent' ? ' selected' : '') + '>SSH Agent (override)</option>'
        : '<option value="key"' + (effectiveAuth === 'key' ? ' selected' : '') + '>Key</option>' +
          '<option value="password"' + (effectiveAuth === 'password' ? ' selected' : '') + '>Password</option>' +
          '<option value="agent"' + (effectiveAuth === 'agent' ? ' selected' : '') + '>SSH Agent</option>';

      const hostInputHtml = invHost ? '' : (
        '<div class="form-group">' +
        '<label class="form-label">Host (Hostname or IP)</label>' +
        '<input type="text" class="form-input" data-hop-field="host" data-hop-index="' + idx + '" value="' + App.escapeHtml(hop.host || '') + '" placeholder="bastion.example.com or IP">' +
        '</div>'
      );

      let credHtml = '';
      if (effectiveAuth === 'password') {
        credHtml =
          '<div class="form-group">' +
          '<label class="form-label">Jump Password</label>' +
          '<input type="password" class="form-input" data-hop-field="password" data-hop-index="' + idx + '" value="' + App.escapeHtml(hop.password || '') + '" placeholder="' + (hop.has_password ? 'Unchanged (leave blank to keep)' : 'Jump host password') + '">' +
          '</div>';
      } else if (effectiveAuth === 'key') {
        let keyOpts = '<option value=""' + (!keyFile ? ' selected' : '') + '>' +
          (invHost ? 'Inherit inventory / target / default key' : 'Same as target host / default (~/.ssh)') + '</option>';
        availableSSHKeys.forEach((k) => {
          keyOpts += '<option value="' + App.escapeHtml(k) + '"' + (keyFile === k ? ' selected' : '') + '>' + App.escapeHtml(k.split(/[\\/]/).pop()) + '</option>';
        });
        if (keyFile && !availableSSHKeys.includes(keyFile)) {
          keyOpts += '<option value="' + App.escapeHtml(keyFile) + '" selected>' + App.escapeHtml(keyFile) + '</option>';
        }
        credHtml =
          '<div class="form-group">' +
          '<label class="form-label">Key File (on Anthesis server)</label>' +
          '<div class="input-row">' +
          '<select class="form-select" data-hop-key-select="' + idx + '">' + keyOpts + '</select>' +
          '<button type="button" class="btn btn-secondary btn-icon" data-hop-refresh-keys="1" title="Refresh server keys">↻</button>' +
          '</div>' +
          '<input type="text" class="form-input mt-sm" data-hop-field="key_file" data-hop-index="' + idx + '" value="' + App.escapeHtml(keyFile) + '" placeholder="Leave blank to inherit key, or enter server path">' +
          '</div>';
      } else if (effectiveAuth === 'agent') {
        credHtml = '<small class="form-help">Uses the Anthesis server\'s SSH agent (SSH_AUTH_SOCK).</small>';
      }

      return '<div class="hop-card">' +
        '<div class="hop-header">' +
        '<span>Jump Host ' + (idx + 1) + '</span>' +
        '<button type="button" class="btn btn-ghost btn-sm" data-hop-remove="' + idx + '">Remove</button>' +
        '</div>' +
        '<div class="form-group">' +
        '<label class="form-label">Jump Host</label>' +
        '<select class="form-select" data-hop-inv-select="' + idx + '">' + invOpts + '</select>' +
        invSummary +
        '</div>' +
        '<div class="form-grid">' +
        hostInputHtml +
        '<div class="form-group">' +
        '<label class="form-label">Port</label>' +
        '<input type="number" class="form-input" data-hop-field="port" data-hop-index="' + idx + '" value="' + (hop.port ? App.escapeHtml(hop.port) : '') + '" placeholder="' + (invHost ? 'Inherited (' + App.escapeHtml(invHost.port || 22) + ')' : '22') + '">' +
        '</div>' +
        '<div class="form-group">' +
        '<label class="form-label">User</label>' +
        '<input type="text" class="form-input" data-hop-field="user" data-hop-index="' + idx + '" value="' + App.escapeHtml(hop.user || '') + '" placeholder="' + (invHost ? 'Inherited (' + App.escapeHtml(invHost.user || 'none') + ')' : 'jumpuser') + '">' +
        '</div>' +
        '<div class="form-group' + (invHost ? ' form-span-2' : '') + '">' +
        '<label class="form-label">Auth Method</label>' +
        '<select class="form-select" data-hop-field="auth_method" data-hop-index="' + idx + '">' + authOpts + '</select>' +
        '</div>' +
        '</div>' +
        credHtml +
        '</div>';
    }).join('');

    hidden.value = JSON.stringify(sshHops);
  }

  function renderHostGroups() {
    const list = document.getElementById('host-groups-list');
    const hidden = document.getElementById('host-groups');
    if (hostGroups.length === 0) {
      list.innerHTML = '<div class="form-help">No groups assigned.</div>';
      hidden.value = '';
      return;
    }
    list.innerHTML = hostGroups.map((g, idx) =>
      '<div class="input-row">' +
      '<input type="text" class="form-input" data-group-index="' + idx + '" value="' + App.escapeHtml(g) + '" placeholder="Group name">' +
      '<button type="button" class="btn btn-ghost btn-sm" data-group-remove="' + idx + '">Remove</button>' +
      '</div>'
    ).join('');
    hidden.value = hostGroups.join(',');
  }

  function openAddHostModal(initialMode) {
    editingId = null;
    document.getElementById('host-modal-title').textContent = initialMode === 'range' ? 'Add Host Range' : 'Add Host';
    document.getElementById('host-mode-switch').hidden = false;
    document.getElementById('host-form').reset();
    document.getElementById('host-connector-type').value = 'ssh';
    document.getElementById('host-auth-method').value = 'key';
    document.getElementById('host-port').value = '22';
    document.getElementById('range-prefix').readOnly = false;
    document.getElementById('range-start').value = '1';
    document.getElementById('range-end').value = '10';
    document.getElementById('range-step').value = '1';
    document.getElementById('host-metadata').value = '';
    document.getElementById('host-tags').value = '';

    sshHops = [];
    hostGroups = [];
    renderJumpHops();
    renderHostGroups();

    document.getElementById('host-jump-section').open = false;
    document.getElementById('host-sudo-section').open = false;
    document.getElementById('host-extra-section').open = false;

    setHostMode(initialMode || 'single');
    App.openModal('host-modal');
    App.updateLineNumbers('host-metadata', 'host-metadata-gutter');
    App.updateLineNumbers('host-tags', 'host-tags-gutter');
    refreshSSHKeys('');
    refreshJumpHostOptions();
  }

  function openEditModal(type, id) {
    const item = currentHosts.find((h) => h.id === id && (type === 'range' ? h.type === 'range' : h.type !== 'range'));
    if (!item) return;
    if (item.source === 'yaml') {
      App.toast('YAML-defined entries must be edited in your inventory YAML file.', 'warning');
      return;
    }

    editingId = id;
    document.getElementById('host-form').reset();
    document.getElementById('host-mode-switch').hidden = true;
    document.getElementById('host-modal-title').textContent = type === 'range' ? 'Edit Host Range' : 'Edit Host';

    if (type === 'range') {
      document.getElementById('range-prefix').value = item.prefix || '';
      document.getElementById('range-prefix').readOnly = true;
      document.getElementById('range-start').value = item.padding > 0 ? String(item.start).padStart(item.padding, '0') : String(item.start);
      document.getElementById('range-end').value = item.padding > 0 ? String(item.end).padStart(item.padding, '0') : String(item.end);
      document.getElementById('range-step').value = item.step || 1;
    } else {
      document.getElementById('host-id').value = item.id || '';
      document.getElementById('host-address').value = item.address || '';
    }

    document.getElementById('host-connector-type').value = item.connector_type || 'ssh';
    document.getElementById('host-port').value = item.port || 22;
    document.getElementById('host-user').value = item.user || '';
    document.getElementById('host-key-file').value = item.key_file || '';
    document.getElementById('host-auth-method').value = normalizeAuthMethod(item.auth_method, 'password');
    document.getElementById('host-metadata').value = item.metadata && item.metadata !== '{}' ? item.metadata : '';
    document.getElementById('host-tags').value = item.tags && item.tags !== '{}' ? item.tags : '';

    hostGroups = (item.groups || '').split(',').map((g) => g.trim()).filter(Boolean);
    renderHostGroups();

    try {
      const parsed = JSON.parse(item.ssh_jump || '[]');
      sshHops = Array.isArray(parsed) ? parsed : [];
    } catch (_) {
      sshHops = [];
    }
    renderJumpHops();

    document.getElementById('host-jump-section').open = sshHops.length > 0;
    document.getElementById('host-sudo-section').open = false;
    document.getElementById('host-extra-section').open = hostGroups.length > 0 || Boolean(document.getElementById('host-metadata').value) || Boolean(document.getElementById('host-tags').value);

    setHostMode(type === 'range' ? 'range' : 'single');
    App.openModal('host-modal');
    App.updateLineNumbers('host-metadata', 'host-metadata-gutter');
    App.updateLineNumbers('host-tags', 'host-tags-gutter');
    refreshSSHKeys(item.key_file || '');
    refreshJumpHostOptions();
  }

  async function saveHostOrRange(e) {
    e.preventDefault();
    const isRange = hostMode === 'range';
    const common = {
      port: parseInt(document.getElementById('host-port').value, 10) || 0,
      user: document.getElementById('host-user').value,
      password: document.getElementById('host-password').value,
      sudo_password: document.getElementById('host-sudo-password').value,
      key_file: document.getElementById('host-key-file').value,
      auth_method: document.getElementById('host-auth-method').value,
      ssh_jump: document.getElementById('host-ssh-jump').value || '',
      groups: document.getElementById('host-groups').value,
      connector_type: document.getElementById('host-connector-type').value,
      metadata: document.getElementById('host-metadata').value,
      tags: document.getElementById('host-tags').value
    };

    let url;
    let method;
    let payload;
    if (isRange) {
      payload = Object.assign({
        prefix: document.getElementById('range-prefix').value,
        start: document.getElementById('range-start').value,
        end: document.getElementById('range-end').value,
        step: parseInt(document.getElementById('range-step').value, 10) || 1
      }, common);
      method = editingId ? 'PUT' : 'POST';
      url = editingId ? '/api/v1/inventory/range/' + encodeURIComponent(editingId) : '/api/v1/inventory/range';
    } else {
      payload = Object.assign({
        id: document.getElementById('host-id').value,
        address: document.getElementById('host-address').value
      }, common);
      method = editingId ? 'PUT' : 'POST';
      url = editingId ? '/api/v1/inventory/' + encodeURIComponent(editingId) : '/api/v1/inventory';
    }

    try {
      const res = await App.api(url, { method, json: payload });
      App.closeModal('host-modal');
      App.toast(res.message || 'Saved.', 'success');
      if (Array.isArray(res.warnings) && res.warnings.length > 0) {
        App.toast(res.warnings.join('\n'), 'warning');
      }
      loadInventory();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteItem(type, id) {
    const item = currentHosts.find((h) => h.id === id && (type === 'range' ? h.type === 'range' : h.type !== 'range'));
    if (item && item.source === 'yaml') {
      App.toast('YAML-defined entries cannot be deleted from the web UI.', 'warning');
      return;
    }
    const ok = await App.confirm({
      title: type === 'range' ? 'Delete Host Range' : 'Delete Host',
      message: type === 'range'
        ? 'Delete host range "' + id + '" and all ' + (item ? item.count : '') + ' hosts in it?'
        : 'Delete host "' + id + '" from inventory?',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;

    const url = type === 'range'
      ? '/api/v1/inventory/range/' + encodeURIComponent(id)
      : '/api/v1/inventory/' + encodeURIComponent(id);
    try {
      const res = await App.api(url, { method: 'DELETE' });
      App.toast(res.message || 'Deleted.', 'success');
      loadInventory();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  /* ---------- Groups ---------- */

  function openAddGroupModal() {
    editingGroupId = null;
    document.getElementById('group-modal-title').textContent = 'Create Group';
    document.getElementById('group-form').reset();
    document.getElementById('group-vars').value = '{}';
    document.getElementById('btn-delete-group').hidden = true;
    App.openModal('group-modal');
    App.updateLineNumbers('group-vars', 'group-vars-gutter');
  }

  function openEditSelectedGroup() {
    const name = document.getElementById('inv-filter-group').value;
    const group = currentGroups.find((g) => g.name === name);
    if (!group) return;
    if (group.source === 'yaml') {
      App.toast('YAML-defined groups must be edited in your inventory file.', 'warning');
      return;
    }
    editingGroupId = group.id;
    document.getElementById('group-modal-title').textContent = 'Edit Group';
    document.getElementById('group-name').value = group.name || '';
    document.getElementById('group-selector').value = group.selector || '[]';
    document.getElementById('group-vars').value = group.vars || '{}';
    document.getElementById('btn-delete-group').hidden = false;
    App.openModal('group-modal');
    App.updateLineNumbers('group-vars', 'group-vars-gutter');
  }

  async function saveGroup(e) {
    e.preventDefault();
    const varsStr = document.getElementById('group-vars').value;
    try {
      if (varsStr.trim()) JSON.parse(varsStr);
    } catch (_) {
      App.toast('Variables must be valid JSON.', 'error');
      return;
    }
    let selectorStr = document.getElementById('group-selector').value.trim();
    try {
      if (selectorStr.startsWith('[')) {
        JSON.parse(selectorStr);
      } else if (selectorStr) {
        selectorStr = JSON.stringify([selectorStr]);
      }
    } catch (_) {
      App.toast('Selector must be key=value or a JSON array.', 'error');
      return;
    }

    const url = editingGroupId ? '/api/v1/inventory/groups/' + encodeURIComponent(editingGroupId) : '/api/v1/inventory/groups';
    try {
      await App.api(url, {
        method: editingGroupId ? 'PUT' : 'POST',
        json: {
          name: document.getElementById('group-name').value,
          selector: selectorStr || '[]',
          vars: varsStr || '{}'
        }
      });
      App.closeModal('group-modal');
      App.toast(editingGroupId ? 'Group updated.' : 'Group created.', 'success');
      loadInventory();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteGroup() {
    if (!editingGroupId) return;
    const ok = await App.confirm({
      title: 'Delete Group',
      message: 'Delete this group? Hosts in the group will not be deleted.',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/inventory/groups/' + encodeURIComponent(editingGroupId), { method: 'DELETE' });
      App.closeModal('group-modal');
      document.getElementById('inv-filter-group').value = '';
      App.toast('Group deleted.', 'success');
      loadInventory();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  /* ---------- Import YAML ---------- */

  function openImportModal() {
    document.getElementById('import-inventory-form').reset();
    document.getElementById('import-inventory-preview').hidden = true;
    App.openModal('import-inventory-modal');
  }

  function previewImportFile(e) {
    const file = e.target.files[0];
    const preview = document.getElementById('import-inventory-preview');
    if (!file) {
      preview.hidden = true;
      return;
    }
    const reader = new FileReader();
    reader.onload = function (ev) {
      const content = String(ev.target.result || '');
      const matches = content.match(/kind:\s*Inventory/g);
      const names = [...content.matchAll(/kind:\s*Inventory[\s\S]*?name:\s*(.+)/gm)];
      document.getElementById('import-inventory-preview-file').textContent = file.name;
      document.getElementById('import-inventory-preview-count').textContent = String(matches ? matches.length : 0);
      const detailsEl = document.getElementById('import-inventory-preview-details');
      detailsEl.innerHTML = names.map((m) => '<div>• ' + App.escapeHtml(m[1].trim()) + '</div>').join('');
      preview.hidden = false;
    };
    reader.readAsText(file);
  }

  async function submitImport(e) {
    e.preventDefault();
    const file = document.getElementById('import-inventory-file').files[0];
    if (!file) {
      App.toast('Select a YAML file first.', 'warning');
      return;
    }
    const formData = new FormData();
    formData.append('file', file);
    try {
      const res = await App.api('/api/v1/inventory/import', { method: 'POST', body: formData });
      App.closeModal('import-inventory-modal');
      App.toast(res.message || 'Inventory imported.', 'success');
      if (Array.isArray(res.warnings) && res.warnings.length > 0) {
        App.toast(res.warnings.join('\n'), 'warning');
      }
      loadInventory();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  /* ---------- Event Binding ---------- */

  document.addEventListener('DOMContentLoaded', function () {
    App.initCodeEditor('host-metadata', 'host-metadata-gutter');
    App.initCodeEditor('host-tags', 'host-tags-gutter');
    App.initCodeEditor('group-vars', 'group-vars-gutter');

    const addHostBtn = document.getElementById('btn-add-host');
    if (addHostBtn) addHostBtn.addEventListener('click', () => openAddHostModal('single'));

    const addRangeBtn = document.getElementById('btn-add-range');
    if (addRangeBtn) addRangeBtn.addEventListener('click', () => openAddHostModal('range'));

    const addGroupBtn = document.getElementById('btn-add-group');
    if (addGroupBtn) addGroupBtn.addEventListener('click', openAddGroupModal);

    const importBtn = document.getElementById('btn-import-inventory');
    if (importBtn) importBtn.addEventListener('click', openImportModal);

    document.getElementById('inv-edit-group-btn').addEventListener('click', openEditSelectedGroup);
    document.getElementById('btn-delete-group').addEventListener('click', deleteGroup);

    document.querySelectorAll('#host-mode-switch [data-mode]').forEach((btn) => {
      btn.addEventListener('click', () => setHostMode(btn.dataset.mode));
    });

    document.getElementById('host-connector-type').addEventListener('change', syncHostFormFields);
    document.getElementById('host-auth-method').addEventListener('change', syncHostFormFields);
    document.getElementById('host-key-file-select').addEventListener('change', (e) => {
      document.getElementById('host-key-file').value = e.target.value;
    });
    document.getElementById('btn-refresh-ssh-keys').addEventListener('click', () => {
      refreshSSHKeys(document.getElementById('host-key-file').value);
    });

    document.getElementById('btn-add-jump-hop').addEventListener('click', () => {
      sshHops.push({ host: '', port: 0, user: '', auth_method: '', key_file: '' });
      renderJumpHops();
    });

    document.getElementById('btn-add-host-group').addEventListener('click', () => {
      hostGroups.push('');
      renderHostGroups();
    });

    // Delegated handlers for Jump Host cards
    const jumpList = document.getElementById('ssh-jump-list');
    jumpList.addEventListener('click', (e) => {
      const rem = e.target.closest('[data-hop-remove]');
      if (rem) {
        sshHops.splice(Number(rem.dataset.hopRemove), 1);
        renderJumpHops();
        return;
      }
      if (e.target.closest('[data-hop-refresh-keys]')) {
        refreshSSHKeys();
      }
    });
    jumpList.addEventListener('change', (e) => {
      const invSel = e.target.closest('[data-hop-inv-select]');
      if (invSel) {
        const idx = Number(invSel.dataset.hopInvSelect);
        sshHops[idx] = invSel.value
          ? { host: invSel.value, port: 0, user: '', auth_method: '', key_file: '' }
          : { host: '', port: 0, user: '', auth_method: 'key', key_file: '' };
        renderJumpHops();
        return;
      }
      const keySel = e.target.closest('[data-hop-key-select]');
      if (keySel) {
        const idx = Number(keySel.dataset.hopKeySelect);
        sshHops[idx].key_file = keySel.value;
        const input = jumpList.querySelector('[data-hop-field="key_file"][data-hop-index="' + idx + '"]');
        if (input) input.value = keySel.value;
        document.getElementById('host-ssh-jump').value = JSON.stringify(sshHops);
        return;
      }
      const fieldEl = e.target.closest('[data-hop-field]');
      if (fieldEl) {
        const idx = Number(fieldEl.dataset.hopIndex);
        const field = fieldEl.dataset.hopField;
        if (field === 'auth_method') {
          sshHops[idx].auth_method = fieldEl.value;
          renderJumpHops();
        } else if (field === 'host') {
          sshHops[idx].host = fieldEl.value;
          renderJumpHops();
        }
      }
    });
    jumpList.addEventListener('input', (e) => {
      const fieldEl = e.target.closest('[data-hop-field]');
      if (!fieldEl) return;
      const idx = Number(fieldEl.dataset.hopIndex);
      const field = fieldEl.dataset.hopField;
      if (field === 'port') {
        sshHops[idx].port = fieldEl.value ? (parseInt(fieldEl.value, 10) || 0) : 0;
      } else {
        sshHops[idx][field] = fieldEl.value;
      }
      if (field === 'key_file') {
        const sel = jumpList.querySelector('[data-hop-key-select="' + idx + '"]');
        if (sel) sel.value = availableSSHKeys.includes(fieldEl.value) ? fieldEl.value : '';
      }
      document.getElementById('host-ssh-jump').value = JSON.stringify(sshHops);
    });

    // Delegated handlers for Host Groups
    const groupsList = document.getElementById('host-groups-list');
    groupsList.addEventListener('input', (e) => {
      if (e.target.dataset.groupIndex !== undefined) {
        hostGroups[Number(e.target.dataset.groupIndex)] = e.target.value;
        document.getElementById('host-groups').value = hostGroups.join(',');
      }
    });
    groupsList.addEventListener('click', (e) => {
      const rem = e.target.closest('[data-group-remove]');
      if (rem) {
        hostGroups.splice(Number(rem.dataset.groupRemove), 1);
        renderHostGroups();
      }
    });

    // Forms
    document.getElementById('host-form').addEventListener('submit', saveHostOrRange);
    document.getElementById('group-form').addEventListener('submit', saveGroup);
    document.getElementById('import-inventory-file').addEventListener('change', previewImportFile);
    document.getElementById('import-inventory-form').addEventListener('submit', submitImport);

    // Search & Filters
    document.getElementById('inv-search').addEventListener('input', () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(loadInventory, 250);
    });
    document.getElementById('inv-search-clear').addEventListener('click', () => {
      document.getElementById('inv-search').value = '';
      document.getElementById('selector-filter').value = '';
      document.getElementById('inv-filter-group').value = '';
      document.getElementById('inv-filter-status').value = '';
      document.getElementById('inv-filter-source').value = '';
      loadInventory();
    });
    document.getElementById('inv-filter-group').addEventListener('change', loadInventory);
    document.getElementById('inv-filter-status').addEventListener('change', loadInventory);
    document.getElementById('inv-filter-source').addEventListener('change', loadInventory);

    const selectorInput = document.getElementById('selector-filter');
    document.getElementById('adv-filter-toggle').addEventListener('click', () => {
      selectorInput.hidden = !selectorInput.hidden;
      if (selectorInput.hidden) {
        selectorInput.value = '';
        loadInventory();
      } else {
        selectorInput.focus();
      }
    });
    selectorInput.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') loadInventory();
    });

    // Table actions
    document.getElementById('inventory-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      const action = btn.dataset.action;
      if (action === 'filter-group') {
        const sel = document.getElementById('inv-filter-group');
        sel.value = sel.value === btn.dataset.group ? '' : btn.dataset.group;
        loadInventory();
      } else if (action === 'edit') {
        openEditModal(btn.dataset.type, btn.dataset.id);
      } else if (action === 'delete') {
        deleteItem(btn.dataset.type, btn.dataset.id);
      }
    });

    loadInventory();
  });
})();
