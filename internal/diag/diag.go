package diag

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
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

// ParseSeverity parses a canonical severity name ("error", "warning", "info"),
// case-insensitively.
func ParseSeverity(s string) (Severity, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error":
		return SeverityError, true
	case "warning":
		return SeverityWarning, true
	case "info":
		return SeverityInfo, true
	default:
		return 0, false
	}
}

// MarshalJSON encodes Severity as its canonical lowercase string name.
func (s Severity) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// UnmarshalJSON decodes Severity from either a canonical string name or a
// numeric uint8 value.
func (s *Severity) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		if parsed, ok := ParseSeverity(str); ok {
			*s = parsed
		} else {
			*s = 0
		}
		return nil
	}
	var num uint8
	if err := json.Unmarshal(data, &num); err != nil {
		return err
	}
	*s = Severity(num)
	return nil
}

// WithHint returns a copy of d with Hint set.
func (d Diagnostic) WithHint(hint string) Diagnostic {
	d.Hint = hint
	return d
}

// WithProtoPath returns a copy of d with ProtoPath set.
func (d Diagnostic) WithProtoPath(protoPath string) Diagnostic {
	d.ProtoPath = protoPath
	return d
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

// HasWarnings reports whether any diagnostic in diags has SeverityWarning.
func HasWarnings(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == SeverityWarning {
			return true
		}
	}
	return false
}

// PromoteWarnings promotes all SeverityWarning diagnostics in diags to
// SeverityError in place. SeverityInfo diagnostics are never promoted.
func PromoteWarnings(diags []Diagnostic) {
	for i := range diags {
		if diags[i].Severity == SeverityWarning {
			diags[i].Severity = SeverityError
		}
	}
}

// Sort sorts diagnostics deterministically in-place by:
// (Span.File, Span.Start.Offset, Span.End.Offset, ProtoPath, Severity, Code, Message).
func Sort(diags []Diagnostic) {
	slices.SortStableFunc(diags, func(a, b Diagnostic) int {
		return cmp.Or(
			cmp.Compare(a.Span.File, b.Span.File),
			cmp.Compare(a.Span.Start.Offset, b.Span.Start.Offset),
			cmp.Compare(a.Span.End.Offset, b.Span.End.Offset),
			cmp.Compare(a.ProtoPath, b.ProtoPath),
			cmp.Compare(a.Severity, b.Severity),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.Message, b.Message),
		)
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
