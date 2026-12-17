package mrbvm

import (
	"context"
	"math"
	"math/bits"
)

// installStringBitopsLibrary adds the mruby-string-bitops methods. They
// work on the string's bytes and ignore its character encoding.
func (s *State) installStringBitopsLibrary() {
	class := s.StringClass
	class.define("bit_get", s.stringBitGetMethod)
	class.define("bit_set?", s.stringBitSetPredicateMethod)
	class.define("bit_set", s.stringBitMutationMethod("set"))
	class.define("bit_clear", s.stringBitMutationMethod("clear"))
	class.define("bit_flip", s.stringBitMutationMethod("flip"))
	class.define("bit_count", s.stringBitCountMethod)
	class.define("bitwise_not", s.stringBitwiseMethod("not", false))
	class.define("bitwise_not!", s.stringBitwiseMethod("not", true))
	class.define("bitwise_and", s.stringBitwiseMethod("and", false))
	class.define("bitwise_and!", s.stringBitwiseMethod("and", true))
	class.define("bitwise_or", s.stringBitwiseMethod("or", false))
	class.define("bitwise_or!", s.stringBitwiseMethod("or", true))
	class.define("bitwise_xor", s.stringBitwiseMethod("xor", false))
	class.define("bitwise_xor!", s.stringBitwiseMethod("xor", true))
}

func (s *State) stringBitopsOffsetArg(value Value) (int64, error) {
	switch value.Kind() {
	case KindInt:
		return value.Int(), nil
	case KindBigInt:
		return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "bit offset out of range")}
	case KindFloat:
		f := value.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) || f >= float64(math.MaxInt64) || f < float64(math.MinInt64) {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "bit offset out of range")}
		}
		return int64(f), nil
	default:
		return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "bit offset must be an Integer")}
	}
}

func (s *State) stringBitopsLSBFirst(kw Value, allowed bool) (bool, error) {
	lsb := true
	if kw.IsNil() {
		return lsb, nil
	}
	data, ok := hashDataOf(kw)
	if !ok {
		return false, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong keyword argument")}
	}
	lsbSet := false
	for _, entry := range data.entries {
		if entry.key.Kind() != KindSymbol && entry.key.Kind() != KindString {
			return false, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unknown keyword")}
		}
		name := entry.key.String()
		if name != "lsb_first" || !allowed {
			return false, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unknown keyword: "+name)}
		}
		if lsbSet {
			return false, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "duplicate keyword: lsb_first")}
		}
		lsbSet = true
		switch entry.value.Kind() {
		case KindTrue:
			lsb = true
		case KindFalse:
			lsb = false
		default:
			return false, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "lsb_first must be true or false")}
		}
	}
	return lsb, nil
}

func stringBitMask(offset int64, lsbFirst bool) (byteIndex int, mask byte, ok bool) {
	if offset < 0 {
		return 0, 0, false
	}
	bit := offset % 8
	if !lsbFirst {
		bit = 7 - bit
	}
	return int(offset / 8), byte(1) << uint(bit), true
}

func (s *State) stringBitGetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, argumentCountError(s, len(args), "1")
	}
	offset, err := s.stringBitopsOffsetArg(args[0])
	if err != nil {
		return Nil, err
	}
	lsb, err := s.stringBitopsLSBFirst(kw, true)
	if err != nil {
		return Nil, err
	}
	if offset < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "bit offset out of range")}
	}
	data, ok := stringDataOf(self)
	if !ok {
		return Nil, nil
	}
	text := data.str()
	byteIndex, mask, ok := stringBitMask(offset, lsb)
	if !ok || byteIndex >= len(text) {
		return Nil, nil
	}
	if text[byteIndex]&mask != 0 {
		return IntValue(1), nil
	}
	return IntValue(0), nil
}

func (s *State) stringBitSetPredicateMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, argumentCountError(s, len(args), "1")
	}
	offset, err := s.stringBitopsOffsetArg(args[0])
	if err != nil {
		return Nil, err
	}
	lsb, err := s.stringBitopsLSBFirst(kw, true)
	if err != nil {
		return Nil, err
	}
	if offset < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "bit offset out of range")}
	}
	data, ok := stringDataOf(self)
	if !ok {
		return Nil, nil
	}
	text := data.str()
	byteIndex, mask, ok := stringBitMask(offset, lsb)
	if !ok || byteIndex >= len(text) {
		return Nil, nil
	}
	return BoolValue(text[byteIndex]&mask != 0), nil
}

func (s *State) stringBitMutationMethod(action string) NativeFunc {
	return func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		offset, err := s.stringBitopsOffsetArg(args[0])
		if err != nil {
			return Nil, err
		}
		lsb, err := s.stringBitopsLSBFirst(kw, true)
		if err != nil {
			return Nil, err
		}
		if err := s.ensureMutableString(self); err != nil {
			return Nil, err
		}
		if offset < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "bit offset out of range")}
		}
		data, ok := stringDataOf(self)
		if !ok {
			return self, nil
		}
		text := data.str()
		byteIndex, mask, ok := stringBitMask(offset, lsb)
		if !ok || byteIndex >= len(text) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "bit offset out of range")}
		}
		bytes := []byte(text)
		switch action {
		case "set":
			bytes[byteIndex] |= mask
		case "clear":
			bytes[byteIndex] &^= mask
		case "flip":
			bytes[byteIndex] ^= mask
		}
		data.set(string(bytes))
		return self, nil
	}
}

func (s *State) stringBitCountMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 0 {
		return Nil, argumentCountError(s, len(args), "0")
	}
	if !kw.IsNil() {
		if data, ok := hashDataOf(kw); ok && len(data.entries) > 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		if _, ok := hashDataOf(kw); !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
	}
	data, ok := stringDataOf(self)
	if !ok {
		return IntValue(0), nil
	}
	count := 0
	text := data.str()
	for i := 0; i < len(text); i++ {
		count += bits.OnesCount8(text[i])
	}
	if count > math.MaxInt64 {
		return Nil, nil
	}
	return IntValue(int64(count)), nil
}

func (s *State) stringBitwiseMethod(op string, bang bool) NativeFunc {
	return func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		arity := 1
		if op == "not" {
			arity = 0
		}
		if len(args) != arity {
			return Nil, argumentCountError(s, len(args), string(rune('0'+arity)))
		}
		if !kw.IsNil() {
			if data, ok := hashDataOf(kw); ok && len(data.entries) > 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
			}
			if _, ok := hashDataOf(kw); !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
			}
		}
		if bang {
			if err := s.ensureMutableString(self); err != nil {
				return Nil, err
			}
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, nil
		}
		text := data.str()
		result := make([]byte, len(text))
		copy(result, text)
		if op == "not" {
			for i := range result {
				result[i] = ^result[i]
			}
		} else {
			arg := args[0]
			if arg.Kind() != KindString {
				// Accept a String instance (String.new/allocate) but refuse
				// arbitrary objects and Symbols.
				if _, isString := stringDataOf(arg); !isString || arg.Kind() == KindSymbol {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+s.classOf(arg).name+" into String")}
				}
			}
			if _, isString := stringDataOf(arg); !isString {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+s.classOf(arg).name+" into String")}
			}
			other := arg.String()
			if len(other) != len(text) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "string length mismatch")}
			}
			for i := range result {
				switch op {
				case "and":
					result[i] &= other[i]
				case "or":
					result[i] |= other[i]
				case "xor":
					result[i] ^= other[i]
				}
			}
		}
		if bang {
			data.set(string(result))
			return self, nil
		}
		return BinaryStringValue(string(result)), nil
	}
}
