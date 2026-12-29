package module

import "context"

// ContentFileContext carries controller-side context for modules that read
// local files relative to the playbook and render them per host.
type ContentFileContext struct {
	PlaybookDir        string
	DisallowLocalFiles bool
	Render             func(string) (string, error)
}

type contentFileContextKey struct{}

// WithContentFileContext attaches local controller file context to ctx.
func WithContentFileContext(ctx context.Context, c ContentFileContext) context.Context {
	return context.WithValue(ctx, contentFileContextKey{}, c)
}

// ContentFileContextFromContext returns the local controller file context, if any.
func ContentFileContextFromContext(ctx context.Context) (ContentFileContext, bool) {
	c, ok := ctx.Value(contentFileContextKey{}).(ContentFileContext)
	return c, ok
}
