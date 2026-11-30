# Official test triage

The manifests in `testdata/` are allowlists of suites that pass on go-mrbvm.
They are not a claim that the full upstream suite passes.

## Current coverage

| Area | Included | Available | Notes |
| --- | ---: | ---: | --- |
| Core (`mruby/test/t`) | 43 | 50 | missing: `codegen`, `env`, `gc`, `refinement`, `syntax`, `sysfail`, `vformat` |
| mrbgem test files | 38 | 110 | 22 gems; many host-facing gems are not implemented |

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
- **C test helpers / GC internals**: `mruby-objectspace/test/objectspace.rb`
  (the C `__gc_root_survivors` helper and a few VM-specific inspect/path
  cases), `mruby-os-memsize` (`__memsize_*` helpers),
  `mruby-test-inline-struct`, `mruby-warning`.
- **Encoding / formatting**: `mruby-encoding*`, `mruby-sprintf`,
  `mruby-strftime`, `mruby-pack`.
- **Remaining Regexp cases**: several `mruby-regexp` files use constructs the
  pure-Go `regexp2` engine cannot express (subroutine calls, some lookaround
  combinations, absent repeaters). These should stay documented exclusions
  until an engine change.
- **Feature extensions that may be fixable**: `mruby-proc-ext`,
  `mruby-range-ext`, `mruby-numeric-ext`, `mruby-enum-lazy`,
  `mruby-enum-chain`, `mruby-error`, `mruby-exit`, `mruby-toplevel-ext`.

## ObjectSpace coverage

`ObjectSpace.each_object`, `count_objects`, `memsize_of`, and
`memsize_of_all` are implemented, as are finalizers and
`ObjectSpace::WeakMap` / `WeakKeyMap`. The finalizer and weak-map suites are
included in `testdata/official-gems.txt`.

The upstream `mruby-objectspace/test/objectspace.rb` file is still excluded
because its last assertion depends on the C `__gc_root_survivors` helper, and
a few frame-isolation assertions exercise VM-specific inspect/constant-path
behavior. `mruby-os-memsize` remains excluded because its assertions are
written against the C `__memsize_*` helpers and exact C object layouts.

## Policy

- Add a file only when it contains meaningful assertions and passes.
- Do not add tests whose only result is a skip or an empty total.
- Record a concrete exclusion reason in this file and in
  `docs/roadmap.ja.md`.
- Re-run the complete inventory after adding a feature, not just the
  manifest.
