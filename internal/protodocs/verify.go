package protodocs

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// ParityOptions configures VerifyDescriptorParity.
type ParityOptions struct {
	// SkipInternalMetaDescriptors skips protobuf compiler meta-descriptors
	// (google/protobuf/descriptor.proto, google/protobuf/go_features.proto)
	// whose internal edition fields may evolve independently of Envoy xDS types.
	// Defaults to true when checking zero-value options via DefaultParityOptions().
	SkipInternalMetaDescriptors bool
}

// DefaultParityOptions returns the standard strict parity options used by
// cmd/gen-protodocs --verify-registry-match and unit tests.
func DefaultParityOptions() ParityOptions {
	return ParityOptions{SkipInternalMetaDescriptors: true}
}

func isInternalMetaProtoFile(filePath string) bool {
	return filePath == "google/protobuf/descriptor.proto" ||
		filePath == "google/protobuf/go_features.proto"
}

func isParityRequiredNamespace(fullName string) bool {
	return strings.HasPrefix(fullName, "envoy.") ||
		strings.HasPrefix(fullName, "xds.") ||
		strings.HasPrefix(fullName, "udpa.") ||
		strings.HasPrefix(fullName, "validate.") ||
		strings.HasPrefix(fullName, "cel.expr.") ||
		strings.HasPrefix(fullName, "grpc.") ||
		strings.HasPrefix(fullName, "google.protobuf.")
}

// VerifyDescriptorParity compares compiled protoreflect MessageDescriptors
// (e.g., from SchemaRegistry) against idx, returning a deterministically sorted
// list of mismatch descriptions. A non-empty slice indicates schema/commit skew
// between go.mod descriptors and upstream .proto sources.
func VerifyDescriptorParity(idx *DocIndex, msgs []protoreflect.MessageDescriptor, opts ParityOptions) []string {
	if idx == nil {
		return []string{"nil DocIndex"}
	}

	var errs []string
	checkedEnums := make(map[string]bool)

	checkEnum := func(ed protoreflect.EnumDescriptor) {
		if ed == nil {
			return
		}
		if opts.SkipInternalMetaDescriptors && ed.ParentFile() != nil && isInternalMetaProtoFile(ed.ParentFile().Path()) {
			return
		}
		enumName := string(ed.FullName())
		if !isParityRequiredNamespace(enumName) || checkedEnums[enumName] {
			return
		}
		checkedEnums[enumName] = true

		docEnum, ok := idx.Enums[enumName]
		if !ok || docEnum == nil {
			errs = append(errs, fmt.Sprintf("missing enum %s in protodocs", enumName))
			return
		}

		regVals := make(map[string]int32, ed.Values().Len())
		for i := 0; i < ed.Values().Len(); i++ {
			ev := ed.Values().Get(i)
			name := string(ev.Name())
			num := int32(ev.Number())
			regVals[name] = num
			dv, exists := docEnum.Values[name]
			if !exists || dv == nil {
				errs = append(errs, fmt.Sprintf("enum %s missing value %s (%d) in protodocs", enumName, name, num))
			} else if dv.Number != num {
				errs = append(errs, fmt.Sprintf("enum %s value %s number mismatch: protodocs=%d registry=%d", enumName, name, dv.Number, num))
			}
		}
		for name := range docEnum.Values {
			if _, exists := regVals[name]; !exists {
				errs = append(errs, fmt.Sprintf("enum %s has extra value %s in protodocs not present in registry", enumName, name))
			}
		}
	}

	for _, md := range msgs {
		if md == nil || md.IsMapEntry() {
			continue
		}
		if opts.SkipInternalMetaDescriptors && md.ParentFile() != nil && isInternalMetaProtoFile(md.ParentFile().Path()) {
			continue
		}
		fullName := string(md.FullName())
		if !isParityRequiredNamespace(fullName) {
			continue
		}

		docMsg, ok := idx.Messages[fullName]
		if !ok || docMsg == nil {
			errs = append(errs, fmt.Sprintf("missing message %s in protodocs", fullName))
			continue
		}

		regFields := make(map[string]bool, md.Fields().Len())
		for i := 0; i < md.Fields().Len(); i++ {
			fd := md.Fields().Get(i)
			fName := string(fd.Name())
			regFields[fName] = true
			if docMsg.Fields == nil || docMsg.Fields[fName] == nil {
				errs = append(errs, fmt.Sprintf("message %s missing field %s in protodocs", fullName, fName))
			}
			if fd.Kind() == protoreflect.EnumKind {
				checkEnum(fd.Enum())
			}
		}
		for fName := range docMsg.Fields {
			if !regFields[fName] {
				errs = append(errs, fmt.Sprintf("message %s has extra field %s in protodocs not present in registry", fullName, fName))
			}
		}
		for i := 0; i < md.Enums().Len(); i++ {
			checkEnum(md.Enums().Get(i))
		}
	}

	sort.Strings(errs)
	return errs
}
