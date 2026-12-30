(function () {
  'use strict';

  const root = document.getElementById('templates-page');
  if (!root) return;

  const canWrite = root.dataset.canWrite === 'true';
  let editingId = null;
  let templates = [];

  function parseCommaList(value) {
    return value.split(',').map((s) => s.trim()).filter(Boolean);
  }

  function visibilityBadge(vis) {
    const v = vis || 'private';
    const cls = v === 'global' ? 'badge-success' : (v === 'shared' ? 'badge-info' : 'badge-neutral');
    return '<span class="badge ' + cls + '">' + App.escapeHtml(v) + '</span>';
  }

  function updateSharedVisibility() {
    const show = document.getElementById('template-visibility').value === 'shared';
    document.getElementById('template-shared-users-group').hidden = !show;
    document.getElementById('template-shared-roles-group').hidden = !show;
  }

  function renderTemplates() {
    const tbody = document.getElementById('template-tbody');
    const summary = document.getElementById('template-summary');
    if (summary) {
      summary.innerHTML = '<span class="summary-stat"><strong>' + templates.length + '</strong> total</span>';
    }
    if (templates.length === 0) {
      tbody.innerHTML = '<tr><td colspan="4" class="empty-state">No templates found.</td></tr>';
      return;
    }

    tbody.innerHTML = templates.map((tpl) => {
      const id = Number(tpl.id);
      const actions = [];
      if (canWrite) {
        actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="edit" data-id="' + id + '">Edit</button>');
        actions.push('<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete" data-id="' + id + '">Delete</button>');
      }
      return '<tr>' +
        '<td><div class="cell-primary">' + App.escapeHtml(tpl.name) + '</div>' +
        (tpl.description ? '<div class="cell-secondary">' + App.escapeHtml(tpl.description) + '</div>' : '') +
        '</td>' +
        '<td>' + visibilityBadge(tpl.visibility) + '</td>' +
        '<td>' + App.escapeHtml(tpl.owner_name || 'Unknown') + '</td>' +
        '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
        '</tr>';
    }).join('');
  }

  async function loadTemplates() {
    const tbody = document.getElementById('template-tbody');
    try {
      const data = await App.api('/api/v1/templates');
      templates = Array.isArray(data) ? data : [];
      renderTemplates();
    } catch (err) {
      tbody.innerHTML = '<tr><td colspan="4" class="empty-state">Failed to load templates.</td></tr>';
      App.toast(err.message, 'error');
    }
  }

  function openCreateModal() {
    editingId = null;
    document.getElementById('template-modal-title').textContent = 'Create Template';
    document.getElementById('template-form').reset();
    document.getElementById('template-visibility').value = 'private';
    document.getElementById('template-content').value = '';
    updateSharedVisibility();
    App.openModal('template-modal');
    App.updateLineNumbers('template-content', 'template-gutter');
  }

  async function openEditModal(id) {
    try {
      const tpl = await App.api('/api/v1/templates/' + encodeURIComponent(id));
      editingId = id;
      document.getElementById('template-modal-title').textContent = 'Edit Template';
      document.getElementById('template-name').value = tpl.name || '';
      document.getElementById('template-description').value = tpl.description || '';
      document.getElementById('template-visibility').value = tpl.visibility || 'private';
      document.getElementById('template-shared-users').value = Array.isArray(tpl.shared_users) ? tpl.shared_users.join(', ') : '';
      document.getElementById('template-shared-roles').value = Array.isArray(tpl.shared_roles) ? tpl.shared_roles.join(', ') : '';
      document.getElementById('template-content').value = tpl.content || '';
      updateSharedVisibility();
      App.openModal('template-modal');
      App.updateLineNumbers('template-content', 'template-gutter');
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function saveTemplate(e) {
    e.preventDefault();
    const visibility = document.getElementById('template-visibility').value;
    const payload = {
      name: document.getElementById('template-name').value,
      description: document.getElementById('template-description').value,
      visibility: visibility,
      content: document.getElementById('template-content').value
    };
    if (visibility === 'shared') {
      payload.shared_users = parseCommaList(document.getElementById('template-shared-users').value);
      payload.shared_roles = parseCommaList(document.getElementById('template-shared-roles').value);
    }

    try {
      const url = editingId ? '/api/v1/templates/' + encodeURIComponent(editingId) : '/api/v1/templates';
      await App.api(url, { method: editingId ? 'PUT' : 'POST', json: payload });
      App.closeModal('template-modal');
      App.toast(editingId ? 'Template updated.' : 'Template created.', 'success');
      loadTemplates();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteTemplate(id) {
    const ok = await App.confirm({
      title: 'Delete Template',
      message: 'Are you sure you want to delete this template? Playbooks referencing it will fail until updated.',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/templates/' + encodeURIComponent(id), { method: 'DELETE' });
      App.toast('Template deleted.', 'success');
      loadTemplates();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    App.initCodeEditor('template-content', 'template-gutter');

    const createBtn = document.getElementById('btn-create-template');
    if (createBtn) createBtn.addEventListener('click', openCreateModal);

    document.getElementById('template-visibility').addEventListener('change', updateSharedVisibility);
    document.getElementById('template-form').addEventListener('submit', saveTemplate);

    document.getElementById('template-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      const id = btn.dataset.id;
      if (btn.dataset.action === 'edit') openEditModal(id);
      else if (btn.dataset.action === 'delete') deleteTemplate(id);
    });

    loadTemplates();
  });
})();
