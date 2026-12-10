package elldiff

import "github.com/envoy-little-lang/ell/internal/syntax"

// ChangeKind classifies the structural diff status of a node.
type ChangeKind uint8

const (
	Unchanged ChangeKind = iota
	Removed              // Present only in A (left)
	Added                // Present only in B (right)
	Modified             // Present in both A and B with structural differences
)

// String returns the canonical lowercase name of the change kind.
func (k ChangeKind) String() string {
	switch k {
	case Unchanged:
		return "unchanged"
	case Removed:
		return "removed"
	case Added:
		return "added"
	case Modified:
		return "modified"
	default:
		return "unknown"
	}
}

// DiffStats summarizes structural changes in a DocumentDiff.
type DiffStats struct {
	Added     int // Leaf/item additions present only in B
	Removed   int // Leaf/item removals present only in A
	Modified  int // Modified leaf attributes / expressions / declarations
	Unchanged int // Unchanged items
}

// DocumentDiff is the root result of comparing ELL CST A (left) to B (right).
type DocumentDiff struct {
	LeftAliases  map[string]string // alias -> canonical proto package in A
	RightAliases map[string]string // alias -> canonical proto package in B
	Items        []*ItemDiff
	Stats        DiffStats
}

// HasChanges reports whether at least one item in the document has structural changes.
func (d *DocumentDiff) HasChanges() bool {
	if d == nil {
		return false
	}
	for _, it := range d.Items {
		if it != nil && it.Change != Unchanged {
			return true
		}
	}
	return false
}

// ItemKind classifies a structural diff item.
type ItemKind uint8

const (
	ItemAttribute ItemKind = iota + 1
	ItemLetDecl
	ItemBlock
	ItemBad
)

// ItemDiff represents the structural diff of a syntax.Item.
//
// Population Invariant: Children is populated only when Change == Modified and
// the block is structurally recursed into. ValueDiff is populated only when
// Change == Modified on an ItemAttribute or ItemLetDecl. For Unchanged,
// Removed, Added, and wholesale-replaced Modified nodes, LeftItem/RightItem are
// authoritative and nested child slices remain nil.
type ItemDiff struct {
	Kind   ItemKind
	Change ChangeKind

	LeftItem  syntax.Item // nil when Added
	RightItem syntax.Item // nil when Removed

	// ItemAttribute & ItemLetDecl
	Key       string // Attribute key name (ItemAttribute)
	VarName   string // Variable name without leading '$' (ItemLetDecl)
	ValueDiff *ExprDiff

	// ItemBlock
	BlockType     string
	Labels        []string // decoded labels (from Right when present, else Left)
	FoldedType    string
	FoldedLabels  []string
	LeftBodyRef   string // without leading '$', non-empty if Left uses `$var` body ref
	RightBodyRef  string // without leading '$', non-empty if Right uses `$var` body ref
	HeaderChanged bool   // true if folded type/labels changed on a matched block
	Children      []*ItemDiff
}

// ExprKind classifies a structural diff expression.
type ExprKind uint8

const (
	ExprScalar ExprKind = iota + 1 // Literal, ConcatString, Ident, VarRef, Duration, ByteSize, Bad
	ExprList
	ExprObject
	ExprBlockBody
	ExprInlineBlock
	ExprCall
)

// ExprDiff represents the structural diff of a syntax.Expr.
//
// Population Invariant: Elements, Entries, Children, and Args are populated
// only when Change == Modified and the expression is structurally recursed into
// rather than replaced wholesale.
type ExprDiff struct {
	Kind   ExprKind
	Change ChangeKind

	LeftExpr  syntax.Expr // nil when Added
	RightExpr syntax.Expr // nil when Removed

	Elements     []*ExprDiff        // ExprList
	Entries      []*ObjectEntryDiff // ExprObject
	Children     []*ItemDiff        // ExprBlockBody, ExprInlineBlock
	LeftBodyRef  string             // ExprInlineBlock (`typed a.B $ref`)
	RightBodyRef string             // ExprInlineBlock
	Callee       string             // ExprCall
	Args         []*ExprDiff        // ExprCall
}

// ObjectEntryDiff represents the structural diff of a syntax.ObjectEntry.
type ObjectEntryDiff struct {
	Key        string
	Change     ChangeKind
	LeftEntry  *syntax.ObjectEntry
	RightEntry *syntax.ObjectEntry
	ValueDiff  *ExprDiff
}
