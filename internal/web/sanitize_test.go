package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestSanitizeAndFormatJSONRedactsNestedSecrets(t *testing.T) {
	in := map[string]any{
		"Results": []any{
			map[string]any{"Details": map[string]any{"sudo_password": "hunter2", "stdout": "ok"}},
		},
		"api_token": "abc123",
	}

	out := sanitizeAndFormatJSON(in)

	for _, secret := range []string{"hunter2", "abc123"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked: %s", secret, out)
		}
	}
	if !strings.Contains(out, `"stdout": "ok"`) {
		t.Fatalf("non-secret field lost: %s", out)
	}
}

func TestTemplatesEnforceStrictCSPAndSafeEscaping(t *testing.T) {
	inlineHandlerRe := regexp.MustCompile(`(?i)\bon(click|change|input|submit|keydown|keyup|focus|blur|load)\s*=\s*["']`)
	inlineScriptRe := regexp.MustCompile(`(?i)<script(?:\s[^>]*)?>\s*[^<\s]`)
	inlineStyleAttrRe := regexp.MustCompile(`(?i)\bstyle\s*=\s*["']`)

	templateEntries, err := fs.Glob(templateFS, "templates/*.html")
	require.NoError(t, err)
	require.NotEmpty(t, templateEntries)

	for _, path := range templateEntries {
		raw, err := templateFS.ReadFile(path)
		require.NoError(t, err)
		src := string(raw)

		assert.False(t, inlineHandlerRe.MatchString(src), "%s contains inline event handler (breaks strict CSP / XSS risk)", path)
		assert.False(t, inlineScriptRe.MatchString(src), "%s contains inline <script> body (breaks strict CSP)", path)
		assert.False(t, strings.Contains(strings.ToLower(src), "<style"), "%s contains inline <style> block (breaks strict CSP)", path)
		assert.False(t, inlineStyleAttrRe.MatchString(src), "%s contains inline style= attribute (breaks strict CSP)", path)
	}

	appJS, err := templateFS.ReadFile("static/app.js")
	require.NoError(t, err)
	assert.Contains(t, string(appJS), "function escapeHtml(")
	assert.Contains(t, string(appJS), "&#39;")

	jsEntries, err := fs.Glob(templateFS, "static/*.js")
	require.NoError(t, err)
	require.NotEmpty(t, jsEntries)

	for _, path := range jsEntries {
		raw, err := templateFS.ReadFile(path)
		require.NoError(t, err)
		src := string(raw)

		assert.False(t, inlineHandlerRe.MatchString(src), "%s injects inline event handler into HTML", path)
		assert.False(t, inlineStyleAttrRe.MatchString(src), "%s injects inline style= attribute into HTML", path)
	}
}

func TestStaticAssetsAndPagesRenderCleanly(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	// Embedded static assets load even before initial setup completes.
	for _, asset := range []string{
		"/static/app.css",
		"/static/app.js",
		"/static/playbooks.js",
		"/static/templates.js",
		"/static/inventory.js",
		"/static/executions.js",
		"/static/jobs.js",
		"/static/settings.js",
		"/static/users.js",
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, asset, nil)
		s.router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, "asset %s", asset)
		assert.NotEmpty(t, w.Body.Bytes(), "asset %s empty", asset)
	}

	// Setup page renders with strict CSP and CSRF field.
	wSetup := httptest.NewRecorder()
	s.router.ServeHTTP(wSetup, httptest.NewRequest(http.MethodGet, "/setup", nil))
	assert.Equal(t, http.StatusOK, wSetup.Code)
	assert.Contains(t, wSetup.Body.String(), `name="_csrf"`)
	csp := wSetup.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "script-src 'self'")
	assert.NotContains(t, csp, "unsafe-inline")

	// Seed an admin user, log in, and render every authenticated page template.
	pwHash, err := bcrypt.GenerateFromPassword([]byte("AdminPass1!"), bcrypt.MinCost)
	require.NoError(t, err)
	_, err = s.db.Exec(
		"INSERT INTO users (username, password_hash, role, session_token) VALUES (?, ?, ?, ?)",
		"admin", string(pwHash), "admin", "tok-admin",
	)
	require.NoError(t, err)

	wLogin := httptest.NewRecorder()
	s.router.ServeHTTP(wLogin, httptest.NewRequest(http.MethodGet, "/login", nil))
	require.Equal(t, http.StatusOK, wLogin.Code)
	csrfMatch := regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`).FindStringSubmatch(wLogin.Body.String())
	require.Len(t, csrfMatch, 2, "login page must include hidden _csrf token")

	form := url.Values{
		"username": {"admin"},
		"password": {"AdminPass1!"},
		"_csrf":    {csrfMatch[1]},
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range wLogin.Result().Cookies() {
		loginReq.AddCookie(c)
	}
	wPost := httptest.NewRecorder()
	s.router.ServeHTTP(wPost, loginReq)
	require.Equal(t, http.StatusFound, wPost.Code, "login should redirect on success")
	sessionCookies := wPost.Result().Cookies()
	require.NotEmpty(t, sessionCookies)

	pages := []struct {
		path       string
		wantScript string
	}{
		{"/", "/static/app.js"},
		{"/manage/playbooks", "/static/playbooks.js"},
		{"/manage/templates", "/static/templates.js"},
		{"/manage/inventory", "/static/inventory.js"},
		{"/manage/executions", "/static/executions.js"},
		{"/manage/scheduled-jobs", "/static/jobs.js"},
		{"/manage/settings", "/static/settings.js"},
		{"/manage/users", "/static/users.js"},
	}
	for _, p := range pages {
		req := httptest.NewRequest(http.MethodGet, p.path, nil)
		for _, c := range sessionCookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, "page %s", p.path)
		body := w.Body.String()
		assert.Contains(t, body, `name="_csrf"`, "page %s missing _csrf", p.path)
		assert.Contains(t, body, p.wantScript, "page %s missing script %s", p.path, p.wantScript)
		assert.NotContains(t, w.Header().Get("Content-Security-Policy"), "unsafe-inline", "page %s CSP", p.path)
	}
}
