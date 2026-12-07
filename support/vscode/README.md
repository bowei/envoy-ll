# VS Code Support for ELL

Syntax highlighting and language configuration for Envoy Little Language (`.ell`) files in Visual Studio Code.

## Files

- `package.json` — VS Code extension manifest registering the `ell` language (`.ell`) and TextMate grammar (`source.ell`)
- `language-configuration.json` — `#` line comment toggling, bracket matching, auto-closing pairs (including `"""..."""`), folding, and indentation rules
- `syntaxes/ell.tmLanguage.json` — TextMate grammar for ELL comments, directives (`%type_alias`, `%let`), `$var` references, blocks, folded `typed`/`any`/`any_raw` headers, qualified type aliases, bare/dotted/quoted keys, built-in constructors, strings, raw multiline strings, durations, byte sizes, numbers, booleans, `null`, and bare enum identifiers

## Installation

### Local symlink (fastest for development)

```sh
ln -s /path/to/envoy-little-lang/support/vscode ~/.vscode/extensions/ell-lang
```

Then reload VS Code (`Developer: Reload Window`).

### Package as `.vsix`

```sh
cd support/vscode
npx @vscode/vsce package
code --install-extension ell-lang-0.1.0.vsix
```
