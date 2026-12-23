package mrbvm

// objectWalk collects objects reachable from the VM roots. It is used by
// ObjectSpace and GC.stat. The walk is deliberately read-only and does not
// allocate Ruby objects, so ObjectSpace.each_object cannot observe values
// that a native method is still building.
type liveObject struct {
	value  Value
	object *Object
}

type objectWalk struct {
	s       *State
	objects []liveObject

	seenObjects map[*Object]struct{}
	seenClasses map[*Class]struct{}
	seenMethods map[*method]struct{}
	seenEnvs    map[*environment]struct{}
	seenFrames  map[*callFrame]struct{}
	seenFibers  map[*fiberData]struct{}
}

func (s *State) liveObjects(extra ...Value) []liveObject {
	w := &objectWalk{
		s:           s,
		seenObjects: make(map[*Object]struct{}),
		seenClasses: make(map[*Class]struct{}),
		seenMethods: make(map[*method]struct{}),
		seenEnvs:    make(map[*environment]struct{}),
		seenFrames:  make(map[*callFrame]struct{}),
		seenFibers:  make(map[*fiberData]struct{}),
	}
	for _, value := range extra {
		w.addValue(value)
	}
	w.addValue(s.TopSelf)
	w.addValue(s.RootFiber)
	w.addValue(s.currentException)
	w.addValue(s.regexpQuotedRegexp)
	w.addClass(s.pendingSuperBase)
	w.addForward(s.pendingEvalForward)
	for _, value := range s.constants {
		w.addValue(value)
	}
	for _, value := range s.globals {
		w.addValue(value)
	}
	for _, scope := range s.evalScopes {
		w.addEvalScope(scope)
	}
	for i := range s.frames {
		w.addFrame(&s.frames[i])
	}
	for _, class := range s.immediateSingletons {
		w.addClass(class)
	}
	w.addFiber(s.rootFiber)
	w.addMethod(s.arrayIndexBuiltin)
	w.addMethod(s.arraySetBuiltin)
	w.addMethod(s.stringPlusBuiltin)
	w.addMethod(s.objectEqBuiltin)
	return w.objects
}

func (w *objectWalk) addValue(value Value) {
	switch value.Kind() {
	case KindObject, KindString, KindSymbol, KindBigInt:
		if value.obj != nil {
			w.addObject(value.obj, value.Kind())
		}
	}
}

func (w *objectWalk) addObject(object *Object, kind Kind) {
	if object == nil {
		return
	}
	if _, seen := w.seenObjects[object]; seen {
		return
	}
	w.seenObjects[object] = struct{}{}
	w.objects = append(w.objects, liveObject{value: Value{kind: kind, obj: object}, object: object})
	if object.class != nil {
		w.addClass(object.class)
	}
	if object.singleton != nil {
		w.addClass(object.singleton)
	}
	for _, iv := range object.ivars {
		w.addValue(iv.value)
	}
	w.addData(object.data)
}

func (w *objectWalk) addClass(class *Class) {
	if class == nil {
		return
	}
	if _, seen := w.seenClasses[class]; seen {
		return
	}
	w.seenClasses[class] = struct{}{}
	w.addObject(class.object, KindObject)
	w.addClass(class.super)
	w.addClass(class.lexicalOuter)
	w.addClass(class.singletonOf)
	w.addClass(class.singleton)
	for _, included := range class.included {
		w.addClass(included)
	}
	for _, prepended := range class.prepended {
		w.addClass(prepended)
	}
	for _, subclass := range class.subclasses {
		w.addClass(subclass)
	}
	for _, value := range class.constants {
		w.addValue(value)
	}
	for _, value := range class.classVars {
		w.addValue(value)
	}
	if class.structKeywordInitSet {
		w.addValue(class.structKeywordInit)
	}
	if class.singletonOf != nil {
		w.addValue(class.singletonOwner)
	}
	for _, method := range class.methods {
		w.addMethod(method)
	}
	for _, method := range class.classMethods {
		w.addMethod(method)
	}
}

func (w *objectWalk) addMethod(method *method) {
	if method == nil {
		return
	}
	if _, seen := w.seenMethods[method]; seen {
		return
	}
	w.seenMethods[method] = struct{}{}
	w.addClass(method.owner)
	w.addClass(method.cref)
	w.addBlock(method.body)
}

func (w *objectWalk) addBlock(block *blockData) {
	if block == nil {
		return
	}
	w.addEnvironment(block.env)
	w.addValue(block.self)
	w.addClass(block.targetClass)
	w.addClass(block.owner)
	w.addClass(block.cref)
}

func (w *objectWalk) addEnvironment(env *environment) {
	if env == nil {
		return
	}
	if _, seen := w.seenEnvs[env]; seen {
		return
	}
	w.seenEnvs[env] = struct{}{}
	w.addEnvironment(env.parent)
	// Only named local slots are Ruby-visible roots. Registers past the
	// local-variable table are expression temporaries; walking them would
	// keep a loop's last temporary alive after the loop ends.
	limit := len(env.regs)
	if len(env.names) > 0 && len(env.names) < limit {
		limit = len(env.names)
	}
	for i := 0; i < limit; i++ {
		if len(env.names) > 0 && env.names[i] == "" {
			continue
		}
		w.addValue(env.regs[i])
	}
	w.addValue(env.block)
	for _, value := range env.extras {
		w.addValue(value)
	}
	for _, frame := range env.evalFrames {
		w.addEnvironment(frame)
	}
	w.addForward(env.evalForward)
}

func (w *objectWalk) addFrame(frame *callFrame) {
	if frame == nil {
		return
	}
	if _, seen := w.seenFrames[frame]; seen {
		return
	}
	w.seenFrames[frame] = struct{}{}
	w.addEnvironment(frame.env)
	w.addValue(frame.self)
	if frame.hasInlined {
		for i := 0; i < int(frame.inlineArgc); i++ {
			w.addValue(frame.inlineArgs[i])
		}
	} else {
		for _, value := range frame.args {
			w.addValue(value)
		}
	}
	if frame.env != nil && !emptyKeywordHash(frame.env.kw) {
		w.addValue(frame.env.kw)
	}
	w.addClass(frame.cref)
	w.addClass(frame.superBase)
	w.addClass(frame.targetClass)
	w.addClass(frame.owner)
	if frame.env != nil {
		w.addForward(frame.env.evalForward)
	}
}

func (w *objectWalk) addForward(forward *evalForward) {
	if forward == nil {
		return
	}
	for _, value := range forward.args {
		w.addValue(value)
	}
	if !emptyKeywordHash(forward.kw) {
		w.addValue(forward.kw)
	}
	w.addValue(forward.block)
	w.addEnvironment(forward.frameEnv)
}

func (w *objectWalk) addEvalScope(scope *evalScope) {
	if scope == nil {
		return
	}
	for _, value := range scope.initial {
		w.addValue(value)
	}
	for _, value := range scope.captured {
		w.addValue(value)
	}
}

func (w *objectWalk) addFiber(fiber *fiberData) {
	if fiber == nil {
		return
	}
	if _, seen := w.seenFibers[fiber]; seen {
		return
	}
	w.seenFibers[fiber] = struct{}{}
	w.addValue(fiber.block)
	w.addValue(fiber.self)
	w.addValue(fiber.storage)
	w.addValue(fiber.vm.currentException)
	w.addFiber(fiber.prev)
	for i := range fiber.vm.frames {
		w.addFrame(&fiber.vm.frames[i])
	}
	for _, scope := range fiber.vm.evalScopes {
		w.addEvalScope(scope)
	}
}

func (w *objectWalk) addHash(hash *hashData) {
	if hash == nil {
		return
	}
	for _, entry := range hash.entries {
		w.addValue(entry.key)
		w.addValue(entry.value)
	}
	w.addValue(hash.defaultValue)
	w.addValue(hash.defaultProc)
}

func emptyKeywordHash(value Value) bool {
	data, ok := hashDataOf(value)
	return ok && len(data.entries) == 0
}

func (w *objectWalk) addData(data any) {
	switch value := data.(type) {
	case *arrayData:
		for _, item := range value.values {
			w.addValue(item)
		}
	case *hashData:
		w.addHash(value)
	case *rangeData:
		w.addValue(value.low)
		w.addValue(value.high)
	case *exceptionData:
		w.addValue(value.backtraceValue)
		w.addValue(value.cause)
		w.addValue(value.name)
		w.addValue(value.receiver)
		w.addValue(value.args)
	case *complexData:
		w.addValue(value.real)
		w.addValue(value.imag)
	case *matchData:
		w.addValue(value.regexp)
	case *setData:
		w.addHash(value.entries)
	case *structData:
		for _, item := range value.values {
			w.addValue(item)
		}
	case *enumeratorData:
		w.addValue(value.receiver)
		for _, arg := range value.args {
			w.addValue(arg)
		}
		w.addValue(value.generator)
		w.addValue(value.result)
		if value.lazy != nil {
			for _, item := range value.lazy.pending {
				w.addValue(item)
			}
			w.addValue(value.lazy.feed)
		}
	case *yielderData:
		w.addValue(value.block)
	case *generatorData:
		w.addValue(value.block)
	case *blockData:
		w.addBlock(value)
	case *fiberData:
		w.addFiber(value)
	case *bindingData:
		w.addEnvironment(value.env)
		w.addValue(value.self)
		w.addClass(value.targetClass)
		w.addClass(value.cref)
		w.addClass(value.owner)
		for _, arg := range value.args {
			w.addValue(arg)
		}
		if !emptyKeywordHash(value.kw) {
			w.addValue(value.kw)
		}
		w.addValue(value.block)
	case *methodObjectData:
		w.addMethod(value.method)
		w.addValue(value.receiver)
		w.addClass(value.owner)
		w.addClass(value.superBase)
	case *signalData:
		if value.signal != nil {
			w.addValue(value.signal.value)
			w.addEnvironment(value.signal.target)
		}
	case *evalScope:
		w.addEvalScope(value)
	case *Class:
		w.addClass(value)
	}
}
