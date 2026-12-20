package mrbvm

import (
	"context"
	"weak"
)

type finalizerEntry struct {
	object weak.Pointer[Object]
	procs  []Value
}

func (s *State) installFinalizerMethods() {
	module := s.ObjectSpaceModule
	module.ensureClassMethods()["define_finalizer"] = &method{owner: module, name: "define_finalizer", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 || len(args) > 2 {
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		target := args[0]
		if !finalizableValue(target) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "can't define finalizer for "+target.Inspect())}
		}
		if target.obj.frozen {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.FrozenErrorClass, "can't modify frozen object")}
		}
		var proc Value
		switch {
		case len(args) == 2:
			proc = args[1]
		case !block.IsNil():
			proc = block
		default:
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no finalizer given")}
		}
		if !s.finalizerCallable(proc) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong argument type "+proc.Inspect()+" (expected Proc)")}
		}
		id := s.objectID(target)
		entry := s.finalizers[id]
		if entry == nil {
			entry = &finalizerEntry{object: weak.Make(target.obj)}
			s.finalizers[id] = entry
		}
		for _, existing := range entry.procs {
			if identicalValue(existing, proc) {
				return ArrayValue([]Value{IntValue(0), proc}), nil
			}
		}
		entry.procs = append(entry.procs, proc)
		return ArrayValue([]Value{IntValue(0), proc}), nil
	}}
	module.ensureClassMethods()["undefine_finalizer"] = &method{owner: module, name: "undefine_finalizer", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		target := args[0]
		if !finalizableValue(target) || target.obj.frozen {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.FrozenErrorClass, "can't modify frozen object")}
		}
		delete(s.finalizers, s.objectID(target))
		return target, nil
	}}
}

func finalizableValue(value Value) bool {
	if value.obj == nil {
		return false
	}
	switch value.Kind() {
	case KindObject, KindString, KindBigInt:
		return true
	default:
		return false
	}
}

func (s *State) finalizerCallable(value Value) bool {
	if value.obj == nil {
		return false
	}
	if _, ok := value.obj.data.(*blockData); ok {
		return true
	}
	if value.Kind() != KindObject {
		return false
	}
	_, ok := s.classOf(value).lookup("call")
	return ok
}

func (s *State) runFinalizers(ctx context.Context) {
	if s.finalizing || len(s.finalizers) == 0 {
		return
	}
	s.finalizing = true
	defer func() { s.finalizing = false }()

	live := make(map[*Object]bool)
	for _, item := range s.liveObjects() {
		live[item.object] = true
	}
	type pendingFinalizer struct {
		id    int64
		procs []Value
	}
	pending := make([]pendingFinalizer, 0, len(s.finalizers))
	for id, entry := range s.finalizers {
		object := entry.object.Value()
		if object != nil && live[object] {
			continue
		}
		pending = append(pending, pendingFinalizer{id: id, procs: entry.procs})
		delete(s.finalizers, id)
	}
	for _, finalizer := range pending {
		for _, proc := range finalizer.procs {
			// A raising finalizer must not stop the others.
			_, _ = s.call(ctx, proc, "call", []Value{IntValue(finalizer.id)}, Nil, Nil)
		}
	}
}
