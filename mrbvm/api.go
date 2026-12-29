package mrbvm

import (
	"context"
	"sort"
	"strings"
)

// Func is the host-facing native method signature. It omits the internal
// keyword dictionary; use Send when keywords are needed.
//
// The args slice is an independent copy for every call, so a host function may
// retain it after returning. Values passed as args, self, and block are
// ordinary Values: they remain valid after the call as long as the host keeps
// them, and the Go garbage collector keeps their objects alive.
//
// Return s.Raise to raise a Ruby exception that rescue and ensure can handle.
// Any other non-nil error is a fatal host error: it is not converted to a Ruby
// exception and ends the current Run, Execute, or Send. A panic in a host
// function is recovered only at the top-level boundary and poisons the State
// with ErrStatePanicked.
type Func func(ctx context.Context, s *State, self Value, args []Value, block Value) (Value, error)

// copyHostArgs detaches the VM's pooled argument slice before it is handed to
// host code, which may retain the slice after returning.
func copyHostArgs(args []Value) []Value {
	if len(args) == 0 {
		return nil
	}
	return append([]Value(nil), args...)
}

// DefineFunction defines a Kernel-level function on Object. Ruby code can call
// it as a normal method.
func (s *State) DefineFunction(name string, fn Func) {
	s.ObjectClass.define(name, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		// Host functions may retain the argument slice, so hand them an
		// independent copy.
		return fn(ctx, s, self, copyHostArgs(args), block)
	})
}

// DefineClass creates a class with the given superclass, registers it as a
// top-level constant, and runs configure. The configure callback may be nil.
func (s *State) DefineClass(name string, super *Class, configure func(*Class)) *Class {
	if super == nil {
		super = s.ObjectClass
	}
	class := newClass(name, super)
	s.ensureClassObject(class)
	value := s.classValue(class)
	s.ensureConstants()[name] = value
	s.ObjectClass.ensureConstants()[name] = value
	s.constantGeneration++
	if configure != nil {
		configure(class)
	}
	return class
}

// DefineModule creates a module (a class without a superclass) and registers
// it as a top-level constant.
func (s *State) DefineModule(name string, configure func(*Class)) *Class {
	module := newClass(name, nil)
	s.ensureClassObject(module)
	value := s.classValue(module)
	s.ensureConstants()[name] = value
	s.ObjectClass.ensureConstants()[name] = value
	s.constantGeneration++
	if configure != nil {
		configure(module)
	}
	return module
}

// DefineConst defines a constant in a class or module. A nil scope means the
// top-level Object scope. The State keeps value as a VM root: it stays
// visible to Ruby, counts toward ObjectSpace and MaxMemory, and keeps objects
// with finalizers alive for VM liveness purposes.
func (s *State) DefineConst(scope *Class, name string, value Value) {
	if scope == nil {
		scope = s.ObjectClass
	}
	scope.ensureConstants()[name] = value
	if scope == s.ObjectClass {
		s.ensureConstants()[name] = value
	}
	s.constantGeneration++
}

// SetGlobal defines a global variable. The name includes the leading dollar
// sign, for example "$DEBUG" or "$0". Like DefineConst, the State keeps value
// as a VM root. Use DefineConst or SetGlobal when a host-held Value must also
// participate in VM object scanning, MaxMemory accounting, and finalizer
// liveness.
func (s *State) SetGlobal(name string, value Value) {
	s.globals[name] = value
}

// Send calls a Ruby method from Go.
//
// Send returns ErrStateClosed after Close and returns the recorded
// ErrStatePanicked error after an internal panic has poisoned the State. A
// panic during the call is recovered and recorded as ErrStatePanicked, just as
// at the Execute boundary. A context cancellation is returned as ctx.Err() and
// is not converted to a Ruby exception.
func (s *State) Send(ctx context.Context, receiver Value, name string, args ...Value) (result Value, err error) {
	if s.isClosed() {
		return Nil, ErrStateClosed
	}
	if err := s.statePanicErr(); err != nil {
		return Nil, err
	}
	defer s.recoverPanic(&result, &err)
	return s.call(ctx, receiver, name, args, Nil, Nil)
}

// Raise returns an error that the VM treats as a Ruby exception. Host
// functions can return it directly.
func (s *State) Raise(class *Class, message string) error {
	if class == nil {
		class = s.RuntimeErrorClass
	}
	return &unwindSignal{kind: unwindException, value: newException(class, message)}
}

// Define defines an instance method on a class or module. As with
// DefineFunction, args is passed as an independent copy that the host function
// may retain.
func (c *Class) Define(name string, fn Func) {
	c.define(name, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		state := stateFromClass(c)
		return fn(ctx, state, self, copyHostArgs(args), block)
	})
}

// DefineClassMethod defines a class-level method. As with DefineFunction, args
// is passed as an independent copy that the host function may retain.
func (c *Class) DefineClassMethod(name string, fn Func) {
	if c.state != nil {
		c.state.methodGeneration++
	}
	c.ensureClassMethods()[name] = &method{owner: c, name: name, native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return fn(ctx, stateFromClass(c), self, copyHostArgs(args), block)
	}}
}

// SetConst defines a constant directly on the class.
func (c *Class) SetConst(name string, value Value) {
	c.ensureConstants()[name] = value
}

// Name returns the class name.
func (c *Class) Name() string { return c.name }

// Super returns the superclass, or nil for a module/root class.
func (c *Class) Super() *Class { return c.super }

// Native methods need the owning State. Classes created through
// State.DefineClass or State.DefineModule record it when ensureClassObject
// initializes the class object.
func stateFromClass(c *Class) *State {
	if c != nil && c.state != nil {
		return c.state
	}
	return nil
}

// AsInt converts an Integer value. It reports ok=false for BigInt, Float, and
// every other kind; use Value.BigInt for arbitrary-precision integers.
func AsInt(v Value) (int64, bool) {
	if v.Kind() != KindInt {
		return 0, false
	}
	return v.Int(), true
}

// AsFloat converts a Float value. It reports ok=false for Integer and every
// other kind.
func AsFloat(v Value) (float64, bool) {
	if v.Kind() != KindFloat {
		return 0, false
	}
	return v.Float(), true
}

// AsString converts a String value. It reports ok=false for Symbol and every
// other kind. The returned Go string shares the VM string's bytes when no
// append buffer is pending; it cannot be mutated and Ruby-side mutation does
// not affect it.
func AsString(v Value) (string, bool) {
	if v.Kind() != KindString {
		return "", false
	}
	return v.String(), true
}

// AsBool converts true/false. It reports ok for nil as false.
func AsBool(v Value) (bool, bool) {
	switch v.Kind() {
	case KindTrue:
		return true, true
	case KindFalse, KindNil:
		return false, true
	default:
		return false, false
	}
}

// Complete returns constant and method names matching prefix. It is a small
// completion source for REPL front ends.
func (s *State) Complete(prefix string) []string {
	names := make(map[string]bool)
	for name := range s.constants {
		if strings.HasPrefix(name, prefix) {
			names[name] = true
		}
	}
	for name := range s.ObjectClass.methods {
		if strings.HasPrefix(name, prefix) {
			names[name] = true
		}
	}
	for name := range s.ObjectClass.classMethods {
		if strings.HasPrefix(name, prefix) {
			names[name] = true
		}
	}
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// HashEntry is one key/value pair of a Ruby Hash, in insertion order.
type HashEntry struct {
	Key   Value
	Value Value
}

// ArrayValues returns the elements of an Array value. ok is false when v is
// not an Array. The returned slice aliases the array storage and must not be
// modified by callers; modifying elements bypasses frozen and limit checks.
// The slice is a snapshot of the backing slice header: after Ruby grows or
// mutates the array, fetch it again instead of retaining an old result.
func ArrayValues(v Value) ([]Value, bool) {
	if v.obj == nil {
		return nil, false
	}
	data, ok := v.obj.data.(*arrayData)
	if !ok {
		return nil, false
	}
	return data.values, true
}

// HashEntries returns the entries of a Hash value in insertion order. The
// result is a copy of the entry headers (one allocation of O(N) entries);
// mutating the returned slice does not change the hash. The Value fields are
// shared handles, so reading an entry does not copy the key or value object.
func HashEntries(v Value) ([]HashEntry, bool) {
	if v.obj == nil {
		return nil, false
	}
	data, ok := v.obj.data.(*hashData)
	if !ok {
		return nil, false
	}
	entries := make([]HashEntry, len(data.entries))
	for i, entry := range data.entries {
		entries[i] = HashEntry{Key: entry.key, Value: entry.value}
	}
	return entries, true
}

// EachHashEntry calls fn for every Hash entry in insertion order without
// copying the table. fn returning false stops the walk. ok is false when v is
// not a Hash. The hash must not be modified while the walk is in progress.
func EachHashEntry(v Value, fn func(key, value Value) bool) bool {
	if v.obj == nil {
		return false
	}
	data, ok := v.obj.data.(*hashData)
	if !ok {
		return false
	}
	for _, entry := range data.entries {
		if !fn(entry.key, entry.value) {
			break
		}
	}
	return true
}

// NewHash builds a Ruby Hash by assigning entries in order with Hash#[]=
// semantics: duplicate keys keep the first insertion position and the last
// value, String keys are copied and frozen on insertion, and user-defined
// hash/eql? methods participate for non-primitive keys. Errors from those
// methods are returned to the caller; a Ruby exception raised by such a
// method is returned as a VM exception error and propagates as a Ruby
// exception when NewHash is called from a host function.
func (s *State) NewHash(ctx context.Context, entries []HashEntry) (Value, error) {
	value := makeHashValue(nil)
	for _, entry := range entries {
		if _, err := s.setIndex(ctx, value, entry.Key, entry.Value); err != nil {
			return Nil, err
		}
	}
	return value, nil
}
