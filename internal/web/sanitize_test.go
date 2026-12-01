package web

import (
	"strings"
	"testing"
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

func TestTemplatesEscapeDynamicInnerHTML(t *testing.T) {
	manageBytes, err := templateFS.ReadFile("templates/manage.html")
	if err != nil {
		t.Fatalf("failed to read manage.html: %v", err)
	}
	manageSrc := string(manageBytes)

	jobsBytes, err := templateFS.ReadFile("templates/scheduled-jobs.html")
	if err != nil {
		t.Fatalf("failed to read scheduled-jobs.html: %v", err)
	}
	jobsSrc := string(jobsBytes)

	usersBytes, err := templateFS.ReadFile("templates/users.html")
	if err != nil {
		t.Fatalf("failed to read users.html: %v", err)
	}
	usersSrc := string(usersBytes)

	// Unsafe unescaped patterns that previously allowed Stored XSS
	forbiddenInManage := []string{
		"<h3>${pb.name}</h3>",
		"<p>${pb.description}</p>",
		"${pb.owner_name || 'Unknown'}",
		`value="${hop.host || ''}"`,
		`value="${hop.user || ''}"`,
		`value="${hop.key_file || ''}"`,
		`<span style="color: #dcdcaa; font-weight: bold;">${stepName}</span>`,
		`<span style="color: #808080;">(${r.ModuleName})</span>`,
		`<div style="margin-left: 74px; color: #ce9178;">${line}</div>`,
		`<div style="margin-left: 74px; color: #f44747;">Error: ${r.ErrorMessage}</div>`,
		`<div style="margin-left: 74px; color: #f44747;">Error: ${errStr}</div>`,
		`<div style="color: #f44747;">${data.error}</div>`,
		`<p><strong>Playbook:</strong> ${exec.playbook_name || 'Unknown'}`,
		`<p><strong>Executed By:</strong> ${exec.executed_by || 'Unknown'}</p>`,
		`'<br>&bull; ' + m[1].trim()`,
	}
	for _, pat := range forbiddenInManage {
		if strings.Contains(manageSrc, pat) {
			t.Errorf("manage.html contains unescaped XSS sink: %s", pat)
		}
	}

	forbiddenInJobs := []string{
		"<h3>${job.name}</h3>",
		"<p>${job.description || 'No description'}</p>",
		"<code>${job.cron_expr}</code>",
	}
	for _, pat := range forbiddenInJobs {
		if strings.Contains(jobsSrc, pat) {
			t.Errorf("scheduled-jobs.html contains unescaped XSS sink: %s", pat)
		}
	}
	if !strings.Contains(jobsSrc, "function escapeHtml(") {
		t.Errorf("scheduled-jobs.html is missing escapeHtml helper")
	}

	// users.html must not use textContent->innerHTML trick which fails to escape quotes in attributes
	if strings.Contains(usersSrc, "div.textContent = text;\n            return div.innerHTML;") {
		t.Errorf("users.html uses quote-unsafe div.textContent escapeHtml implementation")
	}
	forbiddenInUsers := []string{
		`onclick="showEditUserModal(${u.id}, '${escapeHtml(u.username)}', '${u.role}')"`,
		`onclick='showEditRoleModal(${role.id}, ${JSON.stringify(role.name)}`,
	}
	for _, pat := range forbiddenInUsers {
		if strings.Contains(usersSrc, pat) {
			t.Errorf("users.html contains attribute/onclick XSS sink: %s", pat)
		}
	}
}

