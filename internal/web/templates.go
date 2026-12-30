package web

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
	"github.com/twooding/anthesis/internal/web/models"
)

const (
	maxTemplateContentBytes     = 1 << 20
	maxTemplateNameLength       = 128
	maxTemplateDescriptionBytes = 1024
)

var templateSegmentPattern = regexp.MustCompile(`^\.?[A-Za-z0-9][A-Za-z0-9._-]*$`)

func isValidTemplateName(name string) bool {
	if name == "" || name == "." || len(name) > maxTemplateNameLength || !fs.ValidPath(name) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if !templateSegmentPattern.MatchString(seg) {
			return false
		}
	}
	return true
}

func roleIsPlaybookAdmin(role string) bool {
	r := models.Role(role)
	return models.RoleHasPermission(r, models.PermPlaybookUpdateAny) &&
		models.RoleHasPermission(r, models.PermPlaybookDeleteAny)
}

func normalizeTemplateVisibility(raw, fallback string) (string, error) {
	visibility := strings.ToLower(strings.TrimSpace(raw))
	if visibility == "" {
		visibility = fallback
	}
	switch visibility {
	case "private", "shared", "global":
		return visibility, nil
	default:
		return "", fmt.Errorf("visibility must be one of private, shared, or global")
	}
}

func validateTemplateFields(name, description, content string) (string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", fmt.Errorf("template name is required")
	}
	if len(name) > maxTemplateNameLength {
		return "", "", fmt.Errorf("template name must be at most %d characters", maxTemplateNameLength)
	}
	if !isValidTemplateName(name) {
		return "", "", fmt.Errorf("template name must be a clean relative path (e.g. 'app.conf' or 'templates/app.conf') containing only letters, digits, dots, underscores, hyphens, and '/'")
	}
	description = strings.TrimSpace(description)
	if len(description) > maxTemplateDescriptionBytes {
		return "", "", fmt.Errorf("template description must be at most %d bytes", maxTemplateDescriptionBytes)
	}
	if len(content) > maxTemplateContentBytes {
		return "", "", fmt.Errorf("template content must be at most %d bytes", maxTemplateContentBytes)
	}
	return name, description, nil
}

func resolveTemplateShareTargets(db *sql.DB, sharedUsers, sharedRoles []string) ([]int64, []string, error) {
	seenUsers := make(map[string]bool, len(sharedUsers))
	var userIDs []int64
	for _, username := range sharedUsers {
		username = strings.TrimSpace(username)
		if username == "" || seenUsers[username] {
			continue
		}
		seenUsers[username] = true
		var userID int64
		if err := db.QueryRow("SELECT id FROM users WHERE username = ?", username).Scan(&userID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, fmt.Errorf("unknown shared user: %s", username)
			}
			return nil, nil, err
		}
		userIDs = append(userIDs, userID)
	}

	seenRoles := make(map[string]bool, len(sharedRoles))
	var roles []string
	for _, roleName := range sharedRoles {
		roleName = strings.TrimSpace(roleName)
		if roleName == "" || seenRoles[roleName] {
			continue
		}
		if !models.IsValidRole(roleName) {
			return nil, nil, fmt.Errorf("unknown shared role: %s", roleName)
		}
		seenRoles[roleName] = true
		roles = append(roles, roleName)
	}
	return userIDs, roles, nil
}

func replaceTemplateShares(tx *sql.Tx, templateID int64, userIDs []int64, roles []string, visibility string) error {
	if _, err := tx.Exec("DELETE FROM template_shares WHERE template_id = ?", templateID); err != nil {
		return err
	}
	if visibility != "shared" {
		return nil
	}
	if len(userIDs) == 0 && len(roles) == 0 {
		return fmt.Errorf("shared template must specify at least one user or role")
	}
	for _, userID := range userIDs {
		if _, err := tx.Exec("INSERT INTO template_shares (template_id, user_id) VALUES (?, ?)", templateID, userID); err != nil {
			return err
		}
	}
	for _, role := range roles {
		if _, err := tx.Exec("INSERT INTO template_shares (template_id, role) VALUES (?, ?)", templateID, role); err != nil {
			return err
		}
	}
	return nil
}

// loadTemplateSnapshot loads the templates visible to a user into a name -> content
// map. It is a point-in-time snapshot so a run renders consistently even if a
// template is edited mid-execution.
func loadTemplateSnapshot(db *sql.DB, userID int64, role string) (map[string]string, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if roleIsPlaybookAdmin(role) {
		rows, err = db.Query("SELECT name, content FROM templates")
	} else {
		rows, err = db.Query(`
			SELECT name, content FROM templates
			WHERE visibility = 'global'
			   OR owner_id = ?
			   OR (visibility = 'shared' AND id IN (
			       SELECT template_id FROM template_shares WHERE user_id = ? OR role = ?
			   ))`, userID, userID, role)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	snapshot := make(map[string]string)
	for rows.Next() {
		var name, content string
		if err := rows.Scan(&name, &content); err != nil {
			return nil, err
		}
		snapshot[name] = content
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func loadTemplateSnapshotForUser(db *sql.DB, userID int64) (map[string]string, string, error) {
	if userID <= 0 {
		return map[string]string{}, "", nil
	}
	var role string
	err := db.QueryRow("SELECT role FROM users WHERE id = ?", userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	snapshot, err := loadTemplateSnapshot(db, userID, role)
	if err != nil {
		return nil, "", err
	}
	return snapshot, role, nil
}

// dbTemplateFS exposes a point-in-time name -> content template snapshot as a
// read-only io/fs.FS so playbooks resolve relative content_file paths uniformly
// across disk, Git, and Web UI sources.
type dbTemplateFS map[string]string

func (m dbTemplateFS) Open(name string) (fs.File, error) {
	if name == "." || !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	content, ok := m[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &templateMemFile{
		Reader: strings.NewReader(content),
		name:   path.Base(name),
		size:   int64(len(content)),
	}, nil
}

type templateMemFile struct {
	*strings.Reader
	name string
	size int64
}

func (f *templateMemFile) Close() error               { return nil }
func (f *templateMemFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *templateMemFile) Name() string               { return f.name }
func (f *templateMemFile) Size() int64                { return f.size }
func (f *templateMemFile) Mode() fs.FileMode          { return 0o444 }
func (f *templateMemFile) ModTime() time.Time         { return time.Time{} }
func (f *templateMemFile) IsDir() bool                { return false }
func (f *templateMemFile) Sys() any                   { return nil }

func findTemplateRefLocation(source, ref string) (int, int) {
	needle := strings.TrimSpace(ref)
	for i, line := range strings.Split(source, "\n") {
		if strings.Contains(line, "content_file") && (needle == "" || strings.Contains(line, needle)) {
			return i + 1, strings.Index(line, "content_file") + 1
		}
	}
	return 1, 1
}

func playbookTemplateDiagnostics(pb *playbook.Playbook, snapshot map[string]string, source string) []*diagnostic.Diagnostic {
	if pb == nil {
		return nil
	}
	var diags []*diagnostic.Diagnostic
	seen := make(map[string]bool)
	for _, step := range pb.Steps {
		if step.Module != "file" || step.Config == nil {
			continue
		}
		raw, ok := step.Config["content_file"]
		if !ok || raw == nil {
			continue
		}
		ref, ok := raw.(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" || strings.Contains(trimmed, "{{") || module.IsAbsContentPath(trimmed) {
			continue
		}
		stepName := step.Name
		if stepName == "" {
			stepName = step.Module
		}
		cleanName, err := module.CleanSourceFSPath(".", trimmed)
		if err != nil {
			if seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			line, col := findTemplateRefLocation(source, trimmed)
			diags = append(diags, diagnostic.PlaybookValidationError(
				"playbook.yaml",
				fmt.Sprintf("step '%s' content_file '%s' escapes the template root", stepName, trimmed),
				source,
			).WithLocation(diagnostic.Location{File: "playbook.yaml", Line: line, Column: col}).
				WithHelp("Use a clean relative template path such as 'templates/app.conf' or 'app.conf'."))
			continue
		}
		if seen[cleanName] {
			continue
		}
		if _, exists := snapshot[cleanName]; exists {
			continue
		}
		seen[cleanName] = true
		line, col := findTemplateRefLocation(source, trimmed)
		diags = append(diags, diagnostic.PlaybookValidationError(
			"playbook.yaml",
			fmt.Sprintf("step '%s' references template '%s' which was not found or is not accessible", stepName, cleanName),
			source,
		).WithLocation(diagnostic.Location{File: "playbook.yaml", Line: line, Column: col}).
			WithHelp("Create the template on the Templates page, or make sure its visibility/sharing allows the executing user to read it."))
	}
	return diags
}

func (s *Server) requestTemplateSnapshot(c *gin.Context) (map[string]string, error) {
	return loadTemplateSnapshot(s.db, s.getCurrentUserID(c), string(s.currentRole(c)))
}

func (s *Server) validatePlaybookTemplateRefs(c *gin.Context, pb *playbook.Playbook, source string) bool {
	snapshot, err := s.requestTemplateSnapshot(c)
	if err != nil {
		s.logger.Error("Failed to load templates for playbook validation", "error", err)
		s.jsonError(c, http.StatusInternalServerError, "Failed to load templates")
		return false
	}
	diags := playbookTemplateDiagnostics(pb, snapshot, source)
	if len(diags) > 0 {
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(diags[0]))
		return false
	}
	return true
}

// ListTemplates returns templates visible to the current user.
func (s *Server) ListTemplates(c *gin.Context) {
	currentUserID := s.getCurrentUserID(c)
	adminAccess := s.isAdminPlaybookUser(c)
	roleVal, _ := c.Get("currentRole")
	currentRole, _ := roleVal.(string)

	query := `
		SELECT DISTINCT t.id, t.name, t.description, t.owner_id, t.visibility, COALESCE(u.username, '') AS owner_name, t.created_at, t.updated_at
		FROM templates t
		LEFT JOIN users u ON t.owner_id = u.id
		LEFT JOIN template_shares ts ON ts.template_id = t.id
		WHERE t.visibility = 'global'
		   OR t.owner_id = ?
		   OR (t.visibility = 'shared' AND (ts.user_id = ? OR ts.role = ?))
		ORDER BY t.name COLLATE NOCASE ASC`
	args := []any{currentUserID, currentUserID, currentRole}
	if adminAccess {
		query = `
		SELECT t.id, t.name, t.description, t.owner_id, t.visibility, COALESCE(u.username, '') AS owner_name, t.created_at, t.updated_at
		FROM templates t
		LEFT JOIN users u ON t.owner_id = u.id
		ORDER BY t.name COLLATE NOCASE ASC`
		args = nil
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		s.logger.Error("Failed to query templates", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve templates"})
		return
	}
	defer rows.Close()

	templates := []gin.H{}
	for rows.Next() {
		var id int
		var name, description, visibility, ownerName, createdAt, updatedAt string
		var ownerID int64
		if err := rows.Scan(&id, &name, &description, &ownerID, &visibility, &ownerName, &createdAt, &updatedAt); err != nil {
			s.logger.Error("Failed to scan template row", "error", err)
			continue
		}
		templates = append(templates, gin.H{
			"id":          id,
			"name":        name,
			"description": description,
			"visibility":  visibility,
			"owner_id":    ownerID,
			"owner_name":  ownerName,
			"created_at":  createdAt,
			"updated_at":  updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		s.logger.Error("Error iterating template rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve templates"})
		return
	}
	c.JSON(http.StatusOK, templates)
}

func (s *Server) templateSharedWithUser(templateID int64, userID int64, role string) (bool, error) {
	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM template_shares
		WHERE template_id = ? AND (user_id = ? OR role = ?)
	`, templateID, userID, role).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *Server) authorizeTemplateAccess(c *gin.Context, templateID int64, ownerID int64, visibility string) bool {
	currentUserID := s.getCurrentUserID(c)
	adminAccess := s.isAdminPlaybookUser(c)
	if visibility == "private" && ownerID != currentUserID && !adminAccess {
		c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: private template"})
		return false
	}
	if visibility == "shared" && ownerID != currentUserID && !adminAccess {
		allowed, err := s.templateSharedWithUser(templateID, currentUserID, string(s.currentRole(c)))
		if err != nil {
			s.logger.Error("Failed to check shared template access", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve template"})
			return false
		}
		if !allowed {
			c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: shared template"})
			return false
		}
	}
	return true
}

// GetTemplate returns a single template including its content.
func (s *Server) GetTemplate(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid template ID"})
		return
	}

	var name, description, content, visibility, ownerName, createdAt, updatedAt string
	var ownerID int64
	err = s.db.QueryRow(`
		SELECT t.name, t.description, t.content, t.owner_id, t.visibility, COALESCE(u.username, ''), t.created_at, t.updated_at
		FROM templates t
		LEFT JOIN users u ON t.owner_id = u.id
		WHERE t.id = ?
	`, id).Scan(&name, &description, &content, &ownerID, &visibility, &ownerName, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Template not found"})
		} else {
			s.logger.Error("Failed to query template", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve template"})
		}
		return
	}
	if !s.authorizeTemplateAccess(c, id, ownerID, visibility) {
		return
	}

	sharedUsers := []string{}
	sharedRoles := []string{}
	shareRows, err := s.db.Query(`
		SELECT COALESCE(u.username, ''), COALESCE(ts.role, '')
		FROM template_shares ts
		LEFT JOIN users u ON ts.user_id = u.id
		WHERE ts.template_id = ?`, id)
	if err != nil {
		s.logger.Error("Failed to query template share targets", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve template"})
		return
	}
	defer shareRows.Close()
	for shareRows.Next() {
		var sharedUser, sharedRole string
		if err := shareRows.Scan(&sharedUser, &sharedRole); err != nil {
			s.logger.Error("Failed to scan template share row", "error", err)
			continue
		}
		if sharedUser != "" {
			sharedUsers = append(sharedUsers, sharedUser)
		}
		if sharedRole != "" {
			sharedRoles = append(sharedRoles, sharedRole)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"id":           id,
		"name":         name,
		"description":  description,
		"content":      content,
		"visibility":   visibility,
		"owner_id":     ownerID,
		"owner_name":   ownerName,
		"shared_users": sharedUsers,
		"shared_roles": sharedRoles,
		"created_at":   createdAt,
		"updated_at":   updatedAt,
	})
}

// CreateTemplate creates a named file template.
func (s *Server) CreateTemplate(c *gin.Context) {
	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Content     string   `json:"content"`
		Visibility  string   `json:"visibility"`
		SharedUsers []string `json:"shared_users"`
		SharedRoles []string `json:"shared_roles"`
	}
	if !s.bindJSON(c, &req) {
		return
	}

	role := string(s.currentRole(c))
	visibility, err := normalizeTemplateVisibility(req.Visibility, "private")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if visibility != "private" && !models.RoleHasPermission(models.Role(role), models.PermPlaybookSetVisibility) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot change template visibility"})
		return
	}
	if visibility == "shared" && len(req.SharedUsers) == 0 && len(req.SharedRoles) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shared template must include at least one user or role"})
		return
	}
	name, description, err := validateTemplateFields(req.Name, req.Description, req.Content)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	userIDs, roles, err := resolveTemplateShareTargets(s.db, req.SharedUsers, req.SharedRoles)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var existingID int64
	err = s.db.QueryRow("SELECT id FROM templates WHERE name = ?", name).Scan(&existingID)
	if err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "A template with that name already exists"})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("Failed to check existing template name", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create template"})
		return
	}

	ownerID := s.getCurrentUserID(c)
	tx, err := s.db.Begin()
	if err != nil {
		s.logger.Error("Failed to begin template creation transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create template"})
		return
	}
	defer tx.Rollback()

	result, err := tx.Exec(
		"INSERT INTO templates (name, description, content, owner_id, visibility) VALUES (?, ?, ?, ?, ?)",
		name, description, req.Content, ownerID, visibility,
	)
	if err != nil {
		s.logger.Error("Failed to create template", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create template"})
		return
	}
	id, err := result.LastInsertId()
	if err != nil {
		s.logger.Error("Failed to get template ID", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create template"})
		return
	}
	if err := replaceTemplateShares(tx, id, userIDs, roles, visibility); err != nil {
		s.logger.Error("Failed to save template shares", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit(); err != nil {
		s.logger.Error("Failed to commit template creation", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create template"})
		return
	}

	s.logger.Info("Template created successfully", "name", name, "id", id, "visibility", visibility, "owner_id", ownerID)
	c.JSON(http.StatusCreated, gin.H{"id": id})
}

// UpdateTemplate updates an existing template.
func (s *Server) UpdateTemplate(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid template ID"})
		return
	}

	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Content     string   `json:"content"`
		Visibility  string   `json:"visibility"`
		SharedUsers []string `json:"shared_users"`
		SharedRoles []string `json:"shared_roles"`
	}
	if !s.bindJSON(c, &req) {
		return
	}

	var ownerID int64
	var existingVisibility string
	err = s.db.QueryRow("SELECT owner_id, visibility FROM templates WHERE id = ?", id).Scan(&ownerID, &existingVisibility)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Template not found"})
		} else {
			s.logger.Error("Failed to query existing template", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update template"})
		}
		return
	}
	if !s.canUpdatePlaybook(c, ownerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's template"})
		return
	}

	role := string(s.currentRole(c))
	visibility, err := normalizeTemplateVisibility(req.Visibility, existingVisibility)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.Visibility) != "" && visibility != "private" &&
		!models.RoleHasPermission(models.Role(role), models.PermPlaybookSetVisibility) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot change template visibility"})
		return
	}
	if visibility == "shared" && len(req.SharedUsers) == 0 && len(req.SharedRoles) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shared template must include at least one user or role"})
		return
	}
	name, description, err := validateTemplateFields(req.Name, req.Description, req.Content)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	userIDs, roles, err := resolveTemplateShareTargets(s.db, req.SharedUsers, req.SharedRoles)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var conflictID int64
	err = s.db.QueryRow("SELECT id FROM templates WHERE name = ? AND id <> ?", name, id).Scan(&conflictID)
	if err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "A template with that name already exists"})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("Failed to check template name conflict", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update template"})
		return
	}

	tx, err := s.db.Begin()
	if err != nil {
		s.logger.Error("Failed to begin template update transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update template"})
		return
	}
	defer tx.Rollback()

	result, err := tx.Exec(
		"UPDATE templates SET name = ?, description = ?, content = ?, visibility = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		name, description, req.Content, visibility, id,
	)
	if err != nil {
		s.logger.Error("Failed to update template", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update template"})
		return
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Template not found"})
		return
	}
	if err := replaceTemplateShares(tx, id, userIDs, roles, visibility); err != nil {
		s.logger.Error("Failed to save template shares", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit(); err != nil {
		s.logger.Error("Failed to commit template update", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update template"})
		return
	}

	s.logger.Info("Template updated successfully", "name", name, "id", id, "visibility", visibility)
	c.JSON(http.StatusOK, gin.H{"message": "Template updated successfully"})
}

// DeleteTemplate deletes a template and its share entries.
func (s *Server) DeleteTemplate(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid template ID"})
		return
	}

	var ownerID int64
	err = s.db.QueryRow("SELECT owner_id FROM templates WHERE id = ?", id).Scan(&ownerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Template not found"})
		} else {
			s.logger.Error("Failed to query template owner", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete template"})
		}
		return
	}
	if !s.canDeletePlaybook(c, ownerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot delete another user's template"})
		return
	}

	tx, err := s.db.Begin()
	if err != nil {
		s.logger.Error("Failed to begin template delete transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete template"})
		return
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM template_shares WHERE template_id = ?", id); err != nil {
		s.logger.Error("Failed to delete template shares", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete template"})
		return
	}
	result, err := tx.Exec("DELETE FROM templates WHERE id = ?", id)
	if err != nil {
		s.logger.Error("Failed to delete template", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete template"})
		return
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Template not found"})
		return
	}
	if err := tx.Commit(); err != nil {
		s.logger.Error("Failed to commit template deletion", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete template"})
		return
	}

	s.logger.Info("Template deleted successfully", "id", id)
	c.JSON(http.StatusOK, gin.H{"message": "Template deleted successfully"})
}

// ManageTemplates serves the templates management page.
func (s *Server) ManageTemplates(c *gin.Context) {
	c.HTML(http.StatusOK, "templates.html", s.pageContext(c,
		"Title", "Templates",
		"ActiveNav", "templates",
		"PageScript", "templates.js",
	))
}
