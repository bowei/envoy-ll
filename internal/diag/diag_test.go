package diag

import (
	"encoding/json"
	"testing"
)

func TestSpanIsZero(t *testing.T) {
	if !(Span{}).IsZero() {
		t.Fatal("empty span should be zero")
	}
	if (Span{File: "a.ell"}).IsZero() {
		t.Fatal("span with file should not be zero")
	}
	if (Span{Start: Pos{Line: 1, Column: 1}}).IsZero() {
		t.Fatal("span with start pos should not be zero")
	}
}

func TestHasErrorsAndSort(t *testing.T) {
	diags := []Diagnostic{
		{Code: "W3001", Severity: SeverityWarning, Message: "warn", Span: Span{File: "b.ell", Start: Pos{Offset: 10}}},
		{Code: "E1001", Severity: SeverityError, Message: "err", Span: Span{File: "a.ell", Start: Pos{Offset: 5}}},
		{Code: "I2001", Severity: SeverityInfo, Message: "info", ProtoPath: "static_resources.clusters[0]"},
	}
	if !HasErrors(diags) {
		t.Fatal("expected HasErrors to be true")
	}
	if HasErrors(diags[:1]) {
		t.Fatal("expected HasErrors to be false for warning only")
	}
	Sort(diags)
	if diags[0].Code != "I2001" || diags[1].Code != "E1001" || diags[2].Code != "W3001" {
		t.Fatalf("unexpected sort order: %+v", diags)
	}
}

func TestIsValidCode(t *testing.T) {
	valid := []string{"E1001", "W2004", "I6002", "E4099"}
	for _, c := range valid {
		if !IsValidCode(c) {
			t.Errorf("expected %q to be valid", c)
		}
	}
	invalid := []string{"", "X1001", "E0001", "E7001", "E100", "E10001", "E10a1"}
	for _, c := range invalid {
		if IsValidCode(c) {
			t.Errorf("expected %q to be invalid", c)
		}
	}
}

func TestSeverityJSONAndHelpers(t *testing.T) {
	for _, sev := range []Severity{SeverityError, SeverityWarning, SeverityInfo} {
		b, err := json.Marshal(sev)
		if err != nil {
			t.Fatalf("Marshal(%v): %v", sev, err)
		}
		var got Severity
		if err := json.Unmarshal(b, &got); err != nil || got != sev {
			t.Fatalf("Unmarshal(%s) = %v, %v; want %v", b, got, err, sev)
		}
	}
	var numeric Severity
	if err := json.Unmarshal([]byte("2"), &numeric); err != nil || numeric != SeverityWarning {
		t.Fatalf("numeric Unmarshal = %v, %v; want SeverityWarning", numeric, err)
	}

	diags := []Diagnostic{
		Warningf("W3001", Span{}, "warn").WithHint("h").WithProtoPath("p"),
		Infof("I3001", Span{}, "info"),
	}
	if !HasWarnings(diags) || HasErrors(diags) {
		t.Fatalf("unexpected HasWarnings/HasErrors before PromoteWarnings")
	}
	if diags[0].Hint != "h" || diags[0].ProtoPath != "p" {
		t.Fatalf("WithHint/WithProtoPath failed: %+v", diags[0])
	}
	PromoteWarnings(diags)
	if HasWarnings(diags) || !HasErrors(diags) || diags[1].Severity != SeverityInfo {
		t.Fatalf("PromoteWarnings failed: %+v", diags)
	}
}
