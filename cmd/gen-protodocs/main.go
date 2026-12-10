package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/envoy-little-lang/ell/internal/envoyver/pinning"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/protodocs/schemadiff"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func main() {
	var (
		listRegistryFiles   bool
		manifestPath        string
		descriptorSets      stringList
		sourcesFlags        stringList
		envoyVersion        string
		envoyReleaseVersion string
		envoyDocsVersion    string
		matchRegistry       bool
		verifyRegistryMatch bool
		outJSON             string
		outGzip             string
		diffFrom            string
		diffTo              string
	)
	flag.BoolVar(&listRegistryFiles, "list-registry-files", false, "print all unique .proto file paths registered in SchemaRegistry, one per line")
	flag.StringVar(&manifestPath, "manifest", "", "optional path to build/envoy-version.env to populate version and source metadata")
	flag.Var(&descriptorSets, "descriptor-set", "input binary FileDescriptorSet .pb built with --include_source_info (repeatable)")
	flag.Var(&sourcesFlags, "source", "source metadata entry in key=value form (repeatable)")
	flag.StringVar(&envoyVersion, "envoy-version", "", "go-control-plane/envoy module version label (e.g., v1.40.0)")
	flag.StringVar(&envoyReleaseVersion, "envoy-release-version", "", "pinned Envoy proxy release version label (e.g., v1.40.0)")
	flag.StringVar(&envoyDocsVersion, "envoy-docs-version", "", "Envoy docs URL version segment (e.g., v1.40.0)")
	flag.BoolVar(&matchRegistry, "match-registry", false, "restrict output to .proto files registered in SchemaRegistry")
	flag.BoolVar(&verifyRegistryMatch, "verify-registry-match", false, "fail if extracted messages, fields, or enum values diverge from SchemaRegistry")
	flag.StringVar(&outJSON, "out-json", "", "write uncompressed JSON output to this path")
	flag.StringVar(&outGzip, "out-gzip", "", "write deterministic gzipped JSON output to this path")
	flag.StringVar(&diffFrom, "diff-from", "", "generate a Markdown schema upgrade report comparing this old .json.gz against --diff-to (or bundled docs)")
	flag.StringVar(&diffTo, "diff-to", "", "new .json.gz path for --diff-from (defaults to internal/protodocs/envoy_v3_docs.json.gz)")
	flag.Parse()

	if diffFrom != "" {
		if err := runSchemaDiff(diffFrom, diffTo); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if listRegistryFiles {
		files, err := registryProtoFiles()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		for _, f := range files {
			fmt.Println(f)
		}
		return
	}

	if len(descriptorSets) == 0 {
		fmt.Fprintln(os.Stderr, "error: at least one --descriptor-set is required")
		os.Exit(2)
	}
	if outJSON == "" && outGzip == "" && !verifyRegistryMatch {
		fmt.Fprintln(os.Stderr, "error: at least one of --out-json, --out-gzip, or --verify-registry-match is required")
		os.Exit(2)
	}

	sources := make(map[string]string)
	if manifestPath != "" {
		m, err := pinning.ParseEnvFile(manifestPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if envoyVersion == "" {
			envoyVersion = m.GoControlPlaneEnvoyVersion
		}
		if envoyReleaseVersion == "" {
			envoyReleaseVersion = m.EnvoyReleaseVersion
		}
		if envoyDocsVersion == "" {
			envoyDocsVersion = m.EnvoyDocsVersion
		}
		sources["envoy"] = m.EnvoyProtoCommit
		sources["xds"] = m.CNCFXDSCommit
		sources["googleapis"] = m.GoogleapisProtoCommit
		sources["grpc"] = m.GRPCProtoCommit
		sources["pgv"] = m.PGVVersion
		sources["cel"] = m.CELExprVersion
		sources["protoc"] = m.ProtocVersion
	}
	for _, entry := range sourcesFlags {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(k) == "" {
			fmt.Fprintf(os.Stderr, "error: invalid --source %q (expected key=value)\n", entry)
			os.Exit(2)
		}
		sources[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	var allowed map[string]bool
	if matchRegistry {
		files, err := registryProtoFiles()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		allowed = make(map[string]bool, len(files))
		for _, f := range files {
			allowed[f] = true
		}
	}

	var merged *protodocs.DocIndex
	for _, dsPath := range descriptorSets {
		part, err := protodocs.ExtractFromDescriptorSetFile(dsPath, protodocs.ExtractOptions{
			EnvoyVersion:        envoyVersion,
			EnvoyReleaseVersion: envoyReleaseVersion,
			EnvoyDocsVersion:    envoyDocsVersion,
			Sources:             sources,
			AllowedFiles:        allowed,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if merged == nil {
			merged = part
		} else {
			merged = merged.Merge(part)
		}
	}

	if verifyRegistryMatch {
		mds, err := registryMessageDescriptors()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error loading SchemaRegistry descriptors: %v\n", err)
			os.Exit(1)
		}
		mismatches := protodocs.VerifyDescriptorParity(merged, mds)
		if len(mismatches) > 0 {
			fmt.Fprintf(os.Stderr, "error: protodocs/SchemaRegistry parity check failed with %d mismatch(es) (check ENVOY_PROTO_COMMIT and transitive commits in build/envoy-version.env):\n", len(mismatches))
			limit := len(mismatches)
			if limit > 30 {
				limit = 30
			}
			for _, mm := range mismatches[:limit] {
				fmt.Fprintf(os.Stderr, "  - %s\n", mm)
			}
			if len(mismatches) > limit {
				fmt.Fprintf(os.Stderr, "  ... and %d more\n", len(mismatches)-limit)
			}
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "verified 1:1 message, field, and enum parity against SchemaRegistry (%d descriptors)\n", len(mds))
	}

	if outJSON != "" {
		raw, err := protodocs.MarshalJSON(merged)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error marshaling JSON: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(outJSON, raw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error writing %s: %v\n", outJSON, err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "wrote %s (%d bytes)\n", outJSON, len(raw))
	}

	if outGzip != "" {
		gz, err := protodocs.MarshalGzip(merged)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error marshaling gzipped JSON: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(outGzip, gz, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error writing %s: %v\n", outGzip, err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "wrote %s (%d bytes)\n", outGzip, len(gz))
	}

	// Print summary stats.
	nonEmptyMsgs := 0
	totalFields := 0
	nonEmptyFields := 0
	for _, m := range merged.Messages {
		if m.Doc != "" {
			nonEmptyMsgs++
		}
		for _, f := range m.Fields {
			totalFields++
			if f.Doc != "" {
				nonEmptyFields++
			}
		}
	}
	fmt.Fprintf(os.Stderr, "extracted %d messages (%d documented), %d fields (%d documented), %d enums\n",
		len(merged.Messages), nonEmptyMsgs, totalFields, nonEmptyFields, len(merged.Enums))
}

func runSchemaDiff(fromPath, toPath string) error {
	oldBytes, err := os.ReadFile(fromPath)
	if err != nil {
		return fmt.Errorf("read --diff-from %q: %w", fromPath, err)
	}
	oldIdx, err := protodocs.UnmarshalGzip(oldBytes)
	if err != nil {
		return fmt.Errorf("unmarshal --diff-from %q: %w", fromPath, err)
	}

	var newIdx *protodocs.DocIndex
	if toPath == "" {
		newIdx, err = protodocs.Bundled()
		if err != nil {
			return fmt.Errorf("load bundled protodocs: %w", err)
		}
	} else {
		newBytes, err := os.ReadFile(toPath)
		if err != nil {
			return fmt.Errorf("read --diff-to %q: %w", toPath, err)
		}
		newIdx, err = protodocs.UnmarshalGzip(newBytes)
		if err != nil {
			return fmt.Errorf("unmarshal --diff-to %q: %w", toPath, err)
		}
	}

	tier1 := make(map[string]bool)
	for _, name := range schema.Tier1FullNames() {
		tier1[name] = true
	}
	diff := schemadiff.DiffDocIndex(oldIdx, newIdx, schemadiff.DiffOptions{
		Tier1Messages:     tier1,
		ReservedTier1Keys: schema.ReservedTier1Keys(),
	})
	fmt.Print(diff.FormatMarkdown())
	return nil
}

func registryProtoFiles() ([]string, error) {
	reg, err := schema.DefaultRegistry()
	if err != nil {
		return nil, err
	}
	return reg.ListFilePaths(), nil
}

func registryMessageDescriptors() ([]protoreflect.MessageDescriptor, error) {
	reg, err := schema.DefaultRegistry()
	if err != nil {
		return nil, err
	}
	types := reg.ListTypes("")
	out := make([]protoreflect.MessageDescriptor, 0, len(types))
	for _, ti := range types {
		if md, _, ok := reg.DescribeType(ti.FullName); ok && md != nil {
			out = append(out, md)
		}
	}
	return out, nil
}
