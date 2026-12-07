" Vim indent file for Envoy Little Language (ELL)
" Language: Envoy Little Language (ELL)

if exists("b:did_indent")
  finish
endif
let b:did_indent = 1

setlocal indentexpr=GetEllIndent(v:lnum)
setlocal indentkeys=0{,0},0[,0],0(,0),!^F,o,O

let b:undo_indent = "setlocal indentexpr< indentkeys<"

if exists("*GetEllIndent")
  finish
endif

let s:cpo_save = &cpo
set cpo&vim

function! s:IsInRawString(lnum) abort
  let l:syn = synIDattr(synID(a:lnum, 1, 1), "name")
  return l:syn ==# "ellRawString"
endfunction

function! s:StripCommentAndStrings(line) abort
  " Replace quoted strings with empty quotes so braces/brackets inside strings
  " or '#' comments do not affect indentation.
  let l:out = substitute(a:line, '"\%(\\.\|[^"\\]\)*"', '""', 'g')
  let l:out = substitute(l:out, '#.*$', '', '')
  return substitute(l:out, '[ \t]\+$', '', '')
endfunction

function! GetEllIndent(lnum) abort
  " Preserve existing indentation inside multiline raw strings; when opening a
  " new blank line inside a raw string, inherit the previous line's indent.
  if a:lnum > 1 && s:IsInRawString(a:lnum) && s:IsInRawString(a:lnum - 1)
    let l:prev_raw = getline(a:lnum - 1)
    if l:prev_raw =~# '"""[ \t]*$' && l:prev_raw !~# '^[ \t]*"""[ \t]*$'
      return indent(a:lnum - 1) + shiftwidth()
    endif
    if getline(a:lnum) !~# '^[ \t]*$'
      return indent(a:lnum)
    endif
    return indent(a:lnum - 1)
  endif

  let l:prevnum = prevnonblank(a:lnum - 1)
  if l:prevnum == 0
    return 0
  endif

  let l:prevline = getline(l:prevnum)
  let l:curline = getline(a:lnum)

  " After closing '"""' of a raw string, dedent back to the enclosing attribute's indent.
  if l:prevline =~# '^[ \t]*"""[ \t]*$'
    let l:ind = indent(l:prevnum) - shiftwidth()
    if l:curline =~# '^[ \t]*[}\])]'
      let l:ind -= shiftwidth()
    endif
    return l:ind < 0 ? 0 : l:ind
  endif

  let l:ind = indent(l:prevnum)
  let l:clean_prev = s:StripCommentAndStrings(l:prevline)

  " Opening raw string on previous line indents the body by one level.
  if l:prevline =~# '"""[ \t]*$' && l:prevline !~# '^[ \t]*"""[ \t]*$'
    return l:ind + shiftwidth()
  endif

  " Increase indent after lines ending in an opening delimiter.
  if l:clean_prev =~# '[{\[(]$'
    let l:ind += shiftwidth()
  endif

  " Decrease indent when the current line starts with a closing delimiter.
  if l:curline =~# '^[ \t]*[}\])]'
    let l:ind -= shiftwidth()
  endif

  return l:ind < 0 ? 0 : l:ind
endfunction

let &cpo = s:cpo_save
unlet s:cpo_save
