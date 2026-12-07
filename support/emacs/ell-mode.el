;;; ell-mode.el --- Major mode for Envoy Little Language (ELL) -*- lexical-binding: t; -*-

;; Author: Envoy Little Language contributors
;; Version: 0.1.0
;; Package-Requires: ((emacs "27.1"))
;; Keywords: languages, envoy, configuration
;; URL: https://github.com/envoy-little-lang/ell

;;; Commentary:

;; Major mode for editing Envoy Little Language (`.ell`) configuration files.
;;
;; Features:
;; - Syntax highlighting for `#` comments, `%type_alias` / `%let` directives,
;;   `$var` references, blocks, folded `typed`/`any`/`any_raw` headers,
;;   qualified type aliases (`alias.Message`, `alias."Quoted"`), bare/dotted/
;;   quoted keys, built-in constructors (`file`, `inline`, `inline_bytes`,
;;   `env`, `sds`, `enum`), strings with escape highlighting, multiline raw
;;   strings (`"""..."""`), durations, byte sizes, numbers, booleans, null,
;;   and bare enum constants.
;; - Automatic 2-space indentation matching `ell fmt`.
;; - Imenu integration for top-level resources, `%type_alias`, and `%let`.
;; - Buffer formatting via `ell-format-buffer` (`C-c C-f`).

;;; Code:

(require 'prog-mode)

(defgroup ell nil
  "Major mode for Envoy Little Language (ELL)."
  :group 'languages
  :prefix "ell-")

(defcustom ell-indent-offset 2
  "Number of spaces per indentation level in `ell-mode' (matches `ell fmt')."
  :type 'integer
  :safe #'integerp
  :group 'ell)

(defcustom ell-command "ell"
  "Path to the `ell' CLI executable used by `ell-format-buffer'."
  :type 'string
  :group 'ell)

;;; Faces

(defface ell-directive-face
  '((t :inherit font-lock-preprocessor-face))
  "Face for ELL file-local directives (`%type_alias', `%let')."
  :group 'ell)

(defface ell-variable-face
  '((t :inherit font-lock-variable-name-face :weight bold))
  "Face for ELL `%let' variable declarations and `$var' references."
  :group 'ell)

(defface ell-block-type-face
  '((t :inherit font-lock-function-name-face))
  "Face for ELL block type names (`listener', `cluster', `route', etc.)."
  :group 'ell)

(defface ell-type-keyword-face
  '((t :inherit font-lock-keyword-face))
  "Face for ELL type/escape block keywords (`typed', `any', `any_raw', `raw')."
  :group 'ell)

(defface ell-type-alias-face
  '((t :inherit font-lock-type-face))
  "Face for the alias prefix in qualified type labels (`alias.Message')."
  :group 'ell)

(defface ell-type-name-face
  '((t :inherit font-lock-type-face))
  "Face for protobuf type names in qualified or quoted type labels."
  :group 'ell)

(defface ell-key-face
  '((t :inherit font-lock-variable-name-face))
  "Face for ELL attribute and object keys (bare, dotted, and quoted)."
  :group 'ell)

(defface ell-builtin-face
  '((t :inherit font-lock-builtin-face))
  "Face for ELL built-in constructor calls (`file', `inline', `sds', `enum')."
  :group 'ell)

(defface ell-unit-literal-face
  '((t :inherit font-lock-constant-face))
  "Face for ELL duration (`30s', `1m30s') and byte-size (`64KiB', `1MiB') literals."
  :group 'ell)

(defface ell-number-face
  '((t :inherit font-lock-constant-face))
  "Face for ELL integer and floating-point literals."
  :group 'ell)

(defface ell-enum-face
  '((t :inherit font-lock-constant-face))
  "Face for ELL bare enum identifiers (`STRICT_DNS', `V3', `TLSv1_2')."
  :group 'ell)

(defface ell-escape-face
  '((t :inherit font-lock-regexp-grouping-backslash))
  "Face for valid escape sequences inside standard ELL double-quoted strings."
  :group 'ell)

(defface ell-sentinel-face
  '((t :inherit font-lock-doc-face))
  "Face for the `# ell:unmatched-comments' merge sentinel comment."
  :group 'ell)

;;; Syntax table and multiline raw string propertization

(defvar ell-mode-syntax-table
  (let ((st (make-syntax-table)))
    ;; '#' starts a line comment; newline ends it.
    (modify-syntax-entry ?# "<" st)
    (modify-syntax-entry ?\n ">" st)
    ;; Double-quoted strings with backslash escapes.
    (modify-syntax-entry ?\" "\"" st)
    (modify-syntax-entry ?\\ "\\" st)
    ;; Underscore is part of symbols/identifiers.
    (modify-syntax-entry ?_ "_" st)
    ;; Paired delimiters.
    (modify-syntax-entry ?\{ "(}" st)
    (modify-syntax-entry ?\} "){" st)
    (modify-syntax-entry ?\[ "(]" st)
    (modify-syntax-entry ?\] ")[" st)
    (modify-syntax-entry ?\( "()" st)
    (modify-syntax-entry ?\) ")(" st)
    ;; Punctuation.
    (modify-syntax-entry ?= "." st)
    (modify-syntax-entry ?, "." st)
    (modify-syntax-entry ?. "." st)
    (modify-syntax-entry ?% "." st)
    (modify-syntax-entry ?$ "." st)
    (modify-syntax-entry ?- "." st)
    (modify-syntax-entry ?/ "." st)
    (modify-syntax-entry ?* "." st)
    st)
  "Syntax table for `ell-mode'.")

(defun ell--neutralize-raw-string-body (start end)
  "Give quotes and backslashes in raw string region START..END punctuation syntax."
  (save-excursion
    (goto-char start)
    (while (re-search-forward "[\"\\]" end t)
      (put-text-property (match-beginning 0) (match-end 0)
                         'syntax-table (string-to-syntax ".")))))

(defun ell--syntax-propertize-raw-string-continuation (end)
  "Propertize an open `\"\"\"' raw string through closing `\"\"\"' or END."
  (let ((ppss (syntax-ppss)))
    (when (eq t (nth 3 ppss))
      (let ((body-start (point)))
        (if (search-forward "\"\"\"" end 'move)
            (let ((close-start (- (point) 3)))
              (ell--neutralize-raw-string-body body-start close-start)
              (put-text-property close-start (+ close-start 2)
                                 'syntax-table (string-to-syntax "."))
              (put-text-property (+ close-start 2) (point)
                                 'syntax-table (string-to-syntax "|")))
          (ell--neutralize-raw-string-body body-start (point)))))))

(defun ell-syntax-propertize (start end)
  "Apply syntax properties for multiline `\"\"\"...\"\"\"' raw strings in START..END."
  (goto-char start)
  (ell--syntax-propertize-raw-string-continuation end)
  (while (< (point) end)
    (if (search-forward "\"\"\"" end 'move)
        (let* ((open-start (- (point) 3))
               (ppss (save-excursion (syntax-ppss open-start))))
          ;; Ignore '"""' inside comments or standard double-quoted strings.
          (when (and (not (nth 4 ppss))
                     (not (nth 3 ppss)))
            ;; Mark first '"' as generic string fence '|' and the other two as punctuation.
            (put-text-property open-start (1+ open-start)
                               'syntax-table (string-to-syntax "|"))
            (put-text-property (1+ open-start) (point)
                               'syntax-table (string-to-syntax "."))
            (ell--syntax-propertize-raw-string-continuation end)))
      (goto-char end))))

;;; Font-lock matchers and rules

(defun ell--match-string-escape (limit)
  "Match valid escape sequences inside standard `\"...\"' strings up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward
                 "\\\\\\(?:[\"\\\\nrtbf]\\|u[0-9A-Fa-f]\\{4\\}\\|U[0-9A-Fa-f]\\{8\\}\\)"
                 limit t))
      (let ((ppss (save-excursion (syntax-ppss (match-beginning 0)))))
        (when (eq ?\" (nth 3 ppss))
          (setq found t))))
    found))

(defun ell--match-invalid-string-escape (limit)
  "Match invalid escape sequences inside standard `\"...\"' strings up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward "\\\\." limit t))
      (let* ((beg (match-beginning 0))
             (ppss (save-excursion (syntax-ppss beg))))
        (when (and (eq ?\" (nth 3 ppss))
                   (not (save-excursion
                          (goto-char beg)
                          (looking-at
                           "\\\\\\(?:[\"\\\\nrtbf]\\|u[0-9A-Fa-f]\\{4\\}\\|U[0-9A-Fa-f]\\{8\\}\\)"))))
          (setq found t))))
    found))

(defun ell--match-quoted-key (limit)
  "Match quoted attribute/object keys (`\"key\" =') up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward
                 "\\(\"\\(?:\\\\.\\|[^\"\\\\\n]\\)*\"\\)[ \t]*="
                 limit t))
      (let* ((beg (match-beginning 1))
             (ppss (save-excursion (syntax-ppss beg))))
        (when (and (not (nth 3 ppss))
                   (not (nth 4 ppss)))
          (setq found t))))
    found))

(defun ell--match-qualified-quoted-type (limit)
  "Match qualified type labels with quoted segment (`alias.\"Msg\"') up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward
                 "\\_<\\([A-Za-z_][A-Za-z0-9_]*\\)\\.\\(\"\\(?:\\\\.\\|[^\"\\\\\n]\\)*\"\\)"
                 limit t))
      (let* ((beg (match-beginning 1))
             (ppss (save-excursion (syntax-ppss beg))))
        (when (and (not (nth 3 ppss))
                   (not (nth 4 ppss)))
          (setq found t))))
    found))

(defun ell--match-type-string-label (limit)
  "Match quoted type label after `typed', `any', `any_raw', or `protocol_option'.
Searches up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward
                 "\\_<\\(?:typed\\|any\\|any_raw\\|protocol_option\\)\\_>[ \t]+\\(\"\\(?:\\\\.\\|[^\"\\\\\n]\\)*\"\\)"
                 limit t))
      (let* ((beg (match-beginning 0))
             (ppss (save-excursion (syntax-ppss beg))))
        (when (and (not (nth 3 ppss))
                   (not (nth 4 ppss)))
          (setq found t))))
    found))

(defun ell--match-sentinel-comment (limit)
  "Match `# ell:unmatched-comments' sentinel inside comments up to LIMIT."
  (let (found)
    (while (and (not found)
                (re-search-forward "# ell:unmatched-comments\\_>" limit t))
      (when (nth 4 (save-excursion (syntax-ppss (match-end 0))))
        (setq found t)))
    found))

(defconst ell-font-lock-keywords
  `(
    ;; Merge sentinel inside '#' comments.
    (ell--match-sentinel-comment 0 'ell-sentinel-face t)

    ;; Escapes inside standard double-quoted strings (ignored inside raw """...""").
    (ell--match-string-escape 0 'ell-escape-face t)
    (ell--match-invalid-string-escape 0 'font-lock-warning-face t)

    ;; Unsupported C-style comments (lexer error E1008).
    ("//.*$" 0 'font-lock-warning-face)
    ("/\\*\\(?:.\\|\n\\)*?\\*/" 0 'font-lock-warning-face)

    ;; File-local directives (%type_alias, %let) and $var references.
    ("\\(?:^\\|[^A-Za-z0-9_.]\\)\\(%[A-Za-z_][A-Za-z0-9_]*\\)\\_>"
     1 'ell-directive-face)
    ("\\(?:^\\|[^A-Za-z0-9_.]\\)\\(\\$[A-Za-z_][A-Za-z0-9_]*\\)\\_>"
     1 'ell-variable-face)

    ;; Attribute and object keys: quoted, dotted, and bare.
    ;; Ordered before keywords/booleans/blocks so contextual names work as keys.
    (ell--match-quoted-key 1 'ell-key-face t)
    ("\\(?:^\\|[^A-Za-z0-9_.%$]\\)\\([A-Za-z_][A-Za-z0-9_]*\\(?:\\.[A-Za-z_][A-Za-z0-9_]*\\)+\\)[ \t]*="
     1 'ell-key-face)
    ("\\(?:^\\|[^A-Za-z0-9_.%$]\\)\\([A-Za-z_][A-Za-z0-9_]*\\)[ \t]*="
     1 'ell-key-face)

    ;; Built-in constructor calls: file(), inline(), inline_bytes(), env(), sds(), enum().
    ("\\_<\\(file\\|inline\\|inline_bytes\\|env\\|sds\\|enum\\)\\_>[ \t]*("
     1 'ell-builtin-face)

    ;; Quoted type label following typed / any / any_raw / protocol_option.
    (ell--match-type-string-label 1 'ell-type-name-face t)

    ;; Type-keyword blocks and escape blocks.
    ("\\_<\\(typed\\|any\\|any_raw\\|protocol_option\\)\\_>\\(?:[ \t]*{\\|[ \t]+\\(?:\"\\|[A-Za-z_][A-Za-z0-9_]*\\.\\|\\$[A-Za-z_]\\)\\)"
     1 'ell-type-keyword-face)
    ("\\_<\\(raw\\|unknown_fields\\)\\_>\\(?:[ \t]*{\\|[ \t]+\\$[A-Za-z_]\\)"
     1 'ell-type-keyword-face)

    ;; General block headers: ident followed on the same line by '{', '"', alias., or $var.
    ("\\_<\\([a-z_][A-Za-z0-9_]*\\)\\_>\\(?:[ \t]*{\\|[ \t]+\\(?:\"\\|[A-Za-z_][A-Za-z0-9_]*\\.\\|\\$[A-Za-z_]\\)\\)"
     1 'ell-block-type-face)

    ;; Qualified type labels: alias.Message, alias.Outer.Inner, alias."Quoted".
    (ell--match-qualified-quoted-type
     (1 'ell-type-alias-face)
     (2 'ell-type-name-face t))
    ("\\_<\\([A-Za-z_][A-Za-z0-9_]*\\)\\.\\([A-Za-z_][A-Za-z0-9_]*\\(?:\\.[A-Za-z_][A-Za-z0-9_]*\\)*\\)\\_>"
     (1 'ell-type-alias-face)
     (2 'ell-type-name-face))

    ;; Contextual value keywords (true, false, null).
    ("\\_<\\(true\\|false\\|null\\)\\_>" 1 'font-lock-constant-face)

    ;; Byte-size literals (non-negative integer + case-sensitive SI/IEC unit).
    ("\\(?:^\\|[^A-Za-z0-9_.$%-]\\)\\(\\(?:0\\|[1-9][0-9]*\\)\\(?:KiB\\|MiB\\|GiB\\|TiB\\|KB\\|MB\\|GB\\|TB\\|B\\)\\)\\_>"
     1 'ell-unit-literal-face)

    ;; Duration literals: fractional single-unit or compound integer units.
    ("\\(?:^\\|[^A-Za-z0-9_.$%]\\)\\(-?\\(?:0\\|[1-9][0-9]*\\)\\.[0-9]+\\(?:ms\\|us\\|µs\\|μs\\|ns\\|h\\|m\\|s\\)\\)\\_>"
     1 'ell-unit-literal-face)
    ("\\(?:^\\|[^A-Za-z0-9_.$%]\\)\\(-?\\(?:0\\|[1-9][0-9]*\\)\\(?:ms\\|us\\|µs\\|μs\\|ns\\|h\\|m\\|s\\)\\(?:\\(?:0\\|[1-9][0-9]*\\)\\(?:ms\\|us\\|µs\\|μs\\|ns\\|m\\|s\\)\\)*\\)\\_>"
     1 'ell-unit-literal-face)

    ;; Numeric literals (integers and floats).
    ("\\(?:^\\|[^A-Za-z0-9_.$%]\\)\\(-?\\(?:0\\|[1-9][0-9]*\\)\\(?:\\.[0-9]+\\)?\\(?:[eE][+-]?[0-9]+\\)?\\)\\_>"
     1 'ell-number-face)

    ;; Bare enum identifiers (e.g. STATIC, STRICT_DNS, V3, TLSv1_2, NotFound).
    ("\\_<\\([A-Z][A-Za-z0-9_]*\\)\\_>" 1 'ell-enum-face))
  "Font-lock keyword specifications for `ell-mode'.")

;;; Indentation

(defun ell--calculate-indent ()
  "Calculate the target indentation column for the current line."
  (save-excursion
    (beginning-of-line)
    (let* ((bol (point))
           (ppss (syntax-ppss bol))
           (in-string (nth 3 ppss)))
      (cond
       ;; Inside a multiline raw string (`"""..."""').
       ((eq t in-string)
        (let* ((str-start (nth 8 ppss))
               (open-indent (save-excursion
                              (goto-char str-start)
                              (current-indentation)))
               (base-indent (+ open-indent ell-indent-offset)))
          (back-to-indentation)
          (cond
           ;; Closing '"""' aligns to enclosing attribute indent + ell-indent-offset.
           ((looking-at "\"\"\"[ \t]*$") base-indent)
           ;; Preserve existing indentation >= base-indent; otherwise align to base-indent.
           ((and (not (eolp)) (>= (current-indentation) base-indent))
            (current-indentation))
           (t base-indent))))
       ;; Normal code: anchor to the line containing the innermost open delimiter.
       (t
        (let ((paren-pos (nth 1 ppss)))
          (if (not paren-pos)
              0
            (let ((opener-indent (save-excursion
                                   (goto-char paren-pos)
                                   (current-indentation))))
              (back-to-indentation)
              (if (looking-at "[]})]")
                  opener-indent
                (+ opener-indent ell-indent-offset))))))))))

(defun ell-indent-line ()
  "Indent the current line according to ELL canonical formatting rules."
  (interactive)
  (let* ((target (ell--calculate-indent))
         (offset (- (current-column) (current-indentation))))
    (when (integerp target)
      (indent-line-to (max 0 target))
      (when (> offset 0)
        (forward-char offset)))))

;;; Formatting command

(defun ell-format-buffer ()
  "Format the current buffer using `ell fmt'."
  (interactive)
  (unless (executable-find ell-command)
    (user-error "Cannot find `%s' executable in PATH" ell-command))
  (let ((tmp-err (make-temp-file "ell-fmt-err"))
        (out-buf (generate-new-buffer " *ell-fmt-out*"))
        (orig-point (point))
        (orig-window-start (window-start)))
    (unwind-protect
        (let ((status (call-process-region
                       (point-min) (point-max)
                       ell-command nil (list out-buf tmp-err) nil "fmt")))
          (if (zerop status)
              (progn
                (unless (zerop (compare-buffer-substrings
                                (current-buffer) (point-min) (point-max)
                                out-buf nil nil))
                  (replace-buffer-contents out-buf))
                (goto-char (min orig-point (point-max)))
                (set-window-start (selected-window)
                                  (min orig-window-start (point-max)))
                (message "Formatted buffer with `%s fmt'" ell-command))
            (let ((err-msg (with-temp-buffer
                             (insert-file-contents tmp-err)
                             (string-trim (buffer-string)))))
              (user-error "ell fmt failed: %s" err-msg))))
      (when (buffer-live-p out-buf)
        (kill-buffer out-buf))
      (when (file-exists-p tmp-err)
        (delete-file tmp-err)))))

;;; Imenu

(defconst ell-imenu-generic-expression
  '(("Directives" "^[ \t]*\\(%let[ \t]+\\$[A-Za-z_][A-Za-z0-9_]*\\|%type_alias\\)\\_>" 1)
    ("Bootstrap" "^[ \t]*\\(bootstrap\\)[ \t]*{" 1)
    ("Listeners" "^[ \t]*listener[ \t]+\"\\([^\"]+\\)\"" 1)
    ("Clusters" "^[ \t]*cluster[ \t]+\"\\([^\"]+\\)\"" 1)
    ("Route Configs" "^[ \t]*route_config[ \t]+\"\\([^\"]+\\)\"" 1)
    ("Endpoints" "^[ \t]*endpoints[ \t]+\"\\([^\"]+\\)\"" 1)
    ("Secrets" "^[ \t]*secret[ \t]+\"\\([^\"]+\\)\"" 1))
  "Imenu index patterns for `ell-mode'.")

;;; Keymap & mode definition

(defvar ell-mode-map
  (let ((map (make-sparse-keymap)))
    (define-key map (kbd "C-c C-f") #'ell-format-buffer)
    map)
  "Keymap for `ell-mode'.")

;;;###autoload
(define-derived-mode ell-mode prog-mode "ELL"
  "Major mode for editing Envoy Little Language (`.ell') files.

\\{ell-mode-map}"
  :syntax-table ell-mode-syntax-table
  :group 'ell

  ;; Comments: '#' line comments only.
  (setq-local comment-start "# ")
  (setq-local comment-end "")
  (setq-local comment-start-skip "#+[ \t]*")
  (setq-local comment-use-syntax t)

  ;; Canonical 2-space indentation, never tabs.
  (setq-local indent-tabs-mode nil)
  (setq-local tab-width ell-indent-offset)
  (setq-local indent-line-function #'ell-indent-line)
  (setq-local electric-indent-chars
              (append '(?\} ?\] ?\)) electric-indent-chars))

  ;; Syntax propertization for multiline raw strings.
  (setq-local syntax-propertize-function #'ell-syntax-propertize)
  (add-hook 'syntax-propertize-extend-region-functions
            #'syntax-propertize-wholelines nil t)
  (setq-local font-lock-multiline t)

  ;; Case-sensitive font-lock.
  (setq-local font-lock-defaults '(ell-font-lock-keywords nil nil))

  ;; Imenu navigation.
  (setq-local imenu-generic-expression ell-imenu-generic-expression))

;;;###autoload
(add-to-list 'auto-mode-alist '("\\.ell\\'" . ell-mode))

(provide 'ell-mode)

;;; ell-mode.el ends here
