package mrbvm_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onohiroki/go-mrbvm/mrbvm"
)

func valueInts(values []mrbvm.Value) []int64 {
	out := make([]int64, len(values))
	for i, value := range values {
		n, _ := mrbvm.AsInt(value)
		out[i] = n
	}
	return out
}

func equalInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestHostArgsSliceIsIndependent verifies that every host function entry
// point hands out an argument slice that may be retained after the call.
func TestHostArgsSliceIsIndependent(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()

	records := map[string][][]mrbvm.Value{}
	record := func(name string) mrbvm.Func {
		return func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
			records[name] = append(records[name], args)
			return mrbvm.Nil, nil
		}
	}
	state.DefineFunction("capture_fn", record("fn"))
	state.DefineClass("Holder", state.ObjectClass, func(class *mrbvm.Class) {
		class.Define("capture", record("instance"))
		class.DefineClassMethod("capture_class", record("class"))
	})

	source := `
capture_fn(1, 2, 3)
Holder.new.capture(4, 5, 6)
Holder.capture_class(7, 8, 9)
# Reuse the VM argument slice pool with the same argument count.
capture_fn(20, 21, 22)
Holder.new.capture(30, 31, 32)
Holder.capture_class(40, 41, 42)
`
	if _, err := state.Run(ctx, compileSource(t, "args_lifetime.rb", source)); err != nil {
		t.Fatalf("run: %v", err)
	}

	for _, tc := range []struct {
		name string
		want [][]int64
	}{
		{"fn", [][]int64{{1, 2, 3}, {20, 21, 22}}},
		{"instance", [][]int64{{4, 5, 6}, {30, 31, 32}}},
		{"class", [][]int64{{7, 8, 9}, {40, 41, 42}}},
	} {
		got := records[tc.name]
		if len(got) != len(tc.want) {
			t.Fatalf("%s: recorded %d calls, want %d", tc.name, len(got), len(tc.want))
		}
		for i := range tc.want {
			if ints := valueInts(got[i]); !equalInts(ints, tc.want[i]) {
				t.Fatalf("%s: retained args[%d] = %v, want %v (slice was reused)", tc.name, i, ints, tc.want[i])
			}
		}
	}
}

// TestHostPlainErrorIsFatal verifies that a plain Go error returned from a
// host function is not converted to a Ruby exception and bypasses rescue.
func TestHostPlainErrorIsFatal(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out})
	defer state.Close()

	sentinel := errors.New("disk full")
	state.DefineFunction("host_fail", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		return mrbvm.Nil, sentinel
	})
	state.DefineFunction("host_ok", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		return mrbvm.IntValue(7), nil
	})

	source := `
begin
  host_fail
rescue => e
  puts "rescued"
end
puts "after"
`
	_, err := state.Run(ctx, compileSource(t, "plain_error.rb", source))
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel error", err)
	}
	if errors.Is(err, mrbvm.ErrStatePanicked) {
		t.Fatalf("plain error was marked as panic: %v", err)
	}
	if out.String() != "" {
		t.Fatalf("output = %q, want empty (rescue and following code must not run)", out.String())
	}

	// A plain error is fatal for that execution, but it does not poison the
	// State. Callers may still run new code afterwards.
	value, err := state.Send(ctx, state.TopSelf, "host_ok")
	if err != nil {
		t.Fatalf("send after plain error: %v", err)
	}
	if n, ok := mrbvm.AsInt(value); !ok || n != 7 {
		t.Fatalf("host_ok = %v, want 7", value.Inspect())
	}
}

// TestHostRaiseIsRescuable verifies the documented exception path: s.Raise
// produces a Ruby exception that rescue/ensure can handle.
func TestHostRaiseIsRescuable(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()

	state.DefineFunction("host_raise", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		return mrbvm.Nil, s.Raise(s.ArgumentErrorClass, "bad argument")
	})
	source := `
result = []
begin
  host_raise
rescue ArgumentError => e
  result << e.message
ensure
  result << "ensure"
end
result
`
	value, err := state.Run(ctx, compileSource(t, "raise.rb", source))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if value.Inspect() != `["bad argument", "ensure"]` {
		t.Fatalf("result = %s", value.Inspect())
	}
}

// TestSendLifecycleAndPanic verifies Send checks Close and recovers panics the
// same way Run and Execute do.
func TestSendLifecycleAndPanic(t *testing.T) {
	ctx := context.Background()

	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	if _, err := state.Run(ctx, compileSource(t, "value.rb", "def greeting; \"hello\"; end\n")); err != nil {
		t.Fatal(err)
	}
	value, err := state.Send(ctx, state.TopSelf, "greeting")
	if err != nil {
		t.Fatal(err)
	}
	state.Close()
	if value.String() != "hello" {
		t.Fatalf("value after Close = %q, want hello", value.String())
	}
	if _, err := state.Send(ctx, state.TopSelf, "greeting"); !errors.Is(err, mrbvm.ErrStateClosed) {
		t.Fatalf("Send after Close err = %v, want ErrStateClosed", err)
	}

	panicState := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer panicState.Close()
	panicState.DefineFunction("boom", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		panic("host exploded")
	})
	_, err = panicState.Send(ctx, panicState.TopSelf, "boom")
	if !errors.Is(err, mrbvm.ErrStatePanicked) {
		t.Fatalf("Send panic err = %v, want ErrStatePanicked", err)
	}
	if !strings.Contains(err.Error(), "host exploded") || !strings.Contains(err.Error(), "goroutine") {
		t.Fatalf("panic error lacks value or stack: %v", err)
	}
	// The state stays poisoned and reports the first panic on later calls.
	_, again := panicState.Send(ctx, panicState.TopSelf, "boom")
	if !errors.Is(again, mrbvm.ErrStatePanicked) {
		t.Fatalf("second Send err = %v, want ErrStatePanicked", again)
	}
	if again.Error() != err.Error() {
		t.Fatalf("second Send returned a different panic error:\n first=%v\nsecond=%v", err, again)
	}
}

// TestRunPanicPoisonsState verifies the same contract at the Run/Execute
// boundary.
func TestRunPanicPoisonsState(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()
	state.DefineFunction("boom", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		panic("boom")
	})
	data := compileSource(t, "panic.rb", "begin\n  boom\nrescue\n  puts \"rescued\"\nend\n")
	_, err := state.Run(ctx, data)
	if !errors.Is(err, mrbvm.ErrStatePanicked) {
		t.Fatalf("Run err = %v, want ErrStatePanicked", err)
	}
	_, again := state.Run(ctx, data)
	if !errors.Is(again, mrbvm.ErrStatePanicked) || again.Error() != err.Error() {
		t.Fatalf("second Run err = %v, want same ErrStatePanicked", again)
	}
}

// TestContextCancellation verifies context cancellation is reported as a Go
// error from Run and Sleep.
func TestContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()
	_, err := state.Run(ctx, compileSource(t, "cancel.rb", "x = 1\n"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run canceled err = %v, want context.Canceled", err)
	}

	sleepCtx, sleepCancel := context.WithCancel(context.Background())
	state2 := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state2.Close()
	go func() {
		time.Sleep(10 * time.Millisecond)
		sleepCancel()
	}()
	_, err = state2.Run(sleepCtx, compileSource(t, "sleep.rb", "sleep 10\n"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("sleep canceled err = %v, want context.Canceled", err)
	}
}

// TestStringAndArrayReferenceSemantics documents which host helpers share
// storage with Ruby values.
func TestStringAndArrayReferenceSemantics(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()

	source := `
def host_str; HOST_STR; end
def mutate_host_str; HOST_STR << "def"; end
def mutate_arr; ARR[0] = 99; end
ARR
`
	hostString := "abc"
	backing := []mrbvm.Value{mrbvm.IntValue(1), mrbvm.IntValue(2)}
	arr := mrbvm.ArrayValue(backing)
	state.DefineConst(nil, "HOST_STR", mrbvm.StringValue(hostString))
	state.DefineConst(nil, "ARR", arr)

	if _, err := state.Run(ctx, compileSource(t, "strings.rb", source)); err != nil {
		t.Fatal(err)
	}
	if _, err := state.Send(ctx, state.TopSelf, "mutate_host_str"); err != nil {
		t.Fatal(err)
	}
	if hostString != "abc" {
		t.Fatalf("host string changed to %q", hostString)
	}
	got, err := state.Send(ctx, state.TopSelf, "host_str")
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "abcdef" {
		t.Fatalf("ruby string = %q, want abcdef", got.String())
	}

	if _, err := state.Send(ctx, state.TopSelf, "mutate_arr"); err != nil {
		t.Fatal(err)
	}
	values, ok := mrbvm.ArrayValues(arr)
	if !ok || len(values) != 2 {
		t.Fatalf("ArrayValues = %v, %v", values, ok)
	}
	if n, _ := mrbvm.AsInt(values[0]); n != 99 {
		t.Fatalf("array element = %d, want 99 (ArrayValue and ArrayValues alias storage)", n)
	}
	if n, _ := mrbvm.AsInt(backing[0]); n != 99 {
		t.Fatalf("host backing slice element = %d, want 99 (ArrayValue did not copy)", n)
	}
}

// TestFinalizerAndWeakMapUseDifferentLiveness verifies the documented
// distinction: VM finalizers use the VM root walk, while WeakMap uses Go's
// weak pointers.
func TestFinalizerAndWeakMapUseDifferentLiveness(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()

	source := `
$finalized = 0
$wm = ObjectSpace::WeakMap.new
def make_target
  o = Object.new
  ObjectSpace.define_finalizer(o, proc { $finalized += 1 })
  $wm[o] = :present
  o
end
def run_gc
  GC.start
end
def finalized_count
  $finalized
end
def weak_lookup(o)
  $wm[o]
end
`
	if _, err := state.Run(ctx, compileSource(t, "liveness.rb", source)); err != nil {
		t.Fatal(err)
	}
	obj, err := state.Send(ctx, state.TopSelf, "make_target")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.Send(ctx, state.TopSelf, "run_gc"); err != nil {
		t.Fatal(err)
	}
	// The object is still reachable from the host Value, so Go's GC keeps it
	// alive for WeakMap, but it is outside the VM root walk used by finalizers.
	count, err := state.Send(ctx, state.TopSelf, "finalized_count")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := mrbvm.AsInt(count); n != 1 {
		t.Fatalf("finalized count = %d, want 1 while host holds the Value", n)
	}
	got, err := state.Send(ctx, state.TopSelf, "weak_lookup", obj)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind() != mrbvm.KindSymbol || got.String() != "present" {
		t.Fatalf("WeakMap lookup = %s, want :present", got.Inspect())
	}
}

// TestMaxMemoryCountsVMObjectsOnly verifies that Go heap allocations made by
// host functions do not count against Options.MaxMemory.
func TestMaxMemoryCountsVMObjectsOnly(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}, MaxMemory: 1 << 20})
	defer state.Close()

	var scratch []byte
	state.DefineFunction("host_alloc", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		scratch = make([]byte, 4<<20)
		scratch[0] = 1
		return mrbvm.IntValue(int64(len(scratch))), nil
	})
	source := `
total = 0
3.times { total += host_alloc }
total
`
	value, err := state.Run(ctx, compileSource(t, "host_alloc.rb", source))
	if err != nil {
		t.Fatalf("run with host allocations under MaxMemory: %v", err)
	}
	if n, _ := mrbvm.AsInt(value); n != 3*(4<<20) {
		t.Fatalf("total = %d", n)
	}
}
