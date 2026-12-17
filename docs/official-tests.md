# Official test triage

The manifests in `testdata/` are allowlists of suites that pass on go-mrbvm.
They are not a claim that the full upstream suite passes. They target the
**mruby 4.1.1 tag** test tree.

## Current coverage

| Area | Included | Available | Notes |
| --- | ---: | ---: | --- |
| Core (`mruby/test/t`) | 41 | 47 | mruby 4.1.1 tag |
| mrbgem test files | 50 | 88 | 37 gems; host I/O and C-helper gems remain excluded |

## Core exclusions

| File | Reason |
| --- | --- |
| `codegen.rb` | requires compiler edge cases not yet accepted by go-mrbc |
| `env.rb` | depends on the C test helpers `__env_*` and mruby's env internals |
| `gc.rb` | depends on the C helper `__gc_add_region_undersized`; the VM-level `GC.stat`/`ObjectSpace` APIs are implemented |
| `syntax.rb` | contains parser/generator constructs go-mrbc does not currently accept |
| `sysfail.rb` | C test helper / GC failure injection |
| `vformat.rb` | depends on the C `TestVFormat` helper |

The development-tree files `autoload.rb`, `shareable_constant.rb`, and
`refinement.rb` are not present in the mruby 4.1.1 tag and are not part of
the 4.1.1 manifest.

## mrbgem categories

The missing mrbgem files fall into these groups:

- **Host integration not implemented**: `mruby-socket`, `mruby-dir`,
  `mruby-io`, `mruby-task`, `mruby-encoding*`, `mruby-encoding-transcode`.
  `ENV`, `Signal`, `Process`, `Time`, and `sleep` are now implemented and
  included in the 4.1.1 manifest.
- **C test helpers / GC internals**: `mruby-os-memsize` (`__memsize_*`
  helpers), `mruby-test-inline-struct`, `mruby-binding`,
  `mruby-proc-binding`, `mruby-proc-ext`, `mruby-error`, and the
  `mruby-compiler/test/mruby_compat.rb` helper checks.
- **Remaining Regexp cases**: the new 4.1.1 `mruby-regexp` suites
  `ascii_case`, `ascii_ctype`, `backref_scope`, `backtracking_stack`,
  `regexp_call`, `regexp_syntax`, `regexp_utf8`, `unicode_case`, and
  `unicode_ctype` use constructs the pure-Go `regexp2` engine does not
  express (subroutine calls, absent repeaters, certain lookbehind and
  character-class intersections, Unicode property tables, byte-indexed
  semantics). They stay as documented exclusions until an engine change.
- **Feature extensions (partial / blocked)**:
  - `mruby-range-ext`: 9/10 assertions pass; the remaining failure is the
    core-compat conflict on `Range#last` for endless ranges.
  - `mruby-catch`, `mruby-cmath`, `mruby-benchmark`: not implemented.
- **Now passing / included in allowlist**: `mruby-env`, `mruby-signal`,
  `mruby-process` (`process.rb`, `process_clock.rb`, `process_status.rb`),
  `mruby-string-bitops`, `mruby-time`, `mruby-sleep`,
  `mruby-rational/test/complex.rb`, `mruby-string-ext/test/numeric.rb`,
  `mruby-bigint/test/bigint.rb` (all 33 assertions), plus the existing
  core/mrbgem suites. The process tests' C test helpers
  (`ProcessStatusTest`, `ProcessClockTest`) and `ProcessTestUtil` are
  provided as small compatibility helpers in the Go test prelude; the VM
  itself does not expose test-only C APIs.

## ObjectSpace coverage

`ObjectSpace.each_object`, `count_objects`, `memsize_of`, and
`memsize_of_all` are implemented, as are finalizers and
`ObjectSpace::WeakMap` / `WeakKeyMap`. These were implemented against the
development tree and are not part of the mruby 4.1.1 manifest because the
4.1.1 tag does not contain those gem test files. `mruby-os-memsize` remains
excluded because its assertions are written against the C `__memsize_*`
helpers and exact C object layouts.

## Policy

- Add a file only when it contains meaningful assertions and passes.
- Do not add tests whose only result is a skip or an empty total.
- Record a concrete exclusion reason in this file and in
  `docs/roadmap.ja.md`.
- Re-run the complete inventory after adding a feature, not just the
  manifest.
