package schema

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/envoy-little-lang/ell/internal/diag"
	_ "github.com/envoy-little-lang/ell/internal/schema/envoyv3init"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// SchemaError wraps a structured diag.Diagnostic (E2xxx) for error-returning
// internal/schema APIs.
type SchemaError struct {
	Diagnostic diag.Diagnostic
	Cause      error
}

// Error implements error.
func (e *SchemaError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return e.Diagnostic.String()
}

// Unwrap returns the underlying cause, if any.
func (e *SchemaError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// RegistryOptions configures initial dynamic descriptor sets loaded into a
// newly constructed SchemaRegistry.
type RegistryOptions struct {
	DescriptorSetPaths []string
	AdditionalFiles    []*descriptorpb.FileDescriptorSet
}

// baseSnapshot holds the process-wide immutable snapshot of bundled Envoy v3,
// CNCF xDS/UDPA, and well-known protobuf descriptors.
type baseSnapshot struct {
	files     *protoregistry.Files
	types     *protoregistry.Types
	typeIndex map[string]TypeInfo
}

var (
	baseSnapOnce sync.Once
	baseSnap     *baseSnapshot
)

func getBaseSnapshot() *baseSnapshot {
	baseSnapOnce.Do(func() {
		files := new(protoregistry.Files)
		types := new(protoregistry.Types)
		typeIndex := make(map[string]TypeInfo, 1024)

		protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
			_ = files.RegisterFile(fd)
			return true
		})

		protoregistry.GlobalTypes.RangeMessages(func(mt protoreflect.MessageType) bool {
			_ = types.RegisterMessage(mt)
			md := mt.Descriptor()
			fullName := string(md.FullName())
			tier := Tier2SchemaDriven
			if _, ok := tier1FullNames[fullName]; ok {
				tier = Tier1Sugared
			}
			var filePath string
			if pf := md.ParentFile(); pf != nil {
				filePath = pf.Path()
			}
			var shorts []string
			if s, ok := fullNameToShortNames[fullName]; ok {
				shorts = append([]string(nil), s...)
			}
			typeIndex[fullName] = TypeInfo{
				FullName:   fullName,
				TypeURL:    typeURLPrefix + fullName,
				Tier:       tier,
				ShortNames: shorts,
				FilePath:   filePath,
			}
			return true
		})

		protoregistry.GlobalTypes.RangeEnums(func(et protoreflect.EnumType) bool {
			_ = types.RegisterEnum(et)
			return true
		})

		protoregistry.GlobalTypes.RangeExtensions(func(xt protoreflect.ExtensionType) bool {
			_ = types.RegisterExtension(xt)
			return true
		})

		baseSnap = &baseSnapshot{
			files:     files,
			types:     types,
			typeIndex: typeIndex,
		}
	})
	return baseSnap
}

// SchemaRegistry is a concurrency-safe, two-layer Envoy xDS v3 protobuf schema
// registry combining bundled go-control-plane v3 descriptors with isolated
// dynamically loaded FileDescriptorSets. It never mutates protoregistry.GlobalFiles
// or protoregistry.GlobalTypes.
type SchemaRegistry struct {
	mu             sync.RWMutex
	base           *baseSnapshot
	localFiles     *protoregistry.Files
	localTypes     *protoregistry.Types
	localTypeIndex map[string]TypeInfo
}

// NewRegistry initializes a SchemaRegistry backed by the bundled Envoy v3
// descriptors and loads any FileDescriptorSets specified in opts.
func NewRegistry(opts RegistryOptions) (*SchemaRegistry, error) {
	r := &SchemaRegistry{
		base:           getBaseSnapshot(),
		localFiles:     new(protoregistry.Files),
		localTypes:     new(protoregistry.Types),
		localTypeIndex: make(map[string]TypeInfo),
	}

	for _, path := range opts.DescriptorSetPaths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, &SchemaError{
				Diagnostic: diag.Errorf("E2001", diag.Span{}, "failed to read descriptor set %q: %v", path, err),
				Cause:      err,
			}
		}
		var fds descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(raw, &fds); err != nil {
			return nil, &SchemaError{
				Diagnostic: diag.Errorf("E2001", diag.Span{}, "failed to unmarshal descriptor set %q: %v", path, err),
				Cause:      err,
			}
		}
		if err := r.LoadDescriptorSet(&fds); err != nil {
			return nil, err
		}
	}

	for _, fds := range opts.AdditionalFiles {
		if err := r.LoadDescriptorSet(fds); err != nil {
			return nil, err
		}
	}

	return r, nil
}

// LoadDescriptorSet topologically sorts and registers all files in fds into
// this registry's isolated dynamic overlay layer. Identical already-registered
// files are skipped idempotently (I2001); incompatible collisions fail with
// E2002; missing dependencies fail with E2003; import cycles fail with E2004.
func (r *SchemaRegistry) LoadDescriptorSet(fds *descriptorpb.FileDescriptorSet) error {
	if fds == nil {
		return &SchemaError{
			Diagnostic: diag.Errorf("E2001", diag.Span{}, "nil FileDescriptorSet"),
		}
	}

	// Validate file names and deduplicate files within the same FileDescriptorSet.
	byName := make(map[string]*descriptorpb.FileDescriptorProto, len(fds.File))
	order := make([]string, 0, len(fds.File))
	for i, fdp := range fds.File {
		if fdp == nil || fdp.GetName() == "" {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2001", diag.Span{}, "FileDescriptorSet entry %d has empty file name", i),
			}
		}
		name := fdp.GetName()
		if existing, dup := byName[name]; dup {
			if proto.Equal(existing, fdp) {
				continue
			}
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict: duplicate incompatible file %q within FileDescriptorSet", name),
			}
		}
		byName[name] = fdp
		order = append(order, name)
	}

	// Kahn's topological sort over internal dependency edges.
	inDegree := make(map[string]int, len(order))
	dependents := make(map[string][]string, len(order))
	for _, name := range order {
		inDegree[name] = 0
	}
	for _, name := range order {
		fdp := byName[name]
		seenDep := make(map[string]bool, len(fdp.Dependency))
		for _, dep := range fdp.Dependency {
			if dep == name {
				return &SchemaError{
					Diagnostic: diag.Errorf("E2004", diag.Span{}, "cyclic import dependency detected: %q imports itself", name),
				}
			}
			if _, inSet := byName[dep]; inSet && !seenDep[dep] {
				seenDep[dep] = true
				inDegree[name]++
				dependents[dep] = append(dependents[dep], name)
			}
		}
	}

	ready := make([]string, 0, len(order))
	for _, name := range order {
		if inDegree[name] == 0 {
			ready = append(ready, name)
		}
	}
	sort.Strings(ready)

	sorted := make([]*descriptorpb.FileDescriptorProto, 0, len(order))
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		sorted = append(sorted, byName[curr])
		deps := dependents[curr]
		sort.Strings(deps)
		for _, next := range deps {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
				sort.Strings(ready)
			}
		}
	}

	if len(sorted) != len(order) {
		var cycleFiles []string
		for _, name := range order {
			if inDegree[name] > 0 {
				cycleFiles = append(cycleFiles, name)
			}
		}
		sort.Strings(cycleFiles)
		return &SchemaError{
			Diagnostic: diag.Errorf("E2004", diag.Span{}, "cyclic import dependency graph detected in FileDescriptorSet involving: %s", strings.Join(cycleFiles, ", ")),
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Stage all registrations first so a failure leaves r unmodified.
	stageFiles := new(protoregistry.Files)
	var newFileDescs []protoreflect.FileDescriptor

	fileResolver := &layeredFileResolver{
		stage: stageFiles,
		local: r.localFiles,
		base:  r.base.files,
	}

	for _, fdp := range sorted {
		name := fdp.GetName()
		if existing, err := fileResolver.FindFileByPath(name); err == nil {
			if fileDescriptorsCompatible(existing, fdp) {
				// I2001: Identical file already bundled or loaded; skip idempotently.
				continue
			}
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict: %q collides incompatibly with an already registered descriptor", name),
			}
		}

		// Verify all dependencies resolve before constructing the file descriptor so
		// missing imports always produce E2003 with an actionable hint.
		for _, dep := range fdp.Dependency {
			if _, err := fileResolver.FindFileByPath(dep); err != nil {
				return &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:     "E2003",
						Severity: diag.SeverityError,
						Message:  fmt.Sprintf("missing transitive import dependency %q required by %q", dep, name),
						Hint:     "re-run protoc with --include_imports to bundle all transitive dependencies",
					},
					Cause: err,
				}
			}
		}

		fd, err := protodesc.NewFile(fdp, fileResolver)
		if err != nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2001", diag.Span{}, "failed to build file descriptor %q: %v", name, err),
				Cause:      err,
			}
		}
		if err := stageFiles.RegisterFile(fd); err != nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict while registering %q: %v", name, err),
				Cause:      err,
			}
		}
		newFileDescs = append(newFileDescs, fd)
	}

	// Validate no message/enum/extension symbol conflicts before committing.
	var stagedMsgs []protoreflect.MessageDescriptor
	var stagedEnums []protoreflect.EnumDescriptor
	var stagedExts []protoreflect.ExtensionDescriptor
	for _, fd := range newFileDescs {
		collectFileSymbols(fd, &stagedMsgs, &stagedEnums, &stagedExts)
	}
	for _, md := range stagedMsgs {
		if _, err := r.localTypes.FindMessageByName(md.FullName()); err == nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict: message %q already registered", md.FullName()),
			}
		}
		if _, err := r.base.types.FindMessageByName(md.FullName()); err == nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict: message %q collides with bundled Envoy v3 type", md.FullName()),
			}
		}
	}

	// Commit staged files and dynamic types to local overlay.
	for _, fd := range newFileDescs {
		if err := r.localFiles.RegisterFile(fd); err != nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict committing file %q: %v", fd.Path(), err),
				Cause:      err,
			}
		}
	}
	for _, md := range stagedMsgs {
		mt := dynamicpb.NewMessageType(md)
		if err := r.localTypes.RegisterMessage(mt); err != nil {
			return &SchemaError{
				Diagnostic: diag.Errorf("E2002", diag.Span{}, "descriptor conflict registering message %q: %v", md.FullName(), err),
				Cause:      err,
			}
		}
		fullName := string(md.FullName())
		tier := Tier2SchemaDriven
		if _, ok := tier1FullNames[fullName]; ok {
			tier = Tier1Sugared
		}
		var filePath string
		if pf := md.ParentFile(); pf != nil {
			filePath = pf.Path()
		}
		var shorts []string
		if s, ok := fullNameToShortNames[fullName]; ok {
			shorts = append([]string(nil), s...)
		}
		r.localTypeIndex[fullName] = TypeInfo{
			FullName:   fullName,
			TypeURL:    typeURLPrefix + fullName,
			Tier:       tier,
			ShortNames: shorts,
			FilePath:   filePath,
		}
	}
	for _, ed := range stagedEnums {
		_ = r.localTypes.RegisterEnum(dynamicpb.NewEnumType(ed))
	}
	for _, xd := range stagedExts {
		_ = r.localTypes.RegisterExtension(dynamicpb.NewExtensionType(xd))
	}

	return nil
}

func collectFileSymbols(
	fd protoreflect.FileDescriptor,
	msgs *[]protoreflect.MessageDescriptor,
	enums *[]protoreflect.EnumDescriptor,
	exts *[]protoreflect.ExtensionDescriptor,
) {
	for i := 0; i < fd.Enums().Len(); i++ {
		*enums = append(*enums, fd.Enums().Get(i))
	}
	for i := 0; i < fd.Extensions().Len(); i++ {
		*exts = append(*exts, fd.Extensions().Get(i))
	}
	for i := 0; i < fd.Messages().Len(); i++ {
		collectMessageSymbols(fd.Messages().Get(i), msgs, enums, exts)
	}
}

func collectMessageSymbols(
	md protoreflect.MessageDescriptor,
	msgs *[]protoreflect.MessageDescriptor,
	enums *[]protoreflect.EnumDescriptor,
	exts *[]protoreflect.ExtensionDescriptor,
) {
	if !md.IsMapEntry() {
		*msgs = append(*msgs, md)
	}
	for i := 0; i < md.Enums().Len(); i++ {
		*enums = append(*enums, md.Enums().Get(i))
	}
	for i := 0; i < md.Extensions().Len(); i++ {
		*exts = append(*exts, md.Extensions().Get(i))
	}
	for i := 0; i < md.Messages().Len(); i++ {
		collectMessageSymbols(md.Messages().Get(i), msgs, enums, exts)
	}
}

// layeredFileResolver resolves .proto paths across stage -> local -> base.
type layeredFileResolver struct {
	stage *protoregistry.Files
	local *protoregistry.Files
	base  *protoregistry.Files
}

func (l *layeredFileResolver) FindFileByPath(path string) (protoreflect.FileDescriptor, error) {
	if l.stage != nil {
		if fd, err := l.stage.FindFileByPath(path); err == nil {
			return fd, nil
		}
	}
	if l.local != nil {
		if fd, err := l.local.FindFileByPath(path); err == nil {
			return fd, nil
		}
	}
	if l.base != nil {
		if fd, err := l.base.FindFileByPath(path); err == nil {
			return fd, nil
		}
	}
	return nil, protoregistry.NotFound
}

func (l *layeredFileResolver) FindDescriptorByName(name protoreflect.FullName) (protoreflect.Descriptor, error) {
	if l.stage != nil {
		if d, err := l.stage.FindDescriptorByName(name); err == nil {
			return d, nil
		}
	}
	if l.local != nil {
		if d, err := l.local.FindDescriptorByName(name); err == nil {
			return d, nil
		}
	}
	if l.base != nil {
		if d, err := l.base.FindDescriptorByName(name); err == nil {
			return d, nil
		}
	}
	return nil, protoregistry.NotFound
}

// fileDescriptorsCompatible compares an already-registered FileDescriptor with
// a candidate FileDescriptorProto for structural compatibility (package,
// message/enum/extension names, field numbers/names/types).
func fileDescriptorsCompatible(existing protoreflect.FileDescriptor, candidate *descriptorpb.FileDescriptorProto) bool {
	if string(existing.Package()) != candidate.GetPackage() {
		return false
	}
	existingProto := protodesc.ToFileDescriptorProto(existing)
	if len(existingProto.MessageType) != len(candidate.MessageType) {
		return false
	}
	if len(existingProto.EnumType) != len(candidate.EnumType) {
		return false
	}
	if len(existingProto.Extension) != len(candidate.Extension) {
		return false
	}

	eMsgs := make(map[string]*descriptorpb.DescriptorProto, len(existingProto.MessageType))
	for _, m := range existingProto.MessageType {
		eMsgs[m.GetName()] = m
	}
	for _, cm := range candidate.MessageType {
		em, ok := eMsgs[cm.GetName()]
		if !ok || !descriptorProtosCompatible(em, cm) {
			return false
		}
	}

	eEnums := make(map[string]*descriptorpb.EnumDescriptorProto, len(existingProto.EnumType))
	for _, e := range existingProto.EnumType {
		eEnums[e.GetName()] = e
	}
	for _, ce := range candidate.EnumType {
		ee, ok := eEnums[ce.GetName()]
		if !ok || !enumProtosCompatible(ee, ce) {
			return false
		}
	}

	eExts := make(map[int32]*descriptorpb.FieldDescriptorProto, len(existingProto.Extension))
	for _, x := range existingProto.Extension {
		eExts[x.GetNumber()] = x
	}
	for _, cx := range candidate.Extension {
		ex, ok := eExts[cx.GetNumber()]
		if !ok || !fieldProtosCompatible(ex, cx) {
			return false
		}
	}
	return true
}

func descriptorProtosCompatible(a, b *descriptorpb.DescriptorProto) bool {
	if a.GetName() != b.GetName() {
		return false
	}
	if len(a.Field) != len(b.Field) || len(a.NestedType) != len(b.NestedType) || len(a.EnumType) != len(b.EnumType) {
		return false
	}
	aFields := make(map[int32]*descriptorpb.FieldDescriptorProto, len(a.Field))
	for _, f := range a.Field {
		aFields[f.GetNumber()] = f
	}
	for _, bf := range b.Field {
		af, ok := aFields[bf.GetNumber()]
		if !ok || !fieldProtosCompatible(af, bf) {
			return false
		}
	}
	aNested := make(map[string]*descriptorpb.DescriptorProto, len(a.NestedType))
	for _, m := range a.NestedType {
		aNested[m.GetName()] = m
	}
	for _, bm := range b.NestedType {
		am, ok := aNested[bm.GetName()]
		if !ok || !descriptorProtosCompatible(am, bm) {
			return false
		}
	}
	aEnums := make(map[string]*descriptorpb.EnumDescriptorProto, len(a.EnumType))
	for _, e := range a.EnumType {
		aEnums[e.GetName()] = e
	}
	for _, be := range b.EnumType {
		ae, ok := aEnums[be.GetName()]
		if !ok || !enumProtosCompatible(ae, be) {
			return false
		}
	}
	return true
}

func effectiveFieldLabel(f *descriptorpb.FieldDescriptorProto) descriptorpb.FieldDescriptorProto_Label {
	if f.Label == nil {
		return descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	}
	return f.GetLabel()
}

func fieldProtosCompatible(a, b *descriptorpb.FieldDescriptorProto) bool {
	if a.GetName() != b.GetName() || a.GetNumber() != b.GetNumber() {
		return false
	}
	if a.GetType() != b.GetType() || effectiveFieldLabel(a) != effectiveFieldLabel(b) {
		return false
	}
	if strings.TrimPrefix(a.GetTypeName(), ".") != strings.TrimPrefix(b.GetTypeName(), ".") {
		return false
	}
	if strings.TrimPrefix(a.GetExtendee(), ".") != strings.TrimPrefix(b.GetExtendee(), ".") {
		return false
	}
	return true
}

func enumProtosCompatible(a, b *descriptorpb.EnumDescriptorProto) bool {
	if a.GetName() != b.GetName() || len(a.Value) != len(b.Value) {
		return false
	}
	aVals := make(map[string]int32, len(a.Value))
	for _, v := range a.Value {
		aVals[v.GetName()] = v.GetNumber()
	}
	for _, bv := range b.Value {
		an, ok := aVals[bv.GetName()]
		if !ok || an != bv.GetNumber() {
			return false
		}
	}
	return true
}

// layeredTypeResolver implements both protoregistry.MessageTypeResolver and
// protoregistry.ExtensionTypeResolver against localTypes -> baseTypes with
// RWMutex synchronization.
type layeredTypeResolver struct {
	reg *SchemaRegistry
}

func (l layeredTypeResolver) FindMessageByName(message protoreflect.FullName) (protoreflect.MessageType, error) {
	if l.reg == nil {
		return nil, protoregistry.NotFound
	}
	l.reg.mu.RLock()
	mt, err := l.reg.localTypes.FindMessageByName(message)
	l.reg.mu.RUnlock()
	if err == nil {
		return mt, nil
	}
	return l.reg.base.types.FindMessageByName(message)
}

func (l layeredTypeResolver) FindMessageByURL(url string) (protoreflect.MessageType, error) {
	fullName := extractFullName(url)
	if fullName == "" {
		return nil, protoregistry.NotFound
	}
	return l.FindMessageByName(protoreflect.FullName(fullName))
}

func (l layeredTypeResolver) FindExtensionByName(field protoreflect.FullName) (protoreflect.ExtensionType, error) {
	if l.reg == nil {
		return nil, protoregistry.NotFound
	}
	l.reg.mu.RLock()
	xt, err := l.reg.localTypes.FindExtensionByName(field)
	l.reg.mu.RUnlock()
	if err == nil {
		return xt, nil
	}
	return l.reg.base.types.FindExtensionByName(field)
}

func (l layeredTypeResolver) FindExtensionByNumber(message protoreflect.FullName, field protoreflect.FieldNumber) (protoreflect.ExtensionType, error) {
	if l.reg == nil {
		return nil, protoregistry.NotFound
	}
	l.reg.mu.RLock()
	xt, err := l.reg.localTypes.FindExtensionByNumber(message, field)
	l.reg.mu.RUnlock()
	if err == nil {
		return xt, nil
	}
	return l.reg.base.types.FindExtensionByNumber(message, field)
}

// Resolver returns a concurrency-safe MessageTypeResolver backed by this
// registry (dynamic overlay first, bundled Envoy v3 base second).
func (r *SchemaRegistry) Resolver() protoregistry.MessageTypeResolver {
	return layeredTypeResolver{reg: r}
}

// ExtensionResolver returns a concurrency-safe ExtensionTypeResolver backed by
// this registry.
func (r *SchemaRegistry) ExtensionResolver() protoregistry.ExtensionTypeResolver {
	return layeredTypeResolver{reg: r}
}

// FindMessageByURL resolves a protobuf type URL or full name against local
// dynamic descriptors first, then bundled Envoy v3 descriptors.
func (r *SchemaRegistry) FindMessageByURL(typeURL string) (protoreflect.MessageType, bool) {
	if r == nil {
		return nil, false
	}
	fullName := extractFullName(typeURL)
	if fullName == "" {
		return nil, false
	}
	return r.FindMessageByName(protoreflect.FullName(fullName))
}

// FindMessageByName resolves a protobuf full message name against local dynamic
// descriptors first, then bundled Envoy v3 descriptors.
func (r *SchemaRegistry) FindMessageByName(name protoreflect.FullName) (protoreflect.MessageType, bool) {
	if r == nil || name == "" {
		return nil, false
	}
	r.mu.RLock()
	mt, err := r.localTypes.FindMessageByName(name)
	r.mu.RUnlock()
	if err == nil {
		return mt, true
	}
	mt, err = r.base.types.FindMessageByName(name)
	if err == nil {
		return mt, true
	}
	return nil, false
}

// DescribeType looks up a message by full name or type URL and returns its
// MessageDescriptor and TypeInfo metadata.
func (r *SchemaRegistry) DescribeType(nameOrURL string) (protoreflect.MessageDescriptor, TypeInfo, bool) {
	if r == nil {
		return nil, TypeInfo{}, false
	}
	fullName := extractFullName(nameOrURL)
	if fullName == "" {
		return nil, TypeInfo{}, false
	}
	mt, ok := r.FindMessageByName(protoreflect.FullName(fullName))
	if !ok {
		return nil, TypeInfo{}, false
	}

	r.mu.RLock()
	ti, foundLocal := r.localTypeIndex[fullName]
	r.mu.RUnlock()
	if foundLocal {
		return mt.Descriptor(), cloneTypeInfo(ti), true
	}
	if ti, foundBase := r.base.typeIndex[fullName]; foundBase {
		return mt.Descriptor(), cloneTypeInfo(ti), true
	}

	md := mt.Descriptor()
	var filePath string
	if pf := md.ParentFile(); pf != nil {
		filePath = pf.Path()
	}
	var shorts []string
	if s, ok := fullNameToShortNames[fullName]; ok {
		shorts = append([]string(nil), s...)
	}
	return md, TypeInfo{
		FullName:   fullName,
		TypeURL:    typeURLPrefix + fullName,
		Tier:       r.ClassifyType(fullName),
		ShortNames: shorts,
		FilePath:   filePath,
	}, true
}

// NormalizeTypeURL ensures a canonical "type.googleapis.com/<full_name>" URL.
// Custom prefixes (e.g., "type.googleprod.com/...") and bare full names are
// normalized cleanly to the canonical prefix.
func (r *SchemaRegistry) NormalizeTypeURL(nameOrURL string) string {
	fullName := extractFullName(nameOrURL)
	if fullName == "" {
		return ""
	}
	return typeURLPrefix + fullName
}

// ListFilePaths returns all registered .proto file paths (including enum-only
// files with no message declarations) sorted deterministically.
func (r *SchemaRegistry) ListFilePaths() []string {
	if r == nil {
		return nil
	}
	seen := make(map[string]bool)
	r.base.files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if p := fd.Path(); p != "" {
			seen[p] = true
		}
		return true
	})
	r.mu.RLock()
	r.localFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if p := fd.Path(); p != "" {
			seen[p] = true
		}
		return true
	})
	r.mu.RUnlock()

	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ListTypes returns all registered message types matching filterPrefix (matched
// against FullName, stripping any type URL prefix on filterPrefix) sorted
// deterministically by FullName.
func (r *SchemaRegistry) ListTypes(filterPrefix string) []TypeInfo {
	if r == nil {
		return nil
	}
	prefix := extractFullName(filterPrefix)

	r.mu.RLock()
	merged := make(map[string]TypeInfo, len(r.base.typeIndex)+len(r.localTypeIndex))
	for k, v := range r.base.typeIndex {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			merged[k] = v
		}
	}
	for k, v := range r.localTypeIndex {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			merged[k] = v
		}
	}
	r.mu.RUnlock()

	out := make([]TypeInfo, 0, len(merged))
	for _, ti := range merged {
		out = append(out, cloneTypeInfo(ti))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].FullName < out[j].FullName
	})
	return out
}

func cloneTypeInfo(ti TypeInfo) TypeInfo {
	if len(ti.ShortNames) > 0 {
		shorts := make([]string, len(ti.ShortNames))
		copy(shorts, ti.ShortNames)
		ti.ShortNames = shorts
	}
	return ti
}

func protoreflectFullName(s string) protoreflect.FullName {
	return protoreflect.FullName(s)
}
