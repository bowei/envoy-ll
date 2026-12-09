package protodocs

import (
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// ExtractOptions controls how ExtractFromDescriptorSet populates a DocIndex.
type ExtractOptions struct {
	EnvoyVersion        string
	EnvoyReleaseVersion string
	EnvoyDocsVersion    string
	Sources             map[string]string
	// AllowedFiles, when non-empty, restricts extraction to FileDescriptorProto
	// entries whose Name is present in AllowedFiles.
	AllowedFiles map[string]bool
}

// ExtractFromDescriptorSet extracts message, field, oneof, enum, and enum-value
// docstrings from a FileDescriptorSet built with protoc --include_source_info.
func ExtractFromDescriptorSet(fds *descriptorpb.FileDescriptorSet, opts ExtractOptions) (*DocIndex, error) {
	if fds == nil {
		return nil, fmt.Errorf("nil FileDescriptorSet")
	}
	idx := NewDocIndex()
	idx.EnvoyVersion = opts.EnvoyVersion
	idx.EnvoyReleaseVersion = opts.EnvoyReleaseVersion
	idx.EnvoyDocsVersion = opts.EnvoyDocsVersion
	for k, v := range opts.Sources {
		idx.Sources[k] = v
	}

	for _, fdp := range fds.GetFile() {
		if fdp == nil {
			continue
		}
		fileName := fdp.GetName()
		if len(opts.AllowedFiles) > 0 && !opts.AllowedFiles[fileName] {
			continue
		}
		extractFile(idx, fdp)
	}
	return idx, nil
}

type locationIndex map[string]*descriptorpb.SourceCodeInfo_Location

func buildLocationIndex(fdp *descriptorpb.FileDescriptorProto) locationIndex {
	locs := fdp.GetSourceCodeInfo().GetLocation()
	m := make(locationIndex, len(locs))
	for _, loc := range locs {
		key := encodePath(loc.GetPath())
		// Keep the first entry that carries comments, or first entry overall.
		if existing, ok := m[key]; !ok || (locationCommentText(existing) == "" && locationCommentText(loc) != "") {
			m[key] = loc
		}
	}
	return m
}

func encodePath(path []int32) string {
	if len(path) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range path {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(strconv.FormatInt(int64(p), 10))
	}
	return b.String()
}

func locationCommentText(loc *descriptorpb.SourceCodeInfo_Location) string {
	if loc == nil {
		return ""
	}
	lead := strings.TrimSpace(loc.GetLeadingComments())
	trail := strings.TrimSpace(loc.GetTrailingComments())
	if lead != "" && trail != "" {
		return lead + "\n\n" + trail
	}
	if lead != "" {
		return lead
	}
	return trail
}

func extractFileHeaderDoc(locs locationIndex) (string, ProtodocMeta) {
	// Envoy places [#protodoc-title: ...] and file overview comments as a
	// detached comment block immediately preceding the first top-level message
	// ([4,0]) or enum ([5,0]), or attached to package ([2]) / syntax ([12]).
	candidatePaths := [][]int32{
		{4, 0},
		{5, 0},
		{2},
		{12},
	}
	for _, p := range candidatePaths {
		loc := locs[encodePath(p)]
		if loc == nil {
			continue
		}
		for _, detached := range loc.GetLeadingDetachedComments() {
			if strings.Contains(detached, "[#protodoc-title:") || strings.Contains(detached, "[#extension:") {
				return CleanComment(detached)
			}
		}
		if len(p) == 1 && (p[0] == 2 || p[0] == 12) {
			if c := locationCommentText(loc); strings.Contains(c, "[#protodoc-title:") {
				return CleanComment(c)
			}
		}
	}
	// Fallback: check any detached comment on the first top-level message if it
	// is a non-copyright overview comment.
	if loc := locs[encodePath([]int32{4, 0})]; loc != nil {
		for _, detached := range loc.GetLeadingDetachedComments() {
			low := strings.ToLower(detached)
			if strings.Contains(low, "copyright") || strings.Contains(low, "license") {
				continue
			}
			doc, meta := CleanComment(detached)
			if doc != "" || meta.Title != "" {
				return doc, meta
			}
		}
	}
	return "", ProtodocMeta{}
}

func extractFile(idx *DocIndex, fdp *descriptorpb.FileDescriptorProto) {
	locs := buildLocationIndex(fdp)
	pkg := fdp.GetPackage()
	fileName := fdp.GetName()
	fileDoc, fileMeta := extractFileHeaderDoc(locs)

	for i, edp := range fdp.GetEnumType() {
		extractEnum(idx, fileName, pkg, edp, []int32{5, int32(i)}, locs)
	}
	primaryIdx := choosePrimaryMessageIndex(fileName, fdp.GetMessageType(), locs)
	for i, mdp := range fdp.GetMessageType() {
		isPrimary := i == primaryIdx
		extractMessage(idx, fileName, pkg, mdp, []int32{4, int32(i)}, locs, isPrimary, fileDoc, fileMeta)
	}
}

func choosePrimaryMessageIndex(fileName string, msgs []*descriptorpb.DescriptorProto, locs locationIndex) int {
	if len(msgs) == 0 {
		return -1
	}
	base := fileName
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}
	base = strings.TrimSuffix(base, ".proto")
	normBase := strings.ToLower(strings.ReplaceAll(base, "_", ""))

	// 1. Exact match with file basename (e.g. listener.proto -> Listener,
	// http_connection_manager.proto -> HttpConnectionManager).
	for i, m := range msgs {
		if m == nil || m.GetOptions().GetMapEntry() {
			continue
		}
		if strings.ToLower(m.GetName()) == normBase {
			return i
		}
	}
	// 2. First non-hidden, non-Collection message (e.g. cluster.proto has
	// ClusterCollection first, listener.proto has AdditionalAddress/ListenerCollection).
	for i, m := range msgs {
		if m == nil || m.GetOptions().GetMapEntry() {
			continue
		}
		if strings.HasSuffix(m.GetName(), "Collection") {
			continue
		}
		_, meta := CleanComment(locationCommentText(locs[encodePath([]int32{4, int32(i)})]))
		if meta.NotImplemented {
			continue
		}
		return i
	}
	return 0
}

func joinFullName(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func extractMessage(
	idx *DocIndex,
	fileName string,
	parentFullName string,
	mdp *descriptorpb.DescriptorProto,
	path []int32,
	locs locationIndex,
	isPrimary bool,
	fileDoc string,
	fileMeta ProtodocMeta,
) {
	if mdp == nil || mdp.GetOptions().GetMapEntry() {
		return
	}
	fullName := joinFullName(parentFullName, mdp.GetName())

	doc, meta := CleanComment(locationCommentText(locs[encodePath(path)]))
	if isPrimary {
		if meta.Title == "" {
			meta.Title = fileMeta.Title
		}
		if meta.Extension == "" {
			meta.Extension = fileMeta.Extension
		}
		if meta.ExtensionCategory == "" {
			meta.ExtensionCategory = fileMeta.ExtensionCategory
		}
		if doc == "" && fileDoc != "" {
			doc = fileDoc
		}
	}

	// Build lookup of map-entry nested types so map fields get accurate "map<K, V>" types.
	mapEntries := make(map[string]*descriptorpb.DescriptorProto)
	for _, nested := range mdp.GetNestedType() {
		if nested.GetOptions().GetMapEntry() {
			mapEntries[joinFullName(fullName, nested.GetName())] = nested
		}
	}

	// Collect non-synthetic oneofs.
	syntheticOneofs := make(map[int32]bool)
	for _, f := range mdp.GetField() {
		if f.GetProto3Optional() && f.OneofIndex != nil {
			syntheticOneofs[f.GetOneofIndex()] = true
		}
	}
	oneofs := make(map[string]*OneofDoc)
	oneofNames := make(map[int32]string)
	for oi, oo := range mdp.GetOneofDecl() {
		if syntheticOneofs[int32(oi)] {
			continue
		}
		oName := oo.GetName()
		oneofNames[int32(oi)] = oName
		oPath := appendPath(path, 8, int32(oi))
		oDoc, _ := CleanComment(locationCommentText(locs[encodePath(oPath)]))
		oneofs[oName] = &OneofDoc{Doc: oDoc}
	}

	fields := make(map[string]*FieldDoc, len(mdp.GetField()))
	for fi, fdp := range mdp.GetField() {
		fPath := appendPath(path, 2, int32(fi))
		fDoc, fMeta := CleanComment(locationCommentText(locs[encodePath(fPath)]))
		typeStr, typeRef := formatFieldDescriptorProtoType(fdp, mapEntries)
		fd := &FieldDoc{
			Doc:               fDoc,
			Type:              typeStr,
			TypeRef:           typeRef,
			Deprecated:        fdp.GetOptions().GetDeprecated(),
			ExtensionCategory: fMeta.ExtensionCategory,
			NotImplemented:    fMeta.NotImplemented,
		}
		if fdp.OneofIndex != nil && !fdp.GetProto3Optional() {
			if oName, ok := oneofNames[fdp.GetOneofIndex()]; ok {
				fd.Oneof = oName
				oneofs[oName].Fields = append(oneofs[oName].Fields, fdp.GetName())
			}
		}
		fields[fdp.GetName()] = fd
	}

	// Prune empty oneofs map if none exist.
	if len(oneofs) == 0 {
		oneofs = nil
	}
	if len(fields) == 0 {
		fields = nil
	}

	idx.Messages[fullName] = &MessageDoc{
		Title:             meta.Title,
		Doc:               doc,
		File:              fileName,
		Deprecated:        mdp.GetOptions().GetDeprecated(),
		Extension:         meta.Extension,
		ExtensionCategory: meta.ExtensionCategory,
		NotImplemented:    meta.NotImplemented,
		Oneofs:            oneofs,
		Fields:            fields,
	}

	for ei, edp := range mdp.GetEnumType() {
		extractEnum(idx, fileName, fullName, edp, appendPath(path, 4, int32(ei)), locs)
	}
	for ni, nested := range mdp.GetNestedType() {
		extractMessage(idx, fileName, fullName, nested, appendPath(path, 3, int32(ni)), locs, false, "", ProtodocMeta{})
	}
}

func extractEnum(
	idx *DocIndex,
	fileName string,
	parentFullName string,
	edp *descriptorpb.EnumDescriptorProto,
	path []int32,
	locs locationIndex,
) {
	if edp == nil {
		return
	}
	fullName := joinFullName(parentFullName, edp.GetName())
	doc, meta := CleanComment(locationCommentText(locs[encodePath(path)]))

	vals := make(map[string]*EnumValueDoc, len(edp.GetValue()))
	for vi, v := range edp.GetValue() {
		vPath := appendPath(path, 2, int32(vi))
		vDoc, vMeta := CleanComment(locationCommentText(locs[encodePath(vPath)]))
		vals[v.GetName()] = &EnumValueDoc{
			Number:         v.GetNumber(),
			Doc:            vDoc,
			Deprecated:     v.GetOptions().GetDeprecated(),
			NotImplemented: vMeta.NotImplemented,
		}
	}

	idx.Enums[fullName] = &EnumDoc{
		Doc:            doc,
		File:           fileName,
		Deprecated:     edp.GetOptions().GetDeprecated(),
		NotImplemented: meta.NotImplemented,
		Values:         vals,
	}
}

func appendPath(base []int32, extra ...int32) []int32 {
	out := make([]int32, len(base)+len(extra))
	copy(out, base)
	copy(out[len(base):], extra)
	return out
}

func formatFieldDescriptorProtoType(
	f *descriptorpb.FieldDescriptorProto,
	mapEntries map[string]*descriptorpb.DescriptorProto,
) (typeStr string, typeRef string) {
	if f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED &&
		f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
		tName := strings.TrimPrefix(f.GetTypeName(), ".")
		if entry, ok := mapEntries[tName]; ok && len(entry.GetField()) >= 2 {
			var keyField, valField *descriptorpb.FieldDescriptorProto
			for _, ef := range entry.GetField() {
				switch ef.GetNumber() {
				case 1:
					keyField = ef
				case 2:
					valField = ef
				}
			}
			if keyField != nil && valField != nil {
				kt, _ := formatScalarOrNamedType(keyField)
				vt, vr := formatScalarOrNamedType(valField)
				return fmt.Sprintf("map<%s, %s>", kt, vt), vr
			}
		}
	}

	base, ref := formatScalarOrNamedType(f)
	if f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		return "repeated " + base, ref
	}
	return base, ref
}

func formatScalarOrNamedType(f *descriptorpb.FieldDescriptorProto) (string, string) {
	switch f.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE:
		return "double", ""
	case descriptorpb.FieldDescriptorProto_TYPE_FLOAT:
		return "float", ""
	case descriptorpb.FieldDescriptorProto_TYPE_INT64:
		return "int64", ""
	case descriptorpb.FieldDescriptorProto_TYPE_UINT64:
		return "uint64", ""
	case descriptorpb.FieldDescriptorProto_TYPE_INT32:
		return "int32", ""
	case descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return "fixed64", ""
	case descriptorpb.FieldDescriptorProto_TYPE_FIXED32:
		return "fixed32", ""
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		return "bool", ""
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return "string", ""
	case descriptorpb.FieldDescriptorProto_TYPE_BYTES:
		return "bytes", ""
	case descriptorpb.FieldDescriptorProto_TYPE_UINT32:
		return "uint32", ""
	case descriptorpb.FieldDescriptorProto_TYPE_SFIXED32:
		return "sfixed32", ""
	case descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return "sfixed64", ""
	case descriptorpb.FieldDescriptorProto_TYPE_SINT32:
		return "sint32", ""
	case descriptorpb.FieldDescriptorProto_TYPE_SINT64:
		return "sint64", ""
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE,
		descriptorpb.FieldDescriptorProto_TYPE_GROUP,
		descriptorpb.FieldDescriptorProto_TYPE_ENUM:
		name := strings.TrimPrefix(f.GetTypeName(), ".")
		return name, name
	default:
		return strings.ToLower(strings.TrimPrefix(f.GetType().String(), "TYPE_")), ""
	}
}
