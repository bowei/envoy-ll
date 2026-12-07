# `ell diff` Example

This directory contains a realistic API gateway upgrade scenario (`before.ell` → `after.ell`) designed to exercise `ell diff` in text, JSON, and interactive HTML modes.

## Files

- `before.ell` — Gateway v1 configuration (`https_ingress`, `internal_auth`, `api_v2`, `legacy_monolith`, `auth_service`).
- `after.ell` — Gateway v2 configuration introducing a canary traffic split, new search/metrics/ratelimit backends, updated TLS/retry settings, and deprecation of `legacy_monolith`.
- `diff.html` — Pre-generated interactive HTML structural diff (dark theme) produced from `before.ell` and `after.ell`.

## Usage

```bash
# Structural HTML diff (interactive UI with outline, Full Context / Changes-Only toggle, and references)
./bin/ell diff --html -o examples/diff/diff.html examples/diff/before.ell examples/diff/after.ell

# Try another color theme (dark, light, monokai, nord, solarized, ansi16)
./bin/ell diff --html --theme nord -o examples/diff/diff.html examples/diff/before.ell examples/diff/after.ell

# Semantic text diff
./bin/ell diff examples/diff/before.ell examples/diff/after.ell

# Structured JSON diff
./bin/ell diff --json examples/diff/before.ell examples/diff/after.ell
```

> Note: `ell diff` exits with code `3` when differences are found (and `0` when configurations are equivalent).

## What This Example Demonstrates

- **Structural vs. textual diffing**:
  - `stream_idle_timeout`: `1m` (`before.ell`) vs. `60s` (`after.ell`) → no diff.
  - `per_connection_buffer_limit`: `64KiB` (`before.ell`) vs. `65536` (`after.ell`) → no diff.
  - `cluster "auth_service"`: extra comments and formatting changes only → unchanged.
- **Outline view diff indicators**:
  - **Removed (red, `-`)**: `cluster "legacy_monolith"`, `%type_alias` `csrf`, `%let $legacy_circuit_breakers`.
  - **Added (green, `+`)**: `listener "metrics_ingress"`, `cluster "api_canary"`, `cluster "search_service"`, `cluster "ratelimit_service"`, `cluster "metrics_collector"`, `%type_alias` `ratelimit`, `%let $canary_circuit_breakers`.
  - **Modified (purple, `~`)**: `bootstrap`, `listener "https_ingress"`, `cluster "api_v2"`, `%let $default_retry`.
  - **Unchanged**: `listener "internal_auth"`, `cluster "auth_service"`, `%type_alias` `buffer`, `%let $shared_health_check`.
- **Full Context vs. Changes-Only toggle**:
  - Switching to **Changes-Only** collapses unchanged listeners (`internal_auth`), routes (`healthz`), and clusters (`auth_service`), while keeping changed ancestors visible.
- **Forward & backward reference navigation across A and B**:
  - Click any cluster name, `%type_alias` prefix, or `$let` reference (including removed references to `legacy_monolith` and added references to `api_canary` / `ratelimit_service`) to jump to its definition, or use backref badges and sidebar backrefs to jump back to every referencing site.
