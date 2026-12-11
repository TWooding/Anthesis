(function () {
  'use strict';

  const form = document.getElementById('settings-form');
  if (!form) return;

  async function saveSettings(e) {
    e.preventDefault();
    const payload = {
      LogLevel: document.getElementById('setting-log-level').value,
      Verbose: document.getElementById('setting-verbose').checked,
      MaxParallel: parseInt(document.getElementById('setting-max-parallel').value, 10),
      SSHTimeout: parseInt(document.getElementById('setting-ssh-timeout').value, 10),
      SSHKeepAlive: document.getElementById('setting-ssh-keepalive').checked,
      KeepAliveDuration: parseInt(document.getElementById('setting-keepalive-duration').value, 10),
      HealthCheckInterval: parseInt(document.getElementById('setting-health-check-interval').value, 10),
      SessionTimeout: parseInt(document.getElementById('setting-session-timeout').value, 10),
      InactivityTimeout: parseInt(document.getElementById('setting-inactivity-timeout').value, 10),
      SecureCookies: document.getElementById('setting-secure-cookies').checked,
      DisallowLocal: document.getElementById('setting-disallow-local').checked,
      SSOEnabled: document.getElementById('setting-sso-enabled').checked,
      SSOClientID: document.getElementById('setting-sso-client-id').value,
      SSOAuthURL: document.getElementById('setting-sso-auth-url').value,
      SSOTokenURL: document.getElementById('setting-sso-token-url').value,
      SSOUserInfoURL: document.getElementById('setting-sso-userinfo-url').value,
      SSORedirectURL: document.getElementById('setting-sso-redirect-url').value,
      SSOScopes: document.getElementById('setting-sso-scopes').value
    };

    try {
      const res = await App.api('/api/v1/settings', { method: 'POST', json: payload });
      App.toast(res.message || 'Settings saved.', 'success');
    } catch (err) {
      App.toast(err.message, 'error');
    }
  }

  async function discoverSSO() {
    const btn = document.getElementById('sso-discover-btn');
    const issuer = document.getElementById('setting-sso-issuer').value.trim();
    if (!issuer) {
      App.toast('Enter an OIDC issuer or discovery URL first.', 'warning');
      return;
    }
    btn.disabled = true;
    btn.textContent = 'Discovering...';
    try {
      const res = await App.api('/api/v1/sso/discover', { method: 'POST', json: { issuer } });
      if (res.auth_url) document.getElementById('setting-sso-auth-url').value = res.auth_url;
      if (res.token_url) document.getElementById('setting-sso-token-url').value = res.token_url;
      if (res.userinfo_url) document.getElementById('setting-sso-userinfo-url').value = res.userinfo_url;
      if (res.scopes) document.getElementById('setting-sso-scopes').value = res.scopes;
      App.toast('OIDC endpoints filled. Review and save settings.', 'success');
    } catch (err) {
      App.toast('Discovery failed: ' + err.message, 'error');
    } finally {
      btn.disabled = false;
      btn.textContent = 'Auto-discover';
    }
  }

  async function resetDatabase() {
    const confirmed = await App.confirm({
      title: 'Reset Database',
      message: 'This permanently deletes all playbooks, hosts, executions, scheduled jobs, and users. You will be redirected to initial setup.',
      confirmText: 'Reset Database',
      requireText: 'RESET DATABASE',
      danger: true
    });
    if (!confirmed) return;

    const btn = document.getElementById('btn-reset-db');
    btn.disabled = true;
    btn.textContent = 'Resetting...';
    try {
      const res = await App.api('/api/v1/database/reset', {
        method: 'POST',
        json: { confirmation: 'RESET DATABASE' }
      });
      window.location.href = res.redirect || '/setup';
    } catch (err) {
      App.toast(err.message, 'error');
      btn.disabled = false;
      btn.textContent = 'Reset Database';
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    form.addEventListener('submit', saveSettings);
    const discoverBtn = document.getElementById('sso-discover-btn');
    if (discoverBtn) discoverBtn.addEventListener('click', discoverSSO);
    const resetBtn = document.getElementById('btn-reset-db');
    if (resetBtn) resetBtn.addEventListener('click', resetDatabase);
  });
})();
