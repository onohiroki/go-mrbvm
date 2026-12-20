# Macro language workloads

`benchmark/macro/` compares small, realistic macro-language workloads across:

- CPython
- CRuby
- C mruby 4.1.1
- `go-mrbvm` running `go-mrbc` bytecode (`gomruby`)
- `go-mrbvm` running `py2mrb` bytecode (`py2mrb` + `gomruby`)

The existing `mrbvm/benchmark_test.go` suite measures VM micro-operations.
This suite measures whole macro scripts: string work, Hash/dict access, nested
collections, parsing, method calls, and loops.

## Workloads

| Workload | Contents | Main operations |
| --- | --- | --- |
| `report_csv` | Generate 1,500 CSV rows, parse them, aggregate by region/product, find the top result and checksum | `split`, integer parsing, Hash/dict update, sort, string building |
| `word_freq` | Generate 4,000 ASCII words, count frequencies, find the most frequent word and checksum | string split/join, Hash/dict update, string sort |
| `config_graph` | Build a 400-node dependency graph and evaluate it with Kahn topological sort and cumulative weights | nested Hash/Array, adjacency lists, queue, iteration |
| `template_render` | Render a 65-row report template with `FOR`/`END` lines and `${name}` / `${row.field}` interpolation | small parser, string slicing, lookup, class/method calls, string building |

Each workload has an equivalent implementation in Python (`main.py`) and Ruby
(`main.rb`). All implementations:

- use a deterministic 31-bit LCG so every runtime receives the same integer
  input stream;
- keep integers within 64-bit range and avoid floating point;
- use ASCII text and avoid regular expressions so engine differences do not
  dominate;
- print one deterministic summary line, which the runner compares exactly
  across all targets before reporting timings.

Sizes are chosen so the slowest target (`py2mrb+go-mrbvm` in the current
snapshot) finishes one run in roughly 1–2 seconds. Fast runtimes therefore
spend a noticeable share of their wall time in process startup; use the
`bytecode` mode for execution-only numbers without compiler startup.

## Build the tools

The runner accepts explicit paths for every executable. Example from the
workspace root:

```sh
(cd go-mrbc && go build -o /tmp/gomrbc ./cmd/gomrbc)
(cd go-mrbvm && go build -o /tmp/gomruby ./cmd/gomruby)
(cd py2mrb && go build -o /tmp/py2mrb ./cmd/py2mrb)
# C mruby 4.1.1 reference checkout built with rake:
MRUBY_BIN=go-mrbvm/mruby/build/host/bin
# py2mrb runtime (already built in the py2mrb checkout):
PYRT=py2mrb/runtime/pylib/pylib.mrb
```

`py2mrb` requires `runtime/pylib/pylib.mrb` unless `-no-runtime` is used. The
runner can find it automatically from the sibling checkout or `PY2MRB_RUNTIME`,
or it can be passed with `--py2mrb-runtime`.

## Run

```sh
python3 go-mrbvm/benchmark/macro/tools/run_bench.py \
  --mruby go-mrbvm/mruby/build/host/bin/mruby \
  --mrbc  go-mrbvm/mruby/build/host/bin/mrbc \
  --gomrbc /tmp/gomrbc \
  --gomruby /tmp/gomruby \
  --py2mrb /tmp/py2mrb \
  --py2mrb-runtime py2mrb/runtime/pylib/pylib.mrb
```

Useful options:

```text
--mode source|bytecode|cross|all   source-to-result (default), precompiled execution, cross-VM execution, or all
--runs N                          measured runs per workload/target (default: 5)
--warmup N                        warmup runs (default: 1)
--workloads A,B                   run selected workloads only
--json FILE                       write machine-readable results
--python/--ruby/--mruby/...       override tool paths
```

`--mode source` runs:

| Target | Command |
| --- | --- |
| CPython | `python -I main.py` |
| CRuby | `ruby --disable-gems main.rb` |
| mruby | `mruby main.rb` |
| go-mrbc+go-mrbvm | `gomruby main.rb` (compile with go-mrbc and run) |
| py2mrb+go-mrbvm | `py2mrb -runtime ... -o out.mrb main.py` then `gomruby out.mrb` |

`--mode bytecode` compiles once with `mrbc`, `gomrbc`, and `py2mrb`, reports
the preparation times, then times only `mruby out.mrb` / `gomruby out.mrb`.

`--mode cross` compiles each Ruby workload with both `go-mrbc` and reference
`mrbc`, compiles each Python workload with `py2mrb`, and runs the **same
bytecode** on both C mruby and `go-mrbvm`. This separates VM speed from
compiler startup and py2mrb runtime cost; the table compares each `go-mrbvm`
row against the same compiler's C mruby row.

For rbenv users, the runner detects the active Ruby version and sets
`RBENV_VERSION` for child processes so a `.ruby-version` file in the parent
repository (for example `mruby-4.1.1`) does not hide CRuby. An explicit
`--ruby /path/to/ruby` is also supported.

## Interpreting results

The runner prints tool versions first, validates identical stdout for every
target, then prints median and minimum milliseconds and the ratio to CPython.
Results are machine-dependent and are not a CI pass/fail gate. Record the
machine, Go version, and all tool versions with saved snapshots under
`results/`.

Snapshots from the local Apple M4 development machine (arm64, Go 1.27.5,
CPython 3.15.3, CRuby 4.0.7, mruby 4.1.1):

- [`results/2026-12-20-source.txt`](results/2026-12-20-source.txt) — source-to-result timings for all five targets
- [`results/2026-12-20-cross.txt`](results/2026-12-20-cross.txt) — same-bytecode cross-VM execution (`mruby` vs `go-mrbvm`) for `go-mrbc`, `mrbc`, and `py2mrb` output

## Findings (2026-12-20 snapshot)

These are reference wall-clock numbers, not CI thresholds.

### go-mrbc / go-mrbvm are still slow

- Running the same Ruby bytecode (`go-mrbc` or reference `mrbc`) directly on
  `go-mrbvm` is **2.5x–7.3x slower** than running it on C mruby (4.1.1).
- Source-mode `gomruby script.rb` adds about **80 ms of go-mrbc compilation**
  (Prism WASM) on every invocation. That compile cost dominates these small
  workloads and makes source-mode results look much worse than VM execution.
- Optimization work on `go-mrbvm` should continue.

### py2mrb+go-mrbvm is much slower

- The same `py2mrb` bytecode takes **74–129 ms on C mruby** but
  **897–2146 ms on go-mrbvm**, i.e. **10.7x–16.6x** slower.
- Even on C mruby, the Python runtime is much slower than Ruby bytecode
  (74–129 ms vs 2.6–5.3 ms for the Ruby workloads). Both the `py2mrb`
  runtime implementation and `go-mrbvm` have optimization work left.
- `py2mrb` compilation itself costs only about 8 ms; the runtime execution
  dominates.

### Precompile reusable macros to `.mrb`

For repeated use, compile macro code ahead of time to `.mrb` and embed or
load the bytecode (for example with `//go:embed` and `go-mrbvm`), instead of
compiling source on every invocation.

| Workload | go-mrbc+go-mrbvm source | precompiled `.mrb` | Time saved |
| --- | ---: | ---: | ---: |
| config_graph | 95.6 ms | 13.9 ms | 81.7 ms (6.9x faster) |
| report_csv | 109.4 ms | 27.8 ms | 81.6 ms (3.9x faster) |
| template_render | 88.2 ms | 6.7 ms | 81.5 ms (13.2x faster) |
| word_freq | 111.4 ms | 24.4 ms | 87.0 ms (4.6x faster) |

- For `go-mrbc` + `go-mrbvm`, skipping the ~80 ms source compilation gives a
  **3.9x–13.2x** speedup on these small scripts.
- For `py2mrb+go-mrbvm`, precompilation removes only ~8 ms of compiler work
  (about 1.04x–1.08x in the snapshot; execution dominates), but it still
  avoids shipping the compiler and removes compile-time work from production.
- For C mruby, source and precompiled timings differ by only about
  0.1–0.5 ms (noise level); its compiler startup is not the bottleneck.
- The same measurement applies to embedding: a host that only runs
  precompiled macros needs `go-mrbvm`, not `gomrbc` or `py2mrb`, at run time.
