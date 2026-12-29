// Package mrbvm implements a pure-Go mruby 4.1.1 virtual machine.
//
// The VM consumes RITE 04.00 bytecode produced by go-mrbc or by mruby's
// mrbc. See docs/architecture.md for the architecture and the shared contract
// with go-mrbc.
//
// # Embedding contract
//
// A State is owned by one goroutine. Do not call Run, Execute, Send, or Close
// concurrently on the same State; use one State per goroutine. Fibers and
// external Enumerators use internal goroutines, but the VM hands execution
// between them cooperatively, so only one of them touches the State at a time.
//
// A Value is a copyable tagged struct: kind, integer or IEEE-754 bits, and a
// pointer to a heap Object. nil, true, false, Integer, and Float are immediate;
// Symbol, String, BigInt, and objects live on the Go heap. Values may be kept
// outside the VM and remain valid after Close for pure inspection methods
// (Kind, Int, Float, String, Inspect). State operations return ErrStateClosed
// after Close.
//
// Host functions registered with DefineFunction, (*Class).Define, and
// (*Class).DefineClassMethod receive an independent copy of args and may retain
// it. StringValue and BinaryStringValue share the backing bytes of a Go string;
// Ruby string mutation never changes the host string. ArrayValue takes
// ownership of the provided slice without copying, and ArrayValues returns a
// read-only alias of an Array's storage.
//
// Memory is reclaimed by the Go garbage collector. The VM also walks its roots
// for ObjectSpace, GC.stat[:live], finalizers, and Options.MaxMemory accounting.
// MaxMemory is an estimated budget for VM-reachable objects above the live
// baseline at the start of Run or Execute, sampled every 1024 instructions; it
// is not a Go heap limit and does not count memory retained only by the host.
// A host-held Value outside the VM roots is still traced by the Go GC, but it
// is invisible to the VM root walk and to finalizer liveness checks.
//
// A host function raises a Ruby exception by returning s.Raise, which may be
// rescued by Ruby code. Any other non-nil error is a fatal host error: it is
// not converted to a Ruby exception and bypasses rescue and ensure. An
// unrecovered panic in a host function is recovered at the Run, Execute, or
// Send boundary (or in an internal Fiber/Enumerator goroutine) and recorded as
// ErrStatePanicked; the State is permanently unusable after that.
//
// See docs/embedding.md for the full embedding contract and docs/gc.md for GC,
// memory accounting, finalizers, and WeakMap details.
package mrbvm
