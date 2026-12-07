package syntax_test

import (
	"bytes"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func FuzzParseFormat(f *testing.F) {
	seeds := []string{
		"",
		"# comment only\n",
		"envoy_api = \"v3\"\n",
		"bootstrap {\n  node { id = \"a\" }\n}\n",
		"router {}\n",
		"x = [1, 2, 3]\n",
		"m = { a = 1, \"b-c\" = typed \"foo.Bar\" { x = 1MiB } }\n",
		"d = 1m30s\nd2 = -1.5s\nd3 = 250\u00b5s\n",
		"s = \"\"\"\n  hello\n  world\n  \"\"\"\n",
		"c = file(\"/etc/cert.pem\")\n",
		"// bad comment\n",
		"a = [1 2\n",
		"listener \"x\" {\n",
		"a = 0600\nb = 10kb\nc = -64KiB\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, src []byte) {
		file, diags := syntax.Parse("fuzz.ell", src)
		if file == nil {
			t.Fatal("Parse returned nil File")
		}

		// Lossless CST byte reconstruction must hold on EVERY input (valid or invalid).
		want := src
		if bytes.HasPrefix(want, []byte{0xEF, 0xBB, 0xBF}) {
			want = want[3:]
		}
		if got := file.ReconstructBytes(); !bytes.Equal(got, want) {
			t.Fatalf("lossless reconstruction failed:\nsrc=%q\ngot=%q", src, got)
		}

		// Diagnostic cap invariant.
		errCount := 0
		for _, d := range diags {
			if d.Severity == diag.SeverityError {
				errCount++
			}
		}
		if errCount > syntax.MaxDiagnostics {
			t.Fatalf("exceeded MaxDiagnostics: %d", errCount)
		}

		if diag.HasErrors(diags) {
			// FormatSource MUST return nil on any parse error.
			if out, _ := syntax.FormatSource("fuzz.ell", src); out != nil {
				t.Fatalf("FormatSource returned non-nil on error input: %q", src)
			}
			return
		}

		// Valid input: Format must re-parse cleanly with zero errors and be idempotent.
		out1 := syntax.Format(file)
		file2, diags2 := syntax.Parse("fuzz.fmt.ell", out1)
		if diag.HasErrors(diags2) {
			t.Fatalf("Format output failed re-parse:\norig=%q\nfmt1=%q\ndiags=%v", src, out1, diags2)
		}
		out2 := syntax.Format(file2)
		if !bytes.Equal(out1, out2) {
			t.Fatalf("Format not idempotent:\norig=%q\nfmt1=%q\nfmt2=%q", src, out1, out2)
		}
	})
}
