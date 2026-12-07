package protodocs

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// MarshalJSON encodes idx as compact deterministic JSON.
func MarshalJSON(idx *DocIndex) ([]byte, error) {
	if idx == nil {
		idx = NewDocIndex()
	}
	return json.Marshal(idx)
}

// MarshalGzip encodes idx as deterministic gzipped JSON (fixed header fields
// so identical DocIndex values always produce byte-identical output).
func MarshalGzip(idx *DocIndex) ([]byte, error) {
	raw, err := MarshalJSON(idx)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gw.Name = ""
	gw.Comment = ""
	gw.OS = 255
	if _, err := gw.Write(raw); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnmarshalJSON decodes a DocIndex from JSON bytes.
func UnmarshalJSON(data []byte) (*DocIndex, error) {
	var idx DocIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, err
	}
	if idx.Messages == nil {
		idx.Messages = make(map[string]*MessageDoc)
	}
	if idx.Enums == nil {
		idx.Enums = make(map[string]*EnumDoc)
	}
	return &idx, nil
}

// UnmarshalGzip decodes a DocIndex from gzipped JSON bytes.
func UnmarshalGzip(data []byte) (*DocIndex, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	raw, err := io.ReadAll(gr)
	if err != nil {
		return nil, err
	}
	return UnmarshalJSON(raw)
}

// ExtractFromDescriptorSetFile loads a binary FileDescriptorSet from disk and
// extracts its SourceCodeInfo docstrings into a DocIndex.
func ExtractFromDescriptorSetFile(path string, opts ExtractOptions) (*DocIndex, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read descriptor set %q: %w", path, err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		return nil, fmt.Errorf("unmarshal descriptor set %q: %w", path, err)
	}
	return ExtractFromDescriptorSet(&fds, opts)
}
