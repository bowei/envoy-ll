package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func printSchemaUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell schema list [prefix] [--descriptor-set pb]... [--json]
  ell schema describe <type_name_or_url> [--descriptor-set pb]... [--json]

Introspect built-in Envoy xDS v3 schemas and dynamically loaded --descriptor-set types.

Flags:
  --descriptor-set <pb>   Additional FileDescriptorSet .pb file (repeatable)
  --json                  Emit structured JSON output to stdout
  --diag-format <fmt>     Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>          ANSI color mode: auto, always, never (default: auto)
  -h, --help              Show help
`)
}

func runSchema(_ context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	var (
		descriptorSets stringSliceFlag
		jsonOut        bool
	)
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&jsonOut, "json", false, "emit structured JSON output")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printSchemaUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell schema --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if len(positionals) == 0 {
		return finishOutcome(usageErrorOutcome(
			"ell schema requires a subcommand: 'list' or 'describe'",
			"usage: ell schema list [prefix]  |  ell schema describe <type_name_or_url>",
		), ioCfg, gopts)
	}

	action := positionals[0]
	rest := positionals[1:]

	switch action {
	case "list":
		if len(rest) > 1 {
			return finishOutcome(usageErrorOutcome(
				fmt.Sprintf("ell schema list accepts at most one prefix argument, got %d", len(rest)),
				"usage: ell schema list [prefix]",
			), ioCfg, gopts)
		}
		reg, regDiags := loadRegistry(descriptorSets)
		if len(regDiags) > 0 {
			return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
		}
		prefix := ""
		if len(rest) == 1 {
			prefix = rest[0]
		}
		return runSchemaList(reg, prefix, jsonOut, ioCfg, gopts)

	case "describe":
		if len(rest) != 1 {
			return finishOutcome(usageErrorOutcome(
				"ell schema describe requires exactly one <type_name_or_url> argument",
				"usage: ell schema describe <type_name_or_url>",
			), ioCfg, gopts)
		}
		reg, regDiags := loadRegistry(descriptorSets)
		if len(regDiags) > 0 {
			return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
		}
		return runSchemaDescribe(reg, rest[0], jsonOut, ioCfg, gopts)

	default:
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("unknown schema subcommand %q", action),
			"expected 'list' or 'describe'",
		), ioCfg, gopts)
	}
}

type schemaListJSONEntry struct {
	FullName   string   `json:"full_name"`
	TypeURL    string   `json:"type_url"`
	Tier       string   `json:"tier"`
	ShortNames []string `json:"short_names,omitempty"`
	FilePath   string   `json:"file_path,omitempty"`
}

func runSchemaList(reg *schema.SchemaRegistry, prefix string, jsonOut bool, ioCfg IO, gopts globalOpts) int {
	types := reg.ListTypes(prefix)
	if jsonOut {
		entries := make([]schemaListJSONEntry, 0, len(types))
		for _, t := range types {
			entries = append(entries, schemaListJSONEntry{
				FullName:   t.FullName,
				TypeURL:    t.TypeURL,
				Tier:       t.Tier.String(),
				ShortNames: t.ShortNames,
				FilePath:   t.FilePath,
			})
		}
		data, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return finishOutcome(runOutcome{
				diags:    []diag.Diagnostic{{Code: CodeLocalIO, Severity: diag.SeverityError, Message: err.Error()}},
				usageErr: true,
			}, ioCfg, gopts)
		}
		data = append(data, '\n')
		_, _ = ioCfg.Stdout.Write(data)
		return finishOutcome(runOutcome{}, ioCfg, gopts)
	}

	tw := tabwriter.NewWriter(ioCfg.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "FULL NAME\tTIER\tSHORT NAMES")
	for _, t := range types {
		shorts := "-"
		if len(t.ShortNames) > 0 {
			shorts = strings.Join(t.ShortNames, ", ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", t.FullName, t.Tier.String(), shorts)
	}
	_ = tw.Flush()
	return finishOutcome(runOutcome{}, ioCfg, gopts)
}

type schemaOneofJSON struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields"`
}

type schemaFieldJSON struct {
	Name        string   `json:"name"`
	Number      int32    `json:"number"`
	Type        string   `json:"type"`
	Oneof       string   `json:"oneof,omitempty"`
	Wrapper     bool     `json:"wrapper,omitempty"`
	ByteSize    bool     `json:"byte_size_eligible,omitempty"`
	EnumValues  []string `json:"enum_values,omitempty"`
	Annotations []string `json:"annotations,omitempty"`
}

type schemaDescribeJSON struct {
	FullName            string            `json:"full_name"`
	TypeURL             string            `json:"type_url"`
	Tier                string            `json:"tier"`
	TierLabel           string            `json:"tier_label"`
	ShortNames          []string          `json:"short_names,omitempty"`
	CanonicalFilterName string            `json:"canonical_filter_name,omitempty"`
	FilePath            string            `json:"file_path,omitempty"`
	Oneofs              []schemaOneofJSON `json:"oneofs,omitempty"`
	Fields              []schemaFieldJSON `json:"fields"`
	ELLSkeleton         string            `json:"ell_skeleton"`
}

func runSchemaDescribe(reg *schema.SchemaRegistry, target string, jsonOut bool, ioCfg IO, gopts globalOpts) int {
	md, info, ok := reg.DescribeType(target)
	if !ok {
		if url, foundShort := reg.TypeURLForShortName(target); foundShort {
			md, info, ok = reg.DescribeType(url)
		}
	}
	if !ok {
		d := diag.Diagnostic{
			Code:     CodeSchemaNotFound,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("Envoy xDS v3 type %q not found in schema registry", target),
			Hint:     "run 'ell schema list' to browse built-in types or pass --descriptor-set <file.pb> for custom extensions",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}}, ioCfg, gopts)
	}

	canonFilter, _ := reg.CanonicalFilterName(info.TypeURL)
	oneofs := collectSchemaOneofs(md)
	fields := collectSchemaFields(md, reg)
	skeleton := buildELLSkeleton(info.FullName, md, reg)

	if jsonOut {
		payload := schemaDescribeJSON{
			FullName:            info.FullName,
			TypeURL:             info.TypeURL,
			Tier:                info.Tier.String(),
			TierLabel:           tierDisplayLabel(info.Tier),
			ShortNames:          info.ShortNames,
			CanonicalFilterName: canonFilter,
			FilePath:            info.FilePath,
			Oneofs:              oneofs,
			Fields:              fields,
			ELLSkeleton:         skeleton,
		}
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return finishOutcome(runOutcome{
				diags:    []diag.Diagnostic{{Code: CodeLocalIO, Severity: diag.SeverityError, Message: err.Error()}},
				usageErr: true,
			}, ioCfg, gopts)
		}
		data = append(data, '\n')
		_, _ = ioCfg.Stdout.Write(data)
		return finishOutcome(runOutcome{}, ioCfg, gopts)
	}

	w := ioCfg.Stdout
	fmt.Fprintf(w, "Type:       %s\n", info.FullName)
	fmt.Fprintf(w, "Type URL:   %s\n", info.TypeURL)
	fmt.Fprintf(w, "Tier:       %s\n", tierDisplayLabel(info.Tier))
	if len(info.ShortNames) > 0 {
		fmt.Fprintf(w, "Short Name: %s\n", strings.Join(info.ShortNames, ", "))
	}
	if canonFilter != "" {
		fmt.Fprintf(w, "Filter:     %s\n", canonFilter)
	}
	if info.FilePath != "" {
		fmt.Fprintf(w, "Proto File: %s\n", info.FilePath)
	}

	if len(oneofs) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Oneofs:")
		for _, oo := range oneofs {
			fmt.Fprintf(w, "  %s: %s\n", oo.Name, strings.Join(oo.Fields, " | "))
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "Fields:")
	if len(fields) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		for _, f := range fields {
			ann := ""
			if len(f.Annotations) > 0 {
				ann = "(" + strings.Join(f.Annotations, ", ") + ")"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", f.Name, f.Type, ann)
		}
		_ = tw.Flush()
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "ELL Skeleton:")
	for _, line := range strings.Split(skeleton, "\n") {
		fmt.Fprintf(w, "  %s\n", line)
	}

	return finishOutcome(runOutcome{}, ioCfg, gopts)
}

func tierDisplayLabel(t schema.SupportTier) string {
	switch t {
	case schema.Tier1Sugared:
		return "Tier-1 (First-Class Sugar)"
	case schema.Tier2SchemaDriven:
		return "Tier-2 (Schema-Driven)"
	default:
		return "Tier-3 (Opaque)"
	}
}

func collectSchemaOneofs(md protoreflect.MessageDescriptor) []schemaOneofJSON {
	oos := md.Oneofs()
	var out []schemaOneofJSON
	for i := 0; i < oos.Len(); i++ {
		oo := oos.Get(i)
		if oo.IsSynthetic() {
			continue
		}
		flds := oo.Fields()
		names := make([]string, flds.Len())
		for j := 0; j < flds.Len(); j++ {
			names[j] = string(flds.Get(j).Name())
		}
		out = append(out, schemaOneofJSON{
			Name:   string(oo.Name()),
			Fields: names,
		})
	}
	return out
}

func collectSchemaFields(md protoreflect.MessageDescriptor, reg *schema.SchemaRegistry) []schemaFieldJSON {
	flds := md.Fields()
	out := make([]schemaFieldJSON, 0, flds.Len())
	for i := 0; i < flds.Len(); i++ {
		fd := flds.Get(i)
		sf := schemaFieldJSON{
			Name:   string(fd.Name()),
			Number: int32(fd.Number()),
			Type:   formatFieldProtoType(fd),
		}

		var ann []string
		if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
			sf.Oneof = string(oo.Name())
			ann = append(ann, fmt.Sprintf("oneof %s", oo.Name()))
		}
		if isWrapperField(fd) {
			sf.Wrapper = true
			ann = append(ann, "optional wrapper")
		} else if fd.HasOptionalKeyword() {
			ann = append(ann, "optional")
		}
		if reg.IsByteSizeField(fd) {
			sf.ByteSize = true
			ann = append(ann, "byte-size unit eligible")
		}
		if fd.Kind() == protoreflect.EnumKind && !fd.IsMap() {
			ev := fd.Enum().Values()
			vals := make([]string, 0, ev.Len())
			for j := 0; j < ev.Len(); j++ {
				vals = append(vals, string(ev.Get(j).Name()))
			}
			sf.EnumValues = vals
			if len(vals) <= 6 {
				ann = append(ann, "values: "+strings.Join(vals, "|"))
			} else {
				ann = append(ann, fmt.Sprintf("values: %s|... (%d total)", strings.Join(vals[:5], "|"), len(vals)))
			}
		}
		sf.Annotations = ann
		out = append(out, sf)
	}
	return out
}

func formatFieldProtoType(fd protoreflect.FieldDescriptor) string {
	if fd.IsMap() {
		return fmt.Sprintf("map<%s, %s>", formatSingularProtoType(fd.MapKey()), formatSingularProtoType(fd.MapValue()))
	}
	base := formatSingularProtoType(fd)
	if fd.IsList() {
		return "repeated " + base
	}
	return base
}

func formatSingularProtoType(fd protoreflect.FieldDescriptor) string {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return string(fd.Message().FullName())
	case protoreflect.EnumKind:
		return string(fd.Enum().FullName())
	default:
		return fd.Kind().String()
	}
}

func isWrapperField(fd protoreflect.FieldDescriptor) bool {
	if fd.IsList() || fd.IsMap() || fd.Kind() != protoreflect.MessageKind {
		return false
	}
	switch fd.Message().FullName() {
	case "google.protobuf.BoolValue",
		"google.protobuf.Int32Value",
		"google.protobuf.Int64Value",
		"google.protobuf.UInt32Value",
		"google.protobuf.UInt64Value",
		"google.protobuf.FloatValue",
		"google.protobuf.DoubleValue",
		"google.protobuf.StringValue",
		"google.protobuf.BytesValue":
		return true
	default:
		return false
	}
}

func buildELLSkeleton(fullName string, md protoreflect.MessageDescriptor, reg *schema.SchemaRegistry) string {
	flds := md.Fields()
	if flds.Len() == 0 {
		return fmt.Sprintf("typed %q {}", fullName)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "typed %q {\n", fullName)
	seenOneof := make(map[protoreflect.Name]bool)
	emitted := 0
	const maxSkeletonFields = 10

	for i := 0; i < flds.Len(); i++ {
		if emitted >= maxSkeletonFields {
			fmt.Fprintf(&b, "  # ... (%d more field(s))\n", flds.Len()-i)
			break
		}
		fd := flds.Get(i)
		if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
			if seenOneof[oo.Name()] {
				continue
			}
			seenOneof[oo.Name()] = true
		}
		fmt.Fprintf(&b, "  %s = %s\n", fd.Name(), sampleELLValue(fd, reg))
		emitted++
	}
	b.WriteString("}")
	return b.String()
}

func sampleELLValue(fd protoreflect.FieldDescriptor, reg *schema.SchemaRegistry) string {
	if fd.IsMap() {
		return "{}"
	}
	if fd.IsList() {
		return "[]"
	}
	if reg.IsByteSizeField(fd) {
		return "1MiB"
	}
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return "false"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "0"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return "0.0"
	case protoreflect.StringKind, protoreflect.BytesKind:
		return `""`
	case protoreflect.EnumKind:
		if fd.Enum().Values().Len() > 0 {
			return string(fd.Enum().Values().Get(0).Name())
		}
		return "0"
	case protoreflect.MessageKind:
		switch fd.Message().FullName() {
		case "google.protobuf.Duration":
			return "5s"
		case "google.protobuf.BoolValue":
			return "false"
		case "google.protobuf.UInt32Value", "google.protobuf.UInt64Value",
			"google.protobuf.Int32Value", "google.protobuf.Int64Value":
			return "0"
		case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
			return "0.0"
		case "google.protobuf.StringValue", "google.protobuf.BytesValue":
			return `""`
		case "google.protobuf.Any":
			return `typed "<type_name>" {}`
		default:
			return "{}"
		}
	default:
		return "{}"
	}
}
