package mrbvm

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync/atomic"
)

// Kind identifies the runtime type of a Value.
type Kind uint8

const (
	KindNil Kind = iota
	KindFalse
	KindTrue
	KindInt
	KindBigInt
	KindFloat
	KindSymbol
	KindString
	KindObject
)

// Value is an mruby value.
//
// Value is a GC-friendly tagged struct rather than an interface. Nil, true,
// false, Integer, and Float are stored in kind/bits; Symbol, String, BigInt,
// and ordinary objects use obj so the Go garbage collector can trace them.
// On 64-bit platforms a Value occupies 24 bytes. The zero Value has KindNil
// and behaves as nil.
//
// A Value is a copyable handle. It may outlive the call that produced it and
// may be kept outside a State; pure inspection methods such as Kind, Int,
// Float, String, and Inspect do not require a State. Operations that execute
// Ruby through a State require that the State is open.
//
// Values do not cross a garbage-collection boundary as raw pointers: Go's GC
// keeps every object referenced by a live Value reachable. The VM's own root
// walk (used by ObjectSpace, finalizers, and MaxMemory) does not know about a
// Value retained only by the host; see docs/embedding.md and docs/gc.md.
type Value struct {
	kind Kind
	bits uint64
	obj  *Object
}

// Nil is the Ruby nil value.
var Nil = Value{kind: KindNil}

// True is the Ruby true value.
var True = Value{kind: KindTrue}

// False is the Ruby false value.
var False = Value{kind: KindFalse}

// IntValue returns an integer value.
func IntValue(v int64) Value {
	return Value{kind: KindInt, bits: uint64(v)}
}

// BoolValue returns true or false.
func BoolValue(v bool) Value {
	if v {
		return True
	}
	return False
}

// BigIntValue returns an arbitrary-precision integer value.
func BigIntValue(v *big.Int) Value {
	return Value{kind: KindBigInt, obj: &Object{data: &bigIntData{value: v}}}
}

// BigInt returns the arbitrary-precision payload.
func (v Value) BigInt() (*big.Int, bool) {
	if v.kind == KindBigInt && v.obj != nil {
		if data, ok := v.obj.data.(*bigIntData); ok {
			return data.value, true
		}
	}
	return nil, false
}

// Each NaN created at run time gets a distinct payload. mruby treats a NaN as
// an object with identity: two NaNs made apart are not `equal?`, while copies
// of one NaN keep the same `object_id`. IEEE 754 permits any non-zero
// significand, so the payload doubles as the identity without boxing.
var nanSequence uint64

// FloatValue returns a floating-point value.
//
// The float64 is stored as its IEEE-754 bits. A NaN receives a unique
// non-zero payload so that distinct NaN objects keep distinct object
// identities, matching mruby.
func FloatValue(v float64) Value {
	if math.IsNaN(v) {
		id := atomic.AddUint64(&nanSequence, 1) & 0x0007ffffffffffff
		return Value{kind: KindFloat, bits: 0x7ff8000000000000 | id}
	}
	return Value{kind: KindFloat, bits: math.Float64bits(v)}
}

// inlineStringObject keeps an Object and its immediate string payload in a
// single allocation. Object.data points back into the same allocation.
type inlineStringObject struct {
	obj  Object
	data stringData
}

func newStringObject(kind Kind, value string) Value {
	holder := &inlineStringObject{data: stringData{raw: value}}
	holder.obj.data = &holder.data
	return Value{kind: kind, obj: &holder.obj}
}

// stringValues creates an array of string values backed by one holder slice,
// reducing per-element allocation when methods like String#split produce many
// strings at once.
func stringValues(parts []string) []Value {
	if len(parts) == 0 {
		return make([]Value, 0)
	}
	holders := make([]inlineStringObject, len(parts))
	values := make([]Value, len(parts))
	for i, part := range parts {
		setStringValue(holders, values, i, part)
	}
	return values
}

// setStringValue stores a string in a preallocated holder/value list pair.
func setStringValue(holders []inlineStringObject, values []Value, i int, text string) {
	holder := &holders[i]
	holder.data.raw = text
	holder.obj.data = &holder.data
	values[i] = Value{kind: KindString, obj: &holder.obj}
}

// SymbolValue returns a symbol value.
//
// Symbols are heap objects holding their name in stringData rather than
// integer IDs. Symbol equality is by name.
func SymbolValue(name string) Value {
	return newStringObject(KindSymbol, name)
}

// StringValue returns a UTF-8 string value.
//
// The backing bytes of v are shared, not copied. Go strings are immutable, so
// this is safe; Ruby-side mutation (append, sub!, and friends) replaces or
// copies the payload inside the VM and never modifies the Go string v.
func StringValue(v string) Value {
	return newStringObject(KindString, v)
}

// BinaryStringValue returns a string whose characters are its bytes. Like
// StringValue, it shares the backing bytes of v.
func BinaryStringValue(v string) Value {
	value := StringValue(v)
	if data, ok := value.obj.data.(*stringData); ok {
		data.binary = true
	}
	return value
}

// stringBinaryOf reports whether a value is read as bytes rather than UTF-8.
func stringBinaryOf(value Value) bool {
	if value.obj == nil {
		return false
	}
	if data, ok := value.obj.data.(*stringData); ok {
		return data.binary
	}
	return false
}

// stringValueLike returns a string with the same reading as the receiver.
func stringValueLike(receiver Value, text string) Value {
	if stringBinaryOf(receiver) {
		return BinaryStringValue(text)
	}
	return StringValue(text)
}

// ObjectValue returns an object value.
func ObjectValue(v *Object) Value {
	return Value{kind: KindObject, obj: v}
}

type inlineArrayObject struct {
	obj  Object
	data arrayData
}

// ArrayValue returns an array value that uses values directly as its element
// storage. The slice is not copied: the caller must not modify or reuse it
// after this call. Ruby mutations and ArrayValues observe the same backing
// array until an operation reallocates it.
func ArrayValue(values []Value) Value {
	holder := &inlineArrayObject{data: arrayData{values: values}}
	holder.obj.data = &holder.data
	return Value{kind: KindObject, obj: &holder.obj}
}

type inlineHashObject struct {
	obj  Object
	data hashData
}

// makeHashValue returns a hash value.
func makeHashValue(entries []hashEntry) Value {
	holder := &inlineHashObject{data: hashData{entries: entries}}
	holder.obj.data = &holder.data
	return Value{kind: KindObject, obj: &holder.obj}
}

type inlineBlockObject struct {
	obj  Object
	data blockData
}

// makeBlockValue returns a block value in a single allocation.
func makeBlockValue(block blockData) Value {
	holder := &inlineBlockObject{data: block}
	holder.obj.data = &holder.data
	return Value{kind: KindObject, obj: &holder.obj}
}

type inlineRangeObject struct {
	obj  Object
	data rangeData
}

// RangeValue returns a range value.
func RangeValue(low, high Value, exclusive bool) Value {
	holder := &inlineRangeObject{data: rangeData{low: low, high: high, exclusive: exclusive}}
	holder.obj.data = &holder.data
	return Value{kind: KindObject, obj: &holder.obj}
}

// Kind returns the value's runtime kind.
func (v Value) Kind() Kind { return v.kind }

// IsNil reports whether v is nil.
func (v Value) IsNil() bool { return v.kind == KindNil }

// IsTruthy reports whether v is truthy in Ruby (everything except nil/false).
func (v Value) IsTruthy() bool { return v.kind != KindNil && v.kind != KindFalse }

// Int returns the integer payload.
func (v Value) Int() int64 { return int64(v.bits) }

// Float returns the float payload.
func (v Value) Float() float64 { return math.Float64frombits(v.bits) }

// formatFloat renders a float the way mruby 4.1.1 does: the shortest
// round-tripping decimal, exponential form outside [-4, 15), and always with a
// visible decimal point.
func formatFloat(value float64) string {
	if math.IsInf(value, 1) {
		return "Infinity"
	}
	if math.IsInf(value, -1) {
		return "-Infinity"
	}
	if math.IsNaN(value) {
		return "NaN"
	}
	text := strconv.FormatFloat(value, 'g', -1, 64)
	// Go's shortest 'g' switches to exponential notation at exponent >= 6
	// rather than mruby's threshold of 15, so choose the form explicitly.
	if value != 0 {
		exp := int(math.Floor(math.Log10(math.Abs(value))))
		eText := strconv.FormatFloat(value, 'e', -1, 64)
		if idx := strings.IndexByte(eText, 'e'); idx >= 0 {
			parsedExp, err := strconv.Atoi(eText[idx+1:])
			if err == nil {
				exp = parsedExp
			}
		}
		if exp < -4 || exp >= 15 {
			text = eText
		} else {
			text = strconv.FormatFloat(value, 'f', -1, 64)
		}
	}
	for i := 0; i < len(text); i++ {
		if text[i] == '.' {
			return text
		}
		if text[i] == 'e' {
			return text[:i] + ".0" + text[i:]
		}
	}
	return text + ".0"
}

// ToS returns Ruby's to_s representation.
func (v Value) ToS() string {
	switch v.kind {
	case KindNil:
		return ""
	case KindSymbol:
		return v.String()
	case KindString:
		return v.String()
	default:
		if v.obj != nil {
			if data, ok := v.obj.data.(*stringData); ok {
				return data.str()
			}
		}
		return v.Inspect()
	}
}

// String returns the string or symbol payload. For other kinds it returns
// Inspect, which is usually not what a host wants; check Kind or use AsString
// / AsInt / AsFloat / AsBool before calling String.
func (v Value) String() string {
	if v.obj != nil {
		if s, ok := v.obj.data.(*stringData); ok {
			return s.str()
		}
	}
	return v.Inspect()
}

// Inspect returns a debug representation.
func (v Value) Inspect() string {
	return inspectValue(v, make(map[*Object]bool))
}

func inspectValue(v Value, seen map[*Object]bool) string {
	switch v.kind {
	case KindNil:
		return "nil"
	case KindFalse:
		return "false"
	case KindTrue:
		return "true"
	case KindInt:
		return strconv.FormatInt(v.Int(), 10)
	case KindBigInt:
		if value, ok := v.BigInt(); ok {
			return value.String()
		}
		return "0"
	case KindFloat:
		return formatFloat(v.Float())
	case KindSymbol:
		return ":" + v.String()
	case KindString:
		return inspectUTF8String(v.String())
	case KindObject:
		if v.obj != nil {
			if c, ok := v.obj.data.(*Class); ok {
				if c.name == "" || c.name == "#<Class>" || c.name == "#<Module>" {
					kind := "Class"
					if c.isModule {
						kind = "Module"
					}
					return fmt.Sprintf("#<%s:%p>", kind, c)
				}
				return c.name
			}
			switch data := v.obj.data.(type) {
			case *stringData:
				return inspectUTF8String(data.str())
			case *arrayData:
				if seen[v.obj] {
					return "[...]"
				}
				seen[v.obj] = true
				parts := make([]string, len(data.values))
				for i, item := range data.values {
					parts[i] = inspectValue(item, seen)
				}
				delete(seen, v.obj)
				return "[" + strings.Join(parts, ", ") + "]"
			case *hashData:
				if seen[v.obj] {
					return "{...}"
				}
				seen[v.obj] = true
				parts := make([]string, len(data.entries))
				for i, entry := range data.entries {
					if entry.key.Kind() == KindSymbol {
						parts[i] = entry.key.String() + ": " + inspectValue(entry.value, seen)
					} else {
						parts[i] = inspectValue(entry.key, seen) + " => " + inspectValue(entry.value, seen)
					}
				}
				delete(seen, v.obj)
				return "{" + strings.Join(parts, ", ") + "}"
			case *rangeData:
				op := ".."
				if data.exclusive {
					op = "..."
				}
				return inspectValue(data.low, seen) + op + inspectValue(data.high, seen)
			case *exceptionData:
				className := "Exception"
				if v.obj.class != nil {
					className = v.obj.class.name
				}
				if data.message == "" {
					return className
				}
				return "#<" + className + ": " + data.message + ">"
			case *blockData:
				return "#<Proc>"
			case *enumeratorData:
				return "#<Enumerator>"
			case *timeData:
				return data.value.Format("2006-01-02 15:04:05 -0700")
			}
			if v.obj.class != nil {
				return fmt.Sprintf("#<%s>", v.obj.class.name)
			}
		}
		return "#<Object>"
	default:
		return "<unknown>"
	}
}
