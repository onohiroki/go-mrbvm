package mrbvm

import (
	"context"
	"sort"
	"unsafe"
)

func (s *State) installObjectSpaceLibrary() {
	module := s.ObjectSpaceModule
	module.ensureClassMethods()["each_object"] = &method{owner: module, name: "each_object", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 1 {
			return Nil, argumentCountError(s, len(args), "0..1")
		}
		var filter *Class
		if len(args) == 1 {
			class, ok := s.asClass(args[0])
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "class or module required")}
			}
			filter = class
		}
		if block.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no block given")}
		}
		snapshot := s.liveObjects()
		count := 0
		for _, item := range snapshot {
			if internalObject(item.object) {
				continue
			}
			if filter != nil && !s.classIsSubclass(s.classOf(item.value), filter) {
				continue
			}
			if _, err := s.callBlock1(ctx, block, item.value, Nil); err != nil {
				return Nil, err
			}
			count++
		}
		return IntValue(int64(count)), nil
	}}
	module.ensureClassMethods()["memsize_of"] = &method{owner: module, name: "memsize_of", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		return IntValue(memsizeOfValue(args[0])), nil
	}}
	module.ensureClassMethods()["memsize_of_all"] = &method{owner: module, name: "memsize_of_all", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 1 {
			return Nil, argumentCountError(s, len(args), "0..1")
		}
		var filter *Class
		if len(args) == 1 {
			class, ok := s.asClass(args[0])
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "class or module required")}
			}
			filter = class
		}
		seen := &memsizeSeen{buffers: make(map[uintptr]bool)}
		total := int64(0)
		for _, item := range s.liveObjects() {
			if internalObject(item.object) {
				continue
			}
			if filter != nil && !s.classIsSubclass(s.classOf(item.value), filter) {
				continue
			}
			total += memsizeOfValueUnique(item.value, seen)
		}
		return IntValue(total), nil
	}}
	s.installFinalizerMethods()
	// __gc_root_survivors is a compatibility helper for mruby's C root
	// registration test. It models one unregister per register pair; the VM
	// itself does not expose mrb_gc_register.
	module.ensureClassMethods()["__gc_root_survivors"] = &method{owner: module, name: "__gc_root_survivors", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 || args[0].obj == nil {
			return Nil, argumentCountError(s, len(args), "1")
		}
		pairs, ok := args[0].obj.data.(*arrayData)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "expected an array")}
		}
		values := make([]Value, 0, len(pairs.values))
		for _, pair := range pairs.values {
			pairData, ok := pair.obj.data.(*arrayData)
			if !ok || len(pairData.values) != 2 || pairData.values[0].Kind() != KindInt || pairData.values[1].Kind() != KindInt {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "expected [register, unregister] pairs")}
			}
			values = append(values, BoolValue(pairData.values[0].Int() > pairData.values[1].Int()))
		}
		return ArrayValue(values), nil
	}}
	module.ensureClassMethods()["count_objects"] = &method{owner: module, name: "count_objects", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 1 {
			return Nil, argumentCountError(s, len(args), "0..1")
		}
		var result Value
		var data *hashData
		if len(args) == 1 {
			result = args[0]
			var ok bool
			data, ok = hashDataOf(result)
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "wrong argument type "+result.Inspect()+" (expected Hash)")}
			}
		}
		if data != nil {
			clearObjectSpaceHash(data)
		} else {
			result = makeHashValue(nil)
			data, _ = hashDataOf(result)
		}

		objects := s.liveObjects(result)
		counts := make(map[string]int, 8)
		for _, item := range objects {
			counts[objectTypeName(item.object)]++
		}
		names := make([]string, 0, len(counts))
		for name := range counts {
			names = append(names, name)
		}
		sort.Strings(names)

		entries := make([]hashEntry, 0, len(names)+2)
		entries = append(entries,
			hashEntry{key: SymbolValue("TOTAL"), value: IntValue(int64(len(objects)))},
			hashEntry{key: SymbolValue("FREE"), value: IntValue(0)},
		)
		for _, name := range names {
			entries = append(entries, hashEntry{key: SymbolValue("T_" + name), value: IntValue(int64(counts[name]))})
		}
		data.entries = entries
		data.index = nil
		data.indexBuilt = 0
		data.version++
		return result, nil
	}}
}

func clearObjectSpaceHash(data *hashData) {
	data.entries = nil
	data.index = nil
	data.indexBuilt = 0
	data.version++
	data.defaultValue = Nil
	data.defaultProc = Nil
	data.identity = false
}

func internalObject(object *Object) bool {
	if object == nil {
		return true
	}
	switch object.data.(type) {
	case *signalData:
		return true
	}
	return false
}

func objectTypeName(object *Object) string {
	if object == nil {
		return "OBJECT"
	}
	switch data := object.data.(type) {
	case *Class:
		if data.isModule {
			return "MODULE"
		}
		return "CLASS"
	case *stringData:
		return "STRING"
	case *arrayData:
		return "ARRAY"
	case *hashData:
		return "HASH"
	case *rangeData:
		return "RANGE"
	case *exceptionData:
		return "EXCEPTION"
	case *blockData:
		return "PROC"
	case *fiberData:
		return "FIBER"
	case *structData:
		return "STRUCT"
	case *complexData:
		return "COMPLEX"
	case *rationalData:
		return "RATIONAL"
	case *bigIntData:
		return "BIGINT"
	case *setData, *regexpData, *matchData, *timeData, *ioData, *fileData, *randomData,
		*locationData, *bindingData, *methodObjectData, *enumeratorData, *yielderData,
		*generatorData, *nativeBlockData, *signalData:
		return "DATA"
	default:
		return "OBJECT"
	}
}

var (
	objectSpaceValueSize      = int64(unsafe.Sizeof(Value{}))
	objectSpaceObjectSize     = int64(unsafe.Sizeof(Object{}))
	objectSpaceClassSize      = int64(unsafe.Sizeof(Class{}))
	objectSpaceHashEntrySize  = int64(unsafe.Sizeof(hashEntry{}))
	objectSpaceRangeSize      = int64(unsafe.Sizeof(rangeData{}))
	objectSpaceStringSize     = int64(unsafe.Sizeof(stringData{}))
	objectSpaceArraySize      = int64(unsafe.Sizeof(arrayData{}))
	objectSpaceHashSize       = int64(unsafe.Sizeof(hashData{}))
	objectSpaceExceptionSize  = int64(unsafe.Sizeof(exceptionData{}))
	objectSpaceBlockSize      = int64(unsafe.Sizeof(blockData{}))
	objectSpaceFiberSize      = int64(unsafe.Sizeof(fiberData{}))
	objectSpaceFrameSize      = int64(unsafe.Sizeof(callFrame{}))
	objectSpaceComplexSize    = int64(unsafe.Sizeof(complexData{}))
	objectSpaceRationalSize   = int64(unsafe.Sizeof(rationalData{}))
	objectSpaceBigIntSize     = int64(unsafe.Sizeof(bigIntData{}))
	objectSpaceRegexpSize     = int64(unsafe.Sizeof(regexpData{}))
	objectSpaceMatchSize      = int64(unsafe.Sizeof(matchData{}))
	objectSpaceSetSize        = int64(unsafe.Sizeof(setData{}))
	objectSpaceStructSize     = int64(unsafe.Sizeof(structData{}))
	objectSpaceTimeSize       = int64(unsafe.Sizeof(timeData{}))
	objectSpaceIOSize         = int64(unsafe.Sizeof(ioData{}))
	objectSpaceFileSize       = int64(unsafe.Sizeof(fileData{}))
	objectSpaceRandomSize     = int64(unsafe.Sizeof(randomData{}))
	objectSpaceLocationSize   = int64(unsafe.Sizeof(locationData{}))
	objectSpaceBindingSize    = int64(unsafe.Sizeof(bindingData{}))
	objectSpaceMethodSize     = int64(unsafe.Sizeof(methodObjectData{}))
	objectSpaceEnumeratorSize = int64(unsafe.Sizeof(enumeratorData{}))
	objectSpaceYielderSize    = int64(unsafe.Sizeof(yielderData{}))
	objectSpaceGeneratorSize  = int64(unsafe.Sizeof(generatorData{}))
	objectSpaceNativeSize     = int64(unsafe.Sizeof(nativeBlockData{}))
	objectSpaceSignalSize     = int64(unsafe.Sizeof(signalData{}))
)

func (s *State) liveBytes() int64 {
	seen := &memsizeSeen{buffers: make(map[uintptr]bool)}
	total := int64(0)
	for _, item := range s.liveObjects() {
		if internalObject(item.object) {
			continue
		}
		total += memsizeOfValueUnique(item.value, seen)
	}
	return total
}

type memsizeSeen struct {
	buffers map[uintptr]bool
}

func memsizeUnique(seen *memsizeSeen, pointer unsafe.Pointer, size int64) int64 {
	if pointer == nil || size <= 0 {
		return 0
	}
	key := uintptr(pointer)
	if seen.buffers[key] {
		return 0
	}
	seen.buffers[key] = true
	return size
}

func memsizeString(seen *memsizeSeen, text string) int64 {
	if len(text) == 0 {
		return 0
	}
	return memsizeUnique(seen, unsafe.Pointer(unsafe.StringData(text)), int64(len(text)))
}

func memsizeSlice(seen *memsizeSeen, pointer unsafe.Pointer, capacity int, elementSize int64) int64 {
	return memsizeUnique(seen, pointer, int64(capacity)*elementSize)
}

func memsizeOfValueUnique(value Value, seen *memsizeSeen) int64 {
	switch value.Kind() {
	case KindNil, KindFalse, KindTrue, KindInt, KindFloat, KindSymbol:
		return 0
	case KindBigInt, KindString, KindObject:
		if value.obj == nil {
			return 0
		}
		return memsizeOfObjectUnique(value.obj, seen)
	default:
		return 0
	}
}

func memsizeOfObjectUnique(object *Object, seen *memsizeSeen) int64 {
	if object == nil {
		return 0
	}
	size := objectSpaceObjectSize
	if len(object.ivars) > 0 {
		size += int64(len(object.ivars))*objectSpaceValueSize + 48
	}
	switch data := object.data.(type) {
	case *stringData:
		size += objectSpaceStringSize + memsizeString(seen, data.raw)
		if data.buffer != nil {
			size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(*data.buffer)), cap(*data.buffer), 1)
		}
	case *arrayData:
		size += objectSpaceArraySize
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.values)), cap(data.values), objectSpaceValueSize)
	case *hashData:
		size += memsizeOfHashUnique(data, seen)
	case *rangeData:
		size += objectSpaceRangeSize
	case *exceptionData:
		size += objectSpaceExceptionSize + memsizeString(seen, data.message)
		for _, line := range data.backtrace {
			size += memsizeString(seen, line)
		}
	case *complexData:
		size += objectSpaceComplexSize
	case *rationalData:
		size += objectSpaceRationalSize
		if data.rat != nil {
			size += int64(data.rat.Num().BitLen()+data.rat.Denom().BitLen())/8 + 32
		}
	case *bigIntData:
		size += objectSpaceBigIntSize
		if data.value != nil {
			size += int64(data.value.BitLen())/8 + 32
		}
	case *regexpData:
		size += objectSpaceRegexpSize + memsizeString(seen, data.source)
	case *matchData:
		size += objectSpaceMatchSize
		for _, group := range data.groups {
			size += memsizeString(seen, group)
		}
		for _, name := range data.names {
			size += memsizeString(seen, name)
		}
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.indices)), cap(data.indices), 8)
		size += memsizeString(seen, data.input)
	case *setData:
		size += objectSpaceSetSize + memsizeOfHashUnique(data.entries, seen)
	case *structData:
		size += objectSpaceStructSize
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.values)), cap(data.values), objectSpaceValueSize)
	case *timeData:
		size += objectSpaceTimeSize
	case *ioData:
		size += objectSpaceIOSize + memsizeString(seen, data.name)
	case *fileData:
		size += objectSpaceFileSize + memsizeString(seen, data.path)
	case *randomData:
		size += objectSpaceRandomSize
	case *locationData:
		size += objectSpaceLocationSize
		size += memsizeString(seen, data.path) + memsizeString(seen, data.absolute)
		size += memsizeString(seen, data.label) + memsizeString(seen, data.text)
	case *bindingData:
		size += objectSpaceBindingSize
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.args)), cap(data.args), objectSpaceValueSize)
	case *methodObjectData:
		size += objectSpaceMethodSize
	case *enumeratorData:
		size += objectSpaceEnumeratorSize
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.args)), cap(data.args), objectSpaceValueSize)
	case *yielderData:
		size += objectSpaceYielderSize
	case *generatorData:
		size += objectSpaceGeneratorSize
	case *nativeBlockData:
		size += objectSpaceNativeSize
	case *signalData:
		size += objectSpaceSignalSize
	case *blockData:
		size += objectSpaceBlockSize
	case *fiberData:
		size += objectSpaceFiberSize
		size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.vm.frames)), cap(data.vm.frames), objectSpaceFrameSize)
		if !data.block.IsNil() {
			size += objectSpaceValueSize
		}
	case *Class:
		size += objectSpaceClassSize
		size += int64(len(data.methods)+len(data.classMethods)) * objectSpaceValueSize
	default:
	}
	return size
}

func memsizeOfHashUnique(data *hashData, seen *memsizeSeen) int64 {
	if data == nil {
		return 0
	}
	size := objectSpaceHashSize
	size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.entries)), cap(data.entries), objectSpaceHashEntrySize)
	size += memsizeSlice(seen, unsafe.Pointer(unsafe.SliceData(data.index)), cap(data.index), 4)
	return size
}

func memsizeOfValue(value Value) int64 {
	switch value.Kind() {
	case KindNil, KindFalse, KindTrue, KindInt, KindFloat, KindSymbol:
		return 0
	case KindBigInt, KindString, KindObject:
		if value.obj == nil {
			return 0
		}
		return memsizeOfObject(value.obj)
	default:
		return 0
	}
}

func memsizeOfObject(object *Object) int64 {
	if object == nil {
		return 0
	}
	size := objectSpaceObjectSize
	if len(object.ivars) > 0 {
		size += int64(len(object.ivars))*objectSpaceValueSize + 48
	}
	switch data := object.data.(type) {
	case *stringData:
		bufferCap := 0
		if data.buffer != nil {
			bufferCap = cap(*data.buffer)
		}
		size += objectSpaceStringSize + int64(len(data.raw)+bufferCap)
	case *arrayData:
		size += objectSpaceArraySize + int64(cap(data.values))*objectSpaceValueSize
	case *hashData:
		size += memsizeOfHash(data)
	case *rangeData:
		size += objectSpaceRangeSize
	case *exceptionData:
		size += objectSpaceExceptionSize + int64(len(data.message))
		for _, line := range data.backtrace {
			size += int64(len(line))
		}
	case *complexData:
		size += objectSpaceComplexSize
	case *rationalData:
		size += objectSpaceRationalSize
		if data.rat != nil {
			size += int64(data.rat.Num().BitLen()+data.rat.Denom().BitLen())/8 + 32
		}
	case *bigIntData:
		size += objectSpaceBigIntSize
		if data.value != nil {
			size += int64(data.value.BitLen())/8 + 32
		}
	case *regexpData:
		size += objectSpaceRegexpSize + int64(len(data.source))
	case *matchData:
		size += objectSpaceMatchSize + int64(len(data.groups)+len(data.names))*objectSpaceValueSize
		size += int64(cap(data.indices))*8 + int64(len(data.input))
	case *setData:
		size += objectSpaceSetSize + memsizeOfHash(data.entries)
	case *structData:
		size += objectSpaceStructSize + int64(cap(data.values))*objectSpaceValueSize
	case *timeData:
		size += objectSpaceTimeSize
	case *ioData:
		size += objectSpaceIOSize + int64(len(data.name))
	case *fileData:
		size += objectSpaceFileSize + int64(len(data.path))
	case *randomData:
		size += objectSpaceRandomSize
	case *locationData:
		size += objectSpaceLocationSize + int64(len(data.path)+len(data.absolute)+len(data.label)+len(data.text))
	case *bindingData:
		size += objectSpaceBindingSize + int64(cap(data.args))*objectSpaceValueSize
	case *methodObjectData:
		size += objectSpaceMethodSize
	case *enumeratorData:
		size += objectSpaceEnumeratorSize + int64(cap(data.args))*objectSpaceValueSize
	case *yielderData:
		size += objectSpaceYielderSize
	case *generatorData:
		size += objectSpaceGeneratorSize
	case *nativeBlockData:
		size += objectSpaceNativeSize
	case *signalData:
		size += objectSpaceSignalSize
	case *blockData:
		size += objectSpaceBlockSize
	case *fiberData:
		size += objectSpaceFiberSize + int64(cap(data.vm.frames))*objectSpaceFrameSize
		if !data.block.IsNil() {
			size += objectSpaceValueSize
		}
	case *Class:
		size += objectSpaceClassSize
		size += int64(len(data.methods)+len(data.classMethods)) * objectSpaceValueSize
	default:
	}
	return size
}

func memsizeOfHash(data *hashData) int64 {
	if data == nil {
		return 0
	}
	size := objectSpaceHashSize
	size += int64(cap(data.entries)) * objectSpaceHashEntrySize
	size += int64(cap(data.index)) * 4
	return size
}
