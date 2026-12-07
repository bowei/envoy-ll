package equiv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// joinField appends a canonical snake_case field name to a proto path prefix.
func joinField(prefix, field string) string {
	if prefix == "" {
		return field
	}
	return prefix + "." + field
}

// joinIndex appends a repeated-element index suffix to a proto path.
func joinIndex(prefix string, idx int) string {
	return prefix + "[" + strconv.Itoa(idx) + "]"
}

// joinMapKey appends a canonical map-key suffix matching internal/schema
// ProtoPath formatting: ["escaped"] for strings, [404]/[true] for int/bool.
func joinMapKey(prefix string, keyKind protoreflect.Kind, key protoreflect.MapKey) string {
	return prefix + formatMapKeySuffix(keyKind, key)
}

func formatMapKeySuffix(keyKind protoreflect.Kind, key protoreflect.MapKey) string {
	switch keyKind {
	case protoreflect.StringKind:
		return "[" + encodeJSONString(key.String()) + "]"
	case protoreflect.BoolKind:
		return "[" + strconv.FormatBool(key.Bool()) + "]"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return "[" + strconv.FormatInt(key.Int(), 10) + "]"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "[" + strconv.FormatUint(key.Uint(), 10) + "]"
	default:
		return "[" + key.String() + "]"
	}
}

// joinJSONField appends a JSON object key to a display path. Keys containing
// path-special characters ('.', '[', ']', '"', whitespace, or empty) are
// bracket-quoted as ["<escaped>"].
func joinJSONField(prefix, key string) string {
	if needsQuotedJSONPathKey(key) {
		return prefix + "[" + encodeJSONString(key) + "]"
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

// encodeJSONString returns a JSON-quoted string matching internal/schema's
// writeJSONString (HTML escaping disabled).
func encodeJSONString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	return string(b)
}

// overlayPathStep parses canonical envelope-relative ProtoPath strings so
// unvisited UnregisteredAnyOverlays can be validated directly against their
// own envelope's Message (distinguishing genuinely orphaned overlays E6004 from
// valid overlays inside a subtree skipped due to a sibling diff).
type overlayPathStepKind uint8

const (
	ovStepField overlayPathStepKind = iota
	ovStepListIndex
	ovStepMapKey
)

type overlayPathStep struct {
	kind      overlayPathStepKind
	field     string
	listIndex int
	mapKeyRaw string
}

func parseOverlayPath(path string) ([]overlayPathStep, error) {
	if path == "" {
		return nil, nil
	}
	var steps []overlayPathStep
	i := 0
	n := len(path)
	for i < n {
		if len(steps) > 0 {
			if path[i] != '.' {
				return nil, fmt.Errorf("expected '.' at offset %d in %q", i, path)
			}
			i++
			if i >= n {
				return nil, fmt.Errorf("trailing '.' in %q", path)
			}
		}

		start := i
		for i < n && path[i] != '.' && path[i] != '[' {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("empty field segment at offset %d in %q", start, path)
		}
		steps = append(steps, overlayPathStep{
			kind:  ovStepField,
			field: path[start:i],
		})

		for i < n && path[i] == '[' {
			i++ // consume '['
			if i >= n {
				return nil, fmt.Errorf("unterminated '[' in %q", path)
			}
			if path[i] == '"' {
				strStart := i
				i++
				escaped := false
				closed := false
				for i < n {
					c := path[i]
					if escaped {
						escaped = false
						i++
						continue
					}
					if c == '\\' {
						escaped = true
						i++
						continue
					}
					if c == '"' {
						i++
						closed = true
						break
					}
					i++
				}
				if !closed || i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated quoted map key in %q", path)
				}
				var decoded string
				if err := json.Unmarshal([]byte(path[strStart:i]), &decoded); err != nil {
					return nil, fmt.Errorf("invalid JSON map key in %q: %w", path, err)
				}
				i++ // consume ']'
				steps = append(steps, overlayPathStep{
					kind:      ovStepMapKey,
					mapKeyRaw: decoded,
				})
			} else {
				litStart := i
				for i < n && path[i] != ']' {
					i++
				}
				if i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated '[' in %q", path)
				}
				lit := path[litStart:i]
				i++ // consume ']'
				if lit == "" {
					return nil, fmt.Errorf("empty bracket suffix in %q", path)
				}
				if idx, err := strconv.Atoi(lit); err == nil && idx >= 0 && !strings.HasPrefix(lit, "+") && !strings.HasPrefix(lit, "-") {
					steps = append(steps, overlayPathStep{
						kind:      ovStepListIndex,
						listIndex: idx,
						mapKeyRaw: lit,
					})
				} else {
					steps = append(steps, overlayPathStep{
						kind:      ovStepMapKey,
						mapKeyRaw: lit,
					})
				}
			}
		}
	}
	return steps, nil
}

func parseMapKeyFromString(kind protoreflect.Kind, raw string) (protoreflect.MapKey, error) {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw).MapKey(), nil
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfBool(b).MapKey(), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt32(int32(v)).MapKey(), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt64(v).MapKey(), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint32(uint32(v)).MapKey(), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint64(v).MapKey(), nil
	default:
		return protoreflect.MapKey{}, fmt.Errorf("unsupported map key kind %v", kind)
	}
}
