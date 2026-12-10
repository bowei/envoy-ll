package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	stdinDisplayName   = "<stdin>"
	maxLocalInputBytes = 64 * 1024 * 1024 // 64 MiB safety cap for local files/stdin
)

type namedInput struct {
	path    string // Original CLI path ("" or "-" for stdin)
	name    string // Display filename for diagnostics ("<stdin>" or path)
	data    []byte
	isStdin bool
}

// readBounded reads up to limit bytes from r, rejecting larger inputs with E5010.
func readBounded(r io.Reader, limit int64, name string) ([]byte, *diag.Diagnostic) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to read %s: %v", name, err),
		}
		return nil, &d
	}
	if int64(len(data)) > limit {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("input %s exceeds safety size limit of %d MiB", name, limit/(1024*1024)),
			Hint:     "verify that you are passing an ELL or Envoy configuration file rather than a large binary stream",
		}
		return nil, &d
	}
	return data, nil
}

// readSingleInput reads one local file or stdin (when path == "" or "-").
func readSingleInput(path string, stdin io.Reader) (namedInput, *diag.Diagnostic) {
	if path == "" || path == "-" {
		data, d := readBounded(stdin, maxLocalInputBytes, stdinDisplayName)
		if d != nil {
			return namedInput{}, d
		}
		return namedInput{
			path:    path,
			name:    stdinDisplayName,
			data:    data,
			isStdin: true,
		}, nil
	}

	f, err := os.Open(path)
	if err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to open input file %q: %v", path, err),
		}
		return namedInput{}, &d
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to stat input file %q: %v", path, err),
		}
		return namedInput{}, &d
	}
	if fi.IsDir() {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("input path %q is a directory, not a file", path),
			Hint:     "pass explicit file paths",
		}
		return namedInput{}, &d
	}

	data, d := readBounded(f, maxLocalInputBytes, path)
	if d != nil {
		return namedInput{}, d
	}
	return namedInput{
		path:    path,
		name:    path,
		data:    data,
		isStdin: false,
	}, nil
}

// readMultiInputs reads zero (stdin) or more file arguments in argument order,
// rejecting duplicate "-" stdin markers with E5002.
func readMultiInputs(paths []string, stdin io.Reader) ([]namedInput, map[string][]byte, *diag.Diagnostic) {
	sources := make(map[string][]byte)
	if len(paths) == 0 {
		in, d := readSingleInput("-", stdin)
		if d != nil {
			return nil, sources, d
		}
		sources[in.name] = in.data
		return []namedInput{in}, sources, nil
	}

	stdinCount := 0
	for _, p := range paths {
		if p == "-" {
			stdinCount++
		}
	}
	if stdinCount > 1 {
		d := diag.Diagnostic{
			Code:     codeDuplicateStdin,
			Severity: diag.SeverityError,
			Message:  "stdin ('-') cannot be specified more than once",
			Hint:     "specify '-' at most once in the input file list",
		}
		return nil, sources, &d
	}

	inputs := make([]namedInput, 0, len(paths))
	for _, p := range paths {
		in, d := readSingleInput(p, stdin)
		if d != nil {
			return nil, sources, d
		}
		inputs = append(inputs, in)
		sources[in.name] = in.data
	}
	return inputs, sources, nil
}

// atomicWriteFile writes data to path atomically via a same-directory temp
// file + Chmod + Sync + Close + Rename, preserving existing file permissions
// and cleaning up on any failure path.
func atomicWriteFile(path string, data []byte, defaultPerm fs.FileMode) *diag.Diagnostic {
	perm := defaultPerm
	if perm == 0 {
		perm = 0o644
	}

	if fi, err := os.Stat(path); err == nil {
		if fi.IsDir() {
			d := diag.Diagnostic{
				Code:     codeLocalIO,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("cannot write output to %q: target is a directory", path),
			}
			return &d
		}
		perm = fi.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to stat output path %q: %v", path, err),
		}
		return &d
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".ell-tmp-*")
	if err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to create temporary file for %q: %v", path, err),
		}
		return &d
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to write output to %q: %v", path, err),
		}
		return &d
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to set permissions on %q: %v", path, err),
		}
		return &d
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to sync output file %q: %v", path, err),
		}
		return &d
	}
	if err := tmp.Close(); err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to close temporary file for %q: %v", path, err),
		}
		return &d
	}
	if err := os.Rename(tmpPath, path); err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to atomically rename output file to %q: %v", path, err),
		}
		return &d
	}

	success = true
	return nil
}

// writeOutput writes data to stdout when outPath is empty, or atomically to
// outPath otherwise.
func writeOutput(outPath string, data []byte, stdout io.Writer) *diag.Diagnostic {
	if outPath == "" {
		if _, err := stdout.Write(data); err != nil {
			d := diag.Diagnostic{
				Code:     codeLocalIO,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("failed to write output to stdout: %v", err),
			}
			return &d
		}
		return nil
	}
	return atomicWriteFile(outPath, data, 0o644)
}

// loadRegistry initializes a SchemaRegistry and loads any --descriptor-set
// protobuf FileDescriptorSet files, distinguishing unreadable files (E5008,
// exit 2) from corrupt/conflicting descriptors (E5009/E2xxx, exit 1).
func loadRegistry(descriptorSetPaths []string) (*schema.SchemaRegistry, []diag.Diagnostic) {
	reg, _, diags := loadRegistryWithDescriptors(descriptorSetPaths)
	return reg, diags
}

// loadRegistryWithDescriptors is like loadRegistry but also returns the parsed
// FileDescriptorSets so callers (such as ell diff --html) can extract proto
// docs without reading or unmarshaling descriptor files a second time.
func loadRegistryWithDescriptors(descriptorSetPaths []string) (*schema.SchemaRegistry, []*descriptorpb.FileDescriptorSet, []diag.Diagnostic) {
	fdsList := make([]*descriptorpb.FileDescriptorSet, 0, len(descriptorSetPaths))
	for _, p := range descriptorSetPaths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, []diag.Diagnostic{{
				Code:     codeDescriptorRead,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("failed to read --descriptor-set file %q: %v", p, err),
				Hint:     "verify the descriptor set file path exists and is readable",
			}}
		}
		var fds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(raw, &fds); err != nil {
			return nil, nil, []diag.Diagnostic{{
				Code:     codeDescriptorParse,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("failed to parse --descriptor-set file %q as protobuf FileDescriptorSet: %v", p, err),
				Hint:     "generate descriptor sets with 'protoc --include_imports --descriptor_set_out=<file.pb> ...'",
			}}
		}
		fdsList = append(fdsList, &fds)
	}

	reg, err := schema.NewRegistry(schema.RegistryOptions{
		AdditionalFiles: fdsList,
	})
	if err != nil {
		var se *schema.SchemaError
		if errors.As(err, &se) {
			return nil, nil, []diag.Diagnostic{se.Diagnostic}
		}
		return nil, nil, []diag.Diagnostic{{
			Code:     codeDescriptorParse,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to initialize schema registry: %v", err),
		}}
	}
	return reg, fdsList, nil
}
