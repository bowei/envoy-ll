package equiv

import (
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func joinField(prefix, field string) string {
	return schema.JoinProtoField(prefix, field)
}

func joinIndex(prefix string, idx int) string {
	return schema.JoinProtoIndex(prefix, idx)
}

func joinMapKey(prefix string, keyKind protoreflect.Kind, key protoreflect.MapKey) string {
	return prefix + schema.FormatReflectMapKeySuffix(keyKind, key)
}

// joinJSONField appends a JSON object key to a display path. Keys containing
// path-special characters ('.', '[', ']', '"', whitespace, or empty) are
// bracket-quoted as ["<escaped>"].
func joinJSONField(prefix, key string) string {
	if needsQuotedJSONPathKey(key) {
		return prefix + "[" + schema.EncodeJSONString(key) + "]"
	}
	return joinField(prefix, key)
}

func needsQuotedJSONPathKey(key string) bool {
	if key == "" {
		return true
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '.' || c == '[' || c == ']' || c == '"' || c == '\\' || c <= ' ' {
			return true
		}
	}
	return false
}

func encodeJSONString(s string) string {
	return schema.EncodeJSONString(s)
}
