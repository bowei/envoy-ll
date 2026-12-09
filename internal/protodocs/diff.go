package protodocs

import (
	"fmt"
	"sort"
	"strings"
)

// SchemaDiff captures the structured differences between two DocIndex baselines
// (e.g., before and after an Envoy version upgrade).
type SchemaDiff struct {
	OldVersion string
	NewVersion string

	AddedMessages      []string
	RemovedMessages    []string
	DeprecatedMessages []string

	AddedFields      []FieldChange
	RemovedFields    []FieldChange
	TypeChanged      []FieldTypeChange
	DeprecatedFields []FieldChange

	AddedEnums        []string
	RemovedEnums      []string
	AddedEnumValues   []string
	RemovedEnumValues []string

	NewExtensions []ExtensionSummary

	Tier1Impact        []string
	ReservedCollisions []string
	ByteSizeCandidates []FieldChange
}

// FieldChange identifies one added, removed, or newly deprecated field.
type FieldChange struct {
	Message string
	Field   string
	Type    string
}

// FieldTypeChange identifies a field whose protobuf type string changed.
type FieldTypeChange struct {
	Message string
	Field   string
	OldType string
	NewType string
}

// ExtensionSummary describes a newly added Envoy extension message.
type ExtensionSummary struct {
	Message   string
	Extension string
	Category  string
}

// DiffOptions supplies ELL-specific Tier-1 metadata to enrich SchemaDiff.
type DiffOptions struct {
	Tier1Messages     map[string]bool
	ReservedTier1Keys map[string]map[string]bool
}

// DiffDocIndex computes a deterministic SchemaDiff from oldIdx to newIdx.
func DiffDocIndex(oldIdx, newIdx *DocIndex, opts DiffOptions) *SchemaDiff {
	if oldIdx == nil {
		oldIdx = NewDocIndex()
	}
	if newIdx == nil {
		newIdx = NewDocIndex()
	}

	d := &SchemaDiff{
		OldVersion: oldIdx.EnvoyVersion,
		NewVersion: newIdx.EnvoyVersion,
	}

	// Messages & fields.
	for name, nm := range newIdx.Messages {
		om, existed := oldIdx.Messages[name]
		if !existed || om == nil {
			d.AddedMessages = append(d.AddedMessages, name)
			if nm != nil && nm.Extension != "" {
				d.NewExtensions = append(d.NewExtensions, ExtensionSummary{
					Message:   name,
					Extension: nm.Extension,
					Category:  nm.ExtensionCategory,
				})
			}
			if nm != nil {
				for fn, fd := range nm.Fields {
					if fd != nil && isByteSizeCandidateField(fn, fd) {
						d.ByteSizeCandidates = append(d.ByteSizeCandidates, FieldChange{
							Message: name, Field: fn, Type: fd.Type,
						})
					}
				}
			}
			continue
		}
		if nm == nil {
			continue
		}
		if !om.Deprecated && nm.Deprecated {
			d.DeprecatedMessages = append(d.DeprecatedMessages, name)
			if opts.Tier1Messages[name] {
				d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("DEPRECATED message %s", name))
			}
		}
		for fn, nfd := range nm.Fields {
			if nfd == nil {
				continue
			}
			ofd := om.Fields[fn]
			if ofd == nil {
				fc := FieldChange{Message: name, Field: fn, Type: nfd.Type}
				d.AddedFields = append(d.AddedFields, fc)
				if opts.Tier1Messages[name] {
					d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("ADDED %s.%s (%s)", name, fn, nfd.Type))
					if reserved := opts.ReservedTier1Keys[name]; reserved != nil && reserved[fn] {
						d.ReservedCollisions = append(d.ReservedCollisions, fmt.Sprintf("%s.%s collides with reservedTier1Keys", name, fn))
					}
				}
				if isByteSizeCandidateField(fn, nfd) {
					d.ByteSizeCandidates = append(d.ByteSizeCandidates, fc)
				}
				continue
			}
			if ofd.Type != nfd.Type {
				d.TypeChanged = append(d.TypeChanged, FieldTypeChange{
					Message: name, Field: fn, OldType: ofd.Type, NewType: nfd.Type,
				})
				if opts.Tier1Messages[name] {
					d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("TYPE CHANGED %s.%s: %s -> %s", name, fn, ofd.Type, nfd.Type))
				}
			}
			if !ofd.Deprecated && nfd.Deprecated {
				d.DeprecatedFields = append(d.DeprecatedFields, FieldChange{Message: name, Field: fn, Type: nfd.Type})
				if opts.Tier1Messages[name] {
					d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("DEPRECATED %s.%s", name, fn))
				}
			}
		}
		for fn, ofd := range om.Fields {
			if ofd == nil {
				continue
			}
			if nm.Fields[fn] == nil {
				d.RemovedFields = append(d.RemovedFields, FieldChange{Message: name, Field: fn, Type: ofd.Type})
				if opts.Tier1Messages[name] {
					d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("REMOVED %s.%s (%s)", name, fn, ofd.Type))
				}
			}
		}
	}
	for name := range oldIdx.Messages {
		if newIdx.Messages[name] == nil {
			d.RemovedMessages = append(d.RemovedMessages, name)
			if opts.Tier1Messages[name] {
				d.Tier1Impact = append(d.Tier1Impact, fmt.Sprintf("REMOVED message %s", name))
			}
		}
	}

	// Enums & values.
	for name, ne := range newIdx.Enums {
		oe, existed := oldIdx.Enums[name]
		if !existed || oe == nil {
			d.AddedEnums = append(d.AddedEnums, name)
			continue
		}
		if ne == nil {
			continue
		}
		for vn := range ne.Values {
			if oe.Values[vn] == nil {
				d.AddedEnumValues = append(d.AddedEnumValues, name+"."+vn)
			}
		}
		for vn := range oe.Values {
			if ne.Values[vn] == nil {
				d.RemovedEnumValues = append(d.RemovedEnumValues, name+"."+vn)
			}
		}
	}
	for name := range oldIdx.Enums {
		if newIdx.Enums[name] == nil {
			d.RemovedEnums = append(d.RemovedEnums, name)
		}
	}

	// Deterministic sorting everywhere.
	sort.Strings(d.AddedMessages)
	sort.Strings(d.RemovedMessages)
	sort.Strings(d.DeprecatedMessages)
	sort.Strings(d.AddedEnums)
	sort.Strings(d.RemovedEnums)
	sort.Strings(d.AddedEnumValues)
	sort.Strings(d.RemovedEnumValues)
	sort.Strings(d.Tier1Impact)
	sort.Strings(d.ReservedCollisions)

	sortFieldChanges := func(s []FieldChange) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].Message != s[j].Message {
				return s[i].Message < s[j].Message
			}
			return s[i].Field < s[j].Field
		})
	}
	sortFieldChanges(d.AddedFields)
	sortFieldChanges(d.RemovedFields)
	sortFieldChanges(d.DeprecatedFields)
	sortFieldChanges(d.ByteSizeCandidates)
	sort.Slice(d.TypeChanged, func(i, j int) bool {
		if d.TypeChanged[i].Message != d.TypeChanged[j].Message {
			return d.TypeChanged[i].Message < d.TypeChanged[j].Message
		}
		return d.TypeChanged[i].Field < d.TypeChanged[j].Field
	})
	sort.Slice(d.NewExtensions, func(i, j int) bool {
		return d.NewExtensions[i].Message < d.NewExtensions[j].Message
	})

	return d
}

func isByteSizeCandidateField(fieldName string, fd *FieldDoc) bool {
	if fd == nil || fieldName == "" {
		return false
	}
	if strings.HasPrefix(fd.Type, "repeated ") || strings.HasPrefix(fd.Type, "map<") {
		return false
	}
	isInt := false
	switch fd.Type {
	case "int32", "int64", "uint32", "uint64", "sint32", "sint64", "fixed32", "fixed64", "sfixed32", "sfixed64":
		isInt = true
	default:
		switch fd.TypeRef {
		case "google.protobuf.UInt32Value", "google.protobuf.UInt64Value",
			"google.protobuf.Int32Value", "google.protobuf.Int64Value":
			isInt = true
		}
	}
	if !isInt {
		return false
	}
	// Already automatically handled by suffix rules or unit-excluded.
	for _, suf := range []string{"_bytes", "_byte_size", "_kb", "_mb", "_gb", "_kib", "_mib", "_gib"} {
		if strings.HasSuffix(fieldName, suf) {
			return false
		}
	}
	for _, kw := range []string{"size", "length", "limit", "buffer", "window"} {
		if strings.Contains(fieldName, kw) {
			return true
		}
	}
	return false
}

// FormatMarkdown renders d as a concise, deterministic Markdown upgrade impact report.
func (d *SchemaDiff) FormatMarkdown() string {
	var b strings.Builder
	oldV := d.OldVersion
	if oldV == "" {
		oldV = "(unknown)"
	}
	newV := d.NewVersion
	if newV == "" {
		newV = "(unknown)"
	}
	fmt.Fprintf(&b, "# Envoy Schema Upgrade Report (%s -> %s)\n\n", oldV, newV)
	fmt.Fprintf(&b, "## 1. Summary\n\n")
	fmt.Fprintf(&b, "| Category | Added | Removed | Changed / Deprecated |\n")
	fmt.Fprintf(&b, "|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| Messages | %d | %d | %d deprecated |\n", len(d.AddedMessages), len(d.RemovedMessages), len(d.DeprecatedMessages))
	fmt.Fprintf(&b, "| Fields | %d | %d | %d type-changed, %d deprecated |\n", len(d.AddedFields), len(d.RemovedFields), len(d.TypeChanged), len(d.DeprecatedFields))
	fmt.Fprintf(&b, "| Enums | %d | %d | +%d / -%d values |\n", len(d.AddedEnums), len(d.RemovedEnums), len(d.AddedEnumValues), len(d.RemovedEnumValues))
	fmt.Fprintf(&b, "| New Extensions | %d | — | — |\n\n", len(d.NewExtensions))

	fmt.Fprintf(&b, "## 2. Tier-1 Message Impact (%d)\n\n", len(d.Tier1Impact))
	if len(d.Tier1Impact) == 0 {
		fmt.Fprintf(&b, "_No changes detected on Tier-1 messages._\n\n")
	} else {
		for _, item := range d.Tier1Impact {
			fmt.Fprintf(&b, "- `%s`\n", item)
		}
		fmt.Fprintln(&b)
	}

	fmt.Fprintf(&b, "## 3. Reserved Tier-1 Keyword Collisions (%d)\n\n", len(d.ReservedCollisions))
	if len(d.ReservedCollisions) == 0 {
		fmt.Fprintf(&b, "_None._\n\n")
	} else {
		for _, item := range d.ReservedCollisions {
			fmt.Fprintf(&b, "- **ACTION REQUIRED**: `%s`\n", item)
		}
		fmt.Fprintln(&b)
	}

	fmt.Fprintf(&b, "## 4. Breaking / Removed Symbols\n\n")
	if len(d.RemovedMessages) == 0 && len(d.RemovedFields) == 0 && len(d.TypeChanged) == 0 && len(d.RemovedEnums) == 0 && len(d.RemovedEnumValues) == 0 {
		fmt.Fprintf(&b, "_No removed messages, fields, enums, or field type changes._\n\n")
	} else {
		for _, m := range d.RemovedMessages {
			fmt.Fprintf(&b, "- Removed message `%s`\n", m)
		}
		for _, fc := range d.RemovedFields {
			fmt.Fprintf(&b, "- Removed field `%s.%s` (`%s`)\n", fc.Message, fc.Field, fc.Type)
		}
		for _, tc := range d.TypeChanged {
			fmt.Fprintf(&b, "- Type changed `%s.%s`: `%s` -> `%s`\n", tc.Message, tc.Field, tc.OldType, tc.NewType)
		}
		for _, e := range d.RemovedEnums {
			fmt.Fprintf(&b, "- Removed enum `%s`\n", e)
		}
		for _, ev := range d.RemovedEnumValues {
			fmt.Fprintf(&b, "- Removed enum value `%s`\n", ev)
		}
		fmt.Fprintln(&b)
	}

	fmt.Fprintf(&b, "## 5. New Envoy Extensions (%d)\n\n", len(d.NewExtensions))
	if len(d.NewExtensions) == 0 {
		fmt.Fprintf(&b, "_None._\n\n")
	} else {
		for _, ext := range d.NewExtensions {
			if ext.Category != "" {
				fmt.Fprintf(&b, "- `%s` (`%s`, category `%s`)\n", ext.Extension, ext.Message, ext.Category)
			} else {
				fmt.Fprintf(&b, "- `%s` (`%s`)\n", ext.Extension, ext.Message)
			}
		}
		fmt.Fprintln(&b)
	}

	fmt.Fprintf(&b, "## 6. New Byte-Size Curated Field Candidates (%d)\n\n", len(d.ByteSizeCandidates))
	if len(d.ByteSizeCandidates) == 0 {
		fmt.Fprintf(&b, "_None._\n")
	} else {
		for _, fc := range d.ByteSizeCandidates {
			fmt.Fprintf(&b, "- `%s.%s` (`%s`)\n", fc.Message, fc.Field, fc.Type)
		}
	}

	return b.String()
}
