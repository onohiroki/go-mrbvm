package mrbvm

import (
	"context"
	"os"
	"strings"

	"github.com/onohiroki/go-mrbvm/sandbox"
)

type envEntry struct {
	key   string
	value string
}

func environEntries() []envEntry {
	raw := os.Environ()
	entries := make([]envEntry, 0, len(raw))
	for _, item := range raw {
		if i := strings.IndexByte(item, '='); i >= 0 {
			entries = append(entries, envEntry{key: item[:i], value: item[i+1:]})
		}
	}
	return entries
}

func environmentStringArg(s *State, value Value) (string, error) {
	if value.Kind() == KindString {
		return value.String(), nil
	}
	if _, ok := stringDataOf(value); ok && value.Kind() != KindSymbol {
		return value.String(), nil
	}
	name := "Object"
	if c := s.classOf(value); c != nil && c.name != "" {
		name = c.name
	}
	return "", &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
		"no implicit conversion of "+name+" into String")}
}

func (s *State) envRequireString(value Value) (string, error) {
	if err := s.requireCapability(sandbox.OS); err != nil {
		return "", err
	}
	return environmentStringArg(s, value)
}

func (s *State) installEnvLibrary() {
	envObj := &Object{class: s.ObjectClass}
	envValue := ObjectValue(envObj)
	singleton := newClass("#<Class:ENV>", s.ObjectClass)
	singleton.isSingleton = true
	envObj.singleton = singleton
	s.ensureClassObject(singleton)
	includeModule(singleton, s.EnumerableClass)

	s.ensureConstants()["ENV"] = envValue
	s.ObjectClass.ensureConstants()["ENV"] = envValue

	singleton.define("to_s", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return StringValue("ENV"), nil
	})
	singleton.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return StringValue("ENV"), nil
	})
	singleton.define("freeze", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't freeze ENV")}
	})
	singleton.define("[]", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		if value, ok := os.LookupEnv(key); ok {
			return StringValue(value), nil
		}
		return Nil, nil
	})
	setFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 2 {
			return Nil, argumentCountError(s, len(args), "2")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		if args[1].IsNil() {
			_ = os.Unsetenv(key)
			return Nil, nil
		}
		value, err := s.envRequireString(args[1])
		if err != nil {
			return Nil, err
		}
		if err := os.Setenv(key, value); err != nil {
			return Nil, s.ioError(err)
		}
		return StringValue(value), nil
	}
	singleton.define("[]=", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if _, err := setFn(ctx, self, args, kw, block); err != nil {
			return Nil, err
		}
		if len(args) == 2 {
			return args[1], nil
		}
		return Nil, nil
	})
	singleton.define("store", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if _, err := setFn(ctx, self, args, kw, block); err != nil {
			return Nil, err
		}
		if len(args) == 2 {
			return args[1], nil
		}
		return Nil, nil
	})
	singleton.define("delete", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		old, ok := os.LookupEnv(key)
		if !ok {
			if !block.IsNil() {
				return s.callBlock(ctx, block, []Value{StringValue(key)}, Nil)
			}
			return Nil, nil
		}
		_ = os.Unsetenv(key)
		return StringValue(old), nil
	})
	hasKey := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		_, ok := os.LookupEnv(key)
		return BoolValue(ok), nil
	}
	singleton.define("key?", hasKey)
	singleton.define("include?", hasKey)
	singleton.define("has_key?", hasKey)
	singleton.define("member?", hasKey)
	singleton.define("keys", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		entries := environEntries()
		keys := make([]Value, len(entries))
		for i, entry := range entries {
			keys[i] = StringValue(entry.key)
		}
		return ArrayValue(keys), nil
	})
	singleton.define("values", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		entries := environEntries()
		values := make([]Value, len(entries))
		for i, entry := range entries {
			values[i] = StringValue(entry.value)
		}
		return ArrayValue(values), nil
	})
	singleton.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		return IntValue(int64(len(os.Environ()))), nil
	})
	singleton.define("length", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		return IntValue(int64(len(os.Environ()))), nil
	})
	singleton.define("empty?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		return BoolValue(len(os.Environ()) == 0), nil
	})
	hasValue := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		want, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if entry.value == want {
				return True, nil
			}
		}
		return False, nil
	}
	singleton.define("has_value?", hasValue)
	singleton.define("value?", hasValue)
	eachFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return s.toEnum(self, "each", nil), nil
		}
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if _, err := s.callBlock(ctx, block, []Value{StringValue(entry.key), StringValue(entry.value)}, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	}
	singleton.define("each", eachFn)
	singleton.define("each_pair", eachFn)
	singleton.define("each_key", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return s.toEnum(self, "each_key", nil), nil
		}
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if _, err := s.callBlock(ctx, block, []Value{StringValue(entry.key)}, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	singleton.define("each_value", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return s.toEnum(self, "each_value", nil), nil
		}
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if _, err := s.callBlock(ctx, block, []Value{StringValue(entry.value)}, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	singleton.define("fetch", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 || len(args) > 2 {
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		if value, ok := os.LookupEnv(key); ok {
			return StringValue(value), nil
		}
		if len(args) == 2 {
			return args[1], nil
		}
		if !block.IsNil() {
			return s.callBlock(ctx, block, []Value{StringValue(key)}, Nil)
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.KeyErrorClass, "key not found: "+key)}
	})
	singleton.define("to_h", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		entries := environEntries()
		pairs := make([]hashEntry, len(entries))
		for i, entry := range entries {
			pairs[i] = hashEntry{key: StringValue(entry.key), value: StringValue(entry.value)}
		}
		return makeHashValue(pairs), nil
	})
	singleton.define("to_a", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		entries := environEntries()
		out := make([]Value, len(entries))
		for i, entry := range entries {
			out[i] = ArrayValue([]Value{StringValue(entry.key), StringValue(entry.value)})
		}
		return ArrayValue(out), nil
	})
	singleton.define("assoc", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		key, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		if value, ok := os.LookupEnv(key); ok {
			return ArrayValue([]Value{StringValue(key), StringValue(value)}), nil
		}
		return Nil, nil
	})
	singleton.define("rassoc", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		want, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if entry.value == want {
				return ArrayValue([]Value{StringValue(entry.key), StringValue(entry.value)}), nil
			}
		}
		return Nil, nil
	})
	singleton.define("key", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		want, err := s.envRequireString(args[0])
		if err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			if entry.value == want {
				return StringValue(entry.key), nil
			}
		}
		return Nil, nil
	})
	selectFn := func(keep bool) NativeFunc {
		return func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
			if block.IsNil() {
				return s.toEnum(self, "select", nil), nil
			}
			if err := s.requireCapability(sandbox.OS); err != nil {
				return Nil, err
			}
			var pairs []hashEntry
			for _, entry := range environEntries() {
				result, err := s.callBlock(ctx, block, []Value{StringValue(entry.key), StringValue(entry.value)}, Nil)
				if err != nil {
					return Nil, err
				}
				if result.IsTruthy() == keep {
					pairs = append(pairs, hashEntry{key: StringValue(entry.key), value: StringValue(entry.value)})
				}
			}
			return makeHashValue(pairs), nil
		}
	}
	singleton.define("select", selectFn(true))
	singleton.define("filter", selectFn(true))
	singleton.define("reject", selectFn(false))
	singleton.define("replace", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data, ok := hashDataOf(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "replace expects a Hash")}
		}
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		pairs := make([]envEntry, 0, len(data.entries))
		for _, entry := range data.entries {
			key, err := s.envRequireString(entry.key)
			if err != nil {
				return Nil, err
			}
			value, err := s.envRequireString(entry.value)
			if err != nil {
				return Nil, err
			}
			pairs = append(pairs, envEntry{key: key, value: value})
		}
		for _, old := range environEntries() {
			_ = os.Unsetenv(old.key)
		}
		for _, pair := range pairs {
			if err := os.Setenv(pair.key, pair.value); err != nil {
				return Nil, s.ioError(err)
			}
		}
		return self, nil
	})
	updateFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		data, ok := hashDataOf(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "update expects a Hash")}
		}
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		for _, entry := range data.entries {
			key, err := s.envRequireString(entry.key)
			if err != nil {
				return Nil, err
			}
			newValue, err := s.envRequireString(entry.value)
			if err != nil {
				return Nil, err
			}
			if old, exists := os.LookupEnv(key); exists && !block.IsNil() {
				result, err := s.callBlock(ctx, block, []Value{StringValue(key), StringValue(old), StringValue(newValue)}, Nil)
				if err != nil {
					return Nil, err
				}
				newValue, err = s.envRequireString(result)
				if err != nil {
					return Nil, err
				}
			}
			if err := os.Setenv(key, newValue); err != nil {
				return Nil, s.ioError(err)
			}
		}
		return self, nil
	}
	singleton.define("update", updateFn)
	singleton.define("merge!", updateFn)
	singleton.define("slice", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		var pairs []hashEntry
		for _, arg := range args {
			key, err := s.envRequireString(arg)
			if err != nil {
				return Nil, err
			}
			if value, ok := os.LookupEnv(key); ok {
				pairs = append(pairs, hashEntry{key: StringValue(key), value: StringValue(value)})
			}
		}
		return makeHashValue(pairs), nil
	})
	singleton.define("clear", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.requireCapability(sandbox.OS); err != nil {
			return Nil, err
		}
		for _, entry := range environEntries() {
			_ = os.Unsetenv(entry.key)
		}
		return self, nil
	})
}
