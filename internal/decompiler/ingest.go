package decompiler

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
)

func resolveRegistry(reg *schema.SchemaRegistry) (*schema.SchemaRegistry, *diag.Diagnostic) {
	if reg != nil {
		return reg, nil
	}
	r, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		d := diagErr(CodeRegistryInitFailed, "", "", "failed to initialize default SchemaRegistry: %v", err)
		return nil, &d
	}
	return r, nil
}

func normalizeWireFormat(f schema.WireFormat) (schema.WireFormat, *diag.Diagnostic) {
	if f == "" {
		return schema.FormatAuto, nil
	}
	parsed, err := schema.ParseWireFormat(string(f))
	if err != nil {
		d := diagErr(
			CodeUnsupportedWireFormat,
			"",
			"supported formats: auto, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump",
			"unsupported wire format %q", f,
		)
		return "", &d
	}
	return parsed, nil
}

func validateEnvelopes(msgs []*schema.XDSMessage) []diag.Diagnostic {
	var diags []diag.Diagnostic
	for i, env := range msgs {
		if env == nil {
			diags = append(diags, diagErr(CodeNilEnvelope, fmt.Sprintf("envelopes[%d]", i), "", "nil *schema.XDSMessage at index %d", i))
			continue
		}
		if env.Message == nil {
			diags = append(diags, diagErr(CodeNilEnvelope, fmt.Sprintf("envelopes[%d]", i), "", "nil Message in *schema.XDSMessage at index %d", i))
		}
	}
	return diags
}

func inferFormatFromEnvelopes(msgs []*schema.XDSMessage) schema.WireFormat {
	for _, env := range msgs {
		if env == nil || env.Message == nil {
			continue
		}
		if _, ok := env.Message.(*adminv3.ConfigDump); ok {
			return schema.FormatConfigDump
		}
		if string(env.Message.ProtoReflect().Descriptor().FullName()) == "envoy.admin.v3.ConfigDump" {
			return schema.FormatConfigDump
		}
	}
	if len(msgs) == 1 && msgs[0] != nil && msgs[0].Message != nil {
		if _, ok := msgs[0].Message.(*bootstrapv3.Bootstrap); ok {
			return schema.FormatBootstrapYAML
		}
		if string(msgs[0].Message.ProtoReflect().Descriptor().FullName()) == "envoy.config.bootstrap.v3.Bootstrap" {
			return schema.FormatBootstrapYAML
		}
	}
	return schema.FormatResourceYAML
}

// ingestWire executes Stage 1: wire decoding via schema.DecodeWire, translating
// top-level format/empty errors into Component 4 codes while forwarding Component 2
// diagnostics cleanly (deduplicating W2003 against Stage 3's W4003).
func ingestWire(
	ctx context.Context,
	input []byte,
	format schema.WireFormat,
	reg *schema.SchemaRegistry,
	opts DecompileOptions,
) ([]*schema.XDSMessage, schema.WireFormat, []diag.Diagnostic) {
	if err := ctx.Err(); err != nil {
		return nil, "", []diag.Diagnostic{diagErr(CodeContextCanceled, "", "", "decompilation canceled during wire ingestion: %v", err)}
	}

	// Detect empty input upfront so E4010 is always emitted cleanly.
	trimmed := bytes.TrimPrefix(input, []byte{0xef, 0xbb, 0xbf})
	if len(bytes.TrimSpace(trimmed)) == 0 {
		return nil, "", []diag.Diagnostic{diagErr(CodeEmptyInput, "", "provide a valid Envoy xDS YAML or JSON document", "empty input payload")}
	}

	decodeOpts := schema.DecodeOptions{
		IncludeStatic:  opts.IncludeStatic,
		IncludeDynamic: opts.IncludeDynamic,
	}
	envs, detectedFmt, wireDiags := schema.DecodeWire(input, format, reg, decodeOpts)

	var diags []diag.Diagnostic
	hasErr := false
	for _, d := range wireDiags {
		if d.Severity == diag.SeverityError {
			hasErr = true
			if format == schema.FormatAuto && d.Code == "E2013" {
				if strings.Contains(strings.ToLower(d.Message), "empty") || strings.Contains(strings.ToLower(d.Message), "no yaml/json documents") {
					diags = append(diags, diagErr(CodeEmptyInput, d.ProtoPath, d.Hint, "%s", d.Message))
				} else {
					diags = append(diags, diagErr(
						CodeAmbiguousAutoFormat,
						d.ProtoPath,
						"specify --from <bootstrap-yaml|bootstrap-json|resource-yaml|resource-json|xds-snapshot-yaml|xds-snapshot-json|config-dump>",
						"%s", d.Message,
					))
				}
				continue
			}
			if d.Code == "E2017" {
				diags = append(diags, diagErr(CodeMalformedConfigDump, d.ProtoPath, d.Hint, "%s", d.Message))
				continue
			}
			// Forward Component 2 wire error diagnostics verbatim.
			diags = append(diags, d)
			continue
		}

		// Suppress W2003 because Stage 3 emits W4003 (or E4099 if unconsumed)
		// for each UnregisteredAnyOverlay, preventing duplicate warnings.
		if d.Code == "W2003" {
			continue
		}
		diags = append(diags, d)
	}

	if hasErr {
		return nil, detectedFmt, diags
	}
	return envs, detectedFmt, diags
}
