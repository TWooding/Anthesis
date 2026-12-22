(function () {
  'use strict';

  function csrf() {
    const meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) return meta.content;
    const input = document.querySelector('input[name="_csrf"]');
    return input ? input.value : '';
  }

  function escapeHtml(str) {
    if (str === null || str === undefined) return '';
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function formatError(err) {
    if (!err) return 'Request failed';
    if (typeof err === 'string') return err;
    if (err.message) {
      let msg = err.message;
      if (err.help) msg += '\n\nHelp: ' + err.help;
      if (Array.isArray(err.suggested_fixes) && err.suggested_fixes.length > 0) {
        msg += '\n\nSuggested fixes:\n' + err.suggested_fixes.join('\n');
      }
      if (Array.isArray(err.notes) && err.notes.length > 0) {
        msg += '\n\nNotes:\n' + err.notes.join('\n');
      }
      return msg;
    }
    return JSON.stringify(err);
  }

  function formatDate(dateStr) {
    if (!dateStr) return '—';
    const d = new Date(dateStr);
    if (isNaN(d.getTime())) return String(dateStr);
    return d.toLocaleString();
  }

  async function api(url, opts) {
    const options = Object.assign({ method: 'GET' }, opts || {});
    const headers = Object.assign({}, options.headers || {});
    const method = options.method.toUpperCase();

    if (method !== 'GET' && method !== 'HEAD') {
      headers['X-CSRF-TOKEN'] = csrf();
    }
    if (options.json !== undefined) {
      headers['Content-Type'] = 'application/json';
      options.body = JSON.stringify(options.json);
      delete options.json;
    }
    options.headers = headers;

    const resp = await fetch(url, options);
    const contentType = resp.headers.get('content-type') || '';
    const data = contentType.includes('application/json')
      ? await resp.json()
      : await resp.text();

    if (!resp.ok) {
      const errPayload = typeof data === 'object' && data !== null && data.error ? data.error : (data || resp.statusText);
      const err = new Error(formatError(errPayload));
      err.status = resp.status;
      err.payload = data;
      throw err;
    }
    return data;
  }

  function toast(message, type) {
    const stack = document.getElementById('toast-stack');
    if (!stack) return;
    const item = document.createElement('div');
    item.className = 'toast' + (type ? ' toast-' + type : '');

    const text = document.createElement('span');
    text.textContent = message;

    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', 'Dismiss');
    close.textContent = '×';
    close.addEventListener('click', () => item.remove());

    item.appendChild(text);
    item.appendChild(close);
    stack.appendChild(item);

    const ttl = type === 'error' || type === 'warning' ? 8000 : 4500;
    setTimeout(() => {
      if (item.parentNode) item.remove();
    }, ttl);
  }

  let confirmResolve = null;

  function confirmDialog(opts) {
    const modal = document.getElementById('confirm-modal');
    if (!modal) return Promise.resolve(false);

    const titleEl = document.getElementById('confirm-title');
    const msgEl = document.getElementById('confirm-message');
    const inputWrap = document.getElementById('confirm-input-wrap');
    const inputLabel = document.getElementById('confirm-input-label');
    const inputEl = document.getElementById('confirm-input');
    const okBtn = document.getElementById('confirm-ok-btn');

    titleEl.textContent = opts.title || 'Confirm';
    msgEl.textContent = opts.message || '';
    okBtn.textContent = opts.confirmText || 'Confirm';
    okBtn.className = opts.danger ? 'btn btn-danger' : 'btn btn-primary';

    const requiredText = opts.requireText || '';
    if (requiredText) {
      inputWrap.hidden = false;
      inputLabel.textContent = 'Type "' + requiredText + '" to confirm:';
      inputEl.value = '';
      okBtn.disabled = true;
      inputEl.oninput = function () {
        okBtn.disabled = inputEl.value !== requiredText;
      };
    } else {
      inputWrap.hidden = true;
      inputEl.value = '';
      inputEl.oninput = null;
      okBtn.disabled = false;
    }

    openModal('confirm-modal');
    if (requiredText) inputEl.focus();

    return new Promise((resolve) => {
      confirmResolve = resolve;
    });
  }

  function finishConfirm(accepted) {
    closeModal('confirm-modal');
    if (confirmResolve) {
      const fn = confirmResolve;
      confirmResolve = null;
      fn(accepted);
    }
  }

  function openModal(id) {
    const el = document.getElementById(id);
    if (el) el.hidden = false;
  }

  function closeModal(id) {
    const el = document.getElementById(id);
    if (el) el.hidden = true;
  }

  function closeAllModals() {
    document.querySelectorAll('.modal').forEach((m) => {
      m.hidden = true;
    });
    if (confirmResolve) {
      const fn = confirmResolve;
      confirmResolve = null;
      fn(false);
    }
  }

  function serializeLineMarkers(lineMarkers) {
    if (!lineMarkers) return '';
    const errs = lineMarkers.errors ? Array.from(lineMarkers.errors).sort((a, b) => a - b).join(',') : '';
    const warns = lineMarkers.warnings ? Array.from(lineMarkers.warnings).sort((a, b) => a - b).join(',') : '';
    if (!errs && !warns) return '';
    return errs + '|' + warns;
  }

  function updateLineNumbers(textareaId, gutterId, lineMarkers) {
    const textarea = document.getElementById(textareaId);
    const gutter = document.getElementById(gutterId);
    if (!textarea || !gutter) return;

    const val = textarea.value;
    let count = 1;
    for (let i = 0; i < val.length; i++) {
      if (val.charCodeAt(i) === 10) count++;
    }

    const markerSig = serializeLineMarkers(lineMarkers);
    const renderKey = count + ':' + markerSig;
    if (gutter.dataset.renderKey !== renderKey) {
      gutter.dataset.renderKey = renderKey;
      if (markerSig) {
        const errs = lineMarkers.errors || new Set();
        const warns = lineMarkers.warnings || new Set();
        const lines = new Array(count);
        for (let i = 1; i <= count; i++) {
          let cls = 'gutter-line';
          if (errs.has(i)) cls += ' gutter-line-error';
          else if (warns.has(i)) cls += ' gutter-line-warning';
          lines[i - 1] = '<div class="' + cls + '">' + i + '</div>';
        }
        gutter.innerHTML = lines.join('');
      } else {
        gutter.textContent = Array.from({ length: count }, (_, i) => i + 1).join('\n');
      }
    }
    gutter.scrollTop = textarea.scrollTop;
  }

  function initCodeEditor(textareaId, gutterId, opts) {
    const textarea = document.getElementById(textareaId);
    const gutter = document.getElementById(gutterId);
    if (!textarea || !gutter) return;
    const sync = () => {
      gutter.scrollTop = textarea.scrollTop;
    };
    const manageInput = !(opts && opts.manageInput === false);
    if (manageInput) {
      textarea.addEventListener('input', () => updateLineNumbers(textareaId, gutterId));
    }
    textarea.addEventListener('scroll', sync);
    updateLineNumbers(textareaId, gutterId);
  }

  function initTabs() {
    document.querySelectorAll('[data-tabs]').forEach((tabBar) => {
      const buttons = tabBar.querySelectorAll('[data-tab-target]');
      buttons.forEach((btn) => {
        btn.addEventListener('click', () => {
          const targetId = btn.getAttribute('data-tab-target');
          buttons.forEach((b) => b.classList.toggle('active', b === btn));
          document.querySelectorAll('[data-tab-panel]').forEach((panel) => {
            panel.hidden = panel.id !== targetId;
          });
        });
      });
    });
  }

  function initMenus() {
    document.addEventListener('click', (e) => {
      const toggle = e.target.closest('[data-menu-toggle]');
      document.querySelectorAll('.menu-panel').forEach((panel) => {
        if (toggle && panel.id === toggle.getAttribute('data-menu-toggle')) {
          panel.hidden = !panel.hidden;
        } else {
          panel.hidden = true;
        }
      });
    });
  }

  function initChrome() {
    // Modal close buttons & backdrop click
    document.addEventListener('click', (e) => {
      const closeBtn = e.target.closest('[data-modal-close]');
      if (closeBtn) {
        const target = closeBtn.getAttribute('data-modal-close');
        if (target === 'confirm-modal') {
          finishConfirm(false);
        } else if (target) {
          closeModal(target);
        } else {
          closeAllModals();
        }
        return;
      }
      if (e.target.classList && e.target.classList.contains('modal')) {
        if (e.target.id === 'confirm-modal') {
          finishConfirm(false);
        } else {
          e.target.hidden = true;
        }
      }
    });

    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') closeAllModals();
    });

    const okBtn = document.getElementById('confirm-ok-btn');
    if (okBtn) {
      okBtn.addEventListener('click', () => finishConfirm(true));
    }

    const mobileBtn = document.getElementById('mobile-menu-btn');
    const sidebar = document.getElementById('sidebar');
    if (mobileBtn && sidebar) {
      mobileBtn.addEventListener('click', () => sidebar.classList.toggle('open'));
    }

    initTabs();
    initMenus();
  }

  document.addEventListener('DOMContentLoaded', initChrome);

  window.App = {
    csrf,
    api,
    toast,
    confirm: confirmDialog,
    escapeHtml,
    formatError,
    formatDate,
    openModal,
    closeModal,
    closeAllModals,
    initCodeEditor,
    updateLineNumbers
  };
})();
