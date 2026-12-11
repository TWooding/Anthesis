(function () {
  'use strict';

  const root = document.getElementById('executions-page');
  if (!root) return;

  const canManage = root.dataset.canManage === 'true';
  const expanded = new Set();
  let pollTimer = null;

  function statusBadge(status) {
    const s = String(status || 'unknown').toLowerCase();
    let cls = 'badge-neutral';
    if (s === 'completed' || s === 'success') cls = 'badge-success';
    else if (s === 'failed') cls = 'badge-danger';
    else if (s === 'running') cls = 'badge-warning';
    else if (s === 'stopped') cls = 'badge-info';
    return '<span class="badge ' + cls + '">' + App.escapeHtml(status || 'unknown') + '</span>';
  }

  function renderDiagnostic(diag) {
    let html = '<div class="log-diag">';
    html += '<div class="log-failed">' + App.escapeHtml(diag.severity) + '[' + App.escapeHtml(diag.code) + ']: ' + App.escapeHtml(diag.message) + '</div>';
    if (diag.location) {
      html += '<div class="log-changed">→ ' + App.escapeHtml(diag.location.File) + ':' + App.escapeHtml(diag.location.Line) + ':' + App.escapeHtml(diag.location.Column) + '</div>';
    }
    if (diag.source_snippet) {
      html += '<pre>' + App.escapeHtml(diag.source_snippet) + '</pre>';
    }
    if (Array.isArray(diag.notes)) {
      diag.notes.forEach((n) => {
        html += '<div class="log-changed">Note: ' + App.escapeHtml(n) + '</div>';
      });
    }
    if (diag.help) {
      html += '<div class="log-help">Help: ' + App.escapeHtml(diag.help).replace(/\n/g, '<br>') + '</div>';
    }
    if (Array.isArray(diag.suggested_fixes) && diag.suggested_fixes.length > 0) {
      html += '<div class="log-help">Suggested fixes:</div>';
      diag.suggested_fixes.forEach((f, idx) => {
        html += '<div class="log-help">' + (idx + 1) + '. ' + App.escapeHtml(f).replace(/\n/g, '<br>') + '</div>';
      });
    }
    if (Array.isArray(diag.similar_issues) && diag.similar_issues.length > 0) {
      diag.similar_issues.forEach((issue) => {
        html += '<div class="log-msg">• ' + App.escapeHtml(issue) + '</div>';
      });
    }
    if (diag.docs_url && /^https?:\/\//i.test(String(diag.docs_url))) {
      html += '<div><a href="' + App.escapeHtml(diag.docs_url) + '" target="_blank" rel="noopener noreferrer" class="log-changed">View Documentation →</a></div>';
    }
    html += '</div>';
    return html;
  }

  function formatResults(jsonString) {
    if (!jsonString) return '<div class="log-viewer"><span class="log-muted">No output recorded yet.</span></div>';
    try {
      const data = JSON.parse(jsonString);
      if (!data || typeof data !== 'object') {
        return '<pre class="plan-output">' + App.escapeHtml(jsonString) + '</pre>';
      }

      let html = '<div class="log-viewer">';
      if (data.Duration !== undefined) {
        const okCount = data.OK !== undefined ? data.OK : (data.Success ? 1 : 0);
        html += '<div class="log-stats">' +
          '<span class="' + (data.Success ? 'log-ok' : 'log-failed') + '">' + (data.Success ? 'SUCCESS' : 'FAILED') + '</span>' +
          '<span class="log-ok">OK: ' + App.escapeHtml(okCount) + '</span>' +
          '<span class="log-changed">Changed: ' + App.escapeHtml(data.Changed) + '</span>' +
          '<span class="log-failed">Failed: ' + App.escapeHtml(data.Failed) + '</span>' +
          '<span class="log-skipped">Skipped: ' + App.escapeHtml(data.Skipped) + '</span>' +
          '<span class="log-muted">Duration: ' + (Number(data.Duration) / 1000000).toFixed(2) + 'ms</span>' +
          '</div>';
      }

      if (Array.isArray(data.Results)) {
        data.Results.forEach((r) => {
          const status = r.Skipped ? 'SKIPPED' : (r.Success ? (r.Changed ? 'CHANGED' : 'OK') : 'FAILED');
          const cls = r.Skipped ? 'log-skipped' : (r.Success ? (r.Changed ? 'log-changed' : 'log-ok') : 'log-failed');
          const stepName = r.StepName || r.ModuleName || 'Unknown Step';
          html += '<div><span class="' + cls + '">[' + status + ']</span> ' +
            '<span class="log-step">' + App.escapeHtml(stepName) + '</span> ' +
            '<span class="log-muted">(' + App.escapeHtml(r.ModuleName) + ')</span></div>';

          if (r.Message) {
            r.Message.split('\n').forEach((line) => {
              if (line.trim()) html += '<div class="log-msg">' + App.escapeHtml(line) + '</div>';
            });
          }
          if (r.ErrorMessage) {
            html += '<div class="log-err">Error: ' + App.escapeHtml(r.ErrorMessage) + '</div>';
          } else if (r.Error) {
            const errStr = typeof r.Error === 'object' ? (r.Error.summary || r.Error.message || JSON.stringify(r.Error)) : String(r.Error);
            html += '<div class="log-err">Error: ' + App.escapeHtml(errStr) + '</div>';
            if (r.Error.help) html += '<div class="log-help">Help: ' + App.escapeHtml(r.Error.help) + '</div>';
          }
          if (r.Diagnostic) {
            html += renderDiagnostic(r.Diagnostic);
          }
        });
      } else if (data.error) {
        html += '<div class="log-failed">' + App.escapeHtml(data.error) + '</div>';
      }

      html += '</div>';
      return html;
    } catch (_) {
      return '<pre class="plan-output">' + App.escapeHtml(jsonString) + '</pre>';
    }
  }

  function schedulePoll(hasRunning) {
    clearTimeout(pollTimer);
    if (hasRunning) {
      pollTimer = setTimeout(loadExecutions, 3000);
    }
  }

  async function loadExecutions() {
    const tbody = document.getElementById('executions-tbody');
    try {
      const data = await App.api('/api/v1/executions');
      const executions = (data && Array.isArray(data.executions)) ? data.executions : [];
      const hasRunning = executions.some((e) => e.status === 'running');
      schedulePoll(hasRunning);

      if (executions.length === 0) {
        tbody.innerHTML = '<tr><td colspan="6" class="empty-state">No executions recorded yet.</td></tr>';
        return;
      }

      let html = '';
      executions.forEach((exec) => {
        const id = Number(exec.id);
        const isOpen = expanded.has(id);
        const actions = [
          '<button type="button" class="btn btn-secondary btn-sm" data-action="toggle" data-id="' + id + '">' + (isOpen ? 'Hide Logs' : 'Logs') + '</button>'
        ];
        if (exec.status === 'running' && canManage) {
          actions.push('<button type="button" class="btn btn-danger btn-sm" data-action="stop" data-id="' + id + '">Stop</button>');
        }

        html += '<tr>' +
          '<td class="cell-mono">#' + App.escapeHtml(exec.id) + '</td>' +
          '<td><div class="cell-primary">' + App.escapeHtml(exec.playbook_name || 'Unknown') + '</div>' +
          '<div class="cell-secondary">Playbook ID ' + App.escapeHtml(exec.playbook_id) + '</div></td>' +
          '<td>' + statusBadge(exec.status) + '</td>' +
          '<td>' + App.escapeHtml(exec.executed_by || 'Unknown') + '</td>' +
          '<td><div>' + App.escapeHtml(App.formatDate(exec.started_at)) + '</div>' +
          (exec.finished_at ? '<div class="cell-secondary">Finished: ' + App.escapeHtml(App.formatDate(exec.finished_at)) + '</div>' : '') +
          '</td>' +
          '<td class="col-actions"><div class="row-actions">' + actions.join('') + '</div></td>' +
          '</tr>';

        if (isOpen) {
          html += '<tr class="exec-detail-row"><td colspan="6">' + formatResults(exec.results) + '</td></tr>';
        }
      });
      tbody.innerHTML = html;
    } catch (err) {
      tbody.innerHTML = '<tr><td colspan="6" class="empty-state">Failed to load executions.</td></tr>';
      App.toast(err.message, 'error');
    }
  }

  async function stopExecution(id) {
    const ok = await App.confirm({
      title: 'Stop Execution',
      message: 'Stop running execution #' + id + '?',
      confirmText: 'Stop',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/executions/' + encodeURIComponent(id) + '/stop', { method: 'POST' });
      App.toast('Execution stopped.', 'success');
      loadExecutions();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function clearHistory() {
    const ok = await App.confirm({
      title: 'Clear Execution History',
      message: 'Delete all execution history records? This cannot be undone.',
      confirmText: 'Clear All',
      danger: true
    });
    if (!ok) return;
    try {
      await App.api('/api/v1/executions', { method: 'DELETE' });
      expanded.clear();
      App.toast('Execution history cleared.', 'success');
      loadExecutions();
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.getElementById('btn-refresh-executions').addEventListener('click', loadExecutions);
    const clearBtn = document.getElementById('btn-clear-executions');
    if (clearBtn) clearBtn.addEventListener('click', clearHistory);

    document.getElementById('executions-tbody').addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-action]');
      if (!btn) return;
      const id = Number(btn.dataset.id);
      if (btn.dataset.action === 'toggle') {
        if (expanded.has(id)) expanded.delete(id);
        else expanded.add(id);
        loadExecutions();
      } else if (btn.dataset.action === 'stop') {
        stopExecution(id);
      }
    });

    loadExecutions();
  });
})();
