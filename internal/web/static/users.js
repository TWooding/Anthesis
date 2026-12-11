(function () {
  'use strict';

  const root = document.getElementById('users-page');
  if (!root) return;

  const currentUser = root.dataset.currentUser || '';
  const canManageRoles = root.dataset.canManageRoles === 'true';
  let allPermissions = [];
  let allRoles = [];
  let allUsers = [];

  function roleBadgeClass(role) {
    if (role === 'admin') return 'badge-danger';
    if (role === 'operator') return 'badge-info';
    if (role === 'viewer') return 'badge-success';
    return 'badge-warning';
  }

  function populateRoleSelects() {
    const createSel = document.getElementById('new-role');
    const editSel = document.getElementById('edit-role');
    createSel.innerHTML = '';
    editSel.innerHTML = '<option value="">— Keep current —</option>';
    allRoles.forEach((r) => {
      const label = r.is_builtin ? r.name : r.name + ' (custom)';
      createSel.appendChild(new Option(label, r.name));
      editSel.appendChild(new Option(label, r.name));
    });
  }

  function renderPermGrid(containerId, selected) {
    const container = document.getElementById(containerId);
    container.innerHTML = allPermissions.map((p) => {
      const checked = selected.includes(p.id) ? ' checked' : '';
      return '<label class="perm-item">' +
        '<input type="checkbox" value="' + App.escapeHtml(p.id) + '"' + checked + '>' +
        '<span><span class="perm-item-id">' + App.escapeHtml(p.id) + '</span>' +
        '<span class="perm-item-desc">' + App.escapeHtml(p.description) + '</span></span>' +
        '</label>';
    }).join('');
  }

  function getCheckedPerms(containerId) {
    return Array.from(document.querySelectorAll('#' + containerId + ' input[type="checkbox"]:checked'))
      .map((cb) => cb.value);
  }

  function renderUsers() {
    const tbody = document.getElementById('users-tbody');
    document.getElementById('user-count').textContent = allUsers.length + ' user' + (allUsers.length === 1 ? '' : 's');
    if (allUsers.length === 0) {
      tbody.innerHTML = '<tr><td colspan="5" class="empty-state">No users found.</td></tr>';
      return;
    }

    tbody.innerHTML = allUsers.map((u) => {
      const id = Number(u.id);
      const isSelf = u.username === currentUser;
      const actions = [
        '<button type="button" class="btn btn-secondary btn-sm" data-action="edit-user" data-id="' + id + '">Edit</button>'
      ];
      if (!isSelf) {
        actions.push('<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete-user" data-id="' + id + '">Delete</button>');
      }
      return '<tr>' +
        '<td><div class="cell-primary">' + App.escapeHtml(u.username) +
        (isSelf ? ' <span class="badge badge-neutral">you</span>' : '') + '</div></td>' +
        '<td><span class="badge ' + roleBadgeClass(u.role) + '">' + App.escapeHtml(u.role) + '</span></td>' +
        '<td>' + App.escapeHtml(App.formatDate(u.created_at)) + '</td>' +
        '<td>' + (u.last_login ? App.escapeHtml(App.formatDate(u.last_login)) : '<span class="cell-secondary">Never</span>') + '</td>' +
        '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
        '</tr>';
    }).join('');
  }

  function renderRoles() {
    const container = document.getElementById('roles-grid');
    if (allRoles.length === 0) {
      container.innerHTML = '<div class="empty-state">No roles loaded.</div>';
      return;
    }
    container.innerHTML = allRoles.map((role) => {
      const badge = role.is_builtin
        ? '<span class="badge badge-neutral">Built-in</span>'
        : '<span class="badge badge-warning">Custom</span>';
      const perms = (role.permissions || []).map((p) =>
        '<span class="perm-tag">' + App.escapeHtml(p) + '</span>'
      ).join('');
      const actions = role.is_builtin ? '' : (
        '<div class="row-actions">' +
        '<button type="button" class="btn btn-secondary btn-sm" data-action="edit-role" data-id="' + Number(role.id) + '">Edit</button>' +
        '<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete-role" data-id="' + Number(role.id) + '">Delete</button>' +
        '</div>'
      );
      return '<div class="role-card">' +
        '<div class="role-card-header">' +
        '<h4 class="role-card-title">' + App.escapeHtml(role.name) + ' ' + badge + '</h4>' +
        actions +
        '</div>' +
        '<p class="role-card-desc">' + App.escapeHtml(role.description || '') + '</p>' +
        '<div class="perm-tags">' + perms + '</div>' +
        '</div>';
    }).join('');
  }

  async function loadAll() {
    try {
      const [usersData, rolesData, permData] = await Promise.all([
        App.api('/api/v1/users'),
        canManageRoles ? App.api('/api/v1/custom-roles') : App.api('/api/v1/roles'),
        canManageRoles ? App.api('/api/v1/permissions') : Promise.resolve({ permissions: [] })
      ]);
      allPermissions = (permData && permData.permissions) || [];
      allRoles = Array.isArray(rolesData) ? rolesData : ((rolesData && rolesData.roles) || []);
      allUsers = Array.isArray(usersData) ? usersData : [];
      populateRoleSelects();
      renderUsers();
      if (canManageRoles) renderRoles();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  function openEditUser(id) {
    const u = allUsers.find((x) => Number(x.id) === Number(id));
    if (!u) return;
    document.getElementById('edit-user-id').value = u.id;
    document.getElementById('edit-username-display').textContent = u.username;
    document.getElementById('edit-role').value = u.role || '';
    document.getElementById('edit-password').value = '';
    document.getElementById('edit-confirm-password').value = '';
    App.openModal('edit-user-modal');
  }

  async function createUser(e) {
    e.preventDefault();
    const password = document.getElementById('new-password').value;
    if (password !== document.getElementById('new-confirm-password').value) {
      App.toast('Passwords do not match.', 'error');
      return;
    }
    try {
      await App.api('/api/v1/users', {
        method: 'POST',
        json: {
          username: document.getElementById('new-username').value.trim(),
          password: password,
          role: document.getElementById('new-role').value
        }
      });
      App.closeModal('create-user-modal');
      App.toast('User created.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function updateUser(e) {
    e.preventDefault();
    const id = document.getElementById('edit-user-id').value;
    const password = document.getElementById('edit-password').value;
    if (password && password !== document.getElementById('edit-confirm-password').value) {
      App.toast('Passwords do not match.', 'error');
      return;
    }
    const payload = {};
    const role = document.getElementById('edit-role').value;
    if (role) payload.role = role;
    if (password) payload.password = password;
    if (Object.keys(payload).length === 0) {
      App.toast('No changes to save.', 'warning');
      return;
    }
    try {
      await App.api('/api/v1/users/' + encodeURIComponent(id), { method: 'PUT', json: payload });
      App.closeModal('edit-user-modal');
      App.toast('User updated.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteUser(id) {
    const u = allUsers.find((x) => Number(x.id) === Number(id));
    if (!u) return;
    const ok = await App.confirm({
      title: 'Delete User',
      message: 'Delete user "' + u.username + '"? This cannot be undone.',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/users/' + encodeURIComponent(id), { method: 'DELETE' });
      App.toast('User "' + u.username + '" deleted.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  function openEditRole(id) {
    const role = allRoles.find((r) => !r.is_builtin && Number(r.id) === Number(id));
    if (!role) return;
    document.getElementById('edit-role-id').value = role.id;
    document.getElementById('edit-role-name-display').textContent = role.name;
    document.getElementById('edit-role-description').value = role.description || '';
    renderPermGrid('edit-perm-grid', role.permissions || []);
    App.openModal('edit-role-modal');
  }

  async function createRole(e) {
    e.preventDefault();
    const perms = getCheckedPerms('create-perm-grid');
    if (perms.length === 0) {
      App.toast('Select at least one permission.', 'warning');
      return;
    }
    const name = document.getElementById('role-name').value.trim();
    try {
      await App.api('/api/v1/custom-roles', {
        method: 'POST',
        json: {
          name: name,
          description: document.getElementById('role-description').value.trim(),
          permissions: perms
        }
      });
      App.closeModal('create-role-modal');
      App.toast('Custom role "' + name + '" created.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function updateRole(e) {
    e.preventDefault();
    const id = document.getElementById('edit-role-id').value;
    const perms = getCheckedPerms('edit-perm-grid');
    if (perms.length === 0) {
      App.toast('Select at least one permission.', 'warning');
      return;
    }
    try {
      await App.api('/api/v1/custom-roles/' + encodeURIComponent(id), {
        method: 'PUT',
        json: {
          description: document.getElementById('edit-role-description').value.trim(),
          permissions: perms
        }
      });
      App.closeModal('edit-role-modal');
      App.toast('Role updated.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteRole(id) {
    const role = allRoles.find((r) => !r.is_builtin && Number(r.id) === Number(id));
    if (!role) return;
    const ok = await App.confirm({
      title: 'Delete Custom Role',
      message: 'Delete custom role "' + role.name + '"? Assigned users must be reassigned first.',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/custom-roles/' + encodeURIComponent(id), { method: 'DELETE' });
      App.toast('Role "' + role.name + '" deleted.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.getElementById('btn-create-user').addEventListener('click', () => {
      document.getElementById('create-user-form').reset();
      App.openModal('create-user-modal');
    });
    const createRoleBtn = document.getElementById('btn-create-role');
    if (createRoleBtn) {
      createRoleBtn.addEventListener('click', () => {
        document.getElementById('create-role-form').reset();
        renderPermGrid('create-perm-grid', []);
        App.openModal('create-role-modal');
      });
    }

    document.getElementById('create-user-form').addEventListener('submit', createUser);
    document.getElementById('edit-user-form').addEventListener('submit', updateUser);
    const createRoleForm = document.getElementById('create-role-form');
    if (createRoleForm) createRoleForm.addEventListener('submit', createRole);
    const editRoleForm = document.getElementById('edit-role-form');
    if (editRoleForm) editRoleForm.addEventListener('submit', updateRole);

    document.getElementById('users-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      if (btn.dataset.action === 'edit-user') openEditUser(btn.dataset.id);
      else if (btn.dataset.action === 'delete-user') deleteUser(btn.dataset.id);
    });

    const rolesGrid = document.getElementById('roles-grid');
    if (rolesGrid) {
      rolesGrid.addEventListener('click', (e) => {
        const btn = e.target.closest('button[data-action]');
        if (!btn) return;
        if (btn.dataset.action === 'edit-role') openEditRole(btn.dataset.id);
        else if (btn.dataset.action === 'delete-role') deleteRole(btn.dataset.id);
      });
    }

    loadAll();
  });
})();
