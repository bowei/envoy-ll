package protodocs

import (
	_ "embed"
	"sync"
)

//go:embed envoy_v3_docs.json.gz
var bundledDocsGzip []byte

var (
	bundledOnce sync.Once
	bundledIdx  *DocIndex
	bundledErr  error
)

// Bundled returns the lazily decompressed bundled Envoy/xDS/WKT docstring
// index. It is safe for concurrent read-only use and incurs zero startup cost
// until first called.
func Bundled() (*DocIndex, error) {
	bundledOnce.Do(func() {
		bundledIdx, bundledErr = UnmarshalGzip(bundledDocsGzip)
	})
	return bundledIdx, bundledErr
}
