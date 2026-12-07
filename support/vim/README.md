# Vim / Neovim Support for ELL

Syntax highlighting, filetype detection, indentation, and formatting integration for Envoy Little Language (`.ell`) files.

## Files

- `ftdetect/ell.vim` — detects `*.ell` files as `filetype=ell`
- `syntax/ell.vim` — syntax highlighting for ELL directives, variables, blocks, folded type headers, qualified type aliases, dotted/quoted keys, durations, byte sizes, strings, raw multiline strings, enums, built-in constructors, and comments
- `ftplugin/ell.vim` — 2-space indentation, `#` comment configuration, and `formatprg=ell fmt`
- `indent/ell.vim` — automatic indentation for blocks, lists, objects, concatenated strings, and multiline raw strings

## Installation

### Vim (native packages)

```sh
mkdir -p ~/.vim/pack/ell/start
ln -s /path/to/envoy-little-lang/support/vim ~/.vim/pack/ell/start/ell
```

Or copy the subdirectories directly into `~/.vim/`:

```sh
cp -r support/vim/{ftdetect,ftplugin,indent,syntax} ~/.vim/
```

### Neovim (`lazy.nvim`)

```lua
{
  dir = "/path/to/envoy-little-lang/support/vim",
  name = "ell.vim",
}
```

Or symlink into Neovim's package directory:

```sh
mkdir -p ~/.local/share/nvim/site/pack/ell/start
ln -s /path/to/envoy-little-lang/support/vim ~/.local/share/nvim/site/pack/ell/start/ell
```

### Formatting

When `ell` is on your `PATH`, `gq` (e.g., `gggqG`) formats the buffer via `ell fmt`.
