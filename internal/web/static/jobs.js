(function () {
  'use strict';

  const root = document.getElementById('jobs-page');
  if (!root) return;

  const canWrite = root.dataset.canWrite === 'true';
  let jobs = [];
  let playbooks = [];

  function playbookName(id) {
    const pb = playbooks.find((p) => Number(p.id) === Number(id));
    return pb ? pb.name : 'Playbook #' + id;
  }

  function renderPlaybookSelect() {
    const select = document.getElementById('job-playbook-id');
    if (!select) return;
    const prev = select.value;
    select.innerHTML = '<option value="">Select a playbook...</option>';
    playbooks.forEach((pb) => {
      const opt = document.createElement('option');
      opt.value = pb.id;
      opt.textContent = pb.description ? pb.name + ' — ' + pb.description : pb.name;
      select.appendChild(opt);
    });
    if (prev) select.value = prev;
  }

  function renderJobs() {
    const tbody = document.getElementById('jobs-tbody');
    if (jobs.length === 0) {
      tbody.innerHTML = '<tr><td colspan="6" class="empty-state">No scheduled jobs yet.</td></tr>';
      return;
    }

    tbody.innerHTML = jobs.map((job) => {
      const id = Number(job.id);
      const stateBadge = job.enabled
        ? '<span class="badge badge-success">Enabled</span>'
        : '<span class="badge badge-neutral">Disabled</span>';
      const lastBadge = job.last_status
        ? ' <span class="badge ' + (job.last_status === 'completed' ? 'badge-info' : 'badge-danger') + '">' + App.escapeHtml(job.last_status) + '</span>'
        : '';

      const actions = [];
      if (canWrite) {
        actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="toggle" data-id="' + id + '">' + (job.enabled ? 'Disable' : 'Enable') + '</button>');
        actions.push('<button type="button" class="btn btn-secondary btn-sm" data-action="edit" data-id="' + id + '">Edit</button>');
        actions.push('<button type="button" class="btn btn-danger-outline btn-sm" data-action="delete" data-id="' + id + '">Delete</button>');
      }

      return '<tr>' +
        '<td><div class="cell-primary">' + App.escapeHtml(job.name) + '</div>' +
        (job.description ? '<div class="cell-secondary">' + App.escapeHtml(job.description) + '</div>' : '') +
        '</td>' +
        '<td>' + App.escapeHtml(playbookName(job.playbook_id)) + '</td>' +
        '<td class="cell-mono"><code>' + App.escapeHtml(job.cron_expr) + '</code></td>' +
        '<td><div>' + App.escapeHtml(App.formatDate(job.next_run)) + '</div>' +
        (job.last_run ? '<div class="cell-secondary">Last: ' + App.escapeHtml(App.formatDate(job.last_run)) + lastBadge + '</div>' : '') +
        '</td>' +
        '<td>' + stateBadge + '</td>' +
        '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
        '</tr>';
    }).join('');
  }

  async function loadAll() {
    try {
      const [jobsData, pbData] = await Promise.all([
        App.api('/api/v1/scheduled-jobs'),
        App.api('/api/v1/playbooks').catch(() => [])
      ]);
      playbooks = Array.isArray(pbData) ? pbData : [];
      jobs = (jobsData && Array.isArray(jobsData.jobs)) ? jobsData.jobs : [];
      renderPlaybookSelect();
      renderJobs();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  function openCreateModal() {
    document.getElementById('job-modal-title').textContent = 'Create Scheduled Job';
    document.getElementById('job-form').reset();
    document.getElementById('job-id').value = '';
    document.getElementById('job-enabled').checked = true;
    App.openModal('job-modal');
  }

  function openEditModal(id) {
    const job = jobs.find((j) => Number(j.id) === Number(id));
    if (!job) return;
    document.getElementById('job-modal-title').textContent = 'Edit Scheduled Job';
    document.getElementById('job-id').value = job.id;
    document.getElementById('job-name').value = job.name || '';
    document.getElementById('job-description').value = job.description || '';
    document.getElementById('job-playbook-id').value = job.playbook_id || '';
    document.getElementById('job-cron').value = job.cron_expr || '';
    document.getElementById('job-enabled').checked = Boolean(job.enabled);
    App.openModal('job-modal');
  }

  async function toggleJob(id) {
    const job = jobs.find((j) => Number(j.id) === Number(id));
    if (!job) return;
    try {
      await App.api('/api/v1/scheduled-jobs/' + encodeURIComponent(id), {
        method: 'PUT',
        json: {
          name: job.name,
          description: job.description,
          playbook_id: job.playbook_id,
          cron_expr: job.cron_expr,
          enabled: !job.enabled
        }
      });
      App.toast(job.enabled ? 'Job disabled.' : 'Job enabled.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function deleteJob(id) {
    const ok = await App.confirm({
      title: 'Delete Scheduled Job',
      message: 'Are you sure you want to delete this scheduled job?',
      confirmText: 'Delete',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/scheduled-jobs/' + encodeURIComponent(id), { method: 'DELETE' });
      App.toast('Scheduled job deleted.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function saveJob(e) {
    e.preventDefault();
    const id = document.getElementById('job-id').value;
    const payload = {
      name: document.getElementById('job-name').value,
      description: document.getElementById('job-description').value,
      playbook_id: parseInt(document.getElementById('job-playbook-id').value, 10),
      cron_expr: document.getElementById('job-cron').value,
      enabled: document.getElementById('job-enabled').checked
    };
    try {
      const url = id ? '/api/v1/scheduled-jobs/' + encodeURIComponent(id) : '/api/v1/scheduled-jobs';
      await App.api(url, { method: id ? 'PUT' : 'POST', json: payload });
      App.closeModal('job-modal');
      App.toast(id ? 'Scheduled job updated.' : 'Scheduled job created.', 'success');
      loadAll();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    const createBtn = document.getElementById('btn-create-job');
    if (createBtn) createBtn.addEventListener('click', openCreateModal);

    document.getElementById('job-form').addEventListener('submit', saveJob);

    document.querySelectorAll('[data-cron-preset]').forEach((btn) => {
      btn.addEventListener('click', () => {
        document.getElementById('job-cron').value = btn.dataset.cronPreset;
      });
    });

    document.getElementById('jobs-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      const id = btn.dataset.id;
      if (btn.dataset.action === 'toggle') toggleJob(id);
      else if (btn.dataset.action === 'edit') openEditModal(id);
      else if (btn.dataset.action === 'delete') deleteJob(id);
    });

    loadAll();
  });
})();
