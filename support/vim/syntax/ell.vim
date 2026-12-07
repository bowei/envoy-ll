" Vim syntax file
" Language: Envoy Little Language (ELL)
" Maintainer: Envoy Little Language contributors
" Filenames: *.ell

if exists("b:current_syntax")
  finish
endif

let s:cpo_save = &cpo
set cpo&vim

syntax case match

" Comments: ELL supports '#' line comments only.
syntax keyword ellTodo contained TODO FIXME XXX NOTE HACK
syntax match ellSentinel contained "# ell:unmatched-comments\>"
syntax match ellComment "#.*$" contains=ellTodo,ellSentinel,@Spell

" Unsupported C-style comments (lexer error E1008).
syntax match ellCommentError "//.*$"
syntax region ellBlockCommentError start="/\*" end="\*/"

" Structural punctuation and delimiters.
syntax match ellPunct "[{}\[\](),=]"

" Numeric literals (integers and floats, no leading zeros).
" Define ellFloat after ellNumber so floats take precedence over integer prefixes.
syntax match ellNumber "\%([A-Za-z0-9_.$%]\)\@<!-\=\%(0\|[1-9][0-9]*\)\>"
syntax match ellFloat "\%([A-Za-z0-9_.$%]\)\@<!-\=\%(0\|[1-9][0-9]*\)\%(\.[0-9]\+\%([eE][+-]\=[0-9]\+\)\=\|[eE][+-]\=[0-9]\+\)\>"

" Duration literals: optional '-', single fractional unit or compound units
" (h, m, s, ms, us / µs / μs, ns). Defined after ellNumber/ellFloat to take precedence.
syntax match ellDuration "\%([A-Za-z0-9_.$%]\)\@<!-\=\%(0\|[1-9][0-9]*\)\.[0-9]\+\%(ms\|us\|µs\|μs\|ns\|h\|m\|s\)\>"
syntax match ellDuration "\%([A-Za-z0-9_.$%]\)\@<!-\=\%(0\|[1-9][0-9]*\)\%(ms\|us\|µs\|μs\|ns\|h\|m\|s\)\%(\%(0\|[1-9][0-9]*\)\%(ms\|us\|µs\|μs\|ns\|m\|s\)\)*\>"

" Byte-size literals: non-negative integer + case-sensitive SI/IEC unit.
syntax match ellByteSize "\%([A-Za-z0-9_.$%-]\)\@<!\%(0\|[1-9][0-9]*\)\%(KiB\|MiB\|GiB\|TiB\|KB\|MB\|GB\|TB\|B\)\>"

" Bare enum identifiers (e.g. STATIC, STRICT_DNS, V3, TLSv1_2, NotFound).
syntax match ellEnum "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<![A-Z][A-Za-z0-9_]*\>\%([ \t]*[=({.]\)\@!"

" Contextual value keywords (true, false, null) — only in expression position.
syntax match ellBoolean "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<!\<\%(true\|false\)\>\%([ \t]*[=({.]\)\@!"
syntax match ellNull "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<!\<null\>\%([ \t]*[=({.]\)\@!"

" Built-in constructor calls: file(), inline(), inline_bytes(), env(), sds(), enum().
syntax match ellBuiltinFunc "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<!\<\%(file\|inline\|inline_bytes\|env\|sds\|enum\)\>\%([ \t]*(\)\@="

" File-local directives (%type_alias, %let) and variable references ($name).
syntax match ellDirective "\%([A-Za-z0-9_]\)\@<!%[A-Za-z_][A-Za-z0-9_]*\>"
syntax match ellVarRef "\%([A-Za-z0-9_]\)\@<!\$[A-Za-z_][A-Za-z0-9_]*\>"

" Qualified type labels: alias.Message, alias.Outer.Inner, alias."Quoted".
syntax match ellQualifiedDot contained "\." nextgroup=ellQualifiedRest,ellQualifiedQuoted
syntax match ellQualifiedRest contained "[A-Za-z_][A-Za-z0-9_]*\%(\.[A-Za-z_][A-Za-z0-9_]*\)*" contains=ellKeyDot
syntax region ellQualifiedQuoted contained start=+"+ skip=+\\\\\|\\"+ end=+"+ oneline contains=ellStringEscape,ellStringEscapeError
syntax match ellQualifiedType +\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<![A-Za-z_][A-Za-z0-9_]*\ze\.\%([A-Za-z_][A-Za-z0-9_]*\|"\)+ nextgroup=ellQualifiedDot

" Block headers: general block types, escape blocks, and type-keyword blocks.
" Only matches when followed on the same line by '{', string label, qualified label, or '$var'.
syntax region ellBlockLabel contained start=+"+ skip=+\\\\\|\\"+ end=+"+ oneline contains=ellStringEscape,ellStringEscapeError nextgroup=ellBlockLabel,ellTypeKeyword skipwhite
syntax region ellTypeLabel contained start=+"+ skip=+\\\\\|\\"+ end=+"+ oneline contains=ellStringEscape,ellStringEscapeError

syntax match ellBlockType +\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<![a-z_][A-Za-z0-9_]*\>\%([ \t]*{\|[ \t]\+\%("\|[A-Za-z_][A-Za-z0-9_]*\.\|\$[A-Za-z_]\)\)\@=+ nextgroup=ellBlockLabel skipwhite
syntax match ellEscapeBlock +\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<!\<\%(raw\|unknown_fields\)\>\%([ \t]*{\|[ \t]\+\$[A-Za-z_]\)\@=+
syntax match ellTypeKeyword +\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<!\<\%(typed\|any\|any_raw\|protocol_option\)\>\%([ \t]*{\|[ \t]\+\%("\|[A-Za-z_][A-Za-z0-9_]*\.\|\$[A-Za-z_]\)\)\@=+ nextgroup=ellTypeLabel,ellQualifiedType skipwhite

" Attribute and object keys (bare and dotted) — defined after qualified labels and
" block types so 'key =' always takes precedence.
syntax match ellKeyDot contained "\."
syntax match ellKey "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<![A-Za-z_][A-Za-z0-9_]*\>\%([ \t]*=\)\@="
syntax match ellDottedKey "\%(\.\|\$\|%\|[A-Za-z0-9_]\)\@<![A-Za-z_][A-Za-z0-9_]*\%(\.[A-Za-z_][A-Za-z0-9_]*\)\+\%([ \t]*=\)\@=" contains=ellKeyDot

" String escapes inside standard double-quoted strings.
syntax match ellStringEscapeError contained "\\."
syntax match ellStringEscape contained "\\[\"\\nrtbf]"
syntax match ellStringEscape contained "\\u\x\{4}"
syntax match ellStringEscape contained "\\U\x\{8}"

" Standard single-line strings, quoted attribute keys, and raw multiline strings.
" Order matters: ellQuotedKey overrides ellString when followed by '=', and
" ellRawString overrides both when starting with '"""'.
syntax region ellString start=+"+ skip=+\\\\\|\\"+ end=+"+ oneline contains=ellStringEscape,ellStringEscapeError,@Spell
syntax match ellQuotedKey +\%(\.\)\@<!"\%(\\.\|[^"\\\n]\)*"\%([ \t]*=\)\@=+ contains=ellStringEscape,ellStringEscapeError
syntax region ellRawString start=+"""+ end=+"""+

" Keep multiline raw strings synchronized cleanly across edits.
syntax sync minlines=100

" Default highlight links.
highlight default link ellComment           Comment
highlight default link ellTodo              Todo
highlight default link ellSentinel          SpecialComment
highlight default link ellCommentError      Error
highlight default link ellBlockCommentError Error

highlight default link ellDirective         PreProc
highlight default link ellVarRef            Special

highlight default link ellBlockType         Statement
highlight default link ellTypeKeyword       Keyword
highlight default link ellEscapeBlock       Keyword
highlight default link ellBlockLabel        String
highlight default link ellTypeLabel         Type

highlight default link ellQualifiedType     Structure
highlight default link ellQualifiedDot      Delimiter
highlight default link ellQualifiedRest     Type
highlight default link ellQualifiedQuoted   Type

highlight default link ellKey               Identifier
highlight default link ellDottedKey         Identifier
highlight default link ellQuotedKey         Identifier
highlight default link ellKeyDot            Delimiter

highlight default link ellBuiltinFunc       Function

highlight default link ellString            String
highlight default link ellRawString         String
highlight default link ellStringEscape      SpecialChar
highlight default link ellStringEscapeError Error

highlight default link ellNumber            Number
highlight default link ellFloat             Float
highlight default link ellDuration          Number
highlight default link ellByteSize          Number
highlight default link ellBoolean           Boolean
highlight default link ellNull              Constant
highlight default link ellEnum              Constant

highlight default link ellPunct             Delimiter

let b:current_syntax = "ell"

let &cpo = s:cpo_save
unlet s:cpo_save
