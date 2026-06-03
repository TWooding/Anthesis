package diagnostic

import (
	"fmt"
	"strings"
)

// Severity represents the severity level of a diagnostic
type Severity int

const (
	SeverityError Severity = iota
	SeverityWarning
	SeverityInfo
	SeverityHint
)

func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo:
		return "info"
	case SeverityHint:
		return "hint"
	default:
		return "unknown"
	}
}

// Color codes for terminal output
const (
	ColorReset  = "\033[0m"
	ColorRed    = "\033[31m"
	ColorYellow = "\033[33m"
	ColorBlue   = "\033[34m"
	ColorCyan   = "\033[36m"
	ColorWhite  = "\033[37m"
	ColorBold   = "\033[1m"
	ColorDim    = "\033[2m"
)

// Location represents a position in source file
type Location struct {
	File   string
	Line   int
	Column int
}

// Span represents a range in source file
type Span struct {
	Start Location
	End   Location
}

// Label represents an annotation on a span of code
type Label struct {
	Span    Span
	Message string
	Style   LabelStyle
}

// LabelStyle defines how a label should be displayed
type LabelStyle int

const (
	LabelStylePrimary LabelStyle = iota
	LabelStyleSecondary
)

// Diagnostic represents a rich, Rust-like diagnostic message
type Diagnostic struct {
	Code        string    // Error code (e.g., "E001")
	Severity    Severity  // Error, Warning, Info, Hint
	Message     string    // Primary error message
	Labels      []Label   // Code annotations
	Notes       []string  // Additional notes
	Help        string    // Suggestion on how to fix
	DocsURL     string    // Link to documentation
	SourceLines []string  // Lines of source code to display
	Source      string    // Full source content (for extracting lines)
	Location    *Location // Primary location

	// Enhanced debugging features
	SuggestedFixes []string          // Specific code suggestions
	RelatedErrors  []string          // Related error codes that might help
	DebugInfo      map[string]string // Additional debug information for verbose mode
	SimilarIssues  []string          // Common similar issues users face
}

// NewError creates a new error diagnostic
func NewError(code, message string) *Diagnostic {
	return &Diagnostic{
		Code:     code,
		Severity: SeverityError,
		Message:  message,
		Labels:   []Label{},
		Notes:    []string{},
	}
}

// NewWarning creates a new warning diagnostic
func NewWarning(code, message string) *Diagnostic {
	return &Diagnostic{
		Code:     code,
		Severity: SeverityWarning,
		Message:  message,
		Labels:   []Label{},
		Notes:    []string{},
	}
}

// WithLocation sets the primary location
func (d *Diagnostic) WithLocation(loc Location) *Diagnostic {
	d.Location = &loc
	return d
}

// WithLabel adds a labeled span
func (d *Diagnostic) WithLabel(span Span, message string, style LabelStyle) *Diagnostic {
	d.Labels = append(d.Labels, Label{
		Span:    span,
		Message: message,
		Style:   style,
	})
	return d
}

// WithNote adds an additional note
func (d *Diagnostic) WithNote(note string) *Diagnostic {
	d.Notes = append(d.Notes, note)
	return d
}

// WithHelp adds a help message with a suggestion
func (d *Diagnostic) WithHelp(help string) *Diagnostic {
	d.Help = help
	return d
}

// WithDocs adds a documentation URL
func (d *Diagnostic) WithDocs(url string) *Diagnostic {
	d.DocsURL = url
	return d
}

// WithSuggestedFix adds a specific code suggestion
func (d *Diagnostic) WithSuggestedFix(fix string) *Diagnostic {
	d.SuggestedFixes = append(d.SuggestedFixes, fix)
	return d
}

// WithRelatedError adds a related error code
func (d *Diagnostic) WithRelatedError(errorCode string) *Diagnostic {
	d.RelatedErrors = append(d.RelatedErrors, errorCode)
	return d
}

// WithDebugInfo adds debug information (visible in verbose mode)
func (d *Diagnostic) WithDebugInfo(key, value string) *Diagnostic {
	if d.DebugInfo == nil {
		d.DebugInfo = make(map[string]string)
	}
	d.DebugInfo[key] = value
	return d
}

// WithSimilarIssue adds a common similar issue
func (d *Diagnostic) WithSimilarIssue(issue string) *Diagnostic {
	d.SimilarIssues = append(d.SimilarIssues, issue)
	return d
}

// WithSource sets the source content
func (d *Diagnostic) WithSource(source string) *Diagnostic {
	d.Source = source
	d.SourceLines = strings.Split(source, "\n")
	return d
}

// Error implements the error interface
func (d *Diagnostic) Error() string {
	if len(d.Notes) > 0 {
		return fmt.Sprintf("%s: %s", d.Message, d.Notes[0])
	}
	return d.Message
}

// Render formats the diagnostic for display
func (d *Diagnostic) Render(useColor bool) string {
	return d.RenderWithVerbose(useColor, false)
}

// RenderWithVerbose formats the diagnostic with optional verbose information
func (d *Diagnostic) RenderWithVerbose(useColor bool, verbose bool) string {
	var b strings.Builder

	// Helper functions for coloring
	color := func(colorCode string) string {
		if useColor {
			return colorCode
		}
		return ""
	}

	severityColor := func() string {
		switch d.Severity {
		case SeverityError:
			return color(ColorRed)
		case SeverityWarning:
			return color(ColorYellow)
		case SeverityInfo:
			return color(ColorBlue)
		case SeverityHint:
			return color(ColorCyan)
		default:
			return color(ColorWhite)
		}
	}

	// Header: error[E001]: message
	fmt.Fprintf(&b, "%s%s%s[%s]%s: %s%s%s\n",
		color(ColorBold),
		severityColor(),
		d.Severity,
		d.Code,
		color(ColorReset),
		color(ColorBold),
		d.Message,
		color(ColorReset),
	)

	// Location
	if d.Location != nil {
		fmt.Fprintf(&b, "%s  --> %s%s:%d:%d%s\n",
			color(ColorBlue),
			color(ColorReset),
			d.Location.File,
			d.Location.Line,
			d.Location.Column,
			color(ColorReset),
		)
	}

	// Source code with annotations
	if len(d.SourceLines) > 0 && d.Location != nil {
		b.WriteString(color(ColorBlue))
		b.WriteString("   |\n")
		b.WriteString(color(ColorReset))

		// Show context lines (line before, error line, line after)
		startLine := max(1, d.Location.Line-1)
		endLine := min(len(d.SourceLines), d.Location.Line+1)

		for lineNum := startLine; lineNum <= endLine; lineNum++ {
			lineIdx := lineNum - 1
			if lineIdx < 0 || lineIdx >= len(d.SourceLines) {
				break
			}

			// Line number and separator
			fmt.Fprintf(&b, "%s%3d | %s%s\n",
				color(ColorBlue),
				lineNum,
				color(ColorReset),
				d.SourceLines[lineIdx],
			)

			// If this is the error line, show the caret
			if lineNum == d.Location.Line {
				fmt.Fprintf(&b, "%s    | %s",
					color(ColorBlue),
					color(ColorReset),
				)

				// Add spacing before the caret
				for i := 0; i < d.Location.Column-1; i++ {
					b.WriteString(" ")
				}

				// Draw the caret
				fmt.Fprintf(&b, "%s^%s",
					severityColor(),
					color(ColorReset),
				)

				// Add error message on the same line if there's a label
				if len(d.Labels) > 0 {
					fmt.Fprintf(&b, " %s%s%s",
						severityColor(),
						d.Labels[0].Message,
						color(ColorReset),
					)
				}
				b.WriteString("\n")
			}
		}

		b.WriteString(color(ColorBlue))
		b.WriteString("   |\n")
		b.WriteString(color(ColorReset))
	}

	// Notes
	for _, note := range d.Notes {
		fmt.Fprintf(&b, "%s  = note: %s%s\n",
			color(ColorBlue),
			color(ColorReset),
			note,
		)
	}

	// Help
	if d.Help != "" {
		fmt.Fprintf(&b, "%s  = help: %s%s\n",
			color(ColorCyan),
			color(ColorReset),
			d.Help,
		)
	}

	// Suggested fixes
	if len(d.SuggestedFixes) > 0 {
		fmt.Fprintf(&b, "%s  = suggested fix%s: %s",
			color(ColorCyan),
			map[bool]string{true: "es", false: ""}[len(d.SuggestedFixes) > 1],
			color(ColorReset),
		)
		for i, fix := range d.SuggestedFixes {
			if i == 0 {
				fmt.Fprintf(&b, "%s\n", fix)
			} else {
				fmt.Fprintf(&b, "%s                  %s%s\n",
					color(ColorCyan),
					color(ColorReset),
					fix,
				)
			}
		}
	}

	// Similar issues
	if len(d.SimilarIssues) > 0 {
		fmt.Fprintf(&b, "%s  = similar issue%s: %s",
			color(ColorYellow),
			map[bool]string{true: "s", false: ""}[len(d.SimilarIssues) > 1],
			color(ColorReset),
		)
		for i, issue := range d.SimilarIssues {
			if i == 0 {
				fmt.Fprintf(&b, "%s\n", issue)
			} else {
				fmt.Fprintf(&b, "%s                    %s%s\n",
					color(ColorYellow),
					color(ColorReset),
					issue,
				)
			}
		}
	}

	// Documentation
	if d.DocsURL != "" {
		fmt.Fprintf(&b, "%s  = docs: %s%s\n",
			color(ColorBlue),
			color(ColorReset),
			d.DocsURL,
		)
	}

	// Related errors
	if len(d.RelatedErrors) > 0 {
		fmt.Fprintf(&b, "%s  = see also: %s",
			color(ColorBlue),
			color(ColorReset),
		)
		for i, relErr := range d.RelatedErrors {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "[%s]", relErr)
		}
		b.WriteString("\n")
	}

	// Debug information (verbose mode)
	if verbose && len(d.DebugInfo) > 0 {
		fmt.Fprintf(&b, "%s  = debug info:\n",
			color(ColorDim),
		)
		for key, value := range d.DebugInfo {
			fmt.Fprintf(&b, "%s      %s: %s%s\n",
				color(ColorDim),
				key,
				value,
				color(ColorReset),
			)
		}
	}

	return b.String()
}

// RenderSimple returns a simple one-line error message
func (d *Diagnostic) RenderSimple() string {
	if d.Location != nil {
		return fmt.Sprintf("%s[%s] at %s:%d:%d: %s",
			d.Severity,
			d.Code,
			d.Location.File,
			d.Location.Line,
			d.Location.Column,
			d.Message,
		)
	}
	return fmt.Sprintf("%s[%s]: %s", d.Severity, d.Code, d.Message)
}

// DiagnosticData represents the structured data of a diagnostic for serialization
type DiagnosticData struct {
	Code           string            `json:"code"`
	Severity       string            `json:"severity"`
	Message        string            `json:"message"`
	Help           string            `json:"help,omitempty"`
	DocsURL        string            `json:"docs_url,omitempty"`
	Notes          []string          `json:"notes,omitempty"`
	SuggestedFixes []string          `json:"suggested_fixes,omitempty"`
	SimilarIssues  []string          `json:"similar_issues,omitempty"`
	RelatedErrors  []string          `json:"related_errors,omitempty"`
	DebugInfo      map[string]string `json:"debug_info,omitempty"`
	Location       *Location         `json:"location,omitempty"`
	SourceSnippet  string            `json:"source_snippet,omitempty"`
}

// ToStructuredData converts the diagnostic to a structured format for serialization
func (d *Diagnostic) ToStructuredData() DiagnosticData {
	data := DiagnosticData{
		Code:           d.Code,
		Severity:       d.Severity.String(),
		Message:        d.Message,
		Help:           d.Help,
		DocsURL:        d.DocsURL,
		Notes:          d.Notes,
		SuggestedFixes: d.SuggestedFixes,
		SimilarIssues:  d.SimilarIssues,
		RelatedErrors:  d.RelatedErrors,
		DebugInfo:      d.DebugInfo,
		Location:       d.Location,
	}

	// Generate a compact source snippet if we have source lines
	if len(d.SourceLines) > 0 && d.Location != nil {
		var snippet strings.Builder
		startLine := max(1, d.Location.Line-1)
		endLine := min(len(d.SourceLines), d.Location.Line+1)

		for lineNum := startLine; lineNum <= endLine; lineNum++ {
			lineIdx := lineNum - 1
			if lineIdx < 0 || lineIdx >= len(d.SourceLines) {
				break
			}
			prefix := "  "
			if lineNum == d.Location.Line {
				prefix = "> "
			}
			snippet.WriteString(fmt.Sprintf("%s%d | %s\n", prefix, lineNum, d.SourceLines[lineIdx]))
		}
		data.SourceSnippet = snippet.String()
	}

	return data
}
