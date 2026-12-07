# Emacs Support for ELL

Major mode (`ell-mode`) for Envoy Little Language (`.ell`) files.

## Features

- Full syntax highlighting for comments (`#`), directives (`%type_alias`, `%let`), `$var` references, blocks, folded `typed`/`any`/`any_raw` headers, qualified type aliases (`alias.Message`, `alias."Quoted"`), bare/dotted/quoted keys, built-in constructors (`file`, `inline`, `inline_bytes`, `env`, `sds`, `enum`), strings with escape highlighting, multiline raw strings (`"""..."""`), durations, byte sizes, numbers, booleans, `null`, and bare enum identifiers.
- Automatic 2-space indentation matching `ell fmt` (including multiline raw strings and folded inline blocks).
- Imenu index for `%let`, `%type_alias`, `bootstrap`, `listener`, `cluster`, `route_config`, `endpoints`, and `secret`.
- `M-x ell-format-buffer` (bound to `C-c C-f`) to format the current buffer with `ell fmt`.

## Installation

### Manual (`init.el`)

```elisp
(add-to-list 'load-path "/path/to/envoy-little-lang/support/emacs")
(require 'ell-mode)
```

### `use-package`

```elisp
(use-package ell-mode
  :load-path "/path/to/envoy-little-lang/support/emacs"
  :mode "\\.ell\\'")
```

### Customization

Run `M-x customize-group RET ell RET` to configure `ell-indent-offset`, `ell-command`, or any `ell-*-face`.
