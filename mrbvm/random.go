package mrbvm

import (
	"context"
	"math"
	"math/big"
	"time"
)

// randState is the PCG-XSH-RR generator used by mruby-random. The constants
// and the seed sequence match mruby 4.0.0 so a seeded script produces the
// same values as the C implementation.
type randState struct {
	state uint64
	seed  uint32
}

const (
	randMultiplier   = uint64(6364136223846793005)
	randIncrement    = uint64(1442695040888963407)
	randDefaultState = uint64(0x853c49e6748fea9b)
	randDefaultSeed  = uint32(521288629)
)

type randomData struct {
	rng randState
}

func (r *randState) init() {
	r.state = randDefaultState
	r.seed = randDefaultSeed
}

func (r *randState) nextUint32() uint32 {
	old := r.state
	r.state = old*randMultiplier + randIncrement
	x := uint32(((old >> 18) ^ old) >> 27)
	rot := uint32(old >> 59)
	return (x >> rot) | (x << ((32 - rot) & 31))
}

func (r *randState) seedWith(seed uint32) uint32 {
	old := r.seed
	r.state = 0
	r.nextUint32()
	r.state += uint64(seed)
	for i := 0; i < 10; i++ {
		r.nextUint32()
	}
	r.seed = seed
	return old
}

func (r *randState) real() float64 {
	return float64(r.nextUint32()) * (1.0 / 4294967296.0)
}

func (r *randState) uint64() uint64 {
	return uint64(r.nextUint32())<<32 | uint64(r.nextUint32())
}

func (r *randState) uniform(span uint64) uint64 {
	if span == 0 {
		return r.uint64()
	}
	threshold := (uint64(0) - span) % span
	for {
		value := r.uint64()
		if value >= threshold {
			return value % span
		}
	}
}

func (r *randState) uniform32(span uint32) uint32 {
	if span == 0 {
		return r.nextUint32()
	}
	threshold := (uint32(0) - span) % span
	for {
		value := r.nextUint32()
		if value >= threshold {
			return value % span
		}
	}
}

func (r *randState) intn(max int64) int64 {
	if max <= 0 {
		return 0
	}
	if max > math.MaxUint32 {
		return int64(r.uniform(uint64(max)))
	}
	limit := uint32(max)
	threshold := (uint32(0) - limit) % limit
	for {
		value := r.nextUint32()
		if value >= threshold {
			return int64(value % limit)
		}
	}
}

func (s *State) installRandomLibrary() {
	s.random.init()
	if s.deterministic {
		s.random.seedWith(0)
	} else {
		s.random.seedWith(uint32(time.Now().UnixNano()))
	}

	class := s.RandomClass
	class.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "Random receiver is not an object")}
		}
		data, ok := self.obj.data.(*randomData)
		if !ok {
			data = &randomData{}
			self.obj.data = data
		}
		if len(args) == 0 || args[0].IsNil() {
			data.rng.init()
			return self, nil
		}
		seed, ok := randomSeedValue(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+args[0].Inspect()+" into Integer")}
		}
		data.rng.seedWith(seed)
		return self, nil
	})
	class.define("rand", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := randomDataOf(self)
		if !ok {
			if self.obj == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "Random receiver is not an object")}
			}
			data = &randomData{}
			self.obj.data = data
		}
		return s.randomRandImpl(&data.rng, false, args)
	})
	class.define("srand", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := randomDataOf(self)
		if !ok {
			if self.obj == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "Random receiver is not an object")}
			}
			data = &randomData{}
			self.obj.data = data
		}
		return s.randomSrand(&data.rng, args)
	})
	class.define("bytes", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := randomDataOf(self)
		if !ok {
			if self.obj == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "Random receiver is not an object")}
			}
			data = &randomData{}
			self.obj.data = data
		}
		return s.randomBytes(&data.rng, args)
	})

	class.classMethods["rand"] = &method{owner: class, name: "rand", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.randomRandImpl(&s.random, false, args)
	}}
	class.classMethods["srand"] = &method{owner: class, name: "srand", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.randomSrand(&s.random, args)
	}}
	class.classMethods["bytes"] = &method{owner: class, name: "bytes", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.randomBytes(&s.random, args)
	}}

	s.ObjectClass.define("rand", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.randomRandImpl(&s.random, true, args)
	})
	s.ObjectClass.define("srand", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.randomSrand(&s.random, args)
	})

	s.ArrayClass.define("shuffle", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := arrayDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not an array")}
		}
		rng, err := s.randomForKeyword(kw)
		if err != nil {
			return Nil, err
		}
		values := append([]Value(nil), data.values...)
		shuffleValues(values, rng)
		return ArrayValue(values), nil
	})
	s.ArrayClass.define("shuffle!", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		data, ok := arrayDataOf(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not an array")}
		}
		rng, err := s.randomForKeyword(kw)
		if err != nil {
			return Nil, err
		}
		shuffleValues(data.values, rng)
		return self, nil
	})
	s.ArrayClass.define("sample", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.arraySample(self, args, kw)
	})
}

func randomDataOf(value Value) (*randomData, bool) {
	if value.obj == nil {
		return nil, false
	}
	data, ok := value.obj.data.(*randomData)
	return data, ok
}

func randomSeedValue(value Value) (uint32, bool) {
	switch value.Kind() {
	case KindInt:
		return uint32(value.Int()), true
	case KindBigInt:
		if big, ok := value.BigInt(); ok {
			return uint32(big.Uint64()), true
		}
	}
	return 0, false
}

func (s *State) randomSeed() uint32 {
	if s.deterministic {
		return 0
	}
	return uint32(time.Now().UnixNano())
}

func (s *State) randomSrand(rng *randState, args []Value) (Value, error) {
	var seed uint32
	if len(args) == 0 || args[0].IsNil() {
		seed = s.randomSeed()
	} else {
		value, ok := randomSeedValue(args[0])
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "srand expects an Integer")}
		}
		seed = value
	}
	old := rng.seedWith(seed)
	return IntValue(int64(old)), nil
}

func (s *State) randomRandImpl(rng *randState, kernel bool, args []Value) (Value, error) {
	if len(args) == 0 {
		return FloatValue(rng.real()), nil
	}
	arg := args[0]
	switch arg.Kind() {
	case KindInt:
		return s.randomInteger(rng, arg.Int(), kernel)
	case KindFloat:
		value := arg.Float()
		if !kernel && value < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid argument - "+arg.Inspect())}
		}
		if math.IsNaN(value) || math.IsInf(value, 0) || value > math.MaxInt64 || value < math.MinInt64 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float out of range of integer")}
		}
		return s.randomInteger(rng, int64(value), kernel)
	case KindBigInt:
		if value, ok := arg.BigInt(); ok {
			return s.randomBigInt(rng, value, kernel)
		}
	case KindObject:
		if data, ok := rangeDataOf(arg); ok {
			return s.randomRange(rng, data)
		}
	}
	return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+arg.Inspect()+" into Integer")}
}

func (s *State) randomInteger(rng *randState, max int64, kernel bool) (Value, error) {
	if max == 0 {
		return FloatValue(rng.real()), nil
	}
	if max < 0 && !kernel {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid argument - "+IntValue(max).Inspect())}
	}
	limit := uint64(max)
	if max < 0 {
		limit = uint64(0) - uint64(max)
	}
	if limit > math.MaxUint32 {
		return IntValue(int64(rng.uniform(limit))), nil
	}
	return IntValue(rng.intn(int64(limit))), nil
}

func (s *State) randomBigInt(rng *randState, value *big.Int, kernel bool) (Value, error) {
	if value.Sign() == 0 {
		return FloatValue(rng.real()), nil
	}
	limit := value
	if limit.Sign() < 0 {
		if !kernel {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid argument - "+BigIntValue(value).Inspect())}
		}
		limit = new(big.Int).Abs(limit)
	}
	size := (limit.BitLen() + 7) / 8
	bytes := make([]byte, size)
	for i := range bytes {
		bytes[i] = byte(rng.nextUint32())
	}
	result := new(big.Int).SetBytes(bytes)
	result.Mod(result, limit)
	return BigIntValue(result), nil
}

func (s *State) randomRange(rng *randState, data *rangeData) (Value, error) {
	if data.low.Kind() == KindInt && data.high.Kind() == KindInt {
		begin, end := data.low.Int(), data.high.Int()
		if begin > end || (data.exclusive && begin == end) {
			return Nil, nil
		}
		span := uint64(end) - uint64(begin)
		if !data.exclusive {
			span++
		}
		// mruby's mrb_uint is 32-bit in the reference build, so ordinary
		// ranges consume one 32-bit draw. Wide spans use the 64-bit path.
		if span != 0 && span <= math.MaxUint32 {
			return IntValue(int64(uint64(begin) + uint64(rng.uniform32(uint32(span))))), nil
		}
		return IntValue(int64(uint64(begin) + rng.uniform(span))), nil
	}
	low, ok := randomFloatBound(data.low)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+data.low.Inspect()+" into Integer")}
	}
	high, ok := randomFloatBound(data.high)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+data.high.Inspect()+" into Integer")}
	}
	span := high - low
	if span <= 0 {
		return Nil, nil
	}
	return FloatValue(rng.real()*span + low), nil
}

func randomFloatBound(value Value) (float64, bool) {
	switch value.Kind() {
	case KindInt:
		return float64(value.Int()), true
	case KindFloat:
		return value.Float(), true
	}
	return 0, false
}

func (s *State) randomBytes(rng *randState, args []Value) (Value, error) {
	if len(args) != 1 || args[0].Kind() != KindInt {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	size := args[0].Int()
	if size < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative string size")}
	}
	if size > int64(^uint(0)>>1) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "string size too large")}
	}
	if err := s.checkStringSize(int(size)); err != nil {
		return Nil, err
	}
	bytes := make([]byte, size)
	for i := 0; i+4 <= len(bytes); i += 4 {
		value := rng.nextUint32()
		bytes[i] = byte(value)
		bytes[i+1] = byte(value >> 8)
		bytes[i+2] = byte(value >> 16)
		bytes[i+3] = byte(value >> 24)
	}
	if remainder := len(bytes) % 4; remainder != 0 {
		value := rng.nextUint32()
		for i := len(bytes) - remainder; i < len(bytes); i++ {
			bytes[i] = byte(value)
			value >>= 8
		}
	}
	return BinaryStringValue(string(bytes)), nil
}

func (s *State) randomForKeyword(kw Value) (*randState, error) {
	if kw.IsNil() || kw.Kind() != KindObject || kw.obj == nil {
		return &s.random, nil
	}
	hash, ok := kw.obj.data.(*hashData)
	if !ok {
		return &s.random, nil
	}
	value, found := hashLookupValue(hash, "random")
	if !found {
		return &s.random, nil
	}
	if value.obj == nil || !s.classIsSubclass(value.obj.class, s.RandomClass) {
		return nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "Random object required")}
	}
	data, ok := randomDataOf(value)
	if !ok {
		data = &randomData{}
		value.obj.data = data
	}
	return &data.rng, nil
}

func hashLookupValue(data *hashData, name string) (Value, bool) {
	if index, ok := hashLookup(data, SymbolValue(name)); ok {
		return data.entries[index].value, true
	}
	if index, ok := hashLookup(data, StringValue(name)); ok {
		return data.entries[index].value, true
	}
	return Nil, false
}

func shuffleValues(values []Value, rng *randState) {
	for i := len(values) - 1; i > 0; i-- {
		j := int(rng.intn(int64(i + 1)))
		values[i], values[j] = values[j], values[i]
	}
}

func (s *State) arraySample(self Value, args []Value, kw Value) (Value, error) {
	data, ok := arrayDataOf(self)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not an array")}
	}
	if len(args) > 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	rng, err := s.randomForKeyword(kw)
	if err != nil {
		return Nil, err
	}
	length := len(data.values)
	if len(args) == 0 {
		switch length {
		case 0:
			return Nil, nil
		case 1:
			return data.values[0], nil
		default:
			return data.values[rng.intn(int64(length))], nil
		}
	}
	if args[0].Kind() != KindInt {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+args[0].Inspect()+" into Integer")}
	}
	count := args[0].Int()
	if count < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative sample number")}
	}
	if count > int64(length) {
		count = int64(length)
	}
	if count == 0 {
		return ArrayValue(nil), nil
	}
	indices := make([]int, 0, int(count))
	for len(indices) < int(count) {
		index := int(rng.intn(int64(length)))
		duplicate := false
		for _, existing := range indices {
			if existing == index {
				duplicate = true
				break
			}
		}
		if !duplicate {
			indices = append(indices, index)
		}
	}
	result := make([]Value, len(indices))
	for i, index := range indices {
		result[i] = data.values[index]
	}
	return ArrayValue(result), nil
}
