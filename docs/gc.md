# GC, Memory Accounting, and Finalizers

Status: living document for the current `mrbvm` implementation (updated
2026-12-29).

This document explains how Go's garbage collector and the VM's own root walk
interact. The practical API contract is in `docs/embedding.md`; this file
covers `MaxMemory`, `GC.*`, `ObjectSpace`, finalizers, and `WeakMap` in detail.

## 1. Two Notions of Reachability

### Go GC: allocation, tracing, and reclamation

All Ruby objects are ordinary Go allocations. `mrbvm.Value` stores a real
`*Object` pointer, so the Go garbage collector traces every object reachable
from:

- VM `State` fields and interpreter frames,
- Go values returned to or retained by the embedding,
- Go-side structures referenced by host functions,
- and so on.

The VM implements no mark-and-sweep collector, no object arena, and no
write barrier. `runtime.GC()` may be called explicitly (for example by
`GC.start`), but Go decides when memory is reclaimed. A cycle through Ruby
objects is collected by Go's GC normally. There is no public API to free a
`Value` or manually destroy a Ruby object.

### VM root walk: logical liveness

Separately, the VM performs a read-only walk over its own root set
(`liveObjects` in `object_walk.go`). The walk starts from:

- `State.TopSelf`, the root Fiber, and `currentException`,
- constants and globals,
- active interpreter frames and their environments,
- eval scopes,
- classes, methods, and their reachable objects,
- fiber stacks, storages, and nested fibers,
- enumerators, blocks, bindings, and other object payloads.

The walk follows `Class` relationships, method tables, environments, blocks,
instance variables, and each object payload (arrays, hashes, ranges,
exceptions, sets, structs, fibers, and so on). It does not allocate Ruby
objects while walking; results are snapshots.

`liveObjects` is used by:

1. `ObjectSpace.each_object` / `count_objects` / `memsize_of_all`,
2. `GC.stat[:live]`,
3. `ObjectSpace.define_finalizer` liveness checks,
4. `Options.MaxMemory` accounting (`liveBytes`).

It is **not** the Go GC's mark set. In particular, a `Value` held only in Go
memory is reachable for allocation safety (Go GC sees it) but is outside the
VM root walk. See section 7 for the consequences.

## 2. Memory Accounting and MaxMemory

### What `memsize_of` and `liveBytes` count

The accounting layer estimates sizes from the object graph:

- a base size per `Object` (`Object` struct and payload-specific headers),
- extra instance-variable storage if present,
- string payload bytes (`raw` length plus append-buffer capacity),
- array element slices counted by **capacity** times the size of `Value`
  (24 bytes on 64-bit platforms),
- hash entry slices and primitive-key index slices,
- big integer / rational bit lengths plus overhead,
- regexp, match data, set, struct, IO, file, fiber, binding, and other
  payload-specific slices/strings,
- class objects and method table estimates.

Shared backing buffers are deduplicated by pointer within one accounting pass
(`memsizeSeen`), so two strings sharing a Go string payload or two views of
the same buffer are not double-counted. Immediate values (`nil`, booleans,
small floats, small integers) cost zero in the estimate; symbols are also
accounted as zero by `memsizeOfValueUnique`, even though they are heap-backed
internally. The estimate intentionally excludes Go allocator rounding,
runtime metadata, and stack/goroutine overhead.

`ObjectSpace.memsize_of(v)` estimates one value directly, without using the
root walk. It also accepts a host-held Value that is not VM-rooted.
`ObjectSpace.memsize_of_all` sums the estimates for objects reached by the
root walk.

### MaxMemory

`Options.MaxMemory` is a **VM-reachable live-object budget**, not a Go heap
limit:

- When a `Run` or `Execute` starts, the VM records
  `memoryBase = liveBytes()`. This includes all objects already reachable from
  the VM roots at that moment.
- While executing, every 1024th instruction triggers
  `checkExecutionLimits`. If `liveBytes() > memoryBase + MaxMemory`, execution
  stops with the plain Go error
  `mrbvm: memory limit exceeded`.
- Therefore the effective ceiling for that call is
  `baseline + MaxMemory`, where `baseline` is the VM live-object estimate at
  the start of the call. The budget is reset for each `Run`/`Execute` call;
  it is not a lifetime quota for the State.
- `MaxMemory == 0` means unlimited.
- The check is sampled: allocations between two samples (up to 1024
  instructions, plus long native calls) can overshoot the budget. It is a
  practical guard against runaway scripts, not a hard allocator cap and not a
  defense against process OOM.
- Memory allocated in Go host code, Go runtime overhead, and objects held only
  by host `Value`s are **not** counted. A host function may allocate a large
  Go buffer while `MaxMemory` is small and the VM will not notice; conversely
  a host-held Ruby object that is not reachable from VM roots is not counted.
- Enabling `MaxMemory` costs a full VM root walk (`liveBytes`) on each sample.

Other limits share the same instruction-boundary model: `MaxInstructions` is
checked on every instruction; `MaxTime` is checked every 1024 instructions;
array/hash/string size limits are checked by the operations that grow those
collections; output bytes are tracked by the writers and checked through the
same execution-limit path.

## 3. GC Module Semantics

`GC` is a best-effort compatibility shim over Go's runtime and the VM root
walk:

| Method | Behavior |
| --- | --- |
| `GC.start` | calls `runtime.GC()`, then runs VM finalizers (`runFinalizers`) |
| `GC.enable` / `GC.disable` / `GC.enable?` | toggles/queries a VM flag only; it does **not** disable the Go GC |
| `GC.count` | returns `runtime.MemStats.NumGC`, the process-wide Go GC cycle count |
| `GC.stat` | hash with `count`, `heap_alloc`, `heap_sys`, `total_alloc`, `mallocs`, `frees` from process-wide `runtime.MemStats`; `debt` is always `0`; `live` is the number of objects found by the VM root walk |
| `GC.interval_ratio` / `GC.interval_ratio=` | compatibility stub; `interval_ratio` with an argument returns that argument, otherwise `0` |
| `GC.step_ratio`, `GC.step_limit` | compatibility stubs; return `0` |
| `GC.generational_mode` / `GC.generational_mode=` | queries or stores a VM boolean flag; it does not change Go GC behavior |

Because `heap_alloc`, `heap_sys`, and similar values come from
`runtime.MemStats`, they are process-wide and include all goroutines and all
`State` instances in the process. `GC.stat[:live]` is specific to the State
running the call. `GC.disable` has no effect on `runtime.GC()` or on weak
pointer clearing.

## 4. ObjectSpace

`ObjectSpace` methods use the VM root-walk snapshot:

- `ObjectSpace.each_object([class]) { |obj| ... }` walks objects reachable from
  VM roots at the time of the call, skipping internal VM signal wrappers and
  similar non-user objects. A block is required. The snapshot is taken before
  iteration starts, so objects created during iteration are not included in
  that walk.
- `ObjectSpace.count_objects([hash])` counts the snapshot by type name into
  `T_*` keys plus `TOTAL` and `FREE` (always `0`), storing the result in the
  supplied Hash or returning a new one.
- `ObjectSpace.memsize_of(v)` estimates the size of a single value directly
  (including immediate zero results and host-held values).
- `ObjectSpace.memsize_of_all([class])` sums deduplicated estimates for the
  snapshot of VM-rooted objects.
- `ObjectSpace.__gc_root_survivors(pairs)` is a compatibility helper for
  mruby's C root-registration tests; it models register/unregister pairs and
  does not expose a C root API.

All of these operate on the VM root walk. A Value held only by the host does
not appear in `each_object`, `count_objects`, or `memsize_of_all`, and it is not
part of `GC.stat[:live]`, even though the Go GC keeps it allocated.

## 5. Finalizers

### Registration

`ObjectSpace.define_finalizer(target, proc_or_callable)` (or a block) stores a
finalizer for `target`:

- `target` must be a heap object kind that can be finalized: an ordinary
  object, a String, or a BigInt. Immediates, symbols, and frozen objects are
  rejected.
- The proc/callable must be callable (`Proc`/block or an object responding to
  `call`). It is stored strongly in `State.finalizers`.
- The target itself is held only through `weak.Pointer[Object]`, so storing a
  finalizer does not keep the target alive.
- Registration returns `[0, proc]` (the first slot is a compatibility object
  id placeholder).
- `ObjectSpace.undefine_finalizer(target)` removes the target's finalizers.

### When finalizers run

VM finalizers are not Go `runtime.SetFinalizer` callbacks. They run only when
Ruby calls `GC.start` (which calls `runtime.GC()` and then `runFinalizers`):

1. The VM takes the current `liveObjects` snapshot.
2. For each registered finalizer, if the weak pointer still resolves to an
   object **and** that object is in the VM root snapshot, it is skipped.
3. Otherwise the entry is removed from `State.finalizers` and the proc is
   called with the target's object id.
4. Exceptions raised by a finalizer are ignored so one finalizer cannot stop
   the others. Re-entrant finalization is suppressed while finalizers run.
5. Finalizers are not run by `Close`, at process exit, or on a timer.

Because the liveness check is the VM root walk rather than Go reachability,
a target that is alive only because the host holds a `Value` has a non-nil
weak pointer but is not in the VM snapshot. It is therefore eligible for
finalization at the next `GC.start`. This is intentional in the current
implementation: finalizers follow VM-root liveness, while Go memory safety
follows Go GC reachability. If you need a host-held object not to be
finalized, keep it reachable from the VM (for example via `DefineConst` or a
Ruby container).

## 6. WeakMap and WeakKeyMap

`ObjectSpace::WeakMap` and `ObjectSpace::WeakKeyMap` use Go's `weak.Make`
(`weak.Pointer[Object]`) rather than the VM root walk.

### ObjectSpace::WeakMap

- Both keys and values are stored weakly when they are heap kinds
  (`Object`, `String`, `BigInt`).
- Immediate values served as keys or values are stored strongly: `nil`,
  `true`, `false`, Integer, Float, and Symbol (including its heap-backed
  symbol object as an immediate slot).
- Key matching uses object identity (`identicalValue`), not `hash`/`eql?`.
- Iteration and queries skip entries whose weak reference has been cleared
  (or whose value is gone). `size` counts only entries with both key and value
  still alive. Dead entries are cleaned lazily as the map is accessed.
- A host-held `Value` is a strong Go reference, so the Go GC keeps the key or
  value alive and the WeakMap entry remains visible. This differs from
  finalizer liveness above.

### ObjectSpace::WeakKeyMap

- Keys are weak; values are stored strongly.
- Keys must be weak-key-eligible (`Object`, `String`, `BigInt`); immediates and
  symbols are rejected.
- Key lookup uses Ruby-level `hash` and `eql?`, and entries store the computed
  hash.
- Entries whose keys have been collected are skipped by lookup/size; `delete`
  removes matching entries and `clear` empties the map.

### Common rules

- Neither map keeps its weak referents alive.
- Clearing depends on the Go GC. `GC.start` invokes `runtime.GC()` and thus
  usually makes newly unreachable entries disappear promptly, but Go GC
  timing is not a language guarantee.
- `GC.disable` does not stop Go GC or weak-pointer clearing.
- Access is subject to the same single-goroutine `State` ownership rules as
  the rest of the VM.

## 7. Host-Retained Values and Their Effects

| Perspective | Host holds a `Value` only | Value also rooted in VM (`DefineConst` / `SetGlobal` / Ruby container) |
| --- | --- | --- |
| Go GC allocation | kept alive | kept alive |
| `ObjectSpace.each_object` / `count_objects` | not visible | visible |
| `GC.stat[:live]` and `MaxMemory` accounting | not counted | counted |
| VM finalizer at `GC.start` | considered dead; may run | considered alive; skipped |
| `WeakMap` / `WeakKeyMap` weak key/value | kept alive by Go GC | kept alive by Go GC and VM root |
| Readable after `State.Close` | yes (pure Value methods) | yes (pure Value methods) |

Use `DefineConst` or `SetGlobal` (or a Ruby global/array/hash reachable from a
VM root) when a host-held Value must be treated as live by VM-level features.
Use ordinary Go references when only memory safety and WeakMap reachability
matter. Call `Close` after execution to stop internal goroutines and close
files; finalizers do not run during `Close`.
