package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/schema"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func main() {
	var (
		listRegistryFiles bool
		descriptorSets    stringList
		sourcesFlags      stringList
		envoyVersion      string
		matchRegistry     bool
		outJSON           string
		outGzip           string
	)
	flag.BoolVar(&listRegistryFiles, "list-registry-files", false, "print all unique .proto file paths registered in SchemaRegistry, one per line")
	flag.Var(&descriptorSets, "descriptor-set", "input binary FileDescriptorSet .pb built with --include_source_info (repeatable)")
	flag.Var(&sourcesFlags, "source", "source metadata entry in key=value form (repeatable)")
	flag.StringVar(&envoyVersion, "envoy-version", "", "Envoy API version label (e.g., v1.40.0)")
	flag.BoolVar(&matchRegistry, "match-registry", false, "restrict output to .proto files registered in SchemaRegistry")
	flag.StringVar(&outJSON, "out-json", "", "write uncompressed JSON output to this path")
	flag.StringVar(&outGzip, "out-gzip", "", "write deterministic gzipped JSON output to this path")
	flag.Parse()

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
	if outJSON == "" && outGzip == "" {
		fmt.Fprintln(os.Stderr, "error: at least one of --out-json or --out-gzip is required")
		os.Exit(2)
	}

	sources := make(map[string]string)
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

	merged := protodocs.NewDocIndex()
	merged.EnvoyVersion = envoyVersion
	for k, v := range sources {
		merged.Sources[k] = v
	}

	for _, dsPath := range descriptorSets {
		part, err := protodocs.ExtractFromDescriptorSetFile(dsPath, protodocs.ExtractOptions{
			EnvoyVersion: envoyVersion,
			Sources:      sources,
			AllowedFiles: allowed,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		merged = merged.Merge(part)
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

	// Print summary stats and coverage against SchemaRegistry.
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

func registryProtoFiles() ([]string, error) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, ti := range reg.ListTypes("") {
		if ti.FilePath != "" {
			seen[ti.FilePath] = true
		}
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}
