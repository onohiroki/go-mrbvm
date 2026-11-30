package mrbvm

import (
	"context"
	"sort"
)

func (s *State) installObjectSpaceLibrary() {
	module := s.ObjectSpaceModule
	module.classMethods["each_object"] = &method{owner: module, name: "each_object", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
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
	module.classMethods["count_objects"] = &method{owner: module, name: "count_objects", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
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
			result = HashValue(nil)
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
