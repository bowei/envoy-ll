" Vim filetype plugin for Envoy Little Language (ELL)
" Language: Envoy Little Language (ELL)

if exists("b:did_ftplugin")
  finish
endif
let b:did_ftplugin = 1

let s:cpo_save = &cpo
set cpo&vim

" Canonical formatting: 2 spaces per indent level, no tabs (matches `ell fmt`).
setlocal expandtab
setlocal shiftwidth=2
setlocal softtabstop=2
setlocal tabstop=2

" '#' line comments only.
setlocal comments=:#
setlocal commentstring=#\ %s
setlocal formatoptions-=t formatoptions+=croql

" Identifiers match [A-Za-z_][A-Za-z0-9_]*.
setlocal iskeyword=@,48-57,_,192-255

let b:undo_ftplugin = "setlocal expandtab< shiftwidth< softtabstop< tabstop< comments< commentstring< formatoptions< iskeyword<"

if executable("ell")
  setlocal formatprg=ell\ fmt
  let b:undo_ftplugin .= " formatprg<"
endif

let &cpo = s:cpo_save
unlet s:cpo_save
