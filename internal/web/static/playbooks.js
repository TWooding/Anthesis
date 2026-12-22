(function () {
  'use strict';

  const root = document.getElementById('playbooks-page');
  if (!root) return;

  const canWrite = root.dataset.canWrite === 'true';
  const canExecute = root.dataset.canExecute === 'true';
  let editingId = null;
  let searchTimer = null;
  let validateTimer = null;
  let validateSeq = 0;
  let validateController = null;
  let lastValidatedContent = null;
  let lastLineMarkers = { errors: new Set(), warnings: new Set() };

  const DEFAULT_YAML = [
    'apiVersion: anthesis/v1',
    'kind: Playbook',
    'metadata:',
    '  name: my-first-playbook',
    '  version: "1.0.0"',
    '',
    'targets:',
    '  - my-inventory',
    '',
    'steps:',
    '  - name: say-hello',
    '    module: debug',
    '    config:',
    '      message: "Hello World!"'
  ].join('\n');

  function parseCommaList(value) {
    return value.split(',').map((s) => s.trim()).filter(Boolean);
  }

  function visibilityBadge(vis) {
    const v = vis || 'private';
    const cls = v === 'global' ? 'badge-success' : (v === 'shared' ? 'badge-info' : 'badge-neutral');
    return '<span class="badge ' + cls + '">' + App.escapeHtml(v) + '</span>';
  }

  function updateSharedVisibility() {
    const show = document.getElementById('playbook-visibility').value === 'shared';
    document.getElementById('playbook-shared-users-group').hidden = !show;
    document.getElementById('playbook-shared-roles-group').hidden = !show;
  }

  function populateOwnerFilter(playbooks) {
    const select = document.getElementById('pb-filter-owner');
    if (!select) return;
    const prev = select.value;
    const owners = [...new Set(playbooks.map((p) => p.owner_name || 'Unknown'))].filter(Boolean).sort();
    select.innerHTML = '<option value="">All owners</option>';
    owners.forEach((owner) => {
      const opt = document.createElement('option');
      opt.value = owner;
      opt.textContent = owner;
      select.appendChild(opt);
    });
    if (prev) select.value = prev;
  }

  function filterPlaybooks(playbooks) {
    const q = (document.getElementById('pb-search').value || '').trim().toLowerCase();
    const vis = document.getElementById('pb-filter-visibility').value;
    const owner = document.getElementById('pb-filter-owner').value;

    return playbooks.filter((pb) => {
      if (vis && pb.visibility !== vis) return false;
      if (owner && (pb.owner_name || 'Unknown') !== owner) return false;
      if (!q) return true;
      return [pb.name, pb.description, pb.owner_name, pb.visibility]
        .some((v) => String(v || '').toLowerCase().includes(q));
    });
  }

  async function loadPlaybooks() {
    const tbody = document.getElementById('playbook-tbody');
    const summary = document.getElementById('pb-summary');
    try {
      const data = await App.api('/api/v1/playbooks');
      const all = Array.isArray(data) ? data : [];
      populateOwnerFilter(all);
      const filtered = filterPlaybooks(all);

      summary.innerHTML =
        '<span class="summary-stat"><strong>' + filtered.length + '</strong> matching</span>' +
        '<span class="summary-stat"><strong>' + all.length + '</strong> total</span>';

      if (filtered.length === 0) {
        tbody.innerHTML = '<tr><td colspan="4" class="empty-state">No playbooks found.</td></tr>';
        return;
      }

      tbody.innerHTML = filtered.map((pb) => {
        const id = Number(pb.id);
        const actions = [];
        if (canExecute) {
          actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="plan" data-id="' + id + '">Plan</button>');
          actions.push('<button type="button" class="btn btn-primary btn-sm" data-action="execute" data-id="' + id + '">Run</button>');
        }
        if (canWrite) {
          actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="edit" data-id="' + id + '">Edit</button>');
          actions.push('<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete" data-id="' + id + '">Delete</button>');
        }
        return '<tr>' +
          '<td><div class="cell-primary">' + App.escapeHtml(pb.name) + '</div>' +
          (pb.description ? '<div class="cell-secondary">' + App.escapeHtml(pb.description) + '</div>' : '') +
          '</td>' +
          '<td>' + visibilityBadge(pb.visibility) + '</td>' +
          '<td>' + App.escapeHtml(pb.owner_name || 'Unknown') + '</td>' +
          '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
          '</tr>';
      }).join('');
    } catch (err) {
      tbody.innerHTML = '<tr><td colspan="4" class="empty-state">Failed to load playbooks.</td></tr>';
      App.toast(err.message, 'error');
    }
  }

  function jumpToEditorLocation(line, col) {
    const textarea = document.getElementById('playbook-content');
    if (!textarea) return;
    const targetLine = Math.max(1, Number(line) || 1);
    const targetCol = Math.max(1, Number(col) || 1);
    const lines = textarea.value.split('\n');
    let offset = 0;
    for (let i = 0; i < targetLine - 1 && i < lines.length; i++) {
      offset += lines[i].length + 1;
    }
    const lineText = lines[Math.min(targetLine - 1, lines.length - 1)] || '';
    const pos = offset + Math.min(targetCol - 1, lineText.length);
    textarea.focus();
    textarea.setSelectionRange(pos, pos);
    const lineHeight = parseFloat(getComputedStyle(textarea).lineHeight) || 18.75;
    textarea.scrollTop = Math.max(0, (targetLine - 3) * lineHeight);
    const gutter = document.getElementById('playbook-gutter');
    if (gutter) gutter.scrollTop = textarea.scrollTop;
  }

  function resetValidationUI() {
    clearTimeout(validateTimer);
    if (validateController) {
      validateController.abort();
      validateController = null;
    }
    validateSeq++;
    lastValidatedContent = null;
    lastLineMarkers = { errors: new Set(), warnings: new Set() };
    const statusEl = document.getElementById('playbook-validation-status');
    const panelEl = document.getElementById('playbook-diagnostics');
    const wrapEl = document.getElementById('playbook-editor-wrap');
    if (statusEl) statusEl.innerHTML = '';
    if (panelEl) {
      panelEl.innerHTML = '';
      panelEl.hidden = true;
    }
    if (wrapEl) {
      wrapEl.classList.remove('code-editor-invalid', 'code-editor-valid', 'code-editor-warning');
    }
  }

  function renderValidationResult(result) {
    const statusEl = document.getElementById('playbook-validation-status');
    const panelEl = document.getElementById('playbook-diagnostics');
    const wrapEl = document.getElementById('playbook-editor-wrap');
    if (!statusEl || !panelEl || !wrapEl) return;

    const errors = Array.isArray(result.diagnostics) ? result.diagnostics : [];
    const warnings = Array.isArray(result.warnings) ? result.warnings : [];
    const summary = result.summary || {};

    const errLines = new Set();
    const warnLines = new Set();
    errors.forEach((d) => {
      if (d.location && d.location.Line > 0) errLines.add(d.location.Line);
    });
    warnings.forEach((d) => {
      if (d.location && d.location.Line > 0) warnLines.add(d.location.Line);
    });
    lastLineMarkers = { errors: errLines, warnings: warnLines };
    App.updateLineNumbers('playbook-content', 'playbook-gutter', lastLineMarkers);

    wrapEl.classList.remove('code-editor-invalid', 'code-editor-valid', 'code-editor-warning');
    if (errors.length > 0) {
      wrapEl.classList.add('code-editor-invalid');
      statusEl.innerHTML = '<span class="badge badge-danger">' + errors.length + ' error' + (errors.length === 1 ? '' : 's') + '</span>' +
        (warnings.length > 0 ? '<span class="badge badge-warning">' + warnings.length + ' warning' + (warnings.length === 1 ? '' : 's') + '</span>' : '');
    } else if (warnings.length > 0) {
      wrapEl.classList.add('code-editor-warning');
      const stepsNote = typeof summary.steps === 'number' ? ' · ' + summary.steps + ' step' + (summary.steps === 1 ? '' : 's') : '';
      statusEl.innerHTML = '<span class="badge badge-warning">' + warnings.length + ' warning' + (warnings.length === 1 ? '' : 's') + '</span>' +
        '<span>Syntax valid' + App.escapeHtml(stepsNote) + '</span>';
    } else {
      wrapEl.classList.add('code-editor-valid');
      const parts = [];
      if (typeof summary.steps === 'number') parts.push(summary.steps + ' step' + (summary.steps === 1 ? '' : 's'));
      if (typeof summary.resolved_hosts === 'number') parts.push(summary.resolved_hosts + ' host' + (summary.resolved_hosts === 1 ? '' : 's'));
      statusEl.innerHTML = '<span class="badge badge-success">Valid</span>' +
        (parts.length ? '<span>' + App.escapeHtml(parts.join(' · ')) + '</span>' : '');
    }

    const items = [
      ...errors.map((d) => ({ kind: 'error', data: d })),
      ...warnings.map((d) => ({ kind: 'warning', data: d }))
    ];

    if (items.length === 0) {
      panelEl.innerHTML = '';
      panelEl.hidden = true;
      return;
    }

    panelEl.innerHTML = items.map(({ kind, data }) => {
      const loc = data.location || {};
      const line = loc.Line || 1;
      const col = loc.Column || 1;
      const badgeCls = kind === 'error' ? 'badge-danger' : 'badge-warning';
      const itemCls = kind === 'error' ? 'diagnostic-item-error' : 'diagnostic-item-warning';
      const code = data.code ? App.escapeHtml(data.code) : (kind === 'error' ? 'ERR' : 'WARN');

      let extra = '';
      if (Array.isArray(data.notes) && data.notes.length > 0) {
        extra += '<div class="diagnostic-help">' + App.escapeHtml(data.notes.join(' — ')) + '</div>';
      }
      if (data.help) {
        extra += '<div class="diagnostic-help">' + App.escapeHtml(data.help) + '</div>';
      }
      if (Array.isArray(data.suggested_fixes) && data.suggested_fixes.length > 0) {
        extra += '<pre class="diagnostic-fix">' + App.escapeHtml(data.suggested_fixes.join('\n')) + '</pre>';
      }

      return '<div class="diagnostic-item ' + itemCls + '" data-line="' + line + '" data-col="' + col + '" title="Click to jump to line ' + line + '">' +
        '<div class="diagnostic-head">' +
          '<span class="badge ' + badgeCls + '">' + code + '</span>' +
          '<span class="diagnostic-loc">Ln ' + line + ', Col ' + col + '</span>' +
          '<span class="diagnostic-msg">' + App.escapeHtml(data.message || 'Validation error') + '</span>' +
        '</div>' +
        extra +
      '</div>';
    }).join('');
    panelEl.hidden = false;
  }

  async function validateEditorContent() {
    const textarea = document.getElementById('playbook-content');
    const statusEl = document.getElementById('playbook-validation-status');
    if (!textarea) return;
    const content = textarea.value;
    if (!content.trim()) {
      resetValidationUI();
      App.updateLineNumbers('playbook-content', 'playbook-gutter');
      return;
    }
    if (content === lastValidatedContent) {
      return;
    }
    if (validateController) {
      validateController.abort();
    }
    const controller = new AbortController();
    validateController = controller;
    const seq = ++validateSeq;
    if (statusEl) {
      statusEl.innerHTML = '<span>Checking syntax…</span>';
    }
    try {
      const res = await App.api('/api/v1/playbooks/validate', {
        method: 'POST',
        json: { content: content },
        signal: controller.signal
      });
      if (seq !== validateSeq) return;
      validateController = null;
      lastValidatedContent = content;
      renderValidationResult(res);
    } catch (err) {
      if (err && err.name === 'AbortError') return;
      if (seq !== validateSeq) return;
      validateController = null;
      if (statusEl) {
        statusEl.innerHTML = '<span class="badge badge-warning">Validation unavailable</span>';
      }
    }
  }

  function scheduleValidation(immediate) {
    clearTimeout(validateTimer);
    if (validateController) {
      validateController.abort();
      validateController = null;
    }
    if (immediate) {
      validateEditorContent();
      return;
    }
    validateTimer = setTimeout(validateEditorContent, 350);
  }

  function openCreateModal() {
    editingId = null;
    document.getElementById('playbook-modal-title').textContent = 'Create Playbook';
    document.getElementById('playbook-form').reset();
    document.getElementById('playbook-visibility').value = 'private';
    document.getElementById('playbook-content').value = DEFAULT_YAML;
    updateSharedVisibility();
    resetValidationUI();
    App.openModal('playbook-modal');
    App.updateLineNumbers('playbook-content', 'playbook-gutter');
    scheduleValidation(true);
  }

  async function openEditModal(id) {
    try {
      const pb = await App.api('/api/v1/playbooks/' + encodeURIComponent(id));
      editingId = id;
      document.getElementById('playbook-modal-title').textContent = 'Edit Playbook';
      document.getElementById('playbook-name').value = pb.name || '';
      document.getElementById('playbook-description').value = pb.description || '';
      document.getElementById('playbook-visibility').value = pb.visibility || 'private';
      document.getElementById('playbook-shared-users').value = Array.isArray(pb.shared_users) ? pb.shared_users.join(', ') : '';
      document.getElementById('playbook-shared-roles').value = Array.isArray(pb.shared_roles) ? pb.shared_roles.join(', ') : '';
      document.getElementById('playbook-content').value = pb.content || '';
      updateSharedVisibility();
      resetValidationUI();
      App.openModal('playbook-modal');
      App.updateLineNumbers('playbook-content', 'playbook-gutter');
      scheduleValidation(true);
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function savePlaybook(e) {
    e.preventDefault();
    const visibility = document.getElementById('playbook-visibility').value;
    const payload = {
      name: document.getElementById('playbook-name').value,
      description: document.getElementById('playbook-description').value,
      visibility: visibility,
      content: document.getElementById('playbook-content').value
    };
    if (visibility === 'shared') {
      payload.shared_users = parseCommaList(document.getElementById('playbook-shared-users').value);
      payload.shared_roles = parseCommaList(document.getElementById('playbook-shared-roles').value);
    }

    try {
      const url = editingId ? '/api/v1/playbooks/' + encodeURIComponent(editingId) : '/api/v1/playbooks';
      await App.api(url, { method: editingId ? 'PUT' : 'POST', json: payload });
      App.closeModal('playbook-modal');
      App.toast(editingId ? 'Playbook updated.' : 'Playbook created.', 'success');
      loadPlaybooks();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deletePlaybook(id) {
    const ok = await App.confirm({
      title: 'Delete Playbook',
      message: 'Are you sure you want to delete this playbook?',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/playbooks/' + encodeURIComponent(id), { method: 'DELETE' });
      App.toast('Playbook deleted.', 'success');
      loadPlaybooks();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function runPlan(id) {
    const pre = document.getElementById('plan-results-content');
    pre.textContent = 'Generating execution plan...';
    App.openModal('plan-modal');
    try {
      const res = await App.api('/api/v1/playbooks/' + encodeURIComponent(id) + '/plan', { method: 'POST' });
      pre.textContent = res.plan || 'No changes planned.';
    } catch (err) {
      pre.textContent = 'Error: ' + err.message;
    }
  }

  async function runExecute(id) {
    const ok = await App.confirm({
      title: 'Run Playbook',
      message: 'Execute this playbook against its target hosts?',
      confirmText: 'Run'
    });
    if (!ok) return;
    try {
      const res = await App.api('/api/v1/playbooks/' + encodeURIComponent(id) + '/execute', { method: 'POST' });
      App.toast((res.message || 'Playbook execution started') + ' (Execution #' + res.execution_id + ')', 'success');
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  function openImportModal() {
    document.getElementById('import-playbook-form').reset();
    document.getElementById('import-preview').hidden = true;
    App.openModal('import-playbook-modal');
  }

  function previewImportFile(e) {
    const file = e.target.files[0];
    const preview = document.getElementById('import-preview');
    if (!file) {
      preview.hidden = true;
      return;
    }
    const reader = new FileReader();
    reader.onload = function (ev) {
      const content = String(ev.target.result || '');
      const nameMatch = content.match(/^\s*name:\s*(.+)$/m);
      const descMatch = content.match(/^\s*description:\s*(.+)$/m);
      document.getElementById('import-preview-name').textContent = nameMatch ? nameMatch[1].trim() : '(not found)';
      document.getElementById('import-preview-desc').textContent = descMatch ? descMatch[1].trim() : '(not found)';
      document.getElementById('import-preview-file').textContent = file.name;
      preview.hidden = false;
    };
    reader.readAsText(file);
  }

  async function submitImport(e) {
    e.preventDefault();
    const file = document.getElementById('import-playbook-file').files[0];
    if (!file) {
      App.toast('Select a YAML file first.', 'warning');
      return;
    }
    const formData = new FormData();
    formData.append('file', file);
    try {
      const res = await App.api('/api/v1/playbooks/import', { method: 'POST', body: formData });
      App.closeModal('import-playbook-modal');
      App.toast(res.message || 'Playbook imported.', 'success');
      loadPlaybooks();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    App.initCodeEditor('playbook-content', 'playbook-gutter', { manageInput: false });

    const contentArea = document.getElementById('playbook-content');
    if (contentArea) {
      contentArea.addEventListener('input', () => {
        App.updateLineNumbers('playbook-content', 'playbook-gutter', lastLineMarkers);
        scheduleValidation(false);
      });
    }

    const diagPanel = document.getElementById('playbook-diagnostics');
    if (diagPanel) {
      diagPanel.addEventListener('click', (e) => {
        const item = e.target.closest('.diagnostic-item');
        if (!item) return;
        jumpToEditorLocation(item.dataset.line, item.dataset.col);
      });
    }

    const createBtn = document.getElementById('btn-create-playbook');
    if (createBtn) createBtn.addEventListener('click', openCreateModal);

    const importBtn = document.getElementById('btn-import-playbook');
    if (importBtn) importBtn.addEventListener('click', openImportModal);

    document.getElementById('playbook-visibility').addEventListener('change', updateSharedVisibility);
    document.getElementById('playbook-form').addEventListener('submit', savePlaybook);
    document.getElementById('import-playbook-file').addEventListener('change', previewImportFile);
    document.getElementById('import-playbook-form').addEventListener('submit', submitImport);

    document.getElementById('pb-search').addEventListener('input', () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(loadPlaybooks, 250);
    });
    document.getElementById('pb-search-clear').addEventListener('click', () => {
      document.getElementById('pb-search').value = '';
      document.getElementById('pb-filter-visibility').value = '';
      document.getElementById('pb-filter-owner').value = '';
      loadPlaybooks();
    });
    document.getElementById('pb-filter-visibility').addEventListener('change', loadPlaybooks);
    document.getElementById('pb-filter-owner').addEventListener('change', loadPlaybooks);

    document.getElementById('playbook-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      const id = btn.dataset.id;
      const action = btn.dataset.action;
      if (action === 'edit') openEditModal(id);
      else if (action === 'delete') deletePlaybook(id);
      else if (action === 'plan') runPlan(id);
      else if (action === 'execute') runExecute(id);
    });

    loadPlaybooks();
  });
})();
