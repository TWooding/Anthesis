package web

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSSOCallback_PreventsAccountTakeoverAndBindsSubject(t *testing.T) {
	var (
		userInfoStatus int
		userInfoBody   map[string]any
	)

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok-123",
				"token_type":   "Bearer",
			})
		case "/userinfo":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(userInfoStatus)
			_ = json.NewEncoder(w).Encode(userInfoBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	s := makeTestServer(t)
	defer s.Stop()

	cfg := s.config.Get()
	cfg.SSOEnabled = true
	cfg.SSOClientID = "cid"
	cfg.SSOClientSecret = "csec"
	cfg.SSOAuthURL = idp.URL + "/authorize"
	cfg.SSOTokenURL = idp.URL + "/token"
	cfg.SSOUserInfoURL = idp.URL + "/userinfo"
	cfg.SSORedirectURL = "http://localhost:8080/sso/callback"
	cfg.SSOScopes = "openid,email,profile"

	// Seed a local password-authenticated admin so SetupRequiredMiddleware passes
	// and we have a high-privilege local account to protect against takeover.
	seedTestUser(t, s, "admin@corp.example", "admin")

	// Seed a legacy passwordless SSO user (pre-sso_subject migration) with operator role.
	_, err := s.db.Exec(
		"INSERT INTO users (username, password_hash, role, session_token) VALUES (?, '', ?, ?)",
		"legacy@corp.example", "operator", "tok-legacy",
	)
	require.NoError(t, err)

	doSSOLogin := func(t *testing.T, status int, claims map[string]any) (*httptest.ResponseRecorder, []*http.Cookie) {
		t.Helper()
		userInfoStatus = status
		userInfoBody = claims

		wStart := httptest.NewRecorder()
		s.router.ServeHTTP(wStart, httptest.NewRequest(http.MethodGet, "/sso/login", nil))
		require.Equal(t, http.StatusFound, wStart.Code, wStart.Body.String())

		loc, err := url.Parse(wStart.Header().Get("Location"))
		require.NoError(t, err)
		state := loc.Query().Get("state")
		require.NotEmpty(t, state)

		cbReq := httptest.NewRequest(http.MethodGet, "/sso/callback?code=authcode&state="+url.QueryEscape(state), nil)
		// Match browser cookie-jar semantics: when middleware and handler both
		// emit Set-Cookie for the session cookie, the last value wins.
		jar := map[string]*http.Cookie{}
		for _, ck := range wStart.Result().Cookies() {
			jar[ck.Name] = ck
		}
		for _, ck := range jar {
			cbReq.AddCookie(ck)
		}
		wCB := httptest.NewRecorder()
		s.router.ServeHTTP(wCB, cbReq)
		return wCB, wCB.Result().Cookies()
	}

	t.Run("unverified email matching local admin does not log into admin", func(t *testing.T) {
		w, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-attacker-1",
			"email":          "admin@corp.example",
			"email_verified": false,
		})
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/", w.Header().Get("Location"))

		// Must have provisioned a separate viewer keyed by sub, leaving admin unbound.
		var role, sub string
		require.NoError(t, s.db.QueryRow("SELECT role, COALESCE(sso_subject, '') FROM users WHERE username = ?", "oidc-attacker-1").Scan(&role, &sub))
		assert.Equal(t, "viewer", role)
		assert.Equal(t, "oidc-attacker-1", sub)

		var adminSub string
		require.NoError(t, s.db.QueryRow("SELECT COALESCE(sso_subject, '') FROM users WHERE username = ?", "admin@corp.example").Scan(&adminSub))
		assert.Empty(t, adminSub)
	})

	t.Run("verified email matching local password account is refused", func(t *testing.T) {
		w, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-attacker-2",
			"email":          "admin@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/login", w.Header().Get("Location"))

		var adminSub string
		require.NoError(t, s.db.QueryRow("SELECT COALESCE(sso_subject, '') FROM users WHERE username = ?", "admin@corp.example").Scan(&adminSub))
		assert.Empty(t, adminSub)
	})

	t.Run("new verified user binds subject and resists email change or impostor collision", func(t *testing.T) {
		w, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-alice",
			"email":          "alice@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/", w.Header().Get("Location"))

		var role, sub string
		require.NoError(t, s.db.QueryRow("SELECT role, COALESCE(sso_subject, '') FROM users WHERE username = ?", "alice@corp.example").Scan(&role, &sub))
		assert.Equal(t, "viewer", role)
		assert.Equal(t, "oidc-alice", sub)

		// Same sub with a changed email still resolves to the bound account.
		w2, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-alice",
			"email":          "alice-renamed@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w2.Code)
		assert.Equal(t, "/", w2.Header().Get("Location"))

		// Different sub claiming alice's email must be refused.
		w3, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-impostor",
			"email":          "alice@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w3.Code)
		assert.Equal(t, "/login", w3.Header().Get("Location"))
	})

	t.Run("legacy passwordless SSO user migrates cleanly and keeps role", func(t *testing.T) {
		w, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"sub":            "oidc-legacy",
			"email":          "legacy@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/", w.Header().Get("Location"))

		var role, sub string
		require.NoError(t, s.db.QueryRow("SELECT role, COALESCE(sso_subject, '') FROM users WHERE username = ?", "legacy@corp.example").Scan(&role, &sub))
		assert.Equal(t, "operator", role)
		assert.Equal(t, "oidc-legacy", sub)
	})

	t.Run("missing sub or non-200 userinfo is rejected", func(t *testing.T) {
		w1, _ := doSSOLogin(t, http.StatusOK, map[string]any{
			"email":          "nosub@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w1.Code)
		assert.Equal(t, "/login", w1.Header().Get("Location"))

		w2, _ := doSSOLogin(t, http.StatusUnauthorized, map[string]any{
			"sub":            "oidc-unauth",
			"email":          "unauth@corp.example",
			"email_verified": true,
		})
		assert.Equal(t, http.StatusFound, w2.Code)
		assert.Equal(t, "/login", w2.Header().Get("Location"))
	})
}

func TestSSODiscover_BlocksSSRFAndInvalidURLs(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	adminID := seedTestUser(t, s, "admin", "admin")

	badTargets := []string{
		"http://example.com",
		"file:///etc/passwd",
		"://malformed",
		"https://user:pass@example.com",
		"https://127.0.0.1/.well-known/openid-configuration",
		"https://localhost/.well-known/openid-configuration",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]/.well-known/openid-configuration",
		"https://[fd00:ec2::254]/latest/meta-data",
	}

	for _, target := range badTargets {
		t.Run(target, func(t *testing.T) {
			c, w := newAuthedContext(http.MethodPost, "/api/v1/sso/discover", map[string]string{
				"issuer": target,
			}, adminID, "admin", "admin", nil)
			s.SSODiscover(c)
			assert.Equal(t, http.StatusBadRequest, w.Code, "expected 400 for %s, got %d: %s", target, w.Code, w.Body.String())
		})
	}

	// Verify IP classifier directly.
	for _, blocked := range []string{"127.0.0.1", "127.0.0.2", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "fd00:ec2::254"} {
		assert.True(t, isBlockedDiscoveryIP(net.ParseIP(blocked)), "expected %s to be blocked", blocked)
	}
	assert.False(t, isBlockedDiscoveryIP(net.ParseIP("93.184.216.34")))
}

func TestBuildSSODiscoveryURL(t *testing.T) {
	valid := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "hostname",
			input: "https://idp.example.com/.well-known/openid-configuration",
			want:  "https://idp.example.com/.well-known/openid-configuration",
		},
		{
			name:  "issuer path and port",
			input: "https://idp.example.com:8443/realms/acme/.well-known/openid-configuration",
			want:  "https://idp.example.com:8443/realms/acme/.well-known/openid-configuration",
		},
		{
			name:  "public IPv4 literal",
			input: "https://93.184.216.34/.well-known/openid-configuration",
			want:  "https://93.184.216.34/.well-known/openid-configuration",
		},
		{
			name:  "punycode hostname",
			input: "https://xn--bcher-kva.example/.well-known/openid-configuration",
			want:  "https://xn--bcher-kva.example/.well-known/openid-configuration",
		},
	}

	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildSSODiscoveryURL(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	invalid := []struct {
		name  string
		input string
	}{
		{"http scheme", "http://idp.example.com/.well-known/openid-configuration"},
		{"userinfo", "https://user:pass@idp.example.com/.well-known/openid-configuration"},
		{"loopback IPv4", "https://127.0.0.1/.well-known/openid-configuration"},
		{"localhost", "https://localhost/.well-known/openid-configuration"},
		{"link-local metadata", "https://169.254.169.254/latest/meta-data"},
		{"loopback IPv6", "https://[::1]/.well-known/openid-configuration"},
		{"underscore hostname", "https://bad_host.example.com/.well-known/openid-configuration"},
		{"leading hyphen label", "https://-bad.example.com/.well-known/openid-configuration"},
		{"query string", "https://idp.example.com/.well-known/openid-configuration?foo=bar"},
		{"fragment", "https://idp.example.com/.well-known/openid-configuration#frag"},
		{"port out of range", "https://idp.example.com:70000/.well-known/openid-configuration"},
		{"zero port", "https://idp.example.com:0/.well-known/openid-configuration"},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildSSODiscoveryURL(tc.input)
			assert.Error(t, err)
		})
	}
}
