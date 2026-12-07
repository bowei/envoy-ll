package diag

import (
	"fmt"
	"sort"
	"strings"
)

// Pos represents a position in a source file.
// Offset is a 0-based byte offset; Line and Column are 1-based UTF-8 rune coordinates.
type Pos struct {
	Offset int // 0-based byte offset
	Line   int // 1-based line number
	Column int // 1-based UTF-8 column number
}

// Span represents a half-open source range [Start, End) in File.
type Span struct {
	File  string
	Start Pos
	End   Pos
}

// IsZero reports whether the span carries no source location.
func (s Span) IsZero() bool {
	return s.File == "" && s.Start == (Pos{}) && s.End == (Pos{})
}

// Severity indicates diagnostic severity.
type Severity uint8

const (
	SeverityError Severity = iota + 1
	SeverityWarning
	SeverityInfo
)

// String returns the canonical lowercase severity name.
func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo:
		return "info"
	default:
		return "unknown"
	}
}

// Diagnostic is a structured error, warning, or informational message
// emitted by any ELL component.
type Diagnostic struct {
	Code      string   // Disjoint per-component code (E#xxx / W#xxx / I#xxx)
	Severity  Severity // SeverityError (E), SeverityWarning (W), SeverityInfo (I)
	Message   string
	Span      Span   // Zero Span if non-source diagnostic (e.g., xDS proto-only)
	Hint      string // Optional actionable fix suggestion
	ProtoPath string // Optional Envoy xDS field path (e.g., "static_resources.clusters[0].connect_timeout")
}

// String renders a single-line human-readable summary of the diagnostic.
func (d Diagnostic) String() string {
	var b strings.Builder
	if !d.Span.IsZero() {
		if d.Span.File != "" {
			b.WriteString(d.Span.File)
		} else {
			b.WriteString("<input>")
		}
		if d.Span.Start.Line > 0 {
			fmt.Fprintf(&b, ":%d:%d", d.Span.Start.Line, d.Span.Start.Column)
		}
		b.WriteString(": ")
	}
	b.WriteString(d.Severity.String())
	if d.Code != "" {
		fmt.Fprintf(&b, "[%s]", d.Code)
	}
	b.WriteString(": ")
	b.WriteString(d.Message)
	if d.ProtoPath != "" {
		fmt.Fprintf(&b, " (proto: %s)", d.ProtoPath)
	}
	if d.Hint != "" {
		fmt.Fprintf(&b, " (hint: %s)", d.Hint)
	}
	return b.String()
}

// HasErrors reports whether any diagnostic in diags has SeverityError.
func HasErrors(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Sort sorts diagnostics deterministically in-place by:
// (Span.File, Span.Start.Offset, Span.End.Offset, ProtoPath, Severity, Code, Message).
func Sort(diags []Diagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		a, b := diags[i], diags[j]
		if a.Span.File != b.Span.File {
			return a.Span.File < b.Span.File
		}
		if a.Span.Start.Offset != b.Span.Start.Offset {
			return a.Span.Start.Offset < b.Span.Start.Offset
		}
		if a.Span.End.Offset != b.Span.End.Offset {
			return a.Span.End.Offset < b.Span.End.Offset
		}
		if a.ProtoPath != b.ProtoPath {
			return a.ProtoPath < b.ProtoPath
		}
		if a.Severity != b.Severity {
			return a.Severity < b.Severity
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Message < b.Message
	})
}

// IsValidCode reports whether code matches the ELL disjoint namespace rule:
// ^[EWI][1-6][0-9]{3}$.
func IsValidCode(code string) bool {
	if len(code) != 5 {
		return false
	}
	switch code[0] {
	case 'E', 'W', 'I':
	default:
		return false
	}
	if code[1] < '1' || code[1] > '6' {
		return false
	}
	for i := 2; i < 5; i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// Errorf constructs a SeverityError diagnostic.
func Errorf(code string, span Span, format string, args ...any) Diagnostic {
	return Diagnostic{
		Code:     code,
		Severity: SeverityError,
		Message:  fmt.Sprintf(format, args...),
		Span:     span,
	}
}

// Warningf constructs a SeverityWarning diagnostic.
func Warningf(code string, span Span, format string, args ...any) Diagnostic {
	return Diagnostic{
		Code:     code,
		Severity: SeverityWarning,
		Message:  fmt.Sprintf(format, args...),
		Span:     span,
	}
}

// Infof constructs a SeverityInfo diagnostic.
func Infof(code string, span Span, format string, args ...any) Diagnostic {
	return Diagnostic{
		Code:     code,
		Severity: SeverityInfo,
		Message:  fmt.Sprintf(format, args...),
		Span:     span,
	}
}
