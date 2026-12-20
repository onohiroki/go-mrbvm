# Benchmarks

Microbenchmarks live in `mrbvm/benchmark_test.go`. They measure VM execution
with precompiled bytecode and report allocations per operation.

```sh
make bench
```

The command writes `benchmark/latest.txt`. Keep a baseline for each release
when the machine and Go version are recorded alongside it. Benchmarks are
machine-dependent; do not use cross-machine numbers as a hard CI gate.

## Macro-language benchmark

`benchmark/macro/` compares realistic macro workloads across CPython, CRuby,
C mruby 4.1.1, `go-mrbc+go-mrbvm`, and `py2mrb+go-mrbvm`.

```sh
python3 benchmark/macro/tools/run_bench.py --mode source
python3 benchmark/macro/tools/run_bench.py --mode cross
```

Current findings and the precompilation comparison are in
[`benchmark/macro/README.md`](macro/README.md). In summary:

- `go-mrbc` / `go-mrbvm` are still slower than C mruby; Ruby bytecode runs
  about 2.5x–7.3x slower on `go-mrbvm`, and source-mode runs pay about 80 ms
  of go-mrbc compilation per invocation.
- `py2mrb+go-mrbvm` is much slower (about 10.7x–16.6x slower than C mruby on
  the same py2mrb bytecode).
- Reusable macros should be compiled to `.mrb` ahead of time. On these
  workloads precompiling gives a 3.9x–13.2x speedup for `go-mrbc+go-mrbvm`
  (the py2mrb compiler itself is only ~8 ms, but precompiling still removes
  compile-time work and the compiler from production).

## Bundle benchmark

`make bundle-bench` runs `benchmark/bundlebench`, which builds `gomruby`,
`gomrbpack`, and a sample single binary from `benchmark/bundle/`, then
compares wall-clock startup for `gomruby main.rb`, `gomruby app.mrbb`, and the
built binary. The output also records the three binary sizes. It writes
`benchmark/bundle-latest.txt`; the first baseline is
`bundle-baseline-2026-11-28.txt`.

`make bundle-smoke` performs the same build and runs each form once, checking
that all three produce identical output. It is the CI gate; timing numbers are
informational only. The nightly Bench workflow runs `make bundle-bench` and
uploads `latest.txt` and `bundle-latest.txt` together.

To compare two runs, install `benchstat` and run:

```sh
benchstat benchmark/baseline-v0.1.1.txt benchmark/latest.txt
```

A release should investigate a consistent regression of more than roughly
10–20% in the main loops (`ArithmeticLoop`, `MethodCall`, `ArrayMap`,
`HashWrite`, `StringAppend`, `Rescue`). The nightly benchmark workflow uploads
the output as an artifact for trend tracking; it does not fail the build on
noise.
