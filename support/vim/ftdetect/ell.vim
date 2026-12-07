" Vim filetype detection for Envoy Little Language (ELL)
augroup filetypedetect_ell
  autocmd!
  autocmd BufRead,BufNewFile *.ell setfiletype ell
augroup END
