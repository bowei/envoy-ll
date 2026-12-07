package diag

import "testing"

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
