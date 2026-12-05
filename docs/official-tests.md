# Official test triage

The manifests in `testdata/` are allowlists of suites that pass on go-mrbvm.
They are not a claim that the full upstream suite passes.

## Current coverage

| Area | Included | Available | Notes |
| --- | ---: | ---: | --- |
| Core (`mruby/test/t`) | 43 | 50 | missing: `codegen`, `env`, `gc`, `refinement`, `syntax`, `sysfail`, `vformat` |
| mrbgem test files | 49 | 110 | 30 gems; many host-facing gems are not implemented |

`range.rb` and `mruby-string-ext/test/range.rb` were added after a triage run.

## Core exclusions

| File | Reason |
| --- | --- |
| `codegen.rb` | go-mrbc rejects the >255-target multiple assignment case; compiler limitation |
| `env.rb` | depends on the C test helpers `__env_*` and mruby's env internals |
| `gc.rb` | depends on the C helper `__gc_add_region_undersized`; the VM-level `GC.stat`/`ObjectSpace` APIs are implemented |
| `refinement.rb` | upstream test skips unless `MRB_USE_REFINEMENTS`; no assertions run |
| `syntax.rb` | contains parser/generator constructs go-mrbc does not currently accept |
| `sysfail.rb` | C test helper / GC failure injection |
| `vformat.rb` | depends on the C `TestVFormat` helper |

## mrbgem categories

The missing mrbgem files fall into these groups:

- **Host integration not implemented**: `mruby-socket`, `mruby-dir`,
  `mruby-env`, `mruby-process`, `mruby-signal`, `mruby-io`, `mruby-task`,
  `mruby-sleep`.
- **C test helpers / GC internals**: `mruby-os-memsize` (`__memsize_*`
  helpers), `mruby-test-inline-struct`, `mruby-warning`.
- **Encoding**: `mruby-encoding*`, `mruby-encoding-transcode`.
- **Remaining Regexp cases**: several `mruby-regexp` files use constructs the
  pure-Go `regexp2` engine cannot express (subroutine calls, some lookaround
  combinations, absent repeaters). These should stay documented exclusions
  until an engine change.
- **Feature extensions (partial / blocked)**:
  - `mruby-range-ext`: 9/11 assertions pass. Remaining 2 failures are a
    core-compat conflict (`Range#last` on endless ranges: range-ext expects
    `RangeError`, core test expects `nil`) and bigint-only `size`.
  - `mruby-numeric-ext`: 15/16 assertions pass. Remaining failure is
    `Integer#lcm` overflow promotion (numeric-ext expects bigint result;
    current go-mrbc conformance expects `RangeError` for overflow).
  - `mruby-proc-ext`: 10/14 pass; 4 crashes require the C test helper
    `ProcExtTest`.
  - `mruby-error`: blocked by C test helper (`ExceptionTest`).
- **Now passing / included in allowlist**: `mruby-compar-ext`, `mruby-math`,
  `mruby-toplevel-ext`, `mruby-exit`, `mruby-enum-lazy`, and
  `mruby-enum-chain`, and `mruby-coerce` are included in `testdata/official-gems.txt`
  (`exit` is sandbox-safe: raises `SystemExit`).

## ObjectSpace coverage

`ObjectSpace.each_object`, `count_objects`, `memsize_of`, and
`memsize_of_all` are implemented, as are finalizers and
`ObjectSpace::WeakMap` / `WeakKeyMap`. The ObjectSpace, finalizer, and
weak-map suites are included in `testdata/official-gems.txt`.

The ObjectSpace suite's C-only `__gc_root_survivors` assertion is served by a
small compatibility helper that models the register/unregister pair; the VM
does not expose `mrb_gc_register`. `mruby-os-memsize` remains excluded because
its assertions are written against the C `__memsize_*` helpers and exact C
object layouts.

## Policy

- Add a file only when it contains meaningful assertions and passes.
- Do not add tests whose only result is a skip or an empty total.
- Record a concrete exclusion reason in this file and in
  `docs/roadmap.ja.md`.
- Re-run the complete inventory after adding a feature, not just the
  manifest.
