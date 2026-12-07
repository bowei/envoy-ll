package syntax

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// Node is implemented by all CST nodes (*File, Item variants, Expr variants,
// and *ObjectEntry).
type Node interface {
	NodeSpan() diag.Span
}

// File is the root CST node for a parsed or synthesized .ell source file.
type File struct {
	Path      string
	Items     []Item // *Attribute, *Block (or *BadItem on error recovery)
	EOFTrivia []Trivia
	Span      diag.Span
}

// NodeSpan returns the source span of the file.
func (f *File) NodeSpan() diag.Span { return f.Span }

// Item is implemented by *Attribute, *Block, *LetDecl, and *BadItem.
type Item interface {
	Node
	itemNode()
}

// LetDecl represents a %let $<name> = <value> declaration.
type LetDecl struct {
	Directive Token // TokenDirective ("%let")
	Name      Token // TokenVarRef ("$foo")
	Equals    Token // TokenPunct ("=")
	Value     Expr  // *BlockBodyExpr or any Expr
	Span      diag.Span
}

func (*LetDecl) itemNode() {}

// NodeSpan returns the source span of the %let declaration.
func (d *LetDecl) NodeSpan() diag.Span { return d.Span }

// VarName returns the declared variable name with its leading '$' stripped.
func (d *LetDecl) VarName() string { return VarName(d.Name) }

// Attribute represents a key = value statement.
type Attribute struct {
	Key    Token // Ident or String token
	Equals Token
	Value  Expr
	Span   diag.Span
}

func (*Attribute) itemNode() {}

// NodeSpan returns the source span of the attribute.
func (a *Attribute) NodeSpan() diag.Span { return a.Span }

// KeyName returns the decoded attribute key string (bare ident or unquoted string).
func (a *Attribute) KeyName() string {
	if a.Key.Kind == TokenString || a.Key.Kind == TokenRawString {
		if s, err := UnquoteString(a.Key); err == nil {
			return s
		}
	}
	return a.Key.Raw
}

// Block represents a <type> <label>* [<folded_type> <folded_label>*] ({ <items...> } | $<name>) statement.
type Block struct {
	Type         Token   // Ident or Directive token (e.g., "listener", "route", "typed", "%type_alias")
	Labels       []Token // Zero or more String / QualifiedIdent tokens (e.g., "https_ingress")
	FoldedType   Token   // Optional folded extension sub-block keyword ("typed", "any", "any_raw")
	FoldedLabels []Token // Optional folded extension sub-block label tokens
	BodyRef      Token   // Optional TokenVarRef replacing { items... } (e.g., circuit_breakers $cb)
	LBrace       Token
	Items        []Item
	RBrace       Token
	Span         diag.Span
}

func (*Block) itemNode() {}

// NodeSpan returns the source span of the block.
func (b *Block) NodeSpan() diag.Span { return b.Span }

// LabelValues returns the decoded string value of each block label.
func (b *Block) LabelValues() []string {
	if len(b.Labels) == 0 {
		return nil
	}
	out := make([]string, len(b.Labels))
	for i, lbl := range b.Labels {
		if s, err := UnquoteString(lbl); err == nil {
			out[i] = s
		} else {
			out[i] = lbl.Raw
		}
	}
	return out
}

// BadItem preserves skipped tokens during panic-mode error recovery.
// Never present in a File when Parse returns zero SeverityError diagnostics.
type BadItem struct {
	Tokens []Token
	Span   diag.Span
}

func (*BadItem) itemNode() {}

// NodeSpan returns the source span of the bad item.
func (b *BadItem) NodeSpan() diag.Span { return b.Span }

// Expr is implemented by *LiteralExpr, *ConcatStringExpr, *IdentExpr,
// *VarRefExpr, *BlockBodyExpr, *DurationExpr, *ByteSizeExpr, *ListExpr,
// *ObjectExpr, *CallExpr, *InlineBlockExpr, and *BadExpr.
type Expr interface {
	Node
	exprNode()
}

// LiteralKind classifies a LiteralExpr.
type LiteralKind uint8

const (
	LiteralString LiteralKind = iota + 1 // Double-quoted "..." or raw multiline """..."""
	LiteralInt                           // Signed/unsigned integer token (no '.' or 'e'/'E')
	LiteralFloat                         // Floating-point number token (contains '.' or 'e'/'E')
	LiteralBool                          // Contextual true / false
	LiteralNull                          // Contextual null
)

// String returns the canonical name of the literal kind.
func (k LiteralKind) String() string {
	switch k {
	case LiteralString:
		return "String"
	case LiteralInt:
		return "Int"
	case LiteralFloat:
		return "Float"
	case LiteralBool:
		return "Bool"
	case LiteralNull:
		return "Null"
	default:
		return "Unknown"
	}
}

// LiteralExpr represents a string, integer, float, boolean, or null literal.
type LiteralExpr struct {
	Kind     LiteralKind
	Token    Token
	StrVal   string  // Valid when Kind == LiteralString (unescaped / dedented)
	BoolVal  bool    // Valid when Kind == LiteralBool
	FloatVal float64 // Valid when Kind == LiteralFloat
	Span     diag.Span
}

func (*LiteralExpr) exprNode() {}

// NodeSpan returns the source span of the literal.
func (e *LiteralExpr) NodeSpan() diag.Span { return e.Span }

// Int64Value parses the exact int64 value of a LiteralInt expression.
func (e *LiteralExpr) Int64Value() (int64, error) {
	if e.Kind != LiteralInt {
		return 0, fmt.Errorf("syntax: LiteralExpr has kind %s, not Int", e.Kind)
	}
	return strconv.ParseInt(e.Token.Raw, 10, 64)
}

// Uint64Value parses the exact uint64 value of a LiteralInt expression.
func (e *LiteralExpr) Uint64Value() (uint64, error) {
	if e.Kind != LiteralInt {
		return 0, fmt.Errorf("syntax: LiteralExpr has kind %s, not Int", e.Kind)
	}
	return strconv.ParseUint(e.Token.Raw, 10, 64)
}

// ConcatStringExpr represents a parenthesized sequence of adjacent string
// literals whose value is their concatenation:
//
//	(
//	  "stringA"
//	  "stringB"
//	)
type ConcatStringExpr struct {
	LParen Token
	Parts  []Token // One or more TokenString / TokenRawString tokens
	RParen Token
	Value  string // Pre-concatenated decoded string value
	Span   diag.Span
}

func (*ConcatStringExpr) exprNode() {}

// NodeSpan returns the source span of the concatenated string expression.
func (e *ConcatStringExpr) NodeSpan() diag.Span { return e.Span }

// IdentExpr represents a bare identifier expression (e.g., LEAST_REQUEST, TLSv1_2).
type IdentExpr struct {
	Token Token
	Span  diag.Span
}

func (*IdentExpr) exprNode() {}

// NodeSpan returns the source span of the identifier expression.
func (e *IdentExpr) NodeSpan() diag.Span { return e.Span }

// VarRefExpr represents a $<name> variable reference in expression position.
type VarRefExpr struct {
	Token Token // TokenVarRef ("$foo")
	Span  diag.Span
}

func (*VarRefExpr) exprNode() {}

// NodeSpan returns the source span of the variable reference expression.
func (e *VarRefExpr) NodeSpan() diag.Span { return e.Span }

// VarName returns the referenced variable name with its leading '$' stripped.
func (e *VarRefExpr) VarName() string { return VarName(e.Token) }

// BlockBodyExpr represents a { ... } block body on the RHS of a %let declaration,
// allowing attributes (with optional trailing commas) and nested blocks.
type BlockBodyExpr struct {
	LBrace Token
	Items  []Item  // *Attribute, *Block, *BadItem
	Commas []Token // Optional trailing ',' aligned with Items[i] (zero when omitted)
	RBrace Token
	Span   diag.Span
}

func (*BlockBodyExpr) exprNode() {}

// NodeSpan returns the source span of the block body expression.
func (e *BlockBodyExpr) NodeSpan() diag.Span { return e.Span }

// DurationExpr represents a duration literal with exact google.protobuf.Duration components.
type DurationExpr struct {
	Token   Token // TokenDuration (e.g., 30s, 1m30s, 1.5s, -5s)
	Seconds int64 // Exact google.protobuf.Duration seconds component
	Nanos   int32 // Exact google.protobuf.Duration nanos component (same sign as Seconds when non-zero)
	Span    diag.Span
}

func (*DurationExpr) exprNode() {}

// NodeSpan returns the source span of the duration expression.
func (e *DurationExpr) NodeSpan() diag.Span { return e.Span }

// ByteSizeExpr represents a non-negative integer byte-size literal.
type ByteSizeExpr struct {
	Token Token    // TokenByteSize (e.g., 64KiB, 1MiB)
	Bytes uint64   // Exact decoded byte count (e.g., 65536, 1048576)
	Unit  ByteUnit // Original unit suffix
	Span  diag.Span
}

func (*ByteSizeExpr) exprNode() {}

// NodeSpan returns the source span of the byte-size expression.
func (e *ByteSizeExpr) NodeSpan() diag.Span { return e.Span }

// ListExpr represents a [...] list literal.
type ListExpr struct {
	LBracket Token
	Elements []Expr
	Commas   []Token // Preserves exact comma trivia on parsed lists
	RBracket Token
	Span     diag.Span
}

func (*ListExpr) exprNode() {}

// NodeSpan returns the source span of the list expression.
func (e *ListExpr) NodeSpan() diag.Span { return e.Span }

// ObjectEntry represents a key = value entry inside an ObjectExpr.
type ObjectEntry struct {
	Key    Token // TokenIdent or TokenString
	Equals Token
	Value  Expr
	Comma  Token // Zero Token if omitted on final or newline-separated entry
	Span   diag.Span
}

// NodeSpan returns the source span of the object entry.
func (e *ObjectEntry) NodeSpan() diag.Span { return e.Span }

// KeyName returns the decoded object entry key string.
func (e *ObjectEntry) KeyName() string {
	if e.Key.Kind == TokenString || e.Key.Kind == TokenRawString {
		if s, err := UnquoteString(e.Key); err == nil {
			return s
		}
	}
	return e.Key.Raw
}

// ObjectExpr represents a { key = value, ... } object/map literal.
type ObjectExpr struct {
	LBrace  Token
	Entries []ObjectEntry
	RBrace  Token
	Span    diag.Span
}

func (*ObjectExpr) exprNode() {}

// NodeSpan returns the source span of the object expression.
func (e *ObjectExpr) NodeSpan() diag.Span { return e.Span }

// CallExpr represents a constructor call expression such as file("..."),
// inline("..."), or enum(99).
type CallExpr struct {
	Callee Token // TokenIdent
	LParen Token
	Args   []Expr
	Commas []Token
	RParen Token
	Span   diag.Span
}

func (*CallExpr) exprNode() {}

// NodeSpan returns the source span of the call expression.
func (e *CallExpr) NodeSpan() diag.Span { return e.Span }

// InlineBlockExpr represents a block appearing in expression position
// (e.g., typed "..." { ... }, typed a.B $cfg, any "..." { ... }, any_raw "..." { ... }, unknown_fields { ... })
// inside attribute values, ListExpr elements, or ObjectExpr map entries.
type InlineBlockExpr struct {
	Type    Token   // TokenIdent
	Labels  []Token // Zero or more TokenString / TokenQualifiedIdent labels (same line as Type)
	BodyRef Token   // Optional TokenVarRef replacing { items... } (e.g., typed a.B $cfg)
	LBrace  Token
	Items   []Item
	RBrace  Token
	Span    diag.Span
}

func (*InlineBlockExpr) exprNode() {}

// NodeSpan returns the source span of the inline block expression.
func (e *InlineBlockExpr) NodeSpan() diag.Span { return e.Span }

// LabelValues returns the decoded string value of each inline block label.
func (e *InlineBlockExpr) LabelValues() []string {
	if len(e.Labels) == 0 {
		return nil
	}
	out := make([]string, len(e.Labels))
	for i, lbl := range e.Labels {
		if s, err := UnquoteString(lbl); err == nil {
			out[i] = s
		} else {
			out[i] = lbl.Raw
		}
	}
	return out
}

// BadExpr is an error-recovery placeholder; never present when Parse has no SeverityError.
type BadExpr struct {
	Tokens []Token
	Span   diag.Span
}

func (*BadExpr) exprNode() {}

// NodeSpan returns the source span of the bad expression.
func (e *BadExpr) NodeSpan() diag.Span { return e.Span }

// Walk traverses the CST in pre-order rooted at node. If visit returns false
// for a node, Walk skips traversing that node's children.
func Walk(node Node, visit func(Node) bool) {
	if node == nil || !visit(node) {
		return
	}
	switch n := node.(type) {
	case *File:
		for _, item := range n.Items {
			Walk(item, visit)
		}
	case *Attribute:
		if n.Value != nil {
			Walk(n.Value, visit)
		}
	case *LetDecl:
		if n.Value != nil {
			Walk(n.Value, visit)
		}
	case *Block:
		for _, item := range n.Items {
			Walk(item, visit)
		}
	case *BlockBodyExpr:
		for _, item := range n.Items {
			Walk(item, visit)
		}
	case *ListExpr:
		for _, elem := range n.Elements {
			Walk(elem, visit)
		}
	case *ObjectExpr:
		for i := range n.Entries {
			Walk(&n.Entries[i], visit)
		}
	case *ObjectEntry:
		if n.Value != nil {
			Walk(n.Value, visit)
		}
	case *CallExpr:
		for _, arg := range n.Args {
			Walk(arg, visit)
		}
	case *InlineBlockExpr:
		for _, item := range n.Items {
			Walk(item, visit)
		}
	}
}

// Tokens collects all non-zero tokens of the File in exact source order.
func (f *File) Tokens() []Token {
	if f == nil {
		return nil
	}
	var toks []Token
	appendTok := func(t Token) {
		if !t.IsZero() {
			toks = append(toks, t)
		}
	}
	var walkItem func(Item)
	var walkExpr func(Expr)

	walkItem = func(item Item) {
		switch it := item.(type) {
		case *Attribute:
			appendTok(it.Key)
			appendTok(it.Equals)
			walkExpr(it.Value)
		case *LetDecl:
			appendTok(it.Directive)
			appendTok(it.Name)
			appendTok(it.Equals)
			walkExpr(it.Value)
		case *Block:
			appendTok(it.Type)
			for _, lbl := range it.Labels {
				appendTok(lbl)
			}
			appendTok(it.FoldedType)
			for _, lbl := range it.FoldedLabels {
				appendTok(lbl)
			}
			appendTok(it.BodyRef)
			appendTok(it.LBrace)
			for _, child := range it.Items {
				walkItem(child)
			}
			appendTok(it.RBrace)
		case *BadItem:
			for _, tok := range it.Tokens {
				appendTok(tok)
			}
		}
	}

	walkExpr = func(expr Expr) {
		switch e := expr.(type) {
		case *LiteralExpr:
			appendTok(e.Token)
		case *ConcatStringExpr:
			appendTok(e.LParen)
			for _, part := range e.Parts {
				appendTok(part)
			}
			appendTok(e.RParen)
		case *IdentExpr:
			appendTok(e.Token)
		case *VarRefExpr:
			appendTok(e.Token)
		case *BlockBodyExpr:
			appendTok(e.LBrace)
			for i, child := range e.Items {
				walkItem(child)
				if i < len(e.Commas) {
					appendTok(e.Commas[i])
				}
			}
			for i := len(e.Items); i < len(e.Commas); i++ {
				appendTok(e.Commas[i])
			}
			appendTok(e.RBrace)
		case *DurationExpr:
			appendTok(e.Token)
		case *ByteSizeExpr:
			appendTok(e.Token)
		case *ListExpr:
			appendTok(e.LBracket)
			for i, elem := range e.Elements {
				walkExpr(elem)
				if i < len(e.Commas) {
					appendTok(e.Commas[i])
				}
			}
			for i := len(e.Elements); i < len(e.Commas); i++ {
				appendTok(e.Commas[i])
			}
			appendTok(e.RBracket)
		case *ObjectExpr:
			appendTok(e.LBrace)
			for i := range e.Entries {
				ent := &e.Entries[i]
				appendTok(ent.Key)
				appendTok(ent.Equals)
				walkExpr(ent.Value)
				appendTok(ent.Comma)
			}
			appendTok(e.RBrace)
		case *CallExpr:
			appendTok(e.Callee)
			appendTok(e.LParen)
			for i, arg := range e.Args {
				walkExpr(arg)
				if i < len(e.Commas) {
					appendTok(e.Commas[i])
				}
			}
			for i := len(e.Args); i < len(e.Commas); i++ {
				appendTok(e.Commas[i])
			}
			appendTok(e.RParen)
		case *InlineBlockExpr:
			appendTok(e.Type)
			for _, lbl := range e.Labels {
				appendTok(lbl)
			}
			appendTok(e.BodyRef)
			appendTok(e.LBrace)
			for _, child := range e.Items {
				walkItem(child)
			}
			appendTok(e.RBrace)
		case *BadExpr:
			for _, tok := range e.Tokens {
				appendTok(tok)
			}
		}
	}

	for _, item := range f.Items {
		walkItem(item)
	}
	return toks
}

// ReconstructBytes reproduces the exact source bytes stored in a parsed CST by
// concatenating Leading + Raw + Trailing across all tokens plus EOFTrivia.
func (f *File) ReconstructBytes() []byte {
	if f == nil {
		return nil
	}
	var buf bytes.Buffer
	for _, tok := range f.Tokens() {
		for _, tr := range tok.Leading {
			buf.WriteString(tr.Text)
		}
		buf.WriteString(tok.Raw)
		for _, tr := range tok.Trailing {
			buf.WriteString(tr.Text)
		}
	}
	for _, tr := range f.EOFTrivia {
		buf.WriteString(tr.Text)
	}
	return buf.Bytes()
}
