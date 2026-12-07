package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
)

// DiagnosticRenderer formats diagnostics to w using optional loaded source
// buffers for snippet display.
type DiagnosticRenderer interface {
	Render(w io.Writer, diags []diag.Diagnostic, sources map[string][]byte) error
}

// NewDiagnosticRenderer constructs a text, JSON, or SARIF v2.1.0 diagnostic
// renderer.
func NewDiagnosticRenderer(format DiagFormat, color ColorMode, isTTY bool, env func(string) string, build BuildInfo) (DiagnosticRenderer, error) {
	if env == nil {
		env = func(string) string { return "" }
	}
	if build.Version == "" {
		build = DefaultBuildInfo()
	}

	switch format {
	case "", DiagFormatText:
		useColor := shouldUseColor(color, isTTY, env)
		return &textRenderer{useColor: useColor}, nil
	case DiagFormatJSON:
		return &jsonRenderer{}, nil
	case DiagFormatSARIF:
		return &sarifRenderer{build: build}, nil
	default:
		return nil, fmt.Errorf("unsupported diagnostic format %q", format)
	}
}

func shouldUseColor(mode ColorMode, isTTY bool, env func(string) string) bool {
	switch mode {
	case ColorAlways:
		return true
	case ColorNever:
		return false
	default:
		if !isTTY {
			return false
		}
		if env("NO_COLOR") != "" {
			return false
		}
		if strings.EqualFold(env("TERM"), "dumb") {
			return false
		}
		return true
	}
}

func prepareDiagnostics(diags []diag.Diagnostic) []diag.Diagnostic {
	if len(diags) == 0 {
		return nil
	}
	sorted := make([]diag.Diagnostic, len(diags))
	copy(sorted, diags)
	diag.Sort(sorted)

	// Deduplicate identical diagnostics while preserving deterministic order.
	out := make([]diag.Diagnostic, 0, len(sorted))
	for i, d := range sorted {
		if i > 0 && d == sorted[i-1] {
			continue
		}
		out = append(out, d)
	}
	return out
}

// -----------------------------------------------------------------------------
// Text Renderer (Rust/Clang-style anchored excerpts)
// -----------------------------------------------------------------------------

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiRed    = "\x1b[31m"
	ansiYellow = "\x1b[33m"
	ansiBlue   = "\x1b[34m"
	ansiCyan   = "\x1b[36m"
)

type textRenderer struct {
	useColor bool
}

func (r *textRenderer) paint(color, text string) string {
	if !r.useColor || color == "" {
		return text
	}
	return color + text + ansiReset
}

func (r *textRenderer) severityColor(sev diag.Severity) string {
	switch sev {
	case diag.SeverityError:
		return ansiBold + ansiRed
	case diag.SeverityWarning:
		return ansiBold + ansiYellow
	default:
		return ansiBold + ansiCyan
	}
}

func (r *textRenderer) Render(w io.Writer, diags []diag.Diagnostic, sources map[string][]byte) error {
	prepared := prepareDiagnostics(diags)
	if len(prepared) == 0 {
		return nil
	}

	lineCache := make(map[string][]string)
	getLines := func(file string) []string {
		if file == "" || sources == nil {
			return nil
		}
		if lines, ok := lineCache[file]; ok {
			return lines
		}
		raw, ok := sources[file]
		if !ok {
			return nil
		}
		// Normalize CRLF for clean display.
		norm := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		lines := strings.Split(string(norm), "\n")
		lineCache[file] = lines
		return lines
	}

	var buf bytes.Buffer
	emitted := 0
	for _, d := range prepared {
		// Suppress verbose I5201 ("configuration OK") in default text mode per Proposal 05 §2.4.3 & §4.1.
		if d.Code == envoyio.CodeInfoValidateOK && d.Severity == diag.SeverityInfo {
			continue
		}
		if emitted > 0 {
			buf.WriteByte('\n')
		}
		emitted++

		// Header: error[E3008]: message
		label := d.Severity.String()
		if d.Code != "" {
			label = fmt.Sprintf("%s[%s]", label, d.Code)
		}
		fmt.Fprintf(&buf, "%s: %s\n", r.paint(r.severityColor(d.Severity), label), r.paint(ansiBold, d.Message))

		hasLine := d.Span.Start.Line > 0
		gutterWidth := 1
		if hasLine {
			gutterWidth = len(strconv.Itoa(d.Span.Start.Line))
			if gutterWidth < 2 {
				gutterWidth = 2
			}
		}
		pad := strings.Repeat(" ", gutterWidth)

		// Location anchor: --> file:line:col or --> file
		if d.Span.File != "" || hasLine {
			file := d.Span.File
			if file == "" {
				file = "<input>"
			}
			arrow := r.paint(ansiBlue, "-->")
			if hasLine {
				col := d.Span.Start.Column
				if col <= 0 {
					col = 1
				}
				fmt.Fprintf(&buf, "%s%s %s:%d:%d\n", strings.Repeat(" ", gutterWidth-1), arrow, file, d.Span.Start.Line, col)
			} else {
				fmt.Fprintf(&buf, "  %s %s\n", arrow, file)
			}
		}

		// Source excerpt + caret underline
		if hasLine {
			if lines := getLines(d.Span.File); d.Span.Start.Line >= 1 && d.Span.Start.Line <= len(lines) {
				lineText := lines[d.Span.Start.Line-1]
				bar := r.paint(ansiBlue, "|")
				lineNum := r.paint(ansiBlue, fmt.Sprintf("%*d", gutterWidth, d.Span.Start.Line))

				fmt.Fprintf(&buf, "%s %s\n", pad, bar)
				fmt.Fprintf(&buf, "%s %s %s\n", lineNum, bar, lineText)

				caretPrefix, caretRunes, multiSuffix := buildCaretLine(lineText, d.Span)
				carets := r.paint(r.severityColor(d.Severity), strings.Repeat("^", caretRunes))
				if multiSuffix != "" {
					fmt.Fprintf(&buf, "%s %s %s%s %s\n", pad, bar, caretPrefix, carets, r.paint(ansiBlue, multiSuffix))
				} else {
					fmt.Fprintf(&buf, "%s %s %s%s\n", pad, bar, caretPrefix, carets)
				}
			}
		}

		// ProtoPath and Hint notes
		eq := r.paint(ansiBlue, "=")
		if d.ProtoPath != "" {
			fmt.Fprintf(&buf, "%s %s proto: %s\n", pad, eq, d.ProtoPath)
		}
		if d.Hint != "" {
			fmt.Fprintf(&buf, "%s %s hint: %s\n", pad, eq, d.Hint)
		}
	}

	if emitted == 0 {
		return nil
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func buildCaretLine(lineText string, span diag.Span) (prefix string, caretCount int, multiSuffix string) {
	runes := []rune(lineText)
	startCol := span.Start.Column
	if startCol < 1 {
		startCol = 1
	}
	startIdx := startCol - 1
	if startIdx > len(runes) {
		startIdx = len(runes)
	}

	// Preserve tabs in prefix so caret aligns under tabbed indentation.
	var pb strings.Builder
	for i := 0; i < startIdx; i++ {
		if runes[i] == '\t' {
			pb.WriteByte('\t')
		} else {
			pb.WriteByte(' ')
		}
	}

	if span.End.Line > span.Start.Line {
		caretCount = len(runes) - startIdx
		if caretCount < 1 {
			caretCount = 1
		}
		endCol := span.End.Column
		if endCol < 1 {
			endCol = 1
		}
		multiSuffix = fmt.Sprintf("... (ends at line %d:%d)", span.End.Line, endCol)
		return pb.String(), caretCount, multiSuffix
	}

	endCol := span.End.Column
	if span.End.Line == span.Start.Line && endCol > startCol {
		caretCount = endCol - startCol
	} else {
		caretCount = 1
	}
	if caretCount < 1 {
		caretCount = 1
	}
	// Cap underline width to remaining line + 1 for EOL errors.
	maxWidth := utf8.RuneCountInString(lineText) - startIdx + 1
	if maxWidth < 1 {
		maxWidth = 1
	}
	if caretCount > maxWidth {
		caretCount = maxWidth
	}
	return pb.String(), caretCount, ""
}

// -----------------------------------------------------------------------------
// JSON Renderer (--diag-format json)
// -----------------------------------------------------------------------------

type jsonDiagEnvelope struct {
	SchemaVersion string           `json:"schema_version"`
	Tool          string           `json:"tool"`
	Diagnostics   []jsonDiagnostic `json:"diagnostics"`
}

type jsonPos struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Column int `json:"column"`
}

type jsonSpan struct {
	File  string  `json:"file"`
	Start jsonPos `json:"start"`
	End   jsonPos `json:"end"`
}

type jsonDiagnostic struct {
	Code      string    `json:"code"`
	Severity  string    `json:"severity"`
	Message   string    `json:"message"`
	Span      *jsonSpan `json:"span,omitempty"`
	ProtoPath string    `json:"proto_path,omitempty"`
	Hint      string    `json:"hint,omitempty"`
}

func toJSONDiagnostics(diags []diag.Diagnostic) []jsonDiagnostic {
	prepared := prepareDiagnostics(diags)
	out := make([]jsonDiagnostic, 0, len(prepared))
	for _, d := range prepared {
		jd := jsonDiagnostic{
			Code:      d.Code,
			Severity:  d.Severity.String(),
			Message:   d.Message,
			ProtoPath: d.ProtoPath,
			Hint:      d.Hint,
		}
		if !d.Span.IsZero() {
			jd.Span = &jsonSpan{
				File: d.Span.File,
				Start: jsonPos{
					Offset: d.Span.Start.Offset,
					Line:   d.Span.Start.Line,
					Column: d.Span.Start.Column,
				},
				End: jsonPos{
					Offset: d.Span.End.Offset,
					Line:   d.Span.End.Line,
					Column: d.Span.End.Column,
				},
			}
		}
		out = append(out, jd)
	}
	return out
}

type jsonRenderer struct{}

func (r *jsonRenderer) Render(w io.Writer, diags []diag.Diagnostic, _ map[string][]byte) error {
	env := jsonDiagEnvelope{
		SchemaVersion: "1",
		Tool:          "ell",
		Diagnostics:   toJSONDiagnostics(diags),
	}
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// -----------------------------------------------------------------------------
// SARIF v2.1.0 Renderer (--diag-format sarif)
// -----------------------------------------------------------------------------

const sarifSchemaURL = "https://json.schemastore.org/sarif-2.1.0.json"

type sarifReport struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name            string      `json:"name"`
	SemanticVersion string      `json:"semanticVersion"`
	Rules           []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID     string            `json:"ruleId"`
	Level      string            `json:"level"`
	Message    sarifMessage      `json:"message"`
	Locations  []sarifLocation   `json:"locations,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn,omitempty"`
	EndLine     int `json:"endLine,omitempty"`
	EndColumn   int `json:"endColumn,omitempty"`
}

var knownRuleDescriptions = map[string]string{
	"E3008": "raw {} field collides with Tier-1 attribute",
	"E3009": "unrecognized field name in raw {} block",
	"E3010": "unregistered protobuf type in typed block",
	"E3012": "binary any_raw cannot be serialized to JSON/YAML without descriptor",
	"E3014": "Envoy protobuf validation constraint failed",
	"E5001": "invalid CLI flag, format, or argument",
	"E5002": "stdin specified more than once",
	"E5003": "invalid or conflicting Envoy Admin/xDS endpoint flags",
	"E5004": "invalid TLS or CA certificate configuration",
	"E5005": "missing required --node-id for xDS ADS server",
	"E5006": "ell fmt -w cannot be used with stdin",
	"E5007": "mutually exclusive CLI flags combined",
	"E5008": "descriptor set file could not be read",
	"E5009": "descriptor set file could not be parsed or registered",
	"E5010": "local file read or atomic write failure",
	"E5011": "merge-comments source file could not be read",
	"E5012": "merge-comments source file contains syntax errors",
	"E5013": "Envoy xDS v3 type not found in schema registry",
	"E5201": "--validate-envoy requires bootstrap-yaml or bootstrap-json format",
	"E5202": "Envoy binary not found or not executable",
	"E5203": "envoy --mode validate rejected compiled configuration",
	"E5204": "envoy --mode validate timed out",
	"E5205": "envoy --mode validate subprocess failed abnormally",
	"W5001": "format auto-detection fallback advisory",
	"W5002": "unmatched comments preserved at end of file",
}

type sarifRenderer struct {
	build BuildInfo
}

func (r *sarifRenderer) Render(w io.Writer, diags []diag.Diagnostic, _ map[string][]byte) error {
	prepared := prepareDiagnostics(diags)

	ruleMap := make(map[string]string)
	results := make([]sarifResult, 0, len(prepared))

	for _, d := range prepared {
		ruleID := d.Code
		if ruleID == "" {
			ruleID = "ELL0000"
		}
		if _, seen := ruleMap[ruleID]; !seen {
			if desc, ok := knownRuleDescriptions[ruleID]; ok {
				ruleMap[ruleID] = desc
			} else if d.Message != "" {
				ruleMap[ruleID] = d.Message
			} else {
				ruleMap[ruleID] = fmt.Sprintf("ELL diagnostic %s", ruleID)
			}
		}

		res := sarifResult{
			RuleID:  ruleID,
			Level:   sarifLevel(d.Severity),
			Message: sarifMessage{Text: d.Message},
		}

		if !d.Span.IsZero() {
			uri := filepath.ToSlash(d.Span.File)
			if uri == "" {
				uri = "<input>"
			}
			pl := sarifPhysicalLocation{
				ArtifactLocation: sarifArtifactLocation{URI: uri},
			}
			if d.Span.Start.Line > 0 {
				reg := &sarifRegion{
					StartLine: d.Span.Start.Line,
				}
				if d.Span.Start.Column > 0 {
					reg.StartColumn = d.Span.Start.Column
				}
				if d.Span.End.Line >= d.Span.Start.Line {
					reg.EndLine = d.Span.End.Line
					if d.Span.End.Column > 0 {
						// SARIF requires endColumn >= startColumn on same line.
						if d.Span.End.Line > d.Span.Start.Line || d.Span.End.Column >= d.Span.Start.Column {
							reg.EndColumn = d.Span.End.Column
						}
					}
				}
				pl.Region = reg
			}
			res.Locations = []sarifLocation{{PhysicalLocation: pl}}
		}

		if d.ProtoPath != "" || d.Hint != "" {
			props := make(map[string]string, 2)
			if d.ProtoPath != "" {
				props["protoPath"] = d.ProtoPath
			}
			if d.Hint != "" {
				props["hint"] = d.Hint
			}
			res.Properties = props
		}

		results = append(results, res)
	}

	ruleIDs := make([]string, 0, len(ruleMap))
	for id := range ruleMap {
		ruleIDs = append(ruleIDs, id)
	}
	sort.Strings(ruleIDs)

	rules := make([]sarifRule, 0, len(ruleIDs))
	for _, id := range ruleIDs {
		rules = append(rules, sarifRule{
			ID:               id,
			ShortDescription: sarifMessage{Text: ruleMap[id]},
		})
	}

	semVer := r.build.Version
	if semVer == "" {
		semVer = "0.1.0"
	}

	report := sarifReport{
		Schema:  sarifSchemaURL,
		Version: "2.1.0",
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:            "ell",
						SemanticVersion: semVer,
						Rules:           rules,
					},
				},
				Results: results,
			},
		},
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func sarifLevel(sev diag.Severity) string {
	switch sev {
	case diag.SeverityError:
		return "error"
	case diag.SeverityWarning:
		return "warning"
	default:
		return "note"
	}
}
