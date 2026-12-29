# Embedding Contract: Values, Ownership, GC, Concurrency, Errors, and Performance

Status: living contract for Go code embedding `mrbvm` (updated 2026-12-29).

This document is the canonical description of the host-facing API contract.
`docs/architecture.md` describes the VM architecture; `docs/gc.md` goes deeper
on garbage collection, memory accounting, finalizers, and weak maps. The
behavior described here is exercised by `mrbvm/embedding_contract_test.go`.

## 1. Value Representation

`mrbvm.Value` is a **tagged struct**, not an interface and not a boxed pointer
per value:

```go
type Kind uint8

type Value struct {
    kind Kind
    bits uint64
    obj  *Object
}
```

On 64-bit platforms a `Value` is 24 bytes. The zero `Value` has `KindNil` and
behaves as `nil`; normally use the exported `Nil`, `True`, and `False`
singletons or the constructors in `mrbvm/value.go`.

| Kind | Stored as | Constructors and accessors |
| --- | --- | --- |
| `KindNil`, `KindFalse`, `KindTrue` | `kind` only | `Nil`, `True`, `False`, `BoolValue`; test with `IsNil`, `IsTruthy`, `AsBool` |
| `KindInt` | signed 64-bit integer in `bits` | `IntValue`, `Value.Int`, `AsInt` |
| `KindBigInt` | heap `Object` holding `*big.Int` | `BigIntValue`, `Value.BigInt` |
| `KindFloat` | IEEE-754 bits in `bits` | `FloatValue`, `Value.Float`, `AsFloat` |
| `KindSymbol` | heap `Object` holding `stringData` | `SymbolValue`, `Value.String` |
| `KindString` | heap `Object` holding `stringData` | `StringValue`, `BinaryStringValue`; `AsString` |
| `KindObject` | heap `Object` | `ArrayValue`, `RangeValue`, `ObjectValue`, values returned by the VM |

Important details:

- **Integers** hold `int64` directly. Arithmetic that overflows promotes the
  result to a `KindBigInt` heap object. `AsInt` reports `ok=false` for
  `KindBigInt`; use `Value.BigInt` for arbitrary-precision integers.
- **Floats** store their IEEE-754 bits in `bits`. Each NaN created through
  `FloatValue` (or by the VM) gets a distinct non-zero payload so two
  separately created NaNs are not `equal?`, matching mruby; copies of the same
  NaN keep the same identity.
- **Symbols** are heap objects whose payload is `stringData`. They are not
  small interned integer IDs. Symbol equality is by name, and each
  `SymbolValue` call allocates an object.
- **Strings** are `KindString` heap objects with a `stringData` payload: a Go
  string (`raw`), an optional append buffer (`buffer`), a cached hash, and a
  `binary` flag. UTF-8 strings index characters; strings created with
  `BinaryStringValue` (or `String#b`) treat their bytes as characters.
- **`nil`, `true`, and `false`** are immediate values. `IsTruthy` is false only
  for `KindNil` and `KindFalse`, matching Ruby truthiness.
- **Objects** have an unexported `class`, `singleton`, `data` payload, instance
  variables, and a frozen flag. Their internal fields are not part of the host
  API; use the exported constructors and methods.

Conversion helpers are strict:

| Helper | Accepts | Notes |
| --- | --- | --- |
| `AsInt(v)` | `KindInt` | returns `false` for BigInt, Float, and everything else |
| `AsFloat(v)` | `KindFloat` | returns `false` for Integer and everything else |
| `AsString(v)` | `KindString` | returns `false` for Symbol and everything else |
| `AsBool(v)` | `KindTrue`, `KindFalse`, `KindNil` | `nil` reports `ok=true, value=false` (Ruby falsiness) |
| `Value.Kind()` | any | test the kind before calling a typed accessor |
| `Value.Int()` / `Value.Float()` | caller must check kind | no kind check is performed |
| `Value.String()` | String or Symbol | **returns `Inspect()` for other kinds**; check the kind or use `AsString` first |
| `Value.ToS()` | any | Ruby `to_s`-style representation; does not call Ruby methods |
| `Value.Inspect()` | any | debug representation; cycle-safe for arrays and hashes |

`Value.Inspect`, `String`, `ToS`, `Kind`, `Int`, `Float`, and `BigInt` are pure
Go operations. They do not require a live `State`.

## 2. Ownership and Lifetime

### State ownership

A `State` is owned by one goroutine at a time. Do not call `Run`, `Execute`,
`Send`, or `Close` concurrently on the same `State`. Use one `State` per
goroutine when scripts must run in parallel. Ruby Fibers and external
Enumerator iteration use internal goroutines, but execution is handed between
them cooperatively; see section 5.

### Value lifetime

A `Value` is a copyable handle. Copying the struct does not copy the referenced
object; both `Value` copies refer to the same Ruby object. The `obj *Object`
field is visible to the Go garbage collector, so any Ruby object referenced by
a `Value` retained in Go memory stays alive as long as that `Value` is
reachable. No explicit GC registration is required for memory safety.

A host function may retain Values passed through `self`, `block`, and elements
of `args` after returning. The `args` **slice itself** is an independent copy
at every host entry point (`DefineFunction`, `(*Class).Define`,
`(*Class).DefineClassMethod`), so the slice may also be retained without being
overwritten by later calls. (The VM reuses its internal argument slices for
performance; the copy isolates host code from that pooling.)

A `Value` may be created before `New`, passed to a host function, stored in Go
data structures, or returned after `Close`:

| Situation | Behavior |
| --- | --- |
| Pure Value methods after `Close` | `Kind`, `Int`, `Float`, `String`, `Inspect`, `BigInt`, `As*` continue to work |
| State operations after `Close` | `Run`, `Execute`, `Send`, and fiber/enumerator operations return `ErrStateClosed` |
| `Close` | stops the fiber scheduler, waits for internal fiber/enumerator goroutines, and closes files opened through `File`; it does not run finalizers or invalidate Values |
| Dropping the last Go reference | the object becomes eligible for Go GC, like any other Go allocation |

Retaining a `Value` for a normal object can also keep the `State` reachable:
ordinary objects point to a `Class`, and classes created by a `State` point
back to their `State`. This is safe, but it means a long-lived `Value` can pin
more memory than the object itself. Release host-held Values when they are no
longer needed. Strings created with `StringValue` have no class pointer until
the VM assigns one, so they are lighter, but the same rule applies to any
Value once it references a class or the VM graph.

### VM roots versus host-held Values

The Go GC and the VM's own root walk are different:

- The Go GC keeps every object referenced by a host-held `Value` allocated.
- The VM root walk (`liveObjects`) only sees roots stored inside the `State`:
  constants, globals, `TopSelf`, root fiber, active frames, fiber stacks,
  closure environments, and so on. It is used by `ObjectSpace`,
  `GC.stat[:live]`, finalizer liveness, and `Options.MaxMemory`.

Therefore a `Value` held only in Go memory is **alive for allocation** but
**invisible to the VM root walk**. It is not listed by `ObjectSpace`, is not
counted toward `MaxMemory`, and can be considered dead by finalizers. To make
a host Value part of the VM root set, store it with `DefineConst`, `SetGlobal`,
or in a Ruby-visible container. `ObjectSpace::WeakMap` is different again: it
uses Go weak pointers, so a host-held `Value` keeps its key alive there. See
`docs/gc.md` for the complete matrix.

## 3. Strings, Arrays, and Hashes: Copies vs References

| API | Copies? | Mutation visibility | Notes |
| --- | --- | --- | --- |
| `StringValue(s)` / `BinaryStringValue(s)` | shares the Go string bytes (no copy) | Ruby mutation never changes the host Go string | Go strings are immutable; the VM copies on first append or replacement |
| `Value.String()` / `AsString(v)` | shares `raw` when no append buffer exists; materializes a copy when an append buffer is pending | returned Go string is immutable | no `[]byte` zero-copy accessor exists |
| `ArrayValue(values)` | **no copy**; takes ownership of the slice | host and Ruby see the same backing array until a Ruby operation reallocates it | caller must not modify or reuse `values` afterwards; Ruby growth may allocate a new backing array |
| `ArrayValues(v)` | no copy; returns a slice alias | read-only view of the current backing array | returned slice may become stale after Ruby grows/mutates; re-fetch after changes; mutating it bypasses frozen/limit checks |
| `HashEntries(v)` | copies entry headers into a new slice | mutating the result does not change the hash | O(N) allocation; key/value values are shared handles |
| `EachHashEntry(v, fn)` | no table copy | callback sees live entries | do not mutate the hash during the walk |
| `NewHash(ctx, entries)` | builds a new hash | follows `Hash#[]=` semantics | O(N) insertions; String keys are copied and frozen; non-primitive keys dispatch to Ruby `hash`/`eql?` |

### Strings

`StringValue` stores the Go string header directly in `stringData.raw`. No
bytes are copied at construction. Since Go strings are immutable, sharing is
safe: mutating the Ruby string (`<<`, `clear`, `sub!`, `replace`, and so on)
either switches `stringData` to a newly allocated `[]byte` append buffer or
replaces `raw` with a new Go string. The original Go string is never changed.

Conversely, `Value.String()` and `AsString` return an immutable Go string. If
the Ruby string has a pending append buffer, reading it materializes a new Go
string, copying the buffer. There is no API that exposes a Ruby string's bytes
as a mutable `[]byte` alias; converting to `[]byte` in Go copies. To pass
binary data from Go to Ruby without changing its meaning, use
`BinaryStringValue` (or a string whose content the Ruby code treats as bytes).

### Arrays

`ArrayValue(values)` stores the provided slice directly as the Array's
element storage. It is an ownership transfer in spirit, although Go cannot
enforce it: if the caller later writes to `values`, the Ruby Array sees the
change, and vice versa. Ruby operations that grow or shrink the array may
reallocate or reslice the backing storage.

`ArrayValues(v)` returns an alias of the current internal slice with the same
caveats. Treat it as read-only and re-fetch it after any Ruby mutation. If a
stable snapshot is needed, copy it:

```go
elements, ok := mrbvm.ArrayValues(v)
if !ok {
    // not an Array
}
snapshot := append([]mrbvm.Value(nil), elements...)
```

### Hashes

`HashEntries(v)` returns a new slice of `HashEntry{Key, Value}` pairs in
insertion order. Mutating the returned slice does not affect the Hash, but the
key/value `Value` handles still refer to the same Ruby objects.
`EachHashEntry(v, fn)` walks the live table without the allocation; returning
`false` from `fn` stops the walk. Do not add or remove entries while walking.

`NewHash` applies `Hash#[]=` semantics in order: duplicate keys keep the first
insertion position and the last value, String keys are copied and frozen on
insertion, and non-primitive keys invoke Ruby-level `hash` and `eql?`. A Ruby
exception raised by those methods is returned as the usual VM exception error
and propagates as a Ruby exception if returned from a host function.

`HashValue` and `BlockValue` are internal constructors in this version; host
code builds hashes with `NewHash` and arrays with `ArrayValue`.

## 4. GC and Memory Accounting

Memory reclamation is delegated completely to the **Go garbage collector**.
The VM does not implement its own mark-and-sweep collector or object registry.
Every Ruby heap object is a Go allocation reached through `Value.obj` and
other `*Object` pointers, so Go's GC traces the whole object graph.

The VM does maintain a read-only root walk, `liveObjects()`, over its own
roots (constants, globals, frames, fibers, eval scopes, environments, and so
on). It provides logical liveness for:

- `ObjectSpace.each_object`, `count_objects`, and `memsize_of_all`
- `GC.stat[:live]`
- `ObjectSpace.define_finalizer` liveness checks
- `Options.MaxMemory` accounting

`Options.MaxMemory` is **not** the Go heap size and is not a hard memory
limit. For each `Run` or `Execute`, the VM records
`memoryBase = liveBytes()` at the start. On every 1024th instruction it
compares a fresh `liveBytes()` estimate against `memoryBase + MaxMemory`.
`liveBytes()` walks VM roots and sums estimated sizes of reachable objects,
ivars, string payloads, array/hash backing storage, and similar buffers,
deduplicating shared backing buffers by pointer. It excludes Go runtime and
allocator overhead, VM temporary allocations not yet attached to roots, and
anything held only by the host. Because the check is sampled every 1024
instructions, a burst of allocations between samples can overshoot the
budget. Enabling `MaxMemory` also adds a full root walk on every sample.

`GC.start` calls `runtime.GC()` and then runs VM finalizers; `GC.disable` only
toggles a Ruby-visible flag and does **not** disable the Go GC. Finalizers and
WeakMap have different liveness rules (VM root walk vs Go weak pointers); see
`docs/gc.md` for details.

## 5. Threads, Goroutines, Fibers, and Context Cancellation

### One State, one goroutine

`State` is not internally synchronized for general use. The supported model
is:

- one `State` owned by one goroutine at a time
- do not invoke `Run`, `Execute`, `Send`, or `Close` concurrently
- use a separate `State` per goroutine for parallel scripts
- register host functions, classes, and constants before execution (or at
  least while no other call is executing on the State)

### Fibers and external Enumerators

Ruby `Fiber` uses a scheduler goroutine plus one goroutine per Fiber. Fibers
switch cooperatively through channels:

- only one Fiber executes VM code at any moment;
- the VM saves and restores its per-fiber state (`frames`, `callDepth`,
  `strictDepth`, `currentException`, eval scopes) on every switch;
- a host function called from Ruby runs on whichever Fiber goroutine invoked
  it. Do not assume it runs on the goroutine that called `Run`/`Send`;
- do not start a goroutine inside a host function and let it call back into
  the `State`;
- if a host function blocks, that Fiber and effectively the VM stop making
  progress until it returns (other goroutines are not allowed to touch the
  State);
- `Close` stops the scheduler and waits for internal fiber and enumerator
  goroutines; suspended fibers are terminated by `Close`.

External `Enumerator` iteration (`next`, `peek`) also runs its producer in an
internal goroutine and hands control back and forth with the consumer. The
same single-owner and blocking rules apply.

### Context cancellation

`context.Context` is passed through `Run`, `Execute`, `Send`, and every host
function call.

- The interpreter checks `ctx.Err()` at the start of a frame and every 1024
  instructions (`if pc&1023 == 0`). Cancellation returns `ctx.Err()` from
  `Run`/`Execute`/`Send` as a plain Go error; it is **not** converted to a
  Ruby exception and cannot be rescued.
- `sleep` and `usleep` select on `ctx.Done()` and return `ctx.Err()` when
  canceled.
- A host function that blocks inside Go code is not preempted by `ctx`
  cancellation. If it performs I/O, waits on timers, or loops for a long time,
  it must observe `ctx.Done()` or `ctx.Err()` itself and return the context
  error.
- Fiber switches and parked fibers wait on scheduler/channel signals; a
  canceled context is observed when the Fiber next executes instructions.
- Resource limits are also sampled at instruction boundaries: `MaxInstructions`
  is checked on every instruction, while `MaxTime` and `MaxMemory` are checked
  every 1024 instructions. Limit violations are plain Go errors returned from
  the execution call.

## 6. Exception Boundary

A host function returns `(Value, error)`. The meaning of the error depends on
how it was produced:

| Host function return | Meaning at the Ruby boundary |
| --- | --- |
| `nil` error | normal return |
| `s.Raise(class, message)` | a Ruby exception; propagates like Ruby `raise`, runs `ensure`, and can be caught by `rescue` |
| any other non-nil `error` | a **fatal host error**: not a Ruby exception, not catchable by `rescue`, and Ruby `ensure` handlers are bypassed; it is returned to the Go caller |
| `panic(...)` | recovered at the top-level execution boundary and recorded as `ErrStatePanicked`; the State becomes permanently unusable |

### Raising Ruby exceptions

`(*State).Raise(class, message)` returns an error carrying the VM's private
exception-unwind signal. If `class` is nil it defaults to `RuntimeError`.
Return it directly from a host function:

```go
state.DefineFunction("host_fail", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
    return mrbvm.Nil, s.Raise(s.ArgumentErrorClass, "expected one argument")
})
```

Ruby code can `rescue ArgumentError => e` and receive `e.message`; `ensure`
handlers run during unwinding. `NewHash` can return such an error when a
user-defined `hash` or `eql?` method raises.

### Plain Go errors

A plain error (for example `errors.New("disk full")` or `fmt.Errorf(...)`) is
treated as a fatal execution error. It propagates directly out of the current
`Run`, `Execute`, or `Send` and preserves its identity (`errors.Is` works).
Because the interpreter only unwinds Ruby control flow for VM exception
signals, plain errors bypass both `rescue` and `ensure`. They do not poison the
State; after the call returns, the State can still be used for another
execution. Context errors and resource-limit errors use this same fatal path.

Use `s.Raise` for anything Ruby code is expected to handle; reserve plain
errors for errors that should abort the current execution and be reported to
the Go host.

### Panics and ErrStatePanicked

A panic inside a host function (or anywhere in VM execution) is not converted
to a Ruby exception. It is recovered at the execution boundary:

- `Run`, `Execute`, and `Send` recover panics and return an error wrapping
  `ErrStatePanicked`; the message includes the panic value and the goroutine
  stack.
- Panics in Fiber, Enumerator, or scheduler goroutines are caught there and
  recorded on the State in the same way; the error propagates to the caller
  that resumes or drives that operation.
- The State records the **first** panic error. Every later `Run`, `Execute`,
  or `Send` returns that same recorded error immediately without running
  code. The State must not be reused after `ErrStatePanicked`.
- `Close` is still safe to call (it is idempotent); close files and release
  resources by calling `Close` even after a panic.
- `ErrStatePanicked` is not a Ruby exception and cannot be rescued.

A `Send` panic is recovered at the `Send` boundary just like a `Run`/`Execute`
panic. Host code should avoid panics in host functions; return `s.Raise` for
expected failures.

### ErrStateClosed

After `Close`, `Run`, `Execute`, `Send`, and fiber/enumerator operations return
`ErrStateClosed`. Values obtained earlier remain readable with pure Value
methods, as described in section 2.

## 7. Performance and Bulk Data Transfer

### Cost model

- `Value` is 24 bytes on 64-bit platforms. Passing a Ruby Array or Hash to a
  host function is O(1): only the `Value` handle is passed.
- Host entry points copy the `args` slice on every call. This is O(len(args))
  allocation per call. For hot loops
  with many arguments, prefer fewer host calls with aggregate handles or
  batched operations.
- `ArrayValues` is O(1) (slice header) and does not allocate; looping over
  elements and calling `Kind`/`Int`/`Float` is O(N) CPU with no per-element
  allocation. Building a Go-side snapshot costs O(N) and 24 bytes per element.
- `ArrayValue` from Go takes ownership without copying, but the caller must
  have already built a `[]Value` (24 bytes per element plus backing array).
- `HashEntries` allocates a new slice of O(N) entry headers (each header is
  two `Value`s). `EachHashEntry` avoids that allocation for read-only walks.
- `NewHash` performs O(N) insertions and can invoke Ruby-level `hash`/`eql?`
  for non-primitive keys.
- `StringValue` and `AsString` are cheap header-sized operations when no
  append buffer is pending. There is no zero-copy `[]byte` bridge; converting
  between `string` and `[]byte` in Go copies.
- Enabling `MaxMemory` adds a full VM root-walk (`liveBytes`) every 1024
  instructions while executing.

### Existing bulk/collection APIs

Available today:

- `ArrayValue(values []Value) Value` — construct an Array from a Go slice
  (takes ownership, no copy).
- `ArrayValues(v Value) ([]Value, bool)` — read-only alias of an Array's
  storage.
- `NewHash(ctx, []HashEntry)` — construct a Hash with `Hash#[]=` semantics.
- `HashEntries(v Value) ([]HashEntry, bool)` — copy of entries in insertion
  order.
- `EachHashEntry(v Value, fn func(key, value Value) bool) bool` — streaming
  walk without copying.
- `NewHash` is the only safe public Hash constructor; `HashValue` is internal.
- `HashEntry` pairs two `Value`s per entry.

Not currently provided:

- typed bulk conversion for `[]int64`, `[]float64`, or other numeric buffers;
- zero-copy `[]byte` or `unsafe` string/buffer access;
- batch host-call invocation;
- a public host-object/userdata payload API (`Value` does not carry arbitrary
  Go pointers by design).

### Pattern: keep large numeric buffers in Go and pass a handle

For large numeric data, do not box every element into `Value` and do not make
one host call per element. Keep the data in Go and expose an opaque handle to
Ruby. With the current API an integer ID or a small Ruby wrapper object can
serve as the handle; host functions perform whole-buffer operations in Go.

Example sketch:

```go
type floatBuffers struct {
    next  int64
    items map[int64][]float64
}

func registerFloatBuffers(state *mrbvm.State) *floatBuffers {
    buffers := &floatBuffers{items: make(map[int64][]float64)}
    state.DefineFunction("float_buf_new", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
        size, _ := mrbvm.AsInt(args[0])
        buffers.next++
        buffers.items[buffers.next] = make([]float64, size)
        return mrbvm.IntValue(buffers.next), nil
    })
    state.DefineFunction("float_buf_sum", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
        id, _ := mrbvm.AsInt(args[0])
        buf, ok := buffers.items[id]
        if !ok {
            return mrbvm.Nil, s.Raise(s.ArgumentErrorClass, "unknown buffer handle")
        }
        var total float64
        for _, v := range buf {
            total += v
        }
        return mrbvm.FloatValue(total), nil
    })
    // Also provide fill/free/read/write operations that do bulk work in Go.
    return buffers
}
```

A small Ruby wrapper can give this a natural interface:

```ruby
class FloatBuffer
  def initialize(n)
    @id = float_buf_new(n)
  end

  def sum
    float_buf_sum(@id)
  end
end
```

Guidelines for the handle pattern:

- Pass only scalar handles (for example `IntValue(id)`) or small wrapper
  objects across the boundary; keep the backing data in a Go struct owned by
  the embedding.
- Perform whole-buffer operations in a single host call. Do not expose
  `get(i)`/`set(i)` methods as the primary interface for large buffers.
- Host functions run on the State's owning goroutine (or the currently
  executing Fiber goroutine). If the buffer is shared with other Go
  goroutines, synchronize it in Go; the VM does not lock it for you.
- Clean up buffers on explicit free methods or when the embedding closes the
  State. Releasing the State does not automatically notify the embedding to
  drop external buffers.
- Validate handles and return `s.Raise` for invalid or stale handles.

If a future API adds a public host-object payload wrapper, it should preserve
the same single-goroutine ownership, Go-GC tracing, and explicit cleanup rules.
Until then, handles plus Go-side closures/maps are the supported design.

## 8. Checklist and Common Pitfalls

- Do not call `State` methods concurrently from multiple goroutines; use one
  State per goroutine.
- Do not let host-spawned goroutines call back into a State.
- A blocking host function stalls the VM. Respect `ctx` yourself when blocking.
- `args` is copied per call and may be retained. Elements of `args` are normal
  Values and may be stored by the host.
- Do not modify or reuse a slice passed to `ArrayValue`.
- Do not modify the slice returned by `ArrayValues`; re-fetch it after Ruby
  mutates or grows the array.
- Use `s.Raise` for Ruby-visible errors. A plain Go error is fatal to the
  current execution and bypasses `rescue` and `ensure`.
- Never panic from a host function; a recovered panic poisons the State with
  `ErrStatePanicked`.
- Call `Close` after execution finishes (not concurrently with execution).
  Values remain readable after Close; State calls return `ErrStateClosed`.
- Remember that `MaxMemory` is an estimated VM-rooted live-object budget,
  sampled every 1024 instructions, not a Go heap or RSS limit.
- A host-held Value keeps memory alive for the Go GC but is invisible to VM
  root-walk features (`ObjectSpace`, finalizers, MaxMemory). Root it with
  `DefineConst` or `SetGlobal` if it should participate in VM liveness.
- For large numeric arrays, keep the buffer in Go and pass a handle; do not
  convert element by element through `Value`.
