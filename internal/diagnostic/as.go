package diagnostic

import "errors"

// As unwraps err (if needed) and returns the first *Diagnostic found.
//
// This is preferred over direct type assertions because many call sites wrap
// errors using fmt.Errorf("...: %w", err).
func As(err error) (*Diagnostic, bool) {
	if err == nil {
		return nil, false
	}
	var diag *Diagnostic
	if errors.As(err, &diag) {
		return diag, true
	}
	return nil, false
}
