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

// WithSource sets the source content
func (d *Diagnostic) WithSource(source string) *Diagnostic {
	d.Source = source
	d.SourceLines = strings.Split(source, "\n")
	return d
}

// Error implements the error interface
func (d *Diagnostic) Error() string {
	return d.Message
}

// Render formats the diagnostic for display
func (d *Diagnostic) Render(useColor bool) string {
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
			if lineIdx >= len(d.SourceLines) {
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

	// Documentation
	if d.DocsURL != "" {
		fmt.Fprintf(&b, "%s  = docs: %s%s\n",
			color(ColorBlue),
			color(ColorReset),
			d.DocsURL,
		)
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

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
