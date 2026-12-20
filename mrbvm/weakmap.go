package mrbvm

import (
	"context"
	"fmt"
	"strings"
	"weak"
)

type weakSlot struct {
	immediate bool
	value     Value
	pointer   weak.Pointer[Object]
	kind      Kind
}

func makeWeakSlot(value Value) weakSlot {
	if value.obj != nil {
		switch value.Kind() {
		case KindObject, KindString, KindBigInt:
			return weakSlot{pointer: weak.Make(value.obj), kind: value.Kind()}
		}
	}
	return weakSlot{immediate: true, value: value}
}

func (slot weakSlot) get() (Value, bool) {
	if slot.immediate {
		return slot.value, true
	}
	object := slot.pointer.Value()
	if object == nil {
		return Nil, false
	}
	return Value{kind: slot.kind, obj: object}, true
}

type weakMapEntry struct {
	key   weakSlot
	value weakSlot
}

type weakMapData struct {
	entries []weakMapEntry
}

type weakKeyMapEntry struct {
	key   weakSlot
	value Value
	hash  int64
}

type weakKeyMapData struct {
	entries []weakKeyMapEntry
}

func (s *State) installWeakMapLibrary() {
	weakMapClass := newClass("ObjectSpace::WeakMap", s.ObjectClass)
	weakKeyMapClass := newClass("ObjectSpace::WeakKeyMap", s.ObjectClass)
	s.ensureClassObject(weakMapClass)
	s.ensureClassObject(weakKeyMapClass)
	s.ObjectSpaceModule.ensureConstants()["WeakMap"] = s.classValue(weakMapClass)
	s.ObjectSpaceModule.ensureConstants()["WeakKeyMap"] = s.classValue(weakKeyMapClass)
	includeModule(weakMapClass, s.EnumerableClass)

	weakMapClass.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		if self.obj != nil {
			self.obj.data = &weakMapData{}
		}
		return self, nil
	})
	weakMapClass.define("[]=", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 2 {
			return Nil, argumentCountError(s, len(args), "2")
		}
		data := s.weakMapDataFor(self)
		key := makeWeakSlot(args[0])
		for i := range data.entries {
			existing, ok := data.entries[i].key.get()
			if !ok {
				continue
			}
			if identicalValue(existing, args[0]) {
				data.entries[i].value = makeWeakSlot(args[1])
				return args[1], nil
			}
		}
		data.entries = append(data.entries, weakMapEntry{key: key, value: makeWeakSlot(args[1])})
		return args[1], nil
	})
	weakMapClass.ensureClassMethods()["new"] = &method{owner: weakMapClass, name: "new", native: s.classNewMethod}
	weakMapClass.define("[]", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakMapDataFor(self)
		for i := range data.entries {
			key, ok := data.entries[i].key.get()
			if !ok || !identicalValue(key, args[0]) {
				continue
			}
			if value, ok := data.entries[i].value.get(); ok {
				return value, nil
			}
		}
		return Nil, nil
	})
	weakMapClass.define("key?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		return BoolValue(s.weakMapHasKey(self, args[0])), nil
	})
	weakMapClass.define("include?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		return BoolValue(s.weakMapHasKey(self, args[0])), nil
	})
	weakMapClass.define("member?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		return BoolValue(s.weakMapHasKey(self, args[0])), nil
	})
	weakMapClass.define("delete", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakMapDataFor(self)
		for i := range data.entries {
			key, ok := data.entries[i].key.get()
			if !ok || !identicalValue(key, args[0]) {
				continue
			}
			value, alive := data.entries[i].value.get()
			data.entries = append(data.entries[:i], data.entries[i+1:]...)
			if alive {
				return value, nil
			}
			break
		}
		if !block.IsNil() {
			return s.callBlock1(ctx, block, args[0], Nil)
		}
		return Nil, nil
	})
	weakMapClass.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		return IntValue(int64(s.weakMapSize(self))), nil
	})
	weakMapClass.define("length", weakMapClass.methods["size"].native)
	weakMapClass.define("each", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "no block given")}
		}
		data := s.weakMapDataFor(self)
		for i := 0; i < len(data.entries); i++ {
			key, keyOK := data.entries[i].key.get()
			value, valueOK := data.entries[i].value.get()
			if !keyOK || !valueOK {
				continue
			}
			if _, err := s.callBlock(ctx, block, []Value{key, value}, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	weakMapClass.define("each_pair", weakMapClass.methods["each"].native)
	weakMapClass.define("each_key", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "no block given")}
		}
		data := s.weakMapDataFor(self)
		for i := 0; i < len(data.entries); i++ {
			key, keyOK := data.entries[i].key.get()
			if _, valueOK := data.entries[i].value.get(); !keyOK || !valueOK {
				continue
			}
			if _, err := s.callBlock1(ctx, block, key, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	weakMapClass.define("each_value", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "no block given")}
		}
		data := s.weakMapDataFor(self)
		for i := 0; i < len(data.entries); i++ {
			if _, keyOK := data.entries[i].key.get(); !keyOK {
				continue
			}
			value, valueOK := data.entries[i].value.get()
			if !valueOK {
				continue
			}
			if _, err := s.callBlock1(ctx, block, value, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	weakMapClass.define("keys", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data := s.weakMapDataFor(self)
		values := make([]Value, 0, len(data.entries))
		for i := range data.entries {
			key, keyOK := data.entries[i].key.get()
			if _, valueOK := data.entries[i].value.get(); keyOK && valueOK {
				values = append(values, key)
			}
		}
		return ArrayValue(values), nil
	})
	weakMapClass.define("values", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data := s.weakMapDataFor(self)
		values := make([]Value, 0, len(data.entries))
		for i := range data.entries {
			if _, keyOK := data.entries[i].key.get(); !keyOK {
				continue
			}
			if value, valueOK := data.entries[i].value.get(); valueOK {
				values = append(values, value)
			}
		}
		return ArrayValue(values), nil
	})
	weakMapClass.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data := s.weakMapDataFor(self)
		var b strings.Builder
		fmt.Fprintf(&b, "#<ObjectSpace::WeakMap:0x%x", s.objectID(self))
		first := true
		for i := range data.entries {
			key, keyOK := data.entries[i].key.get()
			value, valueOK := data.entries[i].value.get()
			if !keyOK || !valueOK {
				continue
			}
			if first {
				b.WriteString(":")
				first = false
			}
			b.WriteString(" ")
			b.WriteString(key.Inspect())
			b.WriteString(" => ")
			b.WriteString(value.Inspect())
			b.WriteString(",")
		}
		text := strings.TrimSuffix(b.String(), ",")
		return StringValue(text + ">"), nil
	})
	weakMapClass.define("dup", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return ObjectValue(&Object{class: s.classOf(self), data: &weakMapData{}}), nil
	})

	weakKeyMapClass.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		if self.obj != nil {
			self.obj.data = &weakKeyMapData{}
		}
		return self, nil
	})
	weakKeyMapClass.ensureClassMethods()["new"] = &method{owner: weakKeyMapClass, name: "new", native: s.classNewMethod}
	weakKeyMapClass.define("[]=", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 2 {
			return Nil, argumentCountError(s, len(args), "2")
		}
		if !weakKeyValue(args[0]) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "WeakKeyMap keys must be garbage collectable")}
		}
		data := s.weakKeyMapDataFor(self)
		index, found, err := s.weakKeyMapFind(ctx, data, args[0])
		if err != nil {
			return Nil, err
		}
		if found {
			data.entries[index].value = args[1]
			return args[1], nil
		}
		hash, err := s.hashCode(ctx, args[0])
		if err != nil {
			return Nil, err
		}
		data.entries = append(data.entries, weakKeyMapEntry{key: makeWeakSlot(args[0]), value: args[1], hash: hash})
		return args[1], nil
	})
	weakKeyMapClass.define("[]", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakKeyMapDataFor(self)
		index, found, err := s.weakKeyMapFind(ctx, data, args[0])
		if err != nil {
			return Nil, err
		}
		if found {
			return data.entries[index].value, nil
		}
		return Nil, nil
	})
	weakKeyMapClass.define("key?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakKeyMapDataFor(self)
		_, found, err := s.weakKeyMapFind(ctx, data, args[0])
		if err != nil {
			return Nil, err
		}
		return BoolValue(found), nil
	})
	weakKeyMapClass.define("getkey", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakKeyMapDataFor(self)
		index, found, err := s.weakKeyMapFind(ctx, data, args[0])
		if err != nil {
			return Nil, err
		}
		if !found {
			return Nil, nil
		}
		key, _ := data.entries[index].key.get()
		return key, nil
	})
	weakKeyMapClass.define("delete", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data := s.weakKeyMapDataFor(self)
		index, found, err := s.weakKeyMapFind(ctx, data, args[0])
		if err != nil {
			return Nil, err
		}
		if found {
			value := data.entries[index].value
			data.entries = append(data.entries[:index], data.entries[index+1:]...)
			return value, nil
		}
		if !block.IsNil() {
			return s.callBlock1(ctx, block, args[0], Nil)
		}
		return Nil, nil
	})
	weakKeyMapClass.define("clear", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data := s.weakKeyMapDataFor(self)
		data.entries = nil
		return self, nil
	})
	weakKeyMapClass.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return IntValue(int64(s.weakKeyMapSize(self))), nil
	})
	weakKeyMapClass.define("length", weakKeyMapClass.methods["size"].native)
	weakKeyMapClass.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return StringValue(fmt.Sprintf("#<ObjectSpace::WeakKeyMap:0x%x size=%d>", s.objectID(self), s.weakKeyMapSize(self))), nil
	})
	weakKeyMapClass.define("dup", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return ObjectValue(&Object{class: s.classOf(self), data: &weakKeyMapData{}}), nil
	})
}

func (s *State) weakMapDataFor(value Value) *weakMapData {
	if value.obj == nil {
		return &weakMapData{}
	}
	if data, ok := value.obj.data.(*weakMapData); ok {
		return data
	}
	data := &weakMapData{}
	value.obj.data = data
	return data
}

func (s *State) weakKeyMapDataFor(value Value) *weakKeyMapData {
	if value.obj == nil {
		return &weakKeyMapData{}
	}
	if data, ok := value.obj.data.(*weakKeyMapData); ok {
		return data
	}
	data := &weakKeyMapData{}
	value.obj.data = data
	return data
}

func (s *State) weakMapHasKey(self, key Value) bool {
	data := s.weakMapDataFor(self)
	for i := range data.entries {
		existing, ok := data.entries[i].key.get()
		if !ok || !identicalValue(existing, key) {
			continue
		}
		_, valueOK := data.entries[i].value.get()
		return valueOK
	}
	return false
}

func (s *State) weakMapSize(self Value) int {
	data := s.weakMapDataFor(self)
	count := 0
	for i := range data.entries {
		if _, keyOK := data.entries[i].key.get(); !keyOK {
			continue
		}
		if _, valueOK := data.entries[i].value.get(); valueOK {
			count++
		}
	}
	return count
}

func weakKeyValue(value Value) bool {
	if value.obj == nil {
		return false
	}
	switch value.Kind() {
	case KindObject, KindString, KindBigInt:
		return true
	}
	return false
}

func (s *State) weakKeyMapFind(ctx context.Context, data *weakKeyMapData, key Value) (int, bool, error) {
	if !weakKeyValue(key) {
		return -1, false, nil
	}
	hash, err := s.hashCode(ctx, key)
	if err != nil {
		return -1, false, err
	}
	for i := range data.entries {
		stored, ok := data.entries[i].key.get()
		if !ok || data.entries[i].hash != hash {
			continue
		}
		equal, err := s.call(ctx, key, "eql?", []Value{stored}, Nil, Nil)
		if err != nil {
			return -1, false, err
		}
		if equal.IsTruthy() {
			return i, true, nil
		}
	}
	return -1, false, nil
}

func (s *State) weakKeyMapSize(self Value) int {
	data := s.weakKeyMapDataFor(self)
	count := 0
	for i := range data.entries {
		if _, ok := data.entries[i].key.get(); ok {
			count++
		}
	}
	return count
}
