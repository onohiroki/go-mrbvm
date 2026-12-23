package mrbvm

import (
	"context"
	"math/big"
	"strings"
	"unsafe"
)

type stringData struct {
	// raw holds the value when no mutation buffer is active. buffer points
	// to pending appends so repeated String#<< grows amortised instead of
	// copying the whole string each time. Keeping the buffer behind a
	// pointer keeps stringData at 32 bytes for the common read-only string.
	// Use str/set/appendString/len rather than touching raw directly.
	raw    string
	buffer *[]byte
	// hash caches the FNV-1a hash of raw for hash-table lookups; zero means
	// it has not been computed since the last mutation.
	hash uint32
	// binary marks a string whose characters are bytes (String#b and
	// friends). The default UTF-8 reading decodes characters instead.
	binary bool
}

type arrayData struct {
	values []Value
}

type hashEntry struct {
	key   Value
	value Value
}

type hashData struct {
	entries      []hashEntry
	version      uint64
	defaultValue Value
	// index is an open-addressed table of entry indexes (-1 for empty),
	// used only for primitive keys. indexBuilt records how many entries it
	// describes so length-changing mutations can trigger a rebuild.
	index      []int32
	indexBuilt int
	// identity selects compare_by_identity semantics for object keys.
	identity    bool
	defaultProc Value
}

type hashKey struct {
	kind  Kind
	i     int64
	bits  uint64
	str   string
	hashv uint64
}

type rangeData struct {
	low       Value
	high      Value
	exclusive bool
}

// ivarEntry is one instance variable. Objects usually carry only a handful
// of ivars, so a small slice scanned linearly is cheaper to allocate and
// faster to read than a map.
type ivarEntry struct {
	name  string
	value Value
}

// Object is the base representation of a heap-allocated Ruby object.
type Object struct {
	class     *Class
	singleton *Class
	data      any
	ivars     []ivarEntry
	frozen    bool
}

// sameString compares strings, taking a pointer fast path for interned names.
func sameString(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return unsafe.StringData(a) == unsafe.StringData(b) || a == b
}

func (o *Object) ivar(name string) Value {
	for i := range o.ivars {
		if o.ivars[i].name == name {
			return o.ivars[i].value
		}
	}
	return Nil
}

// ivarCached is ivar with a one-slot index hint for the common case where all
// instances of a class lay out their ivars in the same order.
func (o *Object) ivarCached(name string, cache *int32) Value {
	if idx := int(*cache) - 1; idx >= 0 && idx < len(o.ivars) && o.ivars[idx].name == name {
		return o.ivars[idx].value
	}
	for i := range o.ivars {
		if o.ivars[i].name == name {
			*cache = int32(i + 1)
			return o.ivars[i].value
		}
	}
	return Nil
}

func (o *Object) ivarOk(name string) (Value, bool) {
	for i := range o.ivars {
		if o.ivars[i].name == name {
			return o.ivars[i].value, true
		}
	}
	return Nil, false
}

func (o *Object) hasIvar(name string) bool {
	for i := range o.ivars {
		if o.ivars[i].name == name {
			return true
		}
	}
	return false
}

func (o *Object) setIvar(name string, value Value) {
	for i := range o.ivars {
		if o.ivars[i].name == name {
			o.ivars[i].value = value
			return
		}
	}
	if o.ivars == nil {
		o.ivars = make([]ivarEntry, 0, 4)
	}
	o.ivars = append(o.ivars, ivarEntry{name: name, value: value})
}

func (o *Object) setIvarCached(name string, value Value, cache *int32) {
	if idx := int(*cache) - 1; idx >= 0 && idx < len(o.ivars) && o.ivars[idx].name == name {
		o.ivars[idx].value = value
		return
	}
	for i := range o.ivars {
		if o.ivars[i].name == name {
			*cache = int32(i + 1)
			o.ivars[i].value = value
			return
		}
	}
	if o.ivars == nil {
		o.ivars = make([]ivarEntry, 0, 4)
	}
	o.ivars = append(o.ivars, ivarEntry{name: name, value: value})
	*cache = int32(len(o.ivars))
}

// Inline ivar storage: the common case is an object with a small, fixed set
// of instance variables. Keeping the entries next to the Object avoids a
// separate allocation per object. The ivars slice points into the holder's
// inline array and grows onto the heap normally if more ivars are added.
type inlineObject1 struct {
	obj   Object
	ivars [1]ivarEntry
}

type inlineObject2 struct {
	obj   Object
	ivars [2]ivarEntry
}

type inlineObject3 struct {
	obj   Object
	ivars [3]ivarEntry
}

type inlineObject4 struct {
	obj   Object
	ivars [4]ivarEntry
}

// newPlainObject allocates an object with room for up to hint ivars inline.
func newPlainObject(class *Class, hint int) Value {
	if hint >= 1 && hint <= 4 {
		switch hint {
		case 1:
			h := &inlineObject1{obj: Object{class: class}}
			h.obj.ivars = h.ivars[:0]
			return ObjectValue(&h.obj)
		case 2:
			h := &inlineObject2{obj: Object{class: class}}
			h.obj.ivars = h.ivars[:0]
			return ObjectValue(&h.obj)
		case 3:
			h := &inlineObject3{obj: Object{class: class}}
			h.obj.ivars = h.ivars[:0]
			return ObjectValue(&h.obj)
		case 4:
			h := &inlineObject4{obj: Object{class: class}}
			h.obj.ivars = h.ivars[:0]
			return ObjectValue(&h.obj)
		}
	}
	return ObjectValue(&Object{class: class})
}

func (o *Object) deleteIvar(name string) (Value, bool) {
	for i := range o.ivars {
		if o.ivars[i].name == name {
			value := o.ivars[i].value
			last := len(o.ivars) - 1
			o.ivars[i] = o.ivars[last]
			o.ivars[last] = ivarEntry{}
			o.ivars = o.ivars[:last]
			return value, true
		}
	}
	return Nil, false
}

// Class is a minimal mruby class or module.
type Class struct {
	name                  string
	super                 *Class
	lexicalOuter          *Class
	methods               map[string]*method
	classMethods          map[string]*method
	constants             map[string]Value
	autoloads             map[string]string
	classVars             map[string]Value
	object                *Object
	singletonOf           *Class
	singletonOwner        Value
	singleton             *Class
	isModule              bool
	moduleFunction        bool
	defaultVisibility     string
	visibilityEscaped     bool
	bodyMethods           map[string]bool
	privateClassMethods   map[string]bool
	protectedClassMethods map[string]bool
	undefMethods          map[string]bool
	isSingleton           bool
	privateConstants      map[string]bool
	deprecatedConstants   map[string]bool
	included              []*Class
	prepended             []*Class
	subclasses            []*Class
	isStruct              bool
	isData                bool
	structMembers         []string
	structKeywordInit     Value
	structKeywordInitSet  bool
	temporaryName         bool
	permanentName         bool
	privateMethods        map[string]bool
	protectedMethods      map[string]bool
	state                 *State
	ancestorCache         []*Class
	ancestorGen           uint32
	// newKind caches how Class#new allocates and initializes instances of
	// this class. newKindGen ties it to the state's ancestry generation.
	newKind    uint8
	newKindGen uint32
	// initMethod caches the initialize method resolved for Class#new.
	initMethod     *method
	initGen        uint64
	initCacheValid bool
	// initIvarHint is the number of ivars the initialize body assigns, used
	// to size inline ivar storage.
	initIvarHint int
}

type method struct {
	notImplemented bool
	body           *blockData
	originalName   string
	owner          *Class
	cref           *Class
	name           string
	native         NativeFunc
	irep           *Irep
	program        *irepProgram
	builtin        bool
	// bodyVisibility is the visibility a class body had when it closed, for
	// a method defined in that body. Evaluated source inside the method
	// starts there.
	bodyVisibility    string
	hasBodyVisibility bool
	// fastKind classifies tiny irep bodies that can execute without
	// creating a call frame. Zero means "not analyzed yet".
	fastKind      uint8
	fastIvar      string
	fastIvarIndex int32
	fastValue     Value
	// fastInit describes a trivial initialize body that only moves
	// arguments into instance variables.
	fastInitKind  uint8
	fastInitReq   uint8
	fastInitIvars []fastInitIvar
}

type fastInitIvar struct {
	name string
	arg  uint8
}

const (
	methodFastUnknown uint8 = iota
	methodFastNone
	methodFastGetter
	methodFastSetter
	methodFastConstant
)

const (
	methodFastInitUnknown uint8 = iota
	methodFastInitNone
	methodFastInitReady
)

func newMethod(m method) *method {
	return &m
}

// NativeFunc is a Go function exposed as a Ruby method.
//
// The host API will grow a more ergonomic wrapper later; this is the minimal
// internal calling convention used by the VM.
type NativeFunc func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error)

type environment struct {
	parent      *environment
	regs        []Value
	block       Value
	kw          Value
	methodFrame bool
	// pinned marks an environment a Binding reaches. The frame pool must not
	// recycle it when its frame returns.
	pinned bool
	names  []string
	// evalForward is set on the frame environment of evaluated source so
	// that a block made by the string can still forward the caller's
	// arguments through a super.
	evalForward *evalForward
	// evalScope is the eval scope attached to this frame, if any. Storing
	// it here lets the frame cleanup run without a closure over locals.
	evalScope *evalScope
	// extras holds locals an eval added to a frame whose register file is
	// already full of temporaries. Writing them into regs would clobber a
	// temporary the caller is using.
	extras map[string]Value
	// evalFrames holds the frames earlier evals made from this scope. A proc
	// made by one of them must see the locals a later eval writes back.
	evalFrames []*environment
}

// blockVisibility records the method visibility in effect where a block was
// created. Storing it as an enum keeps blockData compact; the empty string
// semantics ("inherit at call time") map to blockVisibilityInherit.
type blockVisibility uint8

const (
	blockVisibilityInherit blockVisibility = iota
	blockVisibilityPublic
	blockVisibilityPrivate
	blockVisibilityProtected
)

func blockVisibilityOf(name string) blockVisibility {
	switch name {
	case "public":
		return blockVisibilityPublic
	case "private":
		return blockVisibilityPrivate
	case "protected":
		return blockVisibilityProtected
	default:
		return blockVisibilityInherit
	}
}

func (v blockVisibility) String() string {
	switch v {
	case blockVisibilityPublic:
		return "public"
	case blockVisibilityPrivate:
		return "private"
	case blockVisibilityProtected:
		return "protected"
	default:
		return ""
	}
}

type blockData struct {
	irep        *Irep
	program     *irepProgram
	env         *environment
	self        Value
	targetClass *Class
	owner       *Class
	cref        *Class
	mid         string
	strict      bool
	visibility  blockVisibility
}

// exceptionData is the payload of a Ruby exception object.
type exceptionData struct {
	message        string
	backtrace      []string
	backtraceValue Value
	cause          Value
	name           Value
	receiver       Value
	receiverSet    bool
	args           Value
}

type bigIntData struct {
	value *big.Int
}

// unwindKind identifies a non-local control-flow signal.
type unwindKind int

const (
	unwindException unwindKind = iota
	unwindReturn
	unwindBreak
	unwindJump
)

// unwindSignal travels through Go error returns while a rescue or ensure
// handler catches it. Carrying the signal as a value lets OP_EXCEPT and
// OP_RAISEIF reproduce mruby's mrb->exc based unwinding.
type unwindSignal struct {
	kind       unwindKind
	value      Value
	target     *environment
	jumpTarget int
}

func (e *unwindSignal) Error() string {
	switch e.kind {
	case unwindException:
		text := "unhandled exception: " + e.value.Inspect()
		if e.value.obj != nil {
			if data, ok := e.value.obj.data.(*exceptionData); ok {
				for _, line := range data.backtrace {
					text += "\n\tfrom " + line
				}
			}
		}
		return text
	case unwindReturn:
		return "return"
	case unwindBreak:
		return "break"
	default:
		return "jump"
	}
}

// signalData wraps a control-flow signal so it can live in a register while
// an ensure body runs.
type signalData struct {
	signal *unwindSignal
}

type enumeratorData struct {
	receiver  Value
	method    string
	args      []Value
	generator Value
	produce   func(ctx context.Context, yield func([]Value) (Value, error)) (Value, error)
	collect   func(ctx context.Context, yield func([]Value) (Value, error)) (Value, error)
	lazy      *enumeratorLazy
	result    Value
}

type enumeratorLazy struct {
	resume     chan enumeratorResume
	out        chan enumeratorOut
	parked     chan struct{}
	exited     chan struct{}
	started    bool
	done       bool
	pending    []Value
	hasPending bool
	feedSet    bool
	feed       Value
}

type enumeratorResume struct {
	values []Value
	cancel bool
}

type enumeratorOut struct {
	values []Value
	done   bool
	err    error
}

type yielderData struct {
	block Value
	fn    func(ctx context.Context, args []Value) (Value, error)
}

type generatorData struct {
	block Value
}

// nativeBlockData lets Go code act as a Ruby block. Enumerable uses it to
// pass a collector block to an arbitrary object's each method.
type nativeBlockData struct {
	fn       func(ctx context.Context, args []Value) (Value, error)
	fnFull   func(ctx context.Context, args []Value, kw Value, block Value) (Value, error)
	strict   bool
	arity    int
	hasArity bool
}

type inlineExceptionObject struct {
	obj  Object
	data exceptionData
}

func newException(class *Class, message string) Value {
	holder := &inlineExceptionObject{data: exceptionData{message: message, cause: Nil}}
	holder.obj.class = class
	holder.obj.data = &holder.data
	return ObjectValue(&holder.obj)
}

func exceptionMessage(v Value) string {
	if v.Kind() == KindObject && v.obj != nil {
		if data, ok := v.obj.data.(*exceptionData); ok {
			return data.message
		}
	}
	return v.ToS()
}

func signalValue(sig *unwindSignal) Value {
	return ObjectValue(&Object{data: &signalData{signal: sig}})
}

func asSignal(v Value) (*unwindSignal, bool) {
	if v.Kind() == KindObject && v.obj != nil {
		if data, ok := v.obj.data.(*signalData); ok {
			return data.signal, true
		}
	}
	return nil, false
}

func newClass(name string, super *Class) *Class {
	return &Class{
		name:          name,
		permanentName: name != "" && !strings.HasPrefix(name, "#<"),
		super:         super,
	}
}

func (c *Class) ensurePrivateMethods() map[string]bool {
	if c.privateMethods == nil {
		c.privateMethods = make(map[string]bool)
	}
	return c.privateMethods
}
func (c *Class) ensureProtectedMethods() map[string]bool {
	if c.protectedMethods == nil {
		c.protectedMethods = make(map[string]bool)
	}
	return c.protectedMethods
}
func (c *Class) ensurePrivateClassMethods() map[string]bool {
	if c.privateClassMethods == nil {
		c.privateClassMethods = make(map[string]bool)
	}
	return c.privateClassMethods
}
func (c *Class) ensureProtectedClassMethods() map[string]bool {
	if c.protectedClassMethods == nil {
		c.protectedClassMethods = make(map[string]bool)
	}
	return c.protectedClassMethods
}
func (c *Class) ensureUndefMethods() map[string]bool {
	if c.undefMethods == nil {
		c.undefMethods = make(map[string]bool)
	}
	return c.undefMethods
}
func (c *Class) ensurePrivateConstants() map[string]bool {
	if c.privateConstants == nil {
		c.privateConstants = make(map[string]bool)
	}
	return c.privateConstants
}
func (c *Class) ensureDeprecatedConstants() map[string]bool {
	if c.deprecatedConstants == nil {
		c.deprecatedConstants = make(map[string]bool)
	}
	return c.deprecatedConstants
}
func (c *Class) ensureBodyMethods() map[string]bool {
	if c.bodyMethods == nil {
		c.bodyMethods = make(map[string]bool)
	}
	return c.bodyMethods
}
func (c *Class) ensureAutoloads() map[string]string {
	if c.autoloads == nil {
		c.autoloads = make(map[string]string)
	}
	return c.autoloads
}
func (c *Class) ensureClassVars() map[string]Value {
	if c.classVars == nil {
		c.classVars = make(map[string]Value)
	}
	return c.classVars
}
func (c *Class) ensureConstants() map[string]Value {
	if c.constants == nil {
		c.constants = make(map[string]Value)
	}
	return c.constants
}
func (c *Class) ensureClassMethods() map[string]*method {
	if c.classMethods == nil {
		c.classMethods = make(map[string]*method)
	}
	return c.classMethods
}
func (c *Class) ensureMethods() map[string]*method {
	if c.methods == nil {
		c.methods = make(map[string]*method)
	}
	return c.methods
}

// classAncestors returns the method lookup order: prepended modules, the
// class itself, included modules (last included first), then the superclass.
func classAncestors(c *Class) []*Class {
	if c == nil {
		return nil
	}
	if c.state != nil {
		if cached := c.ancestorCache; cached != nil && c.ancestorGen == c.state.ancestryGeneration {
			return cached
		}
	}
	result := make([]*Class, 0, 8)
	path := make(map[*Class]bool)
	var visit func(*Class)
	visit = func(current *Class) {
		if current == nil || path[current] {
			return
		}
		path[current] = true
		defer delete(path, current)
		for i := len(current.prepended) - 1; i >= 0; i-- {
			visit(current.prepended[i])
		}
		result = append(result, current)
		for i := len(current.included) - 1; i >= 0; i-- {
			visit(current.included[i])
		}
		visit(current.super)
	}
	visit(c)
	if c.state != nil {
		c.ancestorCache = result
		c.ancestorGen = c.state.ancestryGeneration
	}
	return result
}

func (c *Class) noteDefinition(name string) {
	if c.state != nil {
		c.state.noteOperatorDefinition(name)
	}
}

func (c *Class) lookup(name string) (*method, bool) {
	for _, current := range classAncestors(c) {
		if current.undefMethods[name] {
			return nil, false
		}
		if m, ok := current.methods[name]; ok {
			return m, true
		}
	}
	return nil, false
}

func (c *Class) applyVisibility(name string) {
	if c.moduleFunction {
		if !c.privateMethods[name] {
			c.ensurePrivateMethods()[name] = true
			if c.state != nil {
				c.state.privateMethodCount++
				c.state.noteOperatorVisibility(name)
			}
		}
		if m, ok := c.methods[name]; ok {
			c.ensureClassMethods()[name] = m
		}
	}
	if c.defaultVisibility == "" || c.defaultVisibility == "public" {
		return
	}
	if c.defaultVisibility == "private" {
		if !c.privateMethods[name] {
			c.ensurePrivateMethods()[name] = true
			if c.state != nil {
				c.state.privateMethodCount++
				c.state.noteOperatorVisibility(name)
			}
		}
		return
	}
	if c.defaultVisibility == "protected" {
		if !c.protectedMethods[name] {
			c.ensureProtectedMethods()[name] = true
			if c.state != nil {
				c.state.protectedCount++
				c.state.noteOperatorVisibility(name)
			}
		}
	}
}

func (c *Class) allocNativeMethod(name string, fn NativeFunc) *method {
	if c.state != nil {
		return c.state.allocNativeMethod(c, name, fn)
	}
	return &method{owner: c, name: name, native: fn}
}

func (c *Class) allocIrepMethod(name string, irep *Irep) *method {
	if c.state != nil {
		return c.state.allocIrepMethod(c, name, irep)
	}
	return &method{owner: c, name: name, irep: irep}
}

func (c *Class) define(name string, fn NativeFunc) {
	if c.state != nil {
		c.state.methodGeneration++
	}
	if c.singletonOf != nil {
		c.singletonOf.ensureClassMethods()[name] = c.allocNativeMethod(name, fn)
		if c.defaultVisibility == "private" {
			if !c.singletonOf.privateClassMethods[name] && c.state != nil {
				c.state.classPrivateCount++
			}
			c.singletonOf.ensurePrivateClassMethods()[name] = true
		} else if c.defaultVisibility == "protected" {
			c.singletonOf.ensureProtectedClassMethods()[name] = true
		} else if c.defaultVisibility == "public" {
			delete(c.singletonOf.privateClassMethods, name)
			delete(c.singletonOf.protectedClassMethods, name)
		}
		c.noteDefinition(name)
		return
	}
	c.ensureMethods()[name] = c.allocNativeMethod(name, fn)
	delete(c.undefMethods, name)
	c.applyVisibility(name)
	c.noteDefinition(name)
}

func (c *Class) defineIrep(name string, irep *Irep) {
	if c.state != nil {
		c.state.methodGeneration++
	}
	if c.singletonOf != nil {
		c.singletonOf.ensureClassMethods()[name] = c.allocIrepMethod(name, irep)
		delete(c.singletonOf.undefMethods, name)
		if c.defaultVisibility == "private" {
			if !c.singletonOf.privateClassMethods[name] && c.state != nil {
				c.state.classPrivateCount++
			}
			c.singletonOf.ensurePrivateClassMethods()[name] = true
		} else if c.defaultVisibility == "protected" {
			c.singletonOf.ensureProtectedClassMethods()[name] = true
		} else if c.defaultVisibility == "public" {
			delete(c.singletonOf.privateClassMethods, name)
			delete(c.singletonOf.protectedClassMethods, name)
		}
		c.noteDefinition(name)
		return
	}
	m := c.allocIrepMethod(name, irep)
	c.ensureMethods()[name] = m
	delete(c.undefMethods, name)
	c.applyVisibility(name)
	if c.moduleFunction {
		c.ensureClassMethods()[name] = m
		if !c.privateMethods[name] {
			c.ensurePrivateMethods()[name] = true
			if c.state != nil {
				c.state.privateMethodCount++
				c.state.noteOperatorVisibility(name)
			}
		}
	}
	c.noteDefinition(name)
}

func (c *Class) defineClassIrep(name string, irep *Irep) {
	if c.state != nil {
		c.state.methodGeneration++
	}
	c.ensureClassMethods()[name] = c.allocIrepMethod(name, irep)
	delete(c.undefMethods, name)
	c.noteDefinition(name)
}

func (c *Class) lookupClassMethod(name string) (*method, bool) {
	for current := c; current != nil; current = current.super {
		if m, ok := current.classMethods[name]; ok {
			return m, true
		}
	}
	return nil, false
}

func (s *State) ensureClassObject(c *Class) *Object {
	if c.state == nil {
		c.state = s
	}
	if c.object == nil {
		c.object = &Object{class: s.ClassClass, data: c}
	}
	return c.object
}

func (s *State) classValue(c *Class) Value {
	return ObjectValue(s.ensureClassObject(c))
}

func (s *State) asClass(v Value) (*Class, bool) {
	if v.Kind() == KindObject && v.obj != nil {
		c, ok := v.obj.data.(*Class)
		return c, ok
	}
	return nil, false
}

func (s *State) classOf(v Value) *Class {
	if v.obj != nil && v.obj.singleton != nil {
		return v.obj.singleton
	}
	if v.kind == KindObject && v.obj != nil {
		if c, ok := v.obj.data.(*Class); ok && c.isModule {
			return s.ModuleClass
		}
		if v.obj.class != nil {
			return v.obj.class
		}
		switch v.obj.data.(type) {
		case *arrayData:
			return s.ArrayClass
		case *hashData:
			return s.HashClass
		case *rangeData:
			return s.RangeClass
		case *Class:
			return s.ClassClass
		case *blockData:
			return s.ProcClass
		case *setData:
			return s.SetClass
		case *structData:
			return s.StructClass
		case *enumeratorData:
			return s.EnumeratorClass
		case *timeData:
			return s.TimeClass
		case *fileData:
			return s.FileClass
		case *regexpData:
			return s.RegexpClass
		case *matchData:
			return s.MatchDataClass
		case *fiberData:
			return s.FiberClass
		}
	}
	switch v.kind {
	case KindNil:
		if singleton := s.immediateSingletons[KindNil]; singleton != nil {
			return singleton
		}
		return s.NilClass
	case KindTrue:
		if singleton := s.immediateSingletons[KindTrue]; singleton != nil {
			return singleton
		}
		return s.TrueClass
	case KindFalse:
		if singleton := s.immediateSingletons[KindFalse]; singleton != nil {
			return singleton
		}
		return s.FalseClass
	case KindInt, KindBigInt:
		return s.IntegerClass
	case KindFloat:
		return s.FloatClass
	case KindString, KindSymbol:
		if v.obj != nil && v.obj.class != nil {
			return v.obj.class
		}
		if v.kind == KindSymbol {
			return s.SymbolClass
		}
		return s.StringClass
	default:
		return s.ObjectClass
	}
}

// str returns the string payload, materialising any pending append buffer.
func (d *stringData) str() string {
	if d.buffer != nil {
		d.raw = string(*d.buffer)
		d.buffer = nil
	}
	return d.raw
}

// set replaces the string payload and drops any pending append buffer.
func (d *stringData) set(value string) {
	d.raw = value
	d.buffer = nil
	d.hash = 0
}

func (d *stringData) cachedHash() uint32 {
	if h := d.hash; h != 0 {
		return h
	}
	s := d.str()
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	if h == 0 {
		h = 1
	}
	d.hash = h
	return h
}

// appendString appends to the string, growing a byte buffer instead of
// copying the whole payload on every call.
func (d *stringData) appendString(value string) {
	if value == "" {
		return
	}
	d.hash = 0
	if d.buffer == nil {
		buffer := make([]byte, len(d.raw), len(d.raw)+len(value))
		copy(buffer, d.raw)
		d.raw = ""
		d.buffer = &buffer
	}
	*d.buffer = append(*d.buffer, value...)
}

// len returns the current byte length without materialising the buffer.
func (d *stringData) len() int {
	if d.buffer != nil {
		return len(*d.buffer)
	}
	return len(d.raw)
}
