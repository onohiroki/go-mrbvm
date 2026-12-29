package mrbvm

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *State) installAdvancedCoreLibrary() {
	s.installAdvancedArrayLibrary()
	s.installArrayExtensionLibrary()
	s.installAdvancedHashLibrary()
	s.installHashExtensionLibrary()
	s.installAdvancedStringLibrary()
	s.installStringExtensionLibrary()
	s.installAdvancedIntegerLibrary()
	s.installFloatLibrary()
	s.installEnumerableExtensionLibrary()
	s.installPackLibrary()
	s.installToplevelExtensionLibrary()
	s.installExitLibrary()
	s.installRangeExtLibrary()
	s.installSleepLibrary()
}

func (s *State) installAdvancedArrayLibrary() {
	class := s.ArrayClass
	class.define("take", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.arrayTake(arrayValues(self), intArg(args, 0, 0), false)
	})
	class.define("drop", s.arrayDropMethod)
	class.define("take_while", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.arrayWhileMethod(ctx, self, block, true)
	})
	class.define("drop_while", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.arrayWhileMethod(ctx, self, block, false)
	})
	class.define("each_slice", s.arrayEachSliceMethod)
	class.define("each_cons", s.arrayEachConsMethod)
	class.define("zip", s.arrayZipMethod)
	class.define("flat_map", s.arrayFlatMapMethod)
	class.define("collect_concat", s.arrayFlatMapMethod)
	class.define("group_by", s.arrayGroupByMethod)
	class.define("partition", s.arrayPartitionMethod)
	class.define("each_with_object", s.arrayEachWithObjectMethod)
	class.define("sort_by", s.arraySortByMethod)
	class.define("minmax", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		min, err := s.arrayExtreme(ctx, self, block, true)
		if err != nil {
			return Nil, err
		}
		max, err := s.arrayExtreme(ctx, self, block, false)
		if err != nil {
			return Nil, err
		}
		return ArrayValue([]Value{min, max}), nil
	})
	class.define("sum", s.arraySumMethod)
	class.define("dig", s.arrayDigMethod)
	class.define("transpose", s.arrayTransposeMethod)
	class.define("each_entry", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return self, nil
		}
		for _, value := range arrayValues(self) {
			if _, err := s.callBlock1(ctx, block, value, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
}

func (s *State) installAdvancedHashLibrary() {
	class := s.HashClass
	class.define("map", s.hashMapMethod)
	class.define("collect", s.hashMapMethod)
	class.define("select", s.hashSelectMethod)
	class.define("filter", s.hashSelectMethod)
	class.define("reject", s.hashRejectMethod)
	class.define("find", s.hashFindMethod)
	class.define("detect", s.hashFindMethod)
	class.define("sort_by", s.hashSortByMethod)
	class.define("group_by", s.hashGroupByMethod)
	class.define("each_with_object", s.hashEachWithObjectMethod)
	class.define("key", s.hashKeyOfMethod)
	class.define("dig", s.hashDigMethod)
	class.define("transform_values", s.hashTransformValuesMethod)
	class.define("transform_keys", s.hashTransformKeysMethod)
	class.define("select!", s.hashSelectBangMethod)
	class.define("reject!", s.hashRejectBangMethod)
	class.define("any?", s.hashAnyMethod)
	class.define("all?", s.hashAllMethod)
}

func (s *State) installAdvancedStringLibrary() {
	class := s.StringClass
	class.define("chomp", s.stringChompMethod)
	class.define("chop", s.stringChopMethod)
	class.define("capitalize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		converted, err := convertCase(self.String(), unicodeLower, true)
		if err != nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
		}
		return StringValue(converted), nil
	})
	class.define("swapcase", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return StringValue(strings.Map(func(r rune) rune {
			if unicode.IsUpper(r) {
				return unicode.ToLower(r)
			}
			if unicode.IsLower(r) {
				return unicode.ToUpper(r)
			}
			return r
		}, self.String())), nil
	})
	class.define("ljust", s.stringLjustMethod)
	class.define("rjust", s.stringRjustMethod)
	class.define("center", s.stringCenterMethod)
	class.define("*", s.stringRepeatMethod)
	class.define("%", s.stringFormatMethod)
	class.define("ord", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		runes := []rune(self.String())
		if len(runes) == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "empty string")}
		}
		return IntValue(int64(runes[0])), nil
	})
	class.define("count", s.stringCountMethod)
	class.define("delete", s.stringDeleteMethod)
	class.define("tr", s.stringTrMethod)
	class.define("lines", s.stringLinesMethod)
	class.define("succ", s.stringSuccMethod)
	class.define("next", s.stringSuccMethod)
	class.define("squeeze", s.stringSqueezeMethod)
	class.define("upcase!", s.stringUpcaseBangMethod)
	class.define("downcase!", s.stringDowncaseBangMethod)
	class.define("reverse!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return self, nil
		}
		runes := []rune(data.str())
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		data.set(string(runes))
		return self, nil
	})
	class.define("capitalize!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, nil
		}
		current := data.str()
		updated, err := convertCase(current, unicodeLower, true)
		if err != nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
		}
		if updated == current {
			return Nil, nil
		}
		data.set(updated)
		return self, nil
	})
	class.define("chop!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok || data.len() == 0 {
			return Nil, nil
		}
		if trimmed, ok := chopString(data.str()); ok {
			data.set(trimmed)
			return self, nil
		}
		return Nil, nil
	})
	class.define("chomp!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, nil
		}
		current := data.str()
		suffix := "\n"
		if len(args) > 0 {
			suffix = args[0].String()
		}
		trimmed, changed := chompString(current, suffix)
		if !changed {
			return Nil, nil
		}
		data.set(trimmed)
		return self, nil
	})
	class.define("sub!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		result, err := s.stringSubMethod(ctx, self, args, kw, block)
		if err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, nil
		}
		if result.String() == data.str() {
			return Nil, nil
		}
		data.set(result.String())
		return self, nil
	})
	class.define("gsub!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		result, err := s.stringGsubMethod(ctx, self, args, kw, block)
		if err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, nil
		}
		if result.String() == data.str() {
			return Nil, nil
		}
		data.set(result.String())
		return self, nil
	})
	class.define("intern", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return SymbolValue(self.String()), nil
	})
	class.define("to_sym", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return SymbolValue(self.String()), nil
	})
	class.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := stringDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "initialize expects a String")}
		}
		if len(args) == 0 {
			return self, nil
		}
		if len(args) != 1 || args[0].Kind() != KindString {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "initialize expects a String")}
		}
		data.set(args[0].String())
		return self, nil
	})
	class.define("initialize_copy", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := stringDataOf(self)
		if !ok || len(args) != 1 {
			return Nil, nil
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data.set(args[0].String())
		return self, nil
	})
	class.define("each_line", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return s.toEnum(self, "each_line", args), nil
		}
		separator := "\n"
		if len(args) > 0 {
			separator = args[0].String()
		}
		text := self.String()
		if separator == "" {
			if _, err := s.callBlock1(ctx, block, StringValue(text), Nil); err != nil {
				return Nil, err
			}
			return self, nil
		}
		for len(text) > 0 {
			index := strings.Index(text, separator)
			var line string
			if index < 0 {
				line = text
				text = ""
			} else {
				line = text[:index+len(separator)]
				text = text[index+len(separator):]
			}
			if _, err := s.callBlock1(ctx, block, StringValue(line), Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	class.define("getbyte", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "getbyte expects one argument")}
		}
		index, err := s.indexInteger(args[0])
		if err != nil {
			return Nil, err
		}
		bytes := []byte(self.String())
		if index < 0 {
			index += len(bytes)
		}
		if index < 0 || index >= len(bytes) {
			return Nil, nil
		}
		return IntValue(int64(bytes[index])), nil
	})
	class.define("byteslice", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		bytes := []byte(self.String())
		length := len(bytes)
		switch len(args) {
		case 1:
			if rangeIndex, ok := rangeDataOf(args[0]); ok {
				start, count := rangeBounds(rangeIndex, length)
				if start > length {
					return Nil, nil
				}
				end := start + count
				if end > length {
					end = length
				}
				return StringValue(string(bytes[start:end])), nil
			}
			index, err := s.indexInteger(args[0])
			if err != nil {
				return Nil, err
			}
			if index < 0 {
				index += length
			}
			if index < 0 || index >= length {
				return Nil, nil
			}
			return StringValue(string(bytes[index : index+1])), nil
		case 2:
			index, err := s.indexInteger(args[0])
			if err != nil {
				return Nil, err
			}
			count, err := s.indexInteger(args[1])
			if err != nil {
				return Nil, err
			}
			if index < 0 {
				index += length
			}
			if index < 0 || index > length || count < 0 {
				return Nil, nil
			}
			end := index + count
			if end > length {
				end = length
			}
			return StringValue(string(bytes[index:end])), nil
		default:
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
	})
	class.define("setbyte", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := stringDataOf(self)
		if !ok || len(args) != 2 || args[0].Kind() != KindInt || args[1].Kind() != KindInt {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "setbyte expects two integers")}
		}
		bytes := []byte(data.str())
		index := int(args[0].Int())
		if index < 0 {
			index += len(bytes)
		}
		if index < 0 || index >= len(bytes) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
		}
		bytes[index] = byte(args[1].Int())
		data.set(string(bytes))
		return args[1], nil
	})
	class.define("byterindex", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 {
			return Nil, nil
		}
		text := self.String()
		needle := args[0].String()
		if !utf8.ValidString(needle) {
			return Nil, nil
		}
		offset := len(text)
		if len(args) > 1 && args[1].Kind() == KindInt {
			offset = int(args[1].Int())
			if offset < 0 {
				offset += len(text)
			}
			if offset < 0 {
				return Nil, nil
			}
		}
		if offset > len(text) {
			offset = len(text)
		}
		if !stringIsCharBoundary(text, offset) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "offset is not a character boundary")}
		}
		end := offset + len(needle)
		if end > len(text) {
			end = len(text)
		}
		index := strings.LastIndex(text[:end], needle)
		if index < 0 || index > offset {
			return Nil, nil
		}
		return IntValue(int64(index)), nil
	})
	class.define("[]=", s.stringSetIndexMethod)
	class.define("bytesplice", s.stringBytespliceMethod)
	class.define("+", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 || args[0].Kind() != KindString {
			name := "nil"
			if len(args) == 1 {
				name = s.classOf(args[0]).name
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				"no implicit conversion of "+name+" into String")}
		}
		return StringValue(self.String() + args[0].String()), nil
	})
}

func stringDataOf(self Value) (*stringData, bool) {
	if self.obj == nil {
		return nil, false
	}
	data, ok := self.obj.data.(*stringData)
	return data, ok
}

func (s *State) stringSetIndexMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	data, ok := stringDataOf(self)
	if !ok || len(args) < 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	text := data.str()
	count := stringCharCount(text)
	if args[len(args)-1].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into String")}
	}
	replacement := args[len(args)-1].String()
	if len(args) == 2 && args[0].Kind() == KindString {
		pattern := args[0].String()
		index := strings.Index(text, pattern)
		if index < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "string not matched")}
		}
		data.set(text[:index] + replacement + text[index+len(pattern):])
		return args[len(args)-1], nil
	}
	start, end := 0, 0
	switch len(args) {
	case 2:
		if rangeIndex, ok := rangeDataOf(args[0]); ok {
			start, end = rangeBounds(rangeIndex, count)
			if start > count {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
			}
			end += start
		} else {
			index, err := s.indexInteger(args[0])
			if err != nil {
				return Nil, err
			}
			if index < 0 {
				index += count
			}
			if index < 0 || index > count {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
			}
			start, end = index, index+1
			if index == count {
				end = index
			}
		}
	case 3:
		index, err := s.indexInteger(args[0])
		if err != nil {
			return Nil, err
		}
		length, err := s.indexInteger(args[1])
		if err != nil {
			return Nil, err
		}
		if index < 0 {
			index += count
		}
		if index < 0 || index > count || length < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
		}
		start, end = index, index+length
		if length > count-index || end < start {
			end = count
		}
	}
	if start < 0 {
		start = 0
	}
	if start > count {
		start = count
	}
	if end < start {
		end = start
	}
	if end > count {
		end = count
	}
	startByte, ok := stringCharByteOffset(text, start)
	if !ok {
		startByte = len(text)
	}
	endByte, ok := stringCharByteOffset(text, end)
	if !ok {
		endByte = len(text)
	}
	data.set(text[:startByte] + replacement + text[endByte:])
	return StringValue(replacement), nil
}

func (s *State) stringBytespliceMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	data, ok := stringDataOf(self)
	if !ok || len(args) < 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	original := data.str()
	bytes := []byte(original)
	start, end := 0, 0
	replacementArg := 1
	var sourceStart, sourceEnd = 0, -1
	switch {
	case len(args) == 2:
		if rangeIndex, ok := rangeDataOf(args[0]); ok {
			var length int
			start, length = rangeBounds(rangeIndex, len(bytes))
			end = start + length
		} else {
			index, err := s.indexInteger(args[0])
			if err != nil {
				return Nil, err
			}
			if index < 0 {
				index += len(bytes)
			}
			if index < 0 || index > len(bytes) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
			}
			start, end = index, index+1
		}
	case len(args) == 3 && isRangeValue(args[0]):
		rangeIndex, _ := rangeDataOf(args[0])
		var length int
		start, length = rangeBounds(rangeIndex, len(bytes))
		end = start + length
		replacementArg = 1
		sourceRange, _ := rangeDataOf(args[2])
		sourceStart, sourceEnd = rangeBounds(sourceRange, len(bytes))
		sourceEnd += sourceStart
	case len(args) >= 3:
		index, err := s.indexInteger(args[0])
		if err != nil {
			return Nil, err
		}
		length, err := s.indexInteger(args[1])
		if err != nil {
			return Nil, err
		}
		if index < 0 {
			index += len(bytes)
		}
		if index < 0 || index > len(bytes) || length < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index out of string")}
		}
		start, end = index, index+length
		if length > len(bytes)-index || end < start {
			end = len(bytes)
		}
		replacementArg = 2
		if len(args) == 5 {
			srcIndex, err := s.indexInteger(args[3])
			if err != nil {
				return Nil, err
			}
			srcLength, err := s.indexInteger(args[4])
			if err != nil {
				return Nil, err
			}
			if srcIndex < 0 {
				srcIndex += len(bytes)
			}
			sourceStart, sourceEnd = srcIndex, srcIndex+srcLength
		}
	}
	if start < 0 {
		start = 0
	}
	if start > len(bytes) {
		start = len(bytes)
	}
	if end < start {
		end = start
	}
	if end > len(bytes) {
		end = len(bytes)
	}
	source := args[replacementArg]
	if source.Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into String")}
	}
	sourceBytes := []byte(source.String())
	if sourceEnd >= 0 {
		if sourceStart < 0 {
			sourceStart = 0
		}
		if sourceEnd > len(sourceBytes) {
			sourceEnd = len(sourceBytes)
		}
		if sourceStart > len(sourceBytes) {
			sourceStart = len(sourceBytes)
		}
		if sourceEnd < sourceStart {
			sourceEnd = sourceStart
		}
		sourceBytes = sourceBytes[sourceStart:sourceEnd]
	}
	result := string(bytes[:start]) + string(sourceBytes) + string(bytes[end:])
	data.set(result)
	return self, nil
}

func isRangeValue(value Value) bool {
	_, ok := rangeDataOf(value)
	return ok
}

func (s *State) installAdvancedIntegerLibrary() {
	class := s.IntegerClass
	class.define("div", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "div expects one argument")}
		}
		arg := args[0]
		if arg.Kind() == KindInt {
			if arg.Int() == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			if self.Kind() == KindBigInt {
				a, _ := self.BigInt()
				b := big.NewInt(arg.Int())
				q, _ := new(big.Int).QuoRem(new(big.Int).Set(a), b, new(big.Int))
				r := new(big.Int).Sub(a, new(big.Int).Mul(q, b))
				if r.Sign() != 0 && (r.Sign() < 0) != (b.Sign() < 0) {
					q.Sub(q, big.NewInt(1))
				}
				return normalizedBigInt(q), nil
			}
			return IntValue(floorDiv(self.Int(), arg.Int())), nil
		}
		if arg.Kind() == KindBigInt {
			b, _ := arg.BigInt()
			if b.Sign() == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			var a *big.Int
			if self.Kind() == KindBigInt {
				a, _ = self.BigInt()
				a = new(big.Int).Set(a)
			} else {
				a = big.NewInt(self.Int())
			}
			q, _ := new(big.Int).QuoRem(a, b, new(big.Int))
			r := new(big.Int).Sub(a, new(big.Int).Mul(q, b))
			if r.Sign() != 0 && (r.Sign() < 0) != (b.Sign() < 0) {
				q.Sub(q, big.NewInt(1))
			}
			return normalizedBigInt(q), nil
		}
		if arg.Kind() == KindFloat {
			d := arg.Float()
			if math.IsNaN(d) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, "NaN")}
			}
			if d == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			if math.IsInf(d, 0) {
				return IntValue(0), nil
			}
			if self.Kind() == KindBigInt {
				a, _ := self.BigInt()
				af := new(big.Float).SetInt(a)
				bf := big.NewFloat(d)
				qf := new(big.Float).Quo(af, bf)
				qi, _ := qf.Int(nil)
				// floor adjustment
				qff := new(big.Float).SetInt(qi)
				if qf.Cmp(qff) < 0 {
					qi.Sub(qi, big.NewInt(1))
				}
				return normalizedBigInt(qi), nil
			}
			q := math.Floor(float64(self.Int()) / d)
			return IntValue(int64(q)), nil
		}
		if f, ok := numericFloat(arg); ok {
			if math.IsNaN(f) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, "NaN")}
			}
			if f == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			if math.IsInf(f, 0) {
				return IntValue(0), nil
			}
			if self.Kind() == KindBigInt {
				a, _ := self.BigInt()
				af := new(big.Float).SetInt(a)
				bf := big.NewFloat(f)
				qf := new(big.Float).Quo(af, bf)
				qi, _ := qf.Int(nil)
				qff := new(big.Float).SetInt(qi)
				if qf.Cmp(qff) < 0 {
					qi.Sub(qi, big.NewInt(1))
				}
				return normalizedBigInt(qi), nil
			}
			return IntValue(int64(math.Floor(float64(self.Int()) / f))), nil
		}
		if res, handled, err := s.tryCoerce(ctx, self, arg, "div"); handled {
			return res, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	})
	class.define("divmod", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		arg := args[0]
		if arg.Kind() != KindInt && arg.Kind() != KindBigInt {
			if res, handled, err := s.tryCoerce(ctx, self, arg, "divmod"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "divmod expects an integer")}
		}
		a, _ := integerBig(self)
		b, _ := integerBig(arg)
		if b.Sign() == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		q, r := new(big.Int).QuoRem(a, b, new(big.Int))
		if r.Sign() != 0 && (r.Sign() < 0) != (b.Sign() < 0) {
			q.Sub(q, big.NewInt(1))
			r.Sub(a, new(big.Int).Mul(q, b))
		}
		return ArrayValue([]Value{normalizedBigInt(q), normalizedBigInt(r)}), nil
	})
	class.define("fdiv", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		if args[0].Kind() != KindInt {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "fdiv"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "fdiv expects an integer")}
		}
		if args[0].Int() == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		return FloatValue(float64(self.Int()) / float64(args[0].Int())), nil
	})
	class.define("quo", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "quo expects one argument")}
		}
		if args[0].Kind() == KindInt && args[0].Int() == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "quo"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		return FloatValue(float64(self.Int()) / divisor), nil
	})
	class.define("bit_length", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		value := self.Int()
		if value == 0 {
			return IntValue(0), nil
		}
		var ux uint64
		if value < 0 {
			ux = uint64(^value) // ~x
		} else {
			ux = uint64(value)
		}
		length := int64(0)
		for ux > 0 {
			length++
			ux >>= 1
		}
		return IntValue(length), nil
	})
	class.define("digits", s.integerDigitsMethod)
	class.define("pow", s.integerPowMethod)
	class.define("between?", s.numericBetweenMethod)
	class.define("clamp", s.numericClampMethod)
	class.define("floor", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.integerRoundingMethod(self, args, integerFloorMode)
	})
	class.define("ceil", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.integerRoundingMethod(self, args, integerCeilMode)
	})
	class.define("round", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.integerRoundingMethod(self, args, integerRoundMode)
	})
	class.define("truncate", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.integerRoundingMethod(self, args, integerTruncateMode)
	})
	class.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return IntValue(8), nil
	})
	class.define("coerce", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		other := args[0]
		switch other.Kind() {
		case KindInt, KindBigInt:
			return ArrayValue([]Value{other, self}), nil
		case KindFloat:
			return ArrayValue([]Value{other, FloatValue(float64(self.Int()))}), nil
		default:
			name := "Object"
			if c := s.classOf(other); c != nil && c.name != "" {
				name = c.name
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, fmt.Sprintf("%s can't be coerced into Integer", name))}
		}
	})
	class.define("nonzero?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.Kind() == KindInt && self.Int() == 0 {
			return Nil, nil
		}
		return self, nil
	})
	class.define("remainder", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "remainder expects one argument")}
		}
		arg := args[0]
		if arg.Kind() == KindInt || arg.Kind() == KindBigInt {
			a, _ := integerBig(self)
			b, _ := integerBig(arg)
			if b.Sign() == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			q := new(big.Int).Quo(a, b)
			r := new(big.Int).Sub(a, new(big.Int).Mul(q, b))
			return normalizedBigInt(r), nil
		}
		if arg.Kind() == KindFloat {
			d := arg.Float()
			if math.IsNaN(d) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, "NaN")}
			}
			if d == 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
			}
			a, _ := integerBig(self)
			af, _ := new(big.Float).SetInt(a).Float64()
			q := math.Trunc(af / d)
			return FloatValue(af - q*d), nil
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	})

	s.ensureSingletonOfClass(class).define("sqrt", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		arg := args[0]
		if arg.Kind() == KindInt {
			n := arg.Int()
			if n < 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "non-negative integer required")}
			}
			return IntValue(intSqrt(n)), nil
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "expected Integer")}
	})
}

const (
	integerRoundMode = iota
	integerFloorMode
	integerCeilMode
	integerTruncateMode
)

// integerRoundingMethod implements Integer#ceil/floor/round/truncate with the
// optional ndigits argument. Negative ndigits round to a power of ten, which
// may exceed mrb_int; big.Int keeps the intermediate math exact.
func intSqrt(n int64) int64 {
	if n < 2 {
		return n
	}
	x := n
	y := x - x/2
	for y < x {
		x = y
		if x == 0 {
			return 0
		}
		y = (x + n/x) / 2
	}
	return x
}

func (s *State) integerRoundingMethod(self Value, args []Value, mode int) (Value, error) {
	if len(args) > 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	if len(args) == 0 {
		return self, nil
	}
	var ndigits int64
	switch args[0].Kind() {
	case KindInt:
		ndigits = args[0].Int()
	case KindBigInt:
		value, _ := args[0].BigInt()
		if value.Sign() >= 0 {
			return self, nil
		}
		if !value.IsInt64() {
			ndigits = math.MinInt64
		} else {
			ndigits = value.Int64()
		}
	default:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "ndigits must be an integer")}
	}
	if ndigits >= 0 {
		return self, nil
	}
	places := -ndigits
	if places > 10000 {
		return IntValue(0), nil
	}

	var number *big.Int
	if self.Kind() == KindBigInt {
		number, _ = self.BigInt()
	} else {
		number = big.NewInt(self.Int())
	}
	sign := number.Sign()
	abs := new(big.Int).Abs(number)
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(places), nil)
	quotient := new(big.Int)
	remainder := new(big.Int)
	quotient.QuoRem(abs, factor, remainder)

	increment := false
	switch mode {
	case integerCeilMode:
		increment = sign > 0 && remainder.Sign() > 0
	case integerFloorMode:
		increment = sign < 0 && remainder.Sign() > 0
	case integerRoundMode:
		twice := new(big.Int).Lsh(remainder, 1)
		increment = twice.Cmp(factor) >= 0
	}
	if increment {
		quotient.Add(quotient, big.NewInt(1))
	}
	quotient.Mul(quotient, factor)
	if sign < 0 {
		quotient.Neg(quotient)
	}
	return normalizedBigInt(quotient), nil
}

func (s *State) installFloatLibrary() {
	class := s.FloatClass
	class.define("to_i", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.floatRoundingMethod(ctx, self, nil, floatTruncateMode)
	})
	class.define("to_f", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	class.define("coerce", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		other := args[0]
		switch other.Kind() {
		case KindInt:
			return ArrayValue([]Value{FloatValue(float64(other.Int())), self}), nil
		case KindFloat:
			return ArrayValue([]Value{other, self}), nil
		case KindBigInt:
			bi, _ := other.BigInt()
			f, _ := new(big.Float).SetInt(bi).Float64()
			return ArrayValue([]Value{FloatValue(f), self}), nil
		default:
			name := "Object"
			if c := s.classOf(other); c != nil && c.name != "" {
				name = c.name
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, fmt.Sprintf("%s can't be coerced into Float", name))}
		}
	})
	class.define("abs", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return FloatValue(math.Abs(self.Float())), nil
	})
	class.define("divmod", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "divmod expects one argument")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "divmod"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		if divisor == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		dividend := self.Float()
		quotient := math.Floor(dividend / divisor)
		remainder := math.Mod(dividend, divisor)
		if remainder != 0 && (remainder < 0) != (divisor < 0) {
			remainder += divisor
		}
		return ArrayValue([]Value{IntValue(int64(quotient)), FloatValue(remainder)}), nil
	})
	class.define("div", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "div expects one argument")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "div"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		if math.IsNaN(divisor) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, "NaN")}
		}
		if divisor == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		q := math.Floor(self.Float() / divisor)
		return IntValue(int64(q)), nil
	})
	class.define("remainder", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "remainder expects one argument")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "remainder"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		if divisor == 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
		}
		if math.IsInf(divisor, 0) {
			return FloatValue(self.Float()), nil
		}
		return FloatValue(math.Mod(self.Float(), divisor)), nil
	})
	class.define("fdiv", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "fdiv expects one argument")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "/"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		return FloatValue(self.Float() / divisor), nil
	})
	class.define("floor", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.floatRoundingMethod(ctx, self, args, floatFloorMode)
	})
	class.define("ceil", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.floatRoundingMethod(ctx, self, args, floatCeilMode)
	})
	class.define("round", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.floatRoundingMethod(ctx, self, args, floatRoundMode)
	})
	class.define("truncate", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.floatRoundingMethod(ctx, self, args, floatTruncateMode)
	})
	class.define("finite?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		value := self.Float()
		return BoolValue(!math.IsInf(value, 0) && !math.IsNaN(value)), nil
	})
	class.define("integer?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		value := self.Float()
		return BoolValue(!math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value)), nil
	})
	class.define("quo", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		_, divisor, ok := numeric(args[0])
		if !ok {
			if res, handled, err := s.tryCoerce(ctx, self, args[0], "/"); handled {
				return res, err
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a number")}
		}
		return FloatValue(self.Float() / divisor), nil
	})
	class.define("nan?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return BoolValue(math.IsNaN(self.Float())), nil
	})
	class.define("infinite?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		value := self.Float()
		if math.IsInf(value, 1) {
			return IntValue(1), nil
		}
		if math.IsInf(value, -1) {
			return IntValue(-1), nil
		}
		return Nil, nil
	})
	class.define("zero?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return BoolValue(self.Float() == 0), nil
	})
	class.define("positive?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return BoolValue(self.Float() > 0), nil
	})
	class.define("negative?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return BoolValue(self.Float() < 0), nil
	})
	class.define("between?", s.numericBetweenMethod)
	class.define("clamp", s.numericClampMethod)
}

func (s *State) arrayDropMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	n := intArg(args, 0, 0)
	values := arrayValues(self)
	if n < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "attempt to drop negative size")}
	}
	if n > len(values) {
		n = len(values)
	}
	return ArrayValue(append([]Value(nil), values[n:]...)), nil
}

func (s *State) arrayWhileMethod(ctx context.Context, self Value, block Value, take bool) (Value, error) {
	var result []Value
	dropping := !take
	for _, value := range arrayValues(self) {
		matched := true
		if !block.IsNil() {
			match, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if take {
			if !matched {
				break
			}
			result = append(result, value)
		} else {
			if dropping {
				if matched {
					continue
				}
				dropping = false
			}
			result = append(result, value)
		}
	}
	return ArrayValue(result), nil
}

func (s *State) arrayEachSliceMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	size := intArg(args, 0, 1)
	if size <= 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid slice size")}
	}
	if block.IsNil() {
		return s.toEnum(self, "each_slice", args), nil
	}
	values := arrayValues(self)
	for i := 0; i < len(values); i += size {
		end := i + size
		if end > len(values) {
			end = len(values)
		}
		if _, err := s.callBlock1(ctx, block, ArrayValue(append([]Value(nil), values[i:end]...)), Nil); err != nil {
			return Nil, err
		}
	}
	return self, nil
}

func (s *State) arrayEachConsMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	size := intArg(args, 0, 1)
	if size <= 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid size")}
	}
	if block.IsNil() {
		return s.toEnum(self, "each_cons", args), nil
	}
	values := arrayValues(self)
	for i := 0; i+size <= len(values); i++ {
		if _, err := s.callBlock1(ctx, block, ArrayValue(append([]Value(nil), values[i:i+size]...)), Nil); err != nil {
			return Nil, err
		}
	}
	return self, nil
}

func (s *State) arrayZipMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	values := arrayValues(self)
	arrays := make([][]Value, len(args))
	length := len(values)
	for i, arg := range args {
		arrays[i] = arrayValues(arg)
		if len(arrays[i]) > length {
			length = len(arrays[i])
		}
	}
	result := make([]Value, length)
	for i := 0; i < length; i++ {
		row := make([]Value, 0, 1+len(arrays))
		if i < len(values) {
			row = append(row, values[i])
		} else {
			row = append(row, Nil)
		}
		for _, array := range arrays {
			if i < len(array) {
				row = append(row, array[i])
			} else {
				row = append(row, Nil)
			}
		}
		result[i] = ArrayValue(row)
	}
	if !block.IsNil() {
		for _, row := range result {
			if _, err := s.callBlock1(ctx, block, row, Nil); err != nil {
				return Nil, err
			}
		}
		return Nil, nil
	}
	return ArrayValue(result), nil
}

func (s *State) arrayFlatMapMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	var result []Value
	for _, value := range arrayValues(self) {
		mapped := value
		if !block.IsNil() {
			m, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			mapped = m
		}
		if mapped.obj != nil {
			if data, ok := mapped.obj.data.(*arrayData); ok {
				result = append(result, data.values...)
				continue
			}
		}
		result = append(result, mapped)
	}
	return ArrayValue(result), nil
}

func (s *State) arrayGroupByMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	groups := make([]hashEntry, 0)
	for _, value := range arrayValues(self) {
		key := value
		if !block.IsNil() {
			k, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			key = k
		}
		found := false
		for i := range groups {
			if valuesEqual(groups[i].key, key) {
				data := groups[i].value.obj.data.(*arrayData)
				data.values = append(data.values, value)
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, hashEntry{key: key, value: ArrayValue([]Value{value})})
		}
	}
	return makeHashValue(groups), nil
}

func (s *State) arrayPartitionMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	var yes, no []Value
	for _, value := range arrayValues(self) {
		matched := value.IsTruthy()
		if !block.IsNil() {
			match, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if matched {
			yes = append(yes, value)
		} else {
			no = append(no, value)
		}
	}
	return ArrayValue([]Value{ArrayValue(yes), ArrayValue(no)}), nil
}

func (s *State) arrayEachWithObjectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 || block.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "each_with_object expects a memo and a block")}
	}
	memo := args[0]
	for _, value := range arrayValues(self) {
		if _, err := s.callBlock2(ctx, block, value, memo, Nil); err != nil {
			return Nil, err
		}
	}
	return memo, nil
}

func (s *State) arraySortByMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	values := arrayValues(self)
	type pair struct {
		key   Value
		value Value
	}
	pairs := make([]pair, len(values))
	for i, value := range values {
		key := value
		if !block.IsNil() {
			k, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			key = k
		}
		pairs[i] = pair{key: key, value: value}
	}
	for i := 1; i < len(pairs); i++ {
		for j := i; j > 0; j-- {
			cmp, err := s.compareValues(ctx, pairs[j-1].key, pairs[j].key, Nil)
			if err != nil {
				return Nil, err
			}
			if cmp <= 0 {
				break
			}
			pairs[j-1], pairs[j] = pairs[j], pairs[j-1]
		}
	}
	result := make([]Value, len(pairs))
	for i, p := range pairs {
		result[i] = p.value
	}
	return ArrayValue(result), nil
}

func (s *State) arraySumMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	accumulator := IntValue(0)
	if len(args) > 0 {
		accumulator = args[0]
	}
	for _, value := range arrayValues(self) {
		if !block.IsNil() {
			mapped, err := s.callBlock1(ctx, block, value, Nil)
			if err != nil {
				return Nil, err
			}
			value = mapped
		}
		sum, err := s.call(ctx, accumulator, "+", []Value{value}, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		accumulator = sum
	}
	return accumulator, nil
}

func (s *State) arrayDigMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	current := self
	for _, key := range args {
		value, err := s.digValue(ctx, current, key)
		if err != nil {
			return Nil, err
		}
		if value.IsNil() {
			return Nil, nil
		}
		current = value
	}
	return current, nil
}

func (s *State) digValue(ctx context.Context, receiver, key Value) (Value, error) {
	if receiver.obj != nil {
		switch data := receiver.obj.data.(type) {
		case *arrayData:
			if key.Kind() != KindInt {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
			}
			index := int(key.Int())
			if index < 0 || index >= len(data.values) {
				return Nil, nil
			}
			return data.values[index], nil
		case *hashData:
			for _, entry := range data.entries {
				if valuesEqual(entry.key, key) {
					return entry.value, nil
				}
			}
			return Nil, nil
		case *structData:
			index, err := s.structResolveMember(receiver, key)
			if err != nil {
				return Nil, err
			}
			if index < len(data.values) {
				return data.values[index], nil
			}
			return Nil, nil
		}
	}
	return Nil, nil
}

func (s *State) arrayTransposeMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	rows := arrayValues(self)
	if len(rows) == 0 {
		return ArrayValue(nil), nil
	}
	first, ok := arrayDataOf(rows[0])
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Array")}
	}
	width := len(first.values)
	for _, row := range rows {
		data, ok := arrayDataOf(row)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Array")}
		}
		if len(data.values) != width {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "element size differs")}
		}
	}
	result := make([]Value, width)
	for column := 0; column < width; column++ {
		values := make([]Value, len(rows))
		for row := range rows {
			values[row] = arrayValues(rows[row])[column]
		}
		result[column] = ArrayValue(values)
	}
	return ArrayValue(result), nil
}

func (s *State) hashMapMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "map", nil), nil
	}
	var result []Value
	for _, entry := range hashEntries(self) {
		if block.IsNil() {
			result = append(result, ArrayValue([]Value{entry.key, entry.value}))
			continue
		}
		value, err := s.callHashPairBlock(ctx, block, entry, Nil)
		if err != nil {
			return Nil, err
		}
		result = append(result, value)
	}
	return ArrayValue(result), nil
}

func (s *State) hashSelectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "select", nil), nil
	}
	source, sourceOK := hashDataOf(self)
	var result []hashEntry
	for _, entry := range hashEntries(self) {
		matched := true
		if !block.IsNil() {
			match, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if matched {
			result = append(result, entry)
		}
	}
	return hashResultLike(self, source, sourceOK, result), nil
}

func (s *State) hashRejectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "reject", nil), nil
	}
	source, sourceOK := hashDataOf(self)
	var result []hashEntry
	for _, entry := range hashEntries(self) {
		matched := false
		if !block.IsNil() {
			match, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if !matched {
			result = append(result, entry)
		}
	}
	return hashResultLike(self, source, sourceOK, result), nil
}

func (s *State) hashFindMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "find", args), nil
	}
	var ifnone Value
	if len(args) > 0 {
		ifnone = args[0]
	}
	for _, entry := range hashEntries(self) {
		match, err := s.callHashPairBlock(ctx, block, entry, Nil)
		if err != nil {
			return Nil, err
		}
		if match.IsTruthy() {
			return ArrayValue([]Value{entry.key, entry.value}), nil
		}
	}
	if !ifnone.IsNil() {
		return s.call(ctx, ifnone, "call", nil, Nil, Nil)
	}
	return Nil, nil
}

func (s *State) hashSortByMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "sort_by", nil), nil
	}
	type pair struct {
		key   Value
		entry hashEntry
	}
	entries := hashEntries(self)
	pairs := make([]pair, len(entries))
	for i, entry := range entries {
		key := ArrayValue([]Value{entry.key, entry.value})
		if !block.IsNil() {
			k, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			key = k
		}
		pairs[i] = pair{key: key, entry: entry}
	}
	for i := 1; i < len(pairs); i++ {
		for j := i; j > 0; j-- {
			cmp, err := s.compareValues(ctx, pairs[j-1].key, pairs[j].key, Nil)
			if err != nil {
				return Nil, err
			}
			if cmp <= 0 {
				break
			}
			pairs[j-1], pairs[j] = pairs[j], pairs[j-1]
		}
	}
	result := make([]Value, len(pairs))
	for i, p := range pairs {
		result[i] = ArrayValue([]Value{p.entry.key, p.entry.value})
	}
	return ArrayValue(result), nil
}

func (s *State) hashGroupByMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "group_by", nil), nil
	}
	groups := make([]hashEntry, 0)
	for _, entry := range hashEntries(self) {
		key := ArrayValue([]Value{entry.key, entry.value})
		if !block.IsNil() {
			k, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			key = k
		}
		found := false
		for i := range groups {
			if valuesEqual(groups[i].key, key) {
				data := groups[i].value.obj.data.(*arrayData)
				data.values = append(data.values, ArrayValue([]Value{entry.key, entry.value}))
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, hashEntry{key: key, value: ArrayValue([]Value{ArrayValue([]Value{entry.key, entry.value})})})
		}
	}
	return makeHashValue(groups), nil
}

func (s *State) hashEachWithObjectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 || block.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "each_with_object expects a memo and a block")}
	}
	memo := args[0]
	for _, entry := range hashEntries(self) {
		if _, err := s.callBlock(ctx, block, []Value{ArrayValue([]Value{entry.key, entry.value}), memo}, Nil); err != nil {
			return Nil, err
		}
	}
	return memo, nil
}

func (s *State) hashKeyOfMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, nil
	}
	for _, entry := range hashEntries(self) {
		if valuesEqual(entry.value, args[0]) {
			return entry.key, nil
		}
	}
	return Nil, nil
}

func (s *State) hashDigMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	return s.arrayDigMethod(ctx, self, args, kw, block)
}

func (s *State) hashTransformValuesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return makeHashValue(append([]hashEntry(nil), hashEntries(self)...)), nil
	}
	entries := hashEntries(self)
	result := make([]hashEntry, len(entries))
	for i, entry := range entries {
		value, err := s.callBlock1(ctx, block, entry.value, Nil)
		if err != nil {
			return Nil, err
		}
		result[i] = hashEntry{key: entry.key, value: value}
	}
	return makeHashValue(result), nil
}

func (s *State) hashTransformKeysMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return makeHashValue(append([]hashEntry(nil), hashEntries(self)...)), nil
	}
	entries := hashEntries(self)
	result := make([]hashEntry, len(entries))
	for i, entry := range entries {
		key, err := s.callBlock1(ctx, block, entry.key, Nil)
		if err != nil {
			return Nil, err
		}
		result[i] = hashEntry{key: key, value: entry.value}
	}
	return makeHashValue(result), nil
}

func (s *State) hashSelectBangMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "select!", nil), nil
	}
	selected, err := s.hashSelectMethod(ctx, self, args, kw, block)
	if err != nil {
		return Nil, err
	}
	data, ok := hashDataOf(self)
	if !ok {
		return self, nil
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	entries := hashEntries(selected)
	if hashEntriesEquivalent(data.entries, entries) {
		return Nil, nil
	}
	data.entries = entries
	data.version++
	data.index = nil
	data.indexBuilt = 0
	return self, nil
}

func (s *State) hashRejectBangMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "reject!", nil), nil
	}
	rejected, err := s.hashRejectMethod(ctx, self, args, kw, block)
	if err != nil {
		return Nil, err
	}
	data, ok := hashDataOf(self)
	if !ok {
		return self, nil
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	entries := hashEntries(rejected)
	if hashEntriesEquivalent(data.entries, entries) {
		return Nil, nil
	}
	data.entries = entries
	data.version++
	data.index = nil
	data.indexBuilt = 0
	return self, nil
}

func hashResultLike(self Value, source *hashData, sourceOK bool, entries []hashEntry) Value {
	result := makeHashValue(entries)
	if sourceOK && result.obj != nil {
		if data, ok := result.obj.data.(*hashData); ok {
			data.identity = source.identity
		}
	}
	return result
}

func hashEntriesEquivalent(left, right []hashEntry) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if !valuesEqual(left[i].key, right[i].key) || !valuesEqual(left[i].value, right[i].value) {
			return false
		}
	}
	return true
}

func (s *State) hashAnyMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	for _, entry := range hashEntries(self) {
		matched := true
		if !block.IsNil() {
			match, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if matched {
			return True, nil
		}
	}
	return False, nil
}

func (s *State) hashAllMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	for _, entry := range hashEntries(self) {
		matched := true
		if !block.IsNil() {
			match, err := s.callHashPairBlock(ctx, block, entry, Nil)
			if err != nil {
				return Nil, err
			}
			matched = match.IsTruthy()
		}
		if !matched {
			return False, nil
		}
	}
	return True, nil
}

func chompString(text, separator string) (string, bool) {
	if separator == "" {
		trimmed := strings.TrimRight(text, "\r\n")
		return trimmed, trimmed != text
	}
	if !strings.HasSuffix(text, separator) {
		if separator == "\n" && strings.HasSuffix(text, "\r\n") {
			separator = "\r\n"
		} else {
			return text, false
		}
	}
	if !stringIsCharBoundary(text, len(text)-len(separator)) {
		return text, false
	}
	return text[:len(text)-len(separator)], true
}

func chopString(text string) (string, bool) {
	if strings.HasSuffix(text, "\r\n") && stringIsCharBoundary(text, len(text)-2) {
		return text[:len(text)-2], true
	}
	if text == "" {
		return text, false
	}
	_, size := utf8.DecodeLastRuneInString(text)
	if size <= 0 || size > len(text) {
		size = 1
	}
	return text[:len(text)-size], true
}

func (s *State) stringChompMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	text := self.String()
	separator := "\n"
	if len(args) > 0 {
		if args[0].IsNil() {
			return StringValue(text), nil
		}
		separator = args[0].String()
	}
	trimmed, _ := chompString(text, separator)
	return StringValue(trimmed), nil
}

func (s *State) stringChopMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	trimmed, _ := chopString(self.String())
	return StringValue(trimmed), nil
}

func (s *State) stringPad(text string, width int, pad string, left, right bool) (string, error) {
	if width <= len([]rune(text)) {
		return text, nil
	}
	if pad == "" {
		pad = " "
	}
	missing := width - len([]rune(text))
	padRunes := []rune(pad)
	maxPadBytes := 0
	for _, r := range padRunes {
		if n := utf8.RuneLen(r); n > maxPadBytes {
			maxPadBytes = n
		}
	}
	if missing > 0 && maxPadBytes > 0 && s.maxStringSize > 0 {
		if len(text) > s.maxStringSize {
			return "", errStringLimit
		}
		if missing > (s.maxStringSize-len(text))/maxPadBytes {
			return "", errStringLimit
		}
	}
	build := func(n int) string {
		var builder strings.Builder
		for i := 0; i < n; i++ {
			builder.WriteRune(padRunes[i%len(padRunes)])
		}
		return builder.String()
	}
	leftCount, rightCount := 0, 0
	if left && right {
		leftCount = missing / 2
		rightCount = missing - leftCount
	} else if right {
		rightCount = missing
	} else {
		leftCount = missing
	}
	result := build(leftCount) + text + build(rightCount)
	if err := s.checkStringSize(len(result)); err != nil {
		return "", err
	}
	return result, nil
}

func (s *State) stringLjustMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	width := intArg(args, 0, 0)
	pad := " "
	if len(args) > 1 {
		pad = args[1].String()
	}
	padded, err := s.stringPad(self.String(), width, pad, false, true)
	if err != nil {
		return Nil, err
	}
	return StringValue(padded), nil
}

func (s *State) stringRjustMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	width := intArg(args, 0, 0)
	pad := " "
	if len(args) > 1 {
		pad = args[1].String()
	}
	padded, err := s.stringPad(self.String(), width, pad, true, false)
	if err != nil {
		return Nil, err
	}
	return StringValue(padded), nil
}

func (s *State) stringCenterMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	width := intArg(args, 0, 0)
	pad := " "
	if len(args) > 1 {
		pad = args[1].String()
	}
	padded, err := s.stringPad(self.String(), width, pad, true, true)
	if err != nil {
		return Nil, err
	}
	return StringValue(padded), nil
}

func (s *State) stringRepeatMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	var count int64
	switch args[0].Kind() {
	case KindInt:
		count = args[0].Int()
	case KindFloat:
		value := args[0].Float()
		if math.IsNaN(value) || math.IsInf(value, 0) || value > float64(1<<40) || value < -float64(1<<40) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float domain error")}
		}
		count = int64(value)
	default:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
			"no implicit conversion of "+s.classOf(args[0]).name+" into Integer")}
	}
	if count < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative argument")}
	}
	if count > 1<<30 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "string size too big")}
	}
	if err := s.checkStringSize(len(self.String()) * int(count)); err != nil {
		return Nil, err
	}
	return StringValue(strings.Repeat(self.String(), int(count))), nil
}

func (s *State) stringFormatMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	values := args
	if len(args) == 1 && args[0].obj != nil {
		if data, ok := args[0].obj.data.(*arrayData); ok {
			values = data.values
		}
	}
	formatted, err := s.formatString(ctx, self.String(), values)
	if err != nil {
		if _, ok := err.(*unwindSignal); ok {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	if err := s.checkStringSize(len(formatted)); err != nil {
		return Nil, err
	}
	return StringValue(formatted), nil
}

func (s *State) kernelSprintfMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) < 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments (given 0, expected 1+)")}
	}
	if args[0].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+s.classOf(args[0]).name+" into String")}
	}
	format := args[0].String()
	values := args[1:]
	formatted, err := s.formatString(ctx, format, values)
	if err != nil {
		if _, ok := err.(*unwindSignal); ok {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	if err := s.checkStringSize(len(formatted)); err != nil {
		return Nil, err
	}
	return StringValue(formatted), nil
}

func (s *State) formatString(ctx context.Context, format string, args []Value) (string, error) {
	var builder strings.Builder
	argIndex := 0
	for i := 0; i < len(format); {
		if format[i] != '%' {
			builder.WriteByte(format[i])
			i++
			continue
		}
		if i+1 < len(format) && format[i+1] == '%' {
			builder.WriteByte('%')
			i += 2
			continue
		}
		if i+1 < len(format) && format[i+1] == '{' {
			close := strings.IndexByte(format[i+2:], '}')
			if close < 0 {
				return "", fmt.Errorf("malformed format string")
			}
			name := format[i+2 : i+2+close]
			value, ok := formatNamedValue(args, name)
			if !ok {
				return "", fmt.Errorf("no such name %s", name)
			}
			builder.WriteString(value.ToS())
			i += 2 + close + 1
			continue
		}

		i++
		var named Value
		hasNamed := false
		if i < len(format) && format[i] == '<' {
			close := strings.IndexByte(format[i+1:], '>')
			if close < 0 {
				return "", fmt.Errorf("malformed format string")
			}
			name := format[i+1 : i+1+close]
			value, ok := formatNamedValue(args, name)
			if !ok {
				return "", fmt.Errorf("no such name %s", name)
			}
			named = value
			hasNamed = true
			i += 1 + close + 1
		}

		flags := ""
		for i < len(format) && strings.ContainsRune("-+ 0#", rune(format[i])) {
			flags += string(format[i])
			i++
		}
		width := 0
		widthSet := false
		if i < len(format) && format[i] == '*' {
			j := i + 1
			for j < len(format) && format[j] >= '0' && format[j] <= '9' {
				j++
			}
			if j < len(format) && format[j] == '$' {
				return "", fmt.Errorf("malformed format string - positional star")
			}
			i++
			if argIndex >= len(args) {
				return "", fmt.Errorf("too few arguments")
			}
			wv := args[argIndex]
			argIndex++
			if wv.Kind() != KindInt {
				return "", fmt.Errorf("width given as %s, which is not an Integer", s.classOf(wv).name)
			}
			w := wv.Int()
			if w > math.MaxInt32 || w < math.MinInt32 {
				return "", fmt.Errorf("width too big")
			}
			if w < 0 {
				flags += "-"
				w = -w
			}
			width = int(w)
			widthSet = true
		} else {
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				width = width*10 + int(format[i]-'0')
				widthSet = true
				i++
			}
		}
		precision := -1
		if i < len(format) && format[i] == '.' {
			i++
			precision = 0
			if i < len(format) && format[i] == '*' {
				j := i + 1
				for j < len(format) && format[j] >= '0' && format[j] <= '9' {
					j++
				}
				if j < len(format) && format[j] == '$' {
					return "", fmt.Errorf("malformed format string - positional star")
				}
				i++
				if argIndex >= len(args) {
					return "", fmt.Errorf("too few arguments")
				}
				pv := args[argIndex]
				argIndex++
				if pv.Kind() != KindInt {
					return "", fmt.Errorf("precision given as %s, which is not an Integer", s.classOf(pv).name)
				}
				p := pv.Int()
				if p > math.MaxInt32 || p < math.MinInt32 {
					return "", fmt.Errorf("precision too big")
				}
				if p < 0 {
					precision = -1
				} else {
					precision = int(p)
				}
			} else {
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					precision = precision*10 + int(format[i]-'0')
					i++
				}
			}
		}
		if widthSet && (width > 1<<30) {
			return "", fmt.Errorf("width too big")
		}
		if precision > 1<<30 {
			return "", fmt.Errorf("precision too big")
		}
		if i >= len(format) {
			return "", fmt.Errorf("malformed format string")
		}
		specifier := format[i]
		i++

		var value Value
		if hasNamed {
			value = named
		} else {
			if argIndex >= len(args) {
				return "", fmt.Errorf("too few arguments")
			}
			value = args[argIndex]
			argIndex++
		}

		var text string
		switch specifier {
		case 'd', 'i', 'u', 'x', 'X', 'o', 'b', 'B':
			base := 10
			upper := false
			switch specifier {
			case 'x', 'X':
				base = 16
				upper = specifier == 'X'
			case 'o':
				base = 8
			case 'b', 'B':
				base = 2
				upper = specifier == 'B'
			}
			// extract integer
			var integer *big.Int
			switch value.Kind() {
			case KindInt:
				integer = big.NewInt(value.Int())
			case KindBigInt:
				integer, _ = value.BigInt()
				integer = new(big.Int).Set(integer)
			case KindFloat:
				f := value.Float()
				if math.IsNaN(f) || math.IsInf(f, 0) {
					return "", fmt.Errorf("%s out of range", formatFloat(f))
				}
				integer, _ = new(big.Float).SetFloat64(f).Int(nil)
			default:
				return "", fmt.Errorf("can't convert %s into Integer", value.Inspect())
			}

			signed := base == 10 || strings.Contains(flags, "+") || strings.Contains(flags, " ")
			negative := integer.Sign() < 0
			dots := !signed && negative

			sc := ""
			if signed {
				if negative {
					sc = "-"
					integer = new(big.Int).Neg(integer)
				} else if strings.Contains(flags, "+") {
					sc = "+"
				} else if strings.Contains(flags, " ") {
					sc = " "
				}
			}

			prefix := ""
			if strings.Contains(flags, "#") {
				switch specifier {
				case 'x':
					prefix = "0x"
				case 'X':
					prefix = "0X"
				case 'o':
					prefix = "0"
				case 'b':
					prefix = "0b"
				case 'B':
					prefix = "0B"
				}
			}

			var digits string
			fc := byte('0')
			if dots {
				// two's complement: -v-1 in base, then invert each digit
				absMinus1 := new(big.Int).Neg(integer)
				absMinus1.Sub(absMinus1, big.NewInt(1))
				raw := absMinus1.Text(base)
				buf := make([]byte, len(raw))
				for i := 0; i < len(raw); i++ {
					ch := raw[i]
					var val int
					if ch >= '0' && ch <= '9' {
						val = int(ch - '0')
					} else {
						val = int(ch-'a') + 10
					}
					inv := (base - 1) - val
					if inv < 10 {
						buf[i] = byte('0' + inv)
					} else {
						if upper {
							buf[i] = byte('A' + inv - 10)
						} else {
							buf[i] = byte('a' + inv - 10)
						}
					}
				}
				digits = string(buf)
				switch base {
				case 16:
					if upper {
						fc = 'F'
					} else {
						fc = 'f'
					}
				case 8:
					fc = '7'
				case 2:
					fc = '1'
				}
				// strip leading fc
				for len(digits) > 0 && digits[0] == fc {
					digits = digits[1:]
				}
			} else {
				digits = integer.Text(base)
				if upper {
					digits = strings.ToUpper(digits)
				}
			}

			prec := precision
			w := width
			if dots {
				prec -= 3
				w -= 3
			}

			// octal prefix adjustment
			if base == 8 && strings.Contains(flags, "#") {
				if dots {
					prefix = ""
				} else if len(digits) == 1 && digits[0] == '0' {
					if precision == 0 {
						digits = ""
					}
					prefix = ""
				} else if precision >= 0 && precision > len(digits) {
					prefix = ""
				}
			} else if !dots && strings.Contains(flags, "#") && len(digits) == 1 && digits[0] == '0' && (base == 2 || base == 16) {
				// #b/#x don't add prefix for zero in mruby? Check: 0 => "0", not "0x0"
				prefix = ""
			}

			if prefix != "" {
				w -= len(prefix)
			}
			if sc != "" {
				w -= len(sc)
			}

			if strings.Contains(flags, "0") && !strings.Contains(flags, "-") && precision < 0 {
				prec = w
				w = 0
			} else {
				if prec < len(digits) {
					if !dots && prefix == "" && prec == 0 && len(digits) == 1 && digits[0] == '0' {
						digits = ""
					}
					if prec < len(digits) {
						prec = len(digits)
					}
				}
				w -= prec
			}

			var b strings.Builder
			if !strings.Contains(flags, "-") && w > 0 {
				b.WriteString(strings.Repeat(" ", w))
				w = 0
			}
			if sc != "" {
				b.WriteString(sc)
			}
			if prefix != "" {
				b.WriteString(prefix)
			}
			if dots {
				b.WriteString("..")
				b.WriteByte(fc)
			}
			if prec > len(digits) {
				if dots {
					b.WriteString(strings.Repeat(string(fc), prec-len(digits)))
				} else {
					b.WriteString(strings.Repeat("0", prec-len(digits)))
				}
			}
			b.WriteString(digits)
			if w > 0 {
				b.WriteString(strings.Repeat(" ", w))
			}
			text = b.String()
		case 'f', 'e', 'E', 'g', 'G':
			var err error
			text, err = formatFloatValue(value, specifier, precision, width, flags)
			if err != nil {
				return "", err
			}
		case 'c':
			var char string
			switch value.Kind() {
			case KindInt:
				n := value.Int()
				if n < 0 || n > 0x10FFFF {
					return "", fmt.Errorf("invalid character")
				}
				if n >= 0xD800 && n <= 0xDFFF {
					// UTF-16 surrogate: emit raw 3-byte UTF-8-style surrogate bytes
					b0 := byte(0xE0 | ((n >> 12) & 0x0F))
					b1 := byte(0x80 | ((n >> 6) & 0x3F))
					b2 := byte(0x80 | (n & 0x3F))
					char = string([]byte{b0, b1, b2})
				} else {
					char = string(rune(n))
				}
			case KindBigInt:
				return "", fmt.Errorf("%%c requires a character")
			case KindString:
				runes := []rune(value.String())
				if len(runes) != 1 {
					return "", fmt.Errorf("%%c requires a character")
				}
				char = string(runes[0])
			default:
				return "", fmt.Errorf("%%c requires a character")
			}
			text = padText(char, width, flags)
		case 's':
			strVal, err := s.call(ctx, value, "to_s", nil, Nil, Nil)
			if err != nil {
				return "", err
			}
			valueText := strVal.String()
			if strVal.Kind() != KindString {
				if strVal.obj != nil {
					if sd, ok := strVal.obj.data.(*stringData); ok {
						valueText = sd.str()
					} else {
						valueText = strVal.ToS()
					}
				} else {
					valueText = strVal.ToS()
				}
			}
			if precision >= 0 {
				runes := []rune(valueText)
				if len(runes) > precision {
					valueText = string(runes[:precision])
				}
			}
			text = padText(valueText, width, flags)
		case 'p':
			insVal, err := s.call(ctx, value, "inspect", nil, Nil, Nil)
			if err != nil {
				return "", err
			}
			valueText := insVal.String()
			if insVal.Kind() != KindString {
				if insVal.obj != nil {
					if sd, ok := insVal.obj.data.(*stringData); ok {
						valueText = sd.str()
					} else {
						valueText = insVal.ToS()
					}
				} else {
					valueText = insVal.ToS()
				}
			}
			if precision >= 0 {
				runes := []rune(valueText)
				if len(runes) > precision {
					valueText = string(runes[:precision])
				}
			}
			text = padText(valueText, width, flags)
		default:
			return "", fmt.Errorf("malformed format string - %%%c", specifier)
		}
		builder.WriteString(text)
	}
	return builder.String(), nil
}

func formatNamedValue(args []Value, name string) (Value, bool) {
	if len(args) != 1 || args[0].Kind() != KindObject || args[0].obj == nil {
		return Nil, false
	}
	data, ok := args[0].obj.data.(*hashData)
	if !ok {
		return Nil, false
	}
	if index, ok := hashLookup(data, SymbolValue(name)); ok {
		return data.entries[index].value, true
	}
	if index, ok := hashLookup(data, StringValue(name)); ok {
		return data.entries[index].value, true
	}
	return Nil, false
}

func formatIntegerValue(value Value, base int, upper bool, precision int) (string, string, error) {
	var integer *big.Int
	switch value.Kind() {
	case KindInt:
		integer = big.NewInt(value.Int())
	case KindBigInt:
		integer, _ = value.BigInt()
	case KindFloat:
		f := value.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", "", fmt.Errorf("%s out of range", formatFloat(f))
		}
		integer, _ = new(big.Float).SetFloat64(f).Int(nil)
	default:
		return "", "", fmt.Errorf("can't convert %s into Integer", value.Inspect())
	}
	sign := ""
	if integer.Sign() < 0 {
		sign = "-"
		integer = new(big.Int).Neg(integer)
	}
	digits := integer.Text(base)
	if upper {
		digits = strings.ToUpper(digits)
	}
	if precision == 0 && integer.Sign() == 0 {
		digits = ""
	}
	if precision > 0 && len(digits) < precision {
		digits = strings.Repeat("0", precision-len(digits)) + digits
	}
	return sign, digits, nil
}

func formatFloatValue(value Value, specifier byte, precision, width int, flags string) (string, error) {
	var number float64
	switch value.Kind() {
	case KindInt:
		number = float64(value.Int())
	case KindFloat:
		number = value.Float()
	case KindBigInt:
		bigValue, _ := value.BigInt()
		f, _ := new(big.Float).SetInt(bigValue).Float64()
		number = f
	default:
		return "", fmt.Errorf("can't convert %s into Float", value.Inspect())
	}

	sign := ""
	if math.Signbit(number) && !math.IsNaN(number) {
		sign = "-"
		number = -number
	}
	if math.IsInf(number, 0) || math.IsNaN(number) {
		text := "Inf"
		if math.IsNaN(number) {
			text = "NaN"
			sign = ""
		}
		if sign == "" {
			switch {
			case strings.Contains(flags, "+"):
				sign = "+"
			case strings.Contains(flags, " "):
				sign = " "
			}
		}
		return padNumeric(sign, "", text, width, flags), nil
	}

	digits := 6
	if precision >= 0 {
		digits = precision
	}
	var body string
	switch specifier {
	case 'f':
		body = strconv.FormatFloat(number, 'f', digits, 64)
	case 'e', 'E':
		body = strconv.FormatFloat(number, 'e', digits, 64)
		if specifier == 'E' {
			body = strings.ToUpper(body)
		}
	case 'g', 'G':
		p := digits
		if p == 0 {
			p = 1
		}
		exp := 0
		if number != 0 {
			exp = int(math.Floor(math.Log10(number)))
		}
		useE := exp < -4 || exp >= p
		sharp := strings.Contains(flags, "#")
		if useE {
			// e-style: p-1 digits after decimal
			ePrec := p - 1
			if ePrec < 0 {
				ePrec = 0
			}
			body = strconv.FormatFloat(number, 'e', ePrec, 64)
			if specifier == 'G' {
				body = strings.ToUpper(body)
			}
			if !sharp {
				// trim trailing zeros in mantissa
				parts := strings.SplitN(body, "e", 2)
				if len(parts) == 2 {
					mantissa := parts[0]
					exps := "e" + parts[1]
					if strings.Contains(mantissa, ".") {
						mantissa = strings.TrimRight(mantissa, "0")
						mantissa = strings.TrimRight(mantissa, ".")
					}
					body = mantissa + exps
				} else {
					parts = strings.SplitN(body, "E", 2)
					if len(parts) == 2 {
						mantissa := parts[0]
						exps := "E" + parts[1]
						if strings.Contains(mantissa, ".") {
							mantissa = strings.TrimRight(mantissa, "0")
							mantissa = strings.TrimRight(mantissa, ".")
						}
						body = mantissa + exps
					}
				}
			}
		} else {
			// f-style: p - 1 - exp digits after decimal
			fPrec := p - 1 - exp
			if fPrec < 0 {
				fPrec = 0
			}
			body = strconv.FormatFloat(number, 'f', fPrec, 64)
			if !sharp {
				if strings.Contains(body, ".") {
					body = strings.TrimRight(body, "0")
					body = strings.TrimRight(body, ".")
				}
			}
		}
		if sharp && !strings.Contains(body, ".") {
			// ensure decimal point for # flag
			if idx := strings.IndexAny(body, "eE"); idx >= 0 {
				body = body[:idx] + "." + body[idx:]
			} else {
				body += "."
			}
		}
	}
	if sign == "" {
		switch {
		case strings.Contains(flags, "+"):
			sign = "+"
		case strings.Contains(flags, " "):
			sign = " "
		}
	}
	return padNumeric(sign, "", body, width, flags), nil
}

func padNumeric(sign, prefix, digits string, width int, flags string) string {
	body := sign + prefix + digits
	if width <= len(body) {
		return body
	}
	padding := width - len(body)
	if strings.Contains(flags, "-") {
		return body + strings.Repeat(" ", padding)
	}
	if strings.Contains(flags, "0") {
		return sign + prefix + strings.Repeat("0", padding) + digits
	}
	return strings.Repeat(" ", padding) + body
}

func padText(text string, width int, flags string) string {
	length := len([]rune(text))
	if width <= length {
		return text
	}
	padding := width - length
	if strings.Contains(flags, "-") {
		return text + strings.Repeat(" ", padding)
	}
	return strings.Repeat(" ", padding) + text
}

func (s *State) stringCountMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return IntValue(0), nil
	}
	set, negated := expandCharSetSpec(args[0].String())
	count := 0
	for _, r := range self.String() {
		if set[r] != negated {
			count++
		}
	}
	return IntValue(int64(count)), nil
}

func (s *State) stringDeleteMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return StringValue(self.String()), nil
	}
	set, negated := expandCharSetSpec(args[0].String())
	var builder strings.Builder
	for _, r := range self.String() {
		if set[r] == negated {
			builder.WriteRune(r)
		}
	}
	return StringValue(builder.String()), nil
}

func (s *State) stringTrMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 {
		return StringValue(self.String()), nil
	}
	from := expandCharList(args[0].String())
	to := expandCharList(args[1].String())
	mapping := make(map[rune]rune, len(from))
	for i, r := range from {
		if len(to) == 0 {
			continue
		}
		if i < len(to) {
			mapping[r] = to[i]
		} else {
			mapping[r] = to[len(to)-1]
		}
	}
	var builder strings.Builder
	for _, r := range self.String() {
		if mapped, ok := mapping[r]; ok {
			builder.WriteRune(mapped)
		} else {
			builder.WriteRune(r)
		}
	}
	return StringValue(builder.String()), nil
}

func (s *State) stringLinesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	text := self.String()
	var lines []string
	start := 0
	for i, r := range text {
		if r == '\n' {
			lines = append(lines, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	values := make([]Value, len(lines))
	for i, line := range lines {
		values[i] = StringValue(line)
	}
	return ArrayValue(values), nil
}

func succString(text string) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	for i := len(runes) - 1; i >= 0; i-- {
		r := runes[i]
		switch {
		case r >= '0' && r < '9':
			runes[i] = r + 1
			return string(runes)
		case r == '9':
			runes[i] = '0'
			continue
		case (r >= 'a' && r < 'z') || (r >= 'A' && r < 'Z'):
			runes[i] = r + 1
			return string(runes)
		case r == 'z':
			runes[i] = 'a'
			continue
		case r == 'Z':
			runes[i] = 'A'
			continue
		default:
			runes[i] = r + 1
			return string(runes)
		}
	}
	prefix := "a"
	if len(runes) > 0 && runes[0] >= 'A' && runes[0] <= 'Z' {
		prefix = "A"
	}
	return prefix + string(runes)
}

func (s *State) stringSuccMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	return StringValue(succString(self.String())), nil
}

func (s *State) stringSqueezeMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	set := map[rune]bool(nil)
	negated := false
	if len(args) > 0 {
		set, negated = expandCharSetSpec(args[0].String())
	}
	var builder strings.Builder
	var previous rune
	first := true
	for _, r := range self.String() {
		if !first && r == previous && (set == nil || set[r] != negated) {
			continue
		}
		builder.WriteRune(r)
		previous = r
		first = false
	}
	return StringValue(builder.String()), nil
}

func (s *State) stringUpcaseBangMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return Nil, nil
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if data, ok := self.obj.data.(*stringData); ok {
		current := data.str()
		updated, err := convertCase(current, unicodeUpper, false)
		if err != nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
		}
		if updated == current {
			return Nil, nil
		}
		data.set(updated)
		return self, nil
	}
	return Nil, nil
}

func (s *State) stringDowncaseBangMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return Nil, nil
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if data, ok := self.obj.data.(*stringData); ok {
		current := data.str()
		updated, err := convertCase(current, unicodeLower, false)
		if err != nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
		}
		if updated == current {
			return Nil, nil
		}
		data.set(updated)
		return self, nil
	}
	return Nil, nil
}

func expandCharSetSpec(spec string) (map[rune]bool, bool) {
	set := make(map[rune]bool)
	runes := []rune(spec)
	negated := false
	if len(runes) > 0 && runes[0] == '^' {
		negated = true
		runes = runes[1:]
	}
	for i := 0; i < len(runes); i++ {
		current := runes[i]
		if current == '\\' && i+1 < len(runes) {
			i++
			current = runes[i]
		}
		if i+2 < len(runes) && runes[i+1] == '-' {
			end := runes[i+2]
			if end == '\\' && i+3 < len(runes) {
				i++
				end = runes[i+2]
			}
			if current <= end {
				for r := current; r <= end; r++ {
					set[r] = true
				}
			}
			i += 2
			continue
		}
		set[current] = true
	}
	return set, negated
}

func expandCharList(spec string) []rune {
	var list []rune
	runes := []rune(spec)
	for i := 0; i < len(runes); i++ {
		if i+2 < len(runes) && runes[i+1] == '-' {
			start, end := runes[i], runes[i+2]
			if start <= end {
				for r := start; r <= end; r++ {
					list = append(list, r)
				}
			}
			i += 2
			continue
		}
		list = append(list, runes[i])
	}
	return list
}

func (s *State) integerDigitsMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	base := int64(10)
	if len(args) > 0 && args[0].Kind() == KindInt {
		base = args[0].Int()
	}
	if base < 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid radix")}
	}
	value := self.Int()
	if value < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative number")}
	}
	var values []Value
	if value == 0 {
		values = append(values, IntValue(0))
	}
	for value > 0 {
		values = append(values, IntValue(value%base))
		value /= base
	}
	return ArrayValue(values), nil
}

func (s *State) integerPowMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) == 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "pow expects an exponent")}
	}
	if len(args) == 1 {
		result, ok := binaryValue(self, "**", args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "pow failed")}
		}
		return result, nil
	}
	toBig := func(v Value) (*big.Int, bool) {
		switch v.Kind() {
		case KindInt:
			return big.NewInt(v.Int()), true
		case KindBigInt:
			b, ok := v.BigInt()
			if !ok {
				return nil, false
			}
			return new(big.Int).Set(b), true
		}
		return nil, false
	}
	base, ok := toBig(self)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	}
	exponent, ok := toBig(args[0])
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	}
	modulus, ok := toBig(args[1])
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	}
	if exponent.Sign() < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative exponent")}
	}
	if modulus.Sign() == 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
	}
	negMod := modulus.Sign() < 0
	absMod := new(big.Int).Abs(modulus)
	res := new(big.Int).Exp(base, exponent, absMod)
	if negMod && res.Sign() > 0 {
		res.Sub(res, absMod)
	}
	return normalizedBigInt(res), nil
}

func (s *State) numericBetweenMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 {
		return False, nil
	}
	lower, err := s.compareValues(ctx, self, args[0], Nil)
	if err != nil {
		return Nil, err
	}
	if lower < 0 {
		return False, nil
	}
	upper, err := s.compareValues(ctx, self, args[1], Nil)
	if err != nil {
		return Nil, err
	}
	return BoolValue(upper <= 0), nil
}

func (s *State) numericClampMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) == 1 {
		if data, ok := rangeDataOf(args[0]); ok {
			if data.exclusive {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "cannot clamp with an exclusive range")}
			}
			args = []Value{data.low, data.high}
		}
	}
	if len(args) != 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "clamp expects a range or two bounds")}
	}
	min, max := args[0], args[1]
	if !min.IsNil() && !max.IsNil() {
		order, err := s.compareValues(ctx, min, max, Nil)
		if err != nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "min argument must be smaller than max argument")}
		}
		if order > 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "min argument must be smaller than max argument")}
		}
	}
	if !min.IsNil() {
		lower, err := s.compareValues(ctx, self, min, Nil)
		if err != nil {
			return Nil, err
		}
		if lower < 0 {
			return min, nil
		}
	}
	if !max.IsNil() {
		upper, err := s.compareValues(ctx, self, max, Nil)
		if err != nil {
			return Nil, err
		}
		if upper > 0 {
			return max, nil
		}
	}
	return self, nil
}

const (
	floatRoundMode = iota
	floatFloorMode
	floatCeilMode
	floatTruncateMode
)

func floatModeValue(value float64, mode int) float64 {
	switch mode {
	case floatFloorMode:
		return math.Floor(value)
	case floatCeilMode:
		return math.Ceil(value)
	case floatTruncateMode:
		return math.Trunc(value)
	default:
		// Round half away from zero, as mruby does.
		if value > 0 {
			floor := math.Floor(value)
			if value-floor >= 0.5 {
				return floor + 1
			}
			return floor
		}
		if value < 0 {
			ceil := math.Ceil(value)
			if ceil-value >= 0.5 {
				return ceil - 1
			}
			return ceil
		}
		return value
	}
}

func (s *State) floatRoundingMethod(ctx context.Context, self Value, args []Value, mode int) (Value, error) {
	ndigits := 0
	if len(args) > 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	if len(args) == 1 {
		if args[0].Kind() != KindInt {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "ndigits must be an integer")}
		}
		ndigits = int(args[0].Int())
	}
	value := self.Float()
	if math.IsInf(value, 0) || math.IsNaN(value) {
		if mode == floatRoundMode && ndigits > 0 {
			return FloatValue(value), nil
		}
		message := "Infinity"
		switch {
		case math.IsNaN(value):
			message = "NaN"
		case value < 0:
			message = "-Infinity"
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, message)}
	}
	if ndigits > 0 {
		// Values at or above 1e15 have no fractional bits left to round,
		// and multiplying them by the scale would overflow to Infinity.
		if ndigits > 15 || math.Abs(value) >= 1e15 {
			return FloatValue(value), nil
		}
		scale := math.Pow(10, float64(ndigits))
		return FloatValue(floatModeValue(value*scale, mode) / scale), nil
	}
	if ndigits < -309 {
		return IntValue(0), nil
	}
	var rounded float64
	if ndigits == 0 {
		rounded = floatModeValue(value, mode)
	} else {
		scale := math.Pow(10, float64(-ndigits))
		rounded = floatModeValue(value/scale, mode) * scale
	}
	if math.IsInf(rounded, 0) || math.IsNaN(rounded) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, "Infinity")}
	}
	if rounded >= 9223372036854775808.0 || rounded < -9223372036854775808.0 {
		integer, _ := new(big.Float).SetFloat64(rounded).Int(nil)
		return normalizedBigInt(integer), nil
	}
	return IntValue(int64(rounded)), nil
}

func intArg(args []Value, index int, fallback int) int {
	if index < len(args) && args[index].Kind() == KindInt {
		return int(args[index].Int())
	}
	return fallback
}

func floorDiv(left, right int64) int64 {
	if right == 0 {
		return 0
	}
	quotient := left / right
	remainder := left % right
	if remainder != 0 && (remainder < 0) != (right < 0) {
		quotient--
	}
	return quotient
}

func (s *State) installToplevelExtensionLibrary() {
	topSelf := s.TopSelf
	if topSelf.obj == nil {
		return
	}
	if topSelf.obj.singleton == nil {
		original := s.classOf(topSelf)
		topSelf.obj.singleton = newClass("#<Class:"+original.name+">", original)
		topSelf.obj.singleton.isSingleton = true
		s.ensureClassObject(topSelf.obj.singleton)
	}
	singleton := topSelf.obj.singleton
	singleton.define("include", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.call(ctx, s.classValue(s.ObjectClass), "include", args, Nil, Nil)
	})
	singleton.ensurePrivateMethods()["include"] = true
}

func (s *State) installExitLibrary() {
	sysExit := newClass("SystemExit", s.ExceptionClass)
	s.ensureClassObject(sysExit)
	s.ObjectClass.ensureConstants()["SystemExit"] = s.classValue(sysExit)

	sysExit.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		status := int64(0)
		message := "SystemExit"
		switch len(args) {
		case 0:
		case 1:
			if args[0].Kind() == KindString {
				message = args[0].String()
			} else {
				var err error
				status, err = s.exitStatusFromValue(args[0])
				if err != nil {
					return Nil, err
				}
			}
		case 2:
			if args[0].Kind() == KindString {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong argument type String (expected Integer)")}
			}
			var err error
			status, err = s.exitStatusFromValue(args[0])
			if err != nil {
				return Nil, err
			}
			if args[1].Kind() != KindString {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+s.classOf(args[1]).name+" into String")}
			}
			message = args[1].String()
		default:
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 0..2)", len(args)))}
		}
		if self.obj != nil {
			self.obj.setIvar("@status", IntValue(status))
			self.obj.setIvar("@message", StringValue(message))
			if data, ok := self.obj.data.(*exceptionData); ok {
				data.message = message
			}
		}
		return self, nil
	})
	sysExit.define("status", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj == nil {
			return IntValue(0), nil
		}
		v := self.obj.ivar("@status")
		if v.IsNil() {
			return IntValue(0), nil
		}
		return v, nil
	})
	sysExit.define("success?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		status := int64(0)
		if self.obj != nil {
			v := self.obj.ivar("@status")
			if v.Kind() == KindInt {
				status = v.Int()
			}
		}
		return BoolValue(status == 0), nil
	})

	exitFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		status := int64(0)
		if len(args) > 0 {
			var err error
			status, err = s.exitStatusFromValue(args[0])
			if err != nil {
				return Nil, err
			}
		}
		exc, err := s.call(ctx, s.classValue(sysExit), "new", []Value{IntValue(status)}, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: exc}
	}
	s.ObjectClass.ensureClassMethods()["exit"] = &method{owner: s.ObjectClass, name: "exit", native: exitFn}
	s.ObjectClass.ensurePrivateMethods()["exit"] = true
	s.KernelClass.ensureMethods()["exit"] = &method{owner: s.KernelClass, name: "exit", native: exitFn}
	s.KernelClass.ensurePrivateMethods()["exit"] = true

	atExitFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "called without a block")}
		}
		return block, nil
	}
	s.ObjectClass.ensureClassMethods()["at_exit"] = &method{owner: s.ObjectClass, name: "at_exit", native: atExitFn}
	s.ObjectClass.ensurePrivateMethods()["at_exit"] = true
	s.KernelClass.ensureMethods()["at_exit"] = &method{owner: s.KernelClass, name: "at_exit", native: atExitFn}
	s.KernelClass.ensurePrivateMethods()["at_exit"] = true
}

func (s *State) exitStatusFromValue(v Value) (int64, error) {
	if v.Kind() == KindTrue {
		return 0, nil
	}
	if v.Kind() == KindFalse {
		return 1, nil
	}
	if v.Kind() == KindInt {
		n := v.Int()
		if n < -2147483648 || n > 2147483647 {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, fmt.Sprintf("exit status out of range: %d", n))}
		}
		return n, nil
	}
	return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
}

func (s *State) rangeEmpty(ctx context.Context, b, e Value, excl bool) (bool, error) {
	if b.IsNil() || e.IsNil() {
		return false, nil
	}
	cmp, err := s.compareValues(ctx, b, e, Nil)
	if err != nil {
		return true, nil
	}
	return cmp > 0 || (cmp == 0 && excl), nil
}

func (s *State) equalValues(ctx context.Context, a, b Value) (bool, error) {
	if a.Kind() == b.Kind() && a == b {
		return true, nil
	}
	res, err := s.call(ctx, a, "==", []Value{b}, Nil, Nil)
	if err != nil {
		return false, err
	}
	return res.Kind() == KindTrue, nil
}

func (s *State) rangeLess(ctx context.Context, a, b Value, excl bool) (bool, error) {
	cmp, err := s.compareValues(ctx, a, b, Nil)
	if err != nil {
		return false, nil
	}
	switch cmp {
	case 1:
		return false, nil
	case 0:
		return !excl, nil
	case -1:
		return true, nil
	default:
		return false, nil
	}
}

func (s *State) installSleepLibrary() {
	sleepFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		sec, ok := numericFloat(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't convert into time interval")}
		}
		if sec < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "time interval must not be negative")}
		}
		d := time.Duration(sec * float64(time.Second))
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return Nil, ctx.Err()
		}
		return IntValue(int64(sec)), nil
	}
	usleepFn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		if args[0].Kind() != KindInt {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't convert into Integer")}
		}
		usec := args[0].Int()
		if usec < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "time interval must not be negative")}
		}
		d := time.Duration(usec) * time.Microsecond
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return Nil, ctx.Err()
		}
		return IntValue(0), nil
	}
	for _, pair := range []struct {
		name string
		fn   func(context.Context, Value, []Value, Value, Value) (Value, error)
	}{
		{"sleep", sleepFn},
		{"usleep", usleepFn},
	} {
		s.ObjectClass.ensureClassMethods()[pair.name] = &method{owner: s.ObjectClass, name: pair.name, native: pair.fn}
		s.ObjectClass.ensurePrivateMethods()[pair.name] = true
		s.KernelClass.ensureMethods()[pair.name] = &method{owner: s.KernelClass, name: pair.name, native: pair.fn}
		s.KernelClass.ensurePrivateMethods()[pair.name] = true
	}
}
func (s *State) installRangeExtLibrary() {
	rc := s.RangeClass
	rc.define("max", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		rd, ok := rangeDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a range")}
		}
		beg, end, excl := rd.low, rd.high, rd.exclusive
		if !block.IsNil() {
			if end.IsNil() {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot get the maximum of endless range")}
			}
			return s.enumerableExtreme(ctx, self, block, false)
		}
		if end.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot get the maximum of endless range")}
		}
		if beg.Kind() == KindInt && end.Kind() == KindInt {
			if beg.Int() > end.Int() || (excl && beg.Int() == end.Int()) {
				return Nil, nil
			}
			if excl {
				return IntValue(end.Int() - 1), nil
			}
			return end, nil
		}
		if (beg.Kind() == KindInt || beg.Kind() == KindFloat) && (end.Kind() == KindInt || end.Kind() == KindFloat) {
			bf := float64(0)
			if beg.Kind() == KindFloat {
				bf = beg.Float()
			} else {
				bf = float64(beg.Int())
			}
			ef := float64(0)
			if end.Kind() == KindFloat {
				ef = end.Float()
			} else {
				ef = float64(end.Int())
			}
			if excl && end.Kind() != KindInt {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "cannot exclude non Integer end value")}
			}
			if bf > ef || (excl && bf == ef) {
				return Nil, nil
			}
			if excl {
				return IntValue(int64(ef) - 1), nil
			}
			return end, nil
		}
		return s.enumerableExtreme(ctx, self, Nil, false)
	})
	rc.define("min", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		rd, ok := rangeDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a range")}
		}
		beg, end, excl := rd.low, rd.high, rd.exclusive
		if beg.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot get the minimum of beginless range")}
		}
		if !block.IsNil() {
			if end.IsNil() {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot get the minimum of endless range")}
			}
			return s.enumerableExtreme(ctx, self, block, true)
		}
		if end.IsNil() {
			return beg, nil
		}
		if beg.Kind() == KindInt && end.Kind() == KindInt {
			if beg.Int() > end.Int() || (excl && beg.Int() == end.Int()) {
				return Nil, nil
			}
			return beg, nil
		}
		if (beg.Kind() == KindInt || beg.Kind() == KindFloat) && (end.Kind() == KindInt || end.Kind() == KindFloat) {
			bf := float64(0)
			if beg.Kind() == KindFloat {
				bf = beg.Float()
			} else {
				bf = float64(beg.Int())
			}
			ef := float64(0)
			if end.Kind() == KindFloat {
				ef = end.Float()
			} else {
				ef = float64(end.Int())
			}
			if bf > ef || (excl && bf == ef) {
				return Nil, nil
			}
			return beg, nil
		}
		return s.enumerableExtreme(ctx, self, Nil, true)
	})
	rc.define("cover?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 1)", len(args)))}
		}
		rd, ok := rangeDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a range")}
		}
		val := args[0]
		beg, end, excl := rd.low, rd.high, rd.exclusive
		if beg.IsNil() && end.IsNil() {
			return True, nil
		}
		if rd2, ok2 := rangeDataOf(val); ok2 {
			beg2, end2, excl2 := rd2.low, rd2.high, rd2.exclusive
			if beg2.IsNil() && end2.IsNil() {
				return True, nil
			}
			if end.IsNil() {
				if end2.IsNil() {
					if _, err := s.compareValues(ctx, beg, beg2, Nil); err != nil {
						return False, nil
					}
					return True, nil
				}
				less, err := s.rangeLess(ctx, end2, beg, excl2)
				if err != nil {
					return Nil, err
				}
				if less {
					return False, nil
				}
				return True, nil
			}
			if beg.IsNil() {
				if beg2.IsNil() {
					if _, err := s.compareValues(ctx, end, end2, Nil); err != nil {
						return False, nil
					}
					return True, nil
				}
				less, err := s.rangeLess(ctx, end, beg2, excl)
				if err != nil {
					return Nil, err
				}
				if less {
					return False, nil
				}
				return True, nil
			}
			if end2.IsNil() {
				less, err := s.rangeLess(ctx, beg2, end, excl)
				if err != nil {
					return Nil, err
				}
				return BoolValue(less), nil
			}
			if beg2.IsNil() {
				less, err := s.rangeLess(ctx, beg, end2, excl2)
				if err != nil {
					return Nil, err
				}
				return BoolValue(less), nil
			}
			less, err := s.rangeLess(ctx, end, beg2, excl)
			if err != nil {
				return Nil, err
			}
			if less {
				return False, nil
			}
			less2, err := s.rangeLess(ctx, end2, beg, excl2)
			if err != nil {
				return Nil, err
			}
			if less2 {
				return False, nil
			}
			return True, nil
		}
		begOk := beg.IsNil()
		if !begOk {
			less, err := s.rangeLess(ctx, beg, val, false)
			if err != nil {
				return False, nil
			}
			begOk = less
		}
		if begOk {
			if end.IsNil() {
				return True, nil
			}
			less, err := s.rangeLess(ctx, val, end, excl)
			if err != nil {
				return Nil, err
			}
			if less {
				return True, nil
			}
		}
		return False, nil
	})

	rc.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		rd, ok := rangeDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a range")}
		}
		beg, end, excl := rd.low, rd.high, rd.exclusive
		if beg.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate from nil")}
		}
		if beg.Kind() == KindFloat {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate from Float")}
		}
		if beg.Kind() == KindInt && end.IsNil() {
			return FloatValue(math.Inf(1)), nil
		}
		if beg.Kind() == KindInt && end.Kind() == KindInt {
			a, b := beg.Int(), end.Int()
			if b < a || (excl && b == a) {
				return IntValue(0), nil
			}
			diff := b - a
			if !excl {
				return IntValue(diff + 1), nil
			}
			return IntValue(diff), nil
		}
		bf, okb := 0.0, false
		if beg.Kind() == KindInt {
			bf, okb = float64(beg.Int()), true
		} else if beg.Kind() == KindFloat {
			bf, okb = beg.Float(), true
		}
		ef, oke := 0.0, false
		if end.Kind() == KindInt {
			ef, oke = float64(end.Int()), true
		} else if end.Kind() == KindFloat {
			ef, oke = end.Float(), true
		}
		if okb && oke {
			n := ef - bf
			errf := (math.Abs(bf) + math.Abs(ef) + math.Abs(ef-bf)) * 2.220446049250313e-16
			if errf > 0.5 {
				errf = 0.5
			}
			if excl {
				if n <= 0 {
					return IntValue(0), nil
				}
				if n < 1 {
					n = 0
				} else {
					n = math.Floor(n - errf)
				}
			} else {
				if n < 0 {
					return IntValue(0), nil
				}
				n = math.Floor(n + errf)
			}
			if math.IsInf(n+1, 1) {
				return FloatValue(math.Inf(1)), nil
			}
			return IntValue(int64(n + 1)), nil
		}
		return Nil, nil
	})

	rc.define("overlap?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 1)", len(args)))}
		}
		other, ok := rangeDataOf(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "argument must be a range")}
		}
		rd, ok := rangeDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a range")}
		}
		selfBegin, selfEnd, selfExcl := rd.low, rd.high, rd.exclusive
		otherBegin, otherEnd, otherExcl := other.low, other.high, other.exclusive
		empty1, err := s.rangeEmpty(ctx, selfBegin, otherEnd, otherExcl)
		if err != nil {
			return Nil, err
		}
		if empty1 {
			return False, nil
		}
		empty2, err := s.rangeEmpty(ctx, otherBegin, selfEnd, selfExcl)
		if err != nil {
			return Nil, err
		}
		if empty2 {
			return False, nil
		}
		eq, err := s.equalValues(ctx, selfBegin, otherBegin)
		if err == nil && eq {
			return True, nil
		}
		empty3, err := s.rangeEmpty(ctx, selfBegin, selfEnd, selfExcl)
		if err != nil {
			return Nil, err
		}
		if empty3 {
			return False, nil
		}
		empty4, err := s.rangeEmpty(ctx, otherBegin, otherEnd, otherExcl)
		if err != nil {
			return Nil, err
		}
		if empty4 {
			return False, nil
		}
		return True, nil
	})

	rc.define("__empty_range?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 3 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		b, e := args[0], args[1]
		excl := args[2].Kind() == KindTrue
		if b.IsNil() || e.IsNil() {
			return False, nil
		}
		cmp, err := s.compareValues(ctx, b, e, Nil)
		if err != nil {
			return True, nil
		}
		return BoolValue(cmp > 0 || (cmp == 0 && excl)), nil
	})
}
