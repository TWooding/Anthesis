package module

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// ContentFileContext carries controller-side context for modules that read
// playbook-relative files (from disk or a virtual SourceFS) and render them per host.
type ContentFileContext struct {
	PlaybookDir        string
	SourceFS           fs.FS
	SourceDir          string
	DisallowLocalFiles bool
	Render             func(string) (string, error)
}

type contentFileContextKey struct{}

// WithContentFileContext attaches controller file context to ctx.
func WithContentFileContext(ctx context.Context, c ContentFileContext) context.Context {
	return context.WithValue(ctx, contentFileContextKey{}, c)
}

// ContentFileContextFromContext returns the controller file context, if any.
func ContentFileContextFromContext(ctx context.Context) (ContentFileContext, bool) {
	c, ok := ctx.Value(contentFileContextKey{}).(ContentFileContext)
	return c, ok
}

// IsAbsContentPath reports whether p is an absolute or drive-qualified path on
// either Unix or Windows, regardless of the controller's host OS.
func IsAbsContentPath(p string) bool {
	if filepath.IsAbs(p) || path.IsAbs(p) || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

// CleanSourceFSPath resolves a relative content_file path against baseDir
// inside a virtual fs.FS root and rejects absolute or escaping paths.
func CleanSourceFSPath(baseDir, relPath string) (string, error) {
	if IsAbsContentPath(relPath) {
		return "", fmt.Errorf("path %q escapes the playbook source", relPath)
	}
	slashRel := strings.ReplaceAll(relPath, `\`, "/")
	if baseDir == "" {
		baseDir = "."
	} else {
		baseDir = strings.ReplaceAll(baseDir, `\`, "/")
	}
	fullPath := path.Clean(path.Join(baseDir, slashRel))
	if fullPath == "." || path.IsAbs(fullPath) || !fs.ValidPath(fullPath) {
		return "", fmt.Errorf("path %q escapes the playbook source", relPath)
	}
	return fullPath, nil
}
