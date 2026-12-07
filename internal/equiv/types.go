package equiv

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
)

// DiffKind classifies a semantic difference between two Envoy xDS structures.
type DiffKind string

const (
	DiffMissingLeft  DiffKind = "missing_left"
	DiffMissingRight DiffKind = "missing_right"
	DiffValueChanged DiffKind = "value_changed"
	DiffTypeChanged  DiffKind = "type_changed"
	DiffOrderChanged DiffKind = "order_changed"
	DiffUnknownField DiffKind = "unknown_field"
)

const (
	// maxCompareDepth guards against pathological deeply nested Any/Struct/JSON
	// trees during fuzzing or adversarial inputs (E6009).
	maxCompareDepth = 128

	// maxPermutationLen caps repeated-field permutation detection (Rule 6) so
	// worst-case matching remains bounded. Above this cap, comparison falls back
	// to deterministic index-aligned diffs.
	maxPermutationLen = 256

	// maxReportDiffs bounds collected DiffEntry records per report to prevent
	// unbounded memory growth on huge diffs or fuzz inputs.
	maxReportDiffs = 10000
)

// CompareOptions configures semantic comparison behavior in internal/equiv.
// Callers SHOULD construct options via DefaultCompareOptions(reg) and override
// individual fields to avoid Go zero-value ambiguity on boolean defaults.
type CompareOptions struct {
	Registry              *schema.SchemaRegistry
	IgnoreMapKeyOrder     bool // Always true for protobuf maps (default: true)
	CheckUnknownFields    bool // Compare wire-level unknown fields (default: true)
	NormalizeEmptyWrapper bool // False: strict wrapper presence comparison (default: false)
}

// DefaultCompareOptions returns the strict, deterministic CompareOptions used
// by `ell diff` and ADR-005 conformance verification.
func DefaultCompareOptions(reg *schema.SchemaRegistry) CompareOptions {
	return CompareOptions{
		Registry:              reg,
		IgnoreMapKeyOrder:     true,
		CheckUnknownFields:    true,
		NormalizeEmptyWrapper: false,
	}
}

// DiffEntry describes a single semantic difference at a canonical protobuf path.
type DiffEntry struct {
	Path     string        `json:"path"`
	Kind     DiffKind      `json:"kind"`
	Left     string        `json:"left"`
	Right    string        `json:"right"`
	Severity diag.Severity `json:"severity"`
}

// MarshalJSON encodes DiffEntry with lowercase canonical severity names
// ("error", "warning", "info") matching `ell diff --json`.
func (d DiffEntry) MarshalJSON() ([]byte, error) {
	type wireDiffEntry struct {
		Path     string   `json:"path"`
		Kind     DiffKind `json:"kind"`
		Left     string   `json:"left"`
		Right    string   `json:"right"`
		Severity string   `json:"severity"`
	}
	return json.Marshal(wireDiffEntry{
		Path:     d.Path,
		Kind:     d.Kind,
		Left:     d.Left,
		Right:    d.Right,
		Severity: d.Severity.String(),
	})
}

// UnmarshalJSON decodes a DiffEntry from JSON, accepting string or numeric severity.
func (d *DiffEntry) UnmarshalJSON(data []byte) error {
	type wireDiffEntry struct {
		Path     string          `json:"path"`
		Kind     DiffKind        `json:"kind"`
		Left     string          `json:"left"`
		Right    string          `json:"right"`
		Severity json.RawMessage `json:"severity"`
	}
	var w wireDiffEntry
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	d.Path = w.Path
	d.Kind = w.Kind
	d.Left = w.Left
	d.Right = w.Right
	if len(w.Severity) > 0 {
		var sevStr string
		if err := json.Unmarshal(w.Severity, &sevStr); err == nil {
			switch strings.ToLower(sevStr) {
			case "error":
				d.Severity = diag.SeverityError
			case "warning":
				d.Severity = diag.SeverityWarning
			case "info":
				d.Severity = diag.SeverityInfo
			default:
				d.Severity = 0
			}
		} else {
			var sevNum uint8
			if err := json.Unmarshal(w.Severity, &sevNum); err != nil {
				return err
			}
			d.Severity = diag.Severity(sevNum)
		}
	}
	return nil
}

// EquivError wraps a fatal E6xxx diag.Diagnostic returned as an error by
// CompareEnvelopes, CompareProtos, or CompareSerialized.
type EquivError struct {
	Diag  diag.Diagnostic
	Cause error
}

// Error implements the error interface.
func (e *EquivError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return e.Diag.String()
}

// Unwrap returns the underlying cause error, if any.
func (e *EquivError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newEquivError(code, protoPath, hint string, cause error, format string, args ...any) *EquivError {
	return &EquivError{
		Diag: diag.Diagnostic{
			Code:      code,
			Severity:  diag.SeverityError,
			Message:   fmt.Sprintf(format, args...),
			Hint:      hint,
			ProtoPath: protoPath,
		},
		Cause: cause,
	}
}

// EquivalenceReport summarizes the result of comparing two Envoy xDS inputs.
type EquivalenceReport struct {
	Equivalent  bool              `json:"equivalent"`
	Differences []DiffEntry       `json:"differences"`
	Diagnostics []diag.Diagnostic `json:"diagnostics"` // Non-fatal W6xxx / I6xxx advisories
	Summary     string            `json:"summary"`
}

// MarshalJSON ensures empty Differences and Diagnostics slices serialize as []
// rather than null for stable `ell diff --json` output.
func (r EquivalenceReport) MarshalJSON() ([]byte, error) {
	diffs := r.Differences
	if diffs == nil {
		diffs = []DiffEntry{}
	}
	diags := r.Diagnostics
	if diags == nil {
		diags = []diag.Diagnostic{}
	}
	type wireReport struct {
		Equivalent  bool              `json:"equivalent"`
		Differences []DiffEntry       `json:"differences"`
		Diagnostics []diag.Diagnostic `json:"diagnostics"`
		Summary     string            `json:"summary"`
	}
	return json.Marshal(wireReport{
		Equivalent:  r.Equivalent,
		Differences: diffs,
		Diagnostics: diags,
		Summary:     r.Summary,
	})
}
