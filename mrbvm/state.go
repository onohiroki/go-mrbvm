package mrbvm

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/onohiroki/go-mrbc/bytecode"
	"github.com/onohiroki/go-mrbvm/sandbox"
)

// Options controls VM construction.
// CompileOptions controls evaluator compilation.
type CompileOptions struct {
	FilePath     string
	LocalNames   []string
	LineOffset   int
	Eval         bool
	EvalInMethod bool
}

// CompileFunc compiles Ruby source for eval/load. The VM core does not link a
// compiler; embeddings inject one through Options.Compiler.
type CompileFunc func(ctx context.Context, source []byte, opts CompileOptions) (*Irep, error)

type Options struct {
	Compiler CompileFunc
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer

	// LoadMrblib loads a precompiled subset of mruby's Ruby-level core
	// library (10error, compar, enum, array, hash, string, range) at VM
	// creation. Native implementations stay authoritative where mrblib
	// defines the same method; in particular String#sub / gsub keep their
	// Regexp support.
	LoadMrblib bool

	// Policy is the capability allow-list exposed to embeddings.
	Policy *sandbox.Policy

	// SourceFS is the read-only filesystem used by load, require, and
	// require_relative. Nil selects the host filesystem.
	SourceFS SourceFS

	// AssetFS is consulted by File.read, File.exist?, and File.size before
	// the host filesystem. Bundled assets are application content and do not
	// require the FileRead capability; host access still does.
	AssetFS SourceFS

	// LoadPaths are searched by require after the current directory. They
	// are also what a bundle manifest records for an embedded program.
	LoadPaths []string

	// Execution limits. Zero means unlimited, except MaxDepth, where zero
	// selects the default depth.
	MaxInstructions uint64
	MaxDepth        int
	MaxTime         time.Duration
	MaxOutputBytes  int
	MaxArraySize    int
	MaxHashSize     int
	MaxStringSize   int
	MaxFibers       int
	MaxEnumerators  int

	// MaxMemory caps the estimated size of VM-reachable objects during each
	// Run or Execute. The baseline is the live VM root estimate at the start
	// of the call, so the limit is baseline + MaxMemory; the estimate is
	// sampled every 1024 instructions and covers VM-reachable objects (object
	// headers, ivars, strings, array/hash storage, and similar buffers). It
	// is not a Go heap limit and does not include memory allocated by host
	// code or objects retained only by host Values. Zero means unlimited.
	// Enabling it adds a full VM root walk on each sample.
	MaxMemory int64

	// Deterministic fixes Time.now, object_id values, and the default random
	// seed for reproducible execution. Clock overrides Time.now when set.
	Deterministic bool
	Clock         func() time.Time
}

// State is one mruby VM instance.
//
// A State is owned by a single goroutine. Do not call Run, Execute, Send, or
// Close concurrently on the same State; create one State per goroutine
// instead. Ruby Fibers and external Enumerators use internal goroutines, but
// the VM hands execution between them cooperatively, so only one goroutine
// touches the VM state at a time. A host function called from Ruby runs on
// whichever fiber goroutine invoked it and must not call the State from a
// goroutine it spawns.
//
// Values created by or stored in a State remain readable after Close, but
// operations on the State return ErrStateClosed. Calling Close is idempotent
// and must not overlap a running Run, Execute, or Send.
type State struct {
	BasicObjectClass       *Class
	ObjectClass            *Class
	ModuleClass            *Class
	KernelClass            *Class
	ClassClass             *Class
	NumericClass           *Class
	NilClass               *Class
	TrueClass              *Class
	FalseClass             *Class
	IntegerClass           *Class
	FloatClass             *Class
	StringClass            *Class
	SymbolClass            *Class
	ArrayClass             *Class
	HashClass              *Class
	RangeClass             *Class
	ProcClass              *Class
	RationalClass          *Class
	ComplexClass           *Class
	MathClass              *Class
	SetClass               *Class
	StructClass            *Class
	DataClass              *Class
	MethodClass            *Class
	UnboundMethodClass     *Class
	EnumerableClass        *Class
	EnumeratorClass        *Class
	ComparableClass        *Class
	GCClass                *Class
	ObjectSpaceModule      *Class
	RandomClass            *Class
	TimeClass              *Class
	JSONClass              *Class
	IOClass                *Class
	FileClass              *Class
	RegexpClass            *Class
	MatchDataClass         *Class
	regexpQuotedSet        bool
	regexpQuotedLiteral    string
	regexpQuotedRegexp     Value
	topLevelEnv            *environment
	pendingEvalForward     *evalForward
	BacktraceLocationClass *Class
	FiberClass             *Class
	BindingClass           *Class
	RootFiber              Value
	rootFiber              *fiberData
	fiberSwitchCh          chan fiberSwitchRequest
	fiberCBoundary         int
	compiler               CompileFunc
	sourceFS               SourceFS
	assetFS                SourceFS
	loadPaths              []string
	evalScopes             []*evalScope
	requiredFiles          map[string]bool

	ExceptionClass              *Class
	StandardErrorClass          *Class
	RuntimeErrorClass           *Class
	ArgumentErrorClass          *Class
	TypeErrorClass              *Class
	NameErrorClass              *Class
	NoMethodErrorClass          *Class
	ZeroDivisionErrorClass      *Class
	LocalJumpErrorClass         *Class
	NoMatchingPatternErrorClass *Class
	IndexErrorClass             *Class
	StopIterationClass          *Class
	KeyErrorClass               *Class
	NotImplementedErrorClass    *Class
	RangeErrorClass             *Class
	FloatDomainErrorClass       *Class
	FrozenErrorClass            *Class
	SecurityErrorClass          *Class
	IOErrorClass                *Class
	FiberErrorClass             *Class
	RegexpErrorClass            *Class
	ScriptErrorClass            *Class
	LoadErrorClass              *Class
	SyntaxErrorClass            *Class
	SystemStackErrorClass       *Class
	SystemCallErrorClass        *Class
	ErrnoModule                 *Class
	errnoClasses                map[int64]*Class
	ProcessModule               *Class
	ProcessStatusClass          *Class
	ProcessTmsClass             *Class

	TopSelf Value

	globals           map[string]Value
	pendingSuperStart int
	pendingSuperBase  *Class
	constants         map[string]Value
	stdin             io.Reader
	stdout            io.Writer
	stderr            io.Writer
	currentException  Value
	initErr           error

	arrayIndexBuiltin   *method
	arraySetBuiltin     *method
	hashIndexBuiltin    *method
	hashSetBuiltin      *method
	stringIndexBuiltin  *method
	stringSetBuiltin    *method
	indexBuiltinGen     uint64
	arrayIndexOK        bool
	hashIndexOK         bool
	stringIndexOK       bool
	arraySetOK          bool
	hashSetOK           bool
	stringSetOK         bool
	stringPlusClass     *Class
	stringPlusGen       uint64
	stringPlusOK        bool
	eqSeen              map[objectPair]bool
	immediateSingletons map[Kind]*Class
	// bopRedefined is set when Ruby code replaces one of the builtin
	// arithmetic or comparison operators. Specialized opcodes use it to
	// decide whether they may take their native fast path.
	bopRedefined bool

	frames               []callFrame
	callDepth            int
	programs             map[*Irep]*irepProgram
	symIntern            map[string]string
	methodChunks         [][]method
	stringPlusBuiltin    *method
	objectEqBuiltin      *method
	regFree              [][]Value
	argFree              [][]Value
	envFree              []*environment
	gcEnabled            bool
	gcGenerational       bool
	ancestryGeneration   uint32
	constantGeneration   uint64
	methodGeneration     uint64
	classNewMethodMethod *method
	indexOpCache         methodCacheEntry
	setIndexOpCache      methodCacheEntry

	policy             *sandbox.Policy
	maxInstructions    uint64
	maxDepth           int
	maxTime            time.Duration
	startTime          time.Time
	instructionCount   uint64
	limitsEnabled      bool
	privateMethodCount int
	// operatorVisibilityDirty is set when an operator method is made private or
	// protected so the SEND operator fast path falls back to visibility checks.
	operatorVisibilityDirty bool
	protectedCount          int
	classPrivateCount       int
	strictDepth             int
	definedKind             string
	definedSet              bool
	definedNil              bool
	maxArraySize            int
	maxHashSize             int
	maxStringSize           int
	maxOutputBytes          int
	maxFibers               int
	maxEnumerators          int
	maxMemory               int64
	memoryBase              int64
	resourceMu              sync.Mutex
	activeFibers            int
	activeEnumerators       int
	outputBudget            *outputBudget

	closeOnce     sync.Once
	stopOnce      sync.Once
	closed        chan struct{}
	fiberStop     chan struct{}
	wg            sync.WaitGroup
	shutdownMu    sync.Mutex
	filesMu       sync.Mutex
	openFiles     map[*os.File]struct{}
	panicMu       sync.Mutex
	panicErr      error
	deterministic bool
	clock         func() time.Time
	random        randState
	objectIDsMu   sync.Mutex
	objectIDs     map[*Object]int64
	nextObjectID  int64
	finalizers    map[int64]*finalizerEntry
	finalizing    bool
}

// methodChunkSize is the number of methods stored per arena chunk. Core
// classes define roughly 1600 methods, and fixed-size chunks keep pointers to
// methods stable without growing one slice repeatedly.
const methodChunkSize = 64

// allocNativeMethod stores a native method in a chunked arena owned by the
// state. Methods live for the whole state lifetime, so batching them avoids
// one allocation per core method during New.
func (s *State) allocNativeMethod(owner *Class, name string, fn NativeFunc) *method {
	m := method{owner: owner, name: name, native: fn}
	return s.appendArenaMethod(m)
}

func (s *State) allocIrepMethod(owner *Class, name string, irep *Irep) *method {
	m := method{owner: owner, name: name, irep: irep}
	return s.appendArenaMethod(m)
}

func (s *State) appendArenaMethod(m method) *method {
	if chunks := s.methodChunks; len(chunks) > 0 {
		last := chunks[len(chunks)-1]
		if len(last) < cap(last) {
			n := len(last)
			chunks[len(chunks)-1] = append(last, m)
			return &chunks[len(chunks)-1][n]
		}
	}
	block := make([]method, 1, methodChunkSize)
	block[0] = m
	s.methodChunks = append(s.methodChunks, block)
	return &block[0]
}

func (s *State) ensureConstants() map[string]Value {
	if s.constants == nil {
		s.constants = make(map[string]Value)
	}
	return s.constants
}

// New creates a VM state with the minimal core needed to execute VM-0
// bytecode.
func New(opts Options) *State {
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	s := &State{
		eqSeen:              make(map[objectPair]bool),
		immediateSingletons: make(map[Kind]*Class),
		globals:             make(map[string]Value),
		pendingSuperStart:   -1,
		constantGeneration:  1,
		constants:           make(map[string]Value),
		stdin:               stdin,
		stdout:              stdout,
		stderr:              stderr,

		policy:          opts.Policy,
		maxInstructions: opts.MaxInstructions,
		maxDepth:        opts.MaxDepth,
		maxTime:         opts.MaxTime,
		maxArraySize:    opts.MaxArraySize,
		maxHashSize:     opts.MaxHashSize,
		maxStringSize:   opts.MaxStringSize,
		maxOutputBytes:  opts.MaxOutputBytes,
		maxFibers:       opts.MaxFibers,
		maxEnumerators:  opts.MaxEnumerators,
		maxMemory:       opts.MaxMemory,
		startTime:       time.Now(),
		gcEnabled:       true,
		compiler:        opts.Compiler,
		sourceFS:        opts.SourceFS,
		assetFS:         opts.AssetFS,
		loadPaths:       append([]string(nil), opts.LoadPaths...),
		requiredFiles:   make(map[string]bool),
		closed:          make(chan struct{}),
		fiberStop:       make(chan struct{}),
		openFiles:       make(map[*os.File]struct{}),
		deterministic:   opts.Deterministic,
		clock:           opts.Clock,
		objectIDs:       make(map[*Object]int64),
		finalizers:      make(map[int64]*finalizerEntry),
	}
	if s.maxDepth == 0 {
		s.maxDepth = 200
	}
	s.globals["$LOAD_PATH"] = stringArrayValue(s.loadPaths)
	s.globals["$~"] = Nil
	s.programs = make(map[*Irep]*irepProgram)
	if opts.MaxOutputBytes > 0 {
		s.outputBudget = &outputBudget{remaining: opts.MaxOutputBytes}
		s.stdout = &limitWriter{writer: stdout, budget: s.outputBudget}
		s.stderr = &limitWriter{writer: stderr, budget: s.outputBudget}
	}
	s.limitsEnabled = s.maxInstructions > 0 || s.maxTime > 0 || s.outputBudget != nil || s.maxMemory > 0
	s.BasicObjectClass = newClass("BasicObject", nil)
	s.ObjectClass = newClass("Object", s.BasicObjectClass)
	s.KernelClass = newClass("Kernel", nil)
	s.KernelClass.isModule = true
	s.ModuleClass = newClass("Module", s.ObjectClass)
	s.ClassClass = newClass("Class", s.ModuleClass)
	s.ensureClassObject(s.KernelClass)
	s.ObjectClass.included = append(s.ObjectClass.included, s.KernelClass)
	s.ObjectClass.ensureConstants()["Kernel"] = s.classValue(s.KernelClass)
	s.ensureConstants()["Kernel"] = s.classValue(s.KernelClass)
	s.NumericClass = newClass("Numeric", s.ObjectClass)
	s.NilClass = newClass("NilClass", s.ObjectClass)
	s.TrueClass = newClass("TrueClass", s.ObjectClass)
	s.FalseClass = newClass("FalseClass", s.ObjectClass)
	s.IntegerClass = newClass("Integer", s.NumericClass)
	s.FloatClass = newClass("Float", s.NumericClass)
	s.StringClass = newClass("String", s.ObjectClass)
	s.SymbolClass = newClass("Symbol", s.ObjectClass)
	s.ArrayClass = newClass("Array", s.ObjectClass)
	s.HashClass = newClass("Hash", s.ObjectClass)
	s.RangeClass = newClass("Range", s.ObjectClass)
	s.RationalClass = newClass("Rational", s.NumericClass)
	s.ComplexClass = newClass("Complex", s.NumericClass)
	s.MathClass = newClass("Math", nil)
	s.SetClass = newClass("Set", s.ObjectClass)
	s.StructClass = newClass("Struct", s.ObjectClass)
	s.DataClass = newClass("Data", s.ObjectClass)
	s.MathClass.isModule = true
	s.ensureClassObject(s.MathClass)
	s.ProcClass = newClass("Proc", s.ObjectClass)
	s.MethodClass = newClass("Method", s.ObjectClass)
	s.UnboundMethodClass = newClass("UnboundMethod", s.ObjectClass)
	s.EnumerableClass = newClass("Enumerable", nil)
	s.EnumerableClass.isModule = true
	s.EnumeratorClass = newClass("Enumerator", s.ObjectClass)
	s.ComparableClass = newClass("Comparable", nil)
	s.ComparableClass.isModule = true
	s.GCClass = newClass("GC", nil)
	s.GCClass.isModule = true
	s.ObjectSpaceModule = newClass("ObjectSpace", nil)
	s.ObjectSpaceModule.isModule = true
	s.RandomClass = newClass("Random", s.ObjectClass)
	s.TimeClass = newClass("Time", s.ObjectClass)
	s.JSONClass = newClass("JSON", nil)
	s.JSONClass.isModule = true
	s.IOClass = newClass("IO", s.ObjectClass)
	s.FileClass = newClass("File", s.IOClass)
	s.RegexpClass = newClass("Regexp", s.ObjectClass)
	s.MatchDataClass = newClass("MatchData", s.ObjectClass)
	s.FiberClass = newClass("Fiber", s.ObjectClass)
	s.BindingClass = newClass("Binding", s.ObjectClass)
	s.ExceptionClass = newClass("Exception", s.ObjectClass)
	s.StandardErrorClass = newClass("StandardError", s.ExceptionClass)
	s.RuntimeErrorClass = newClass("RuntimeError", s.StandardErrorClass)
	s.ArgumentErrorClass = newClass("ArgumentError", s.StandardErrorClass)
	s.TypeErrorClass = newClass("TypeError", s.StandardErrorClass)
	s.NameErrorClass = newClass("NameError", s.StandardErrorClass)
	s.NoMethodErrorClass = newClass("NoMethodError", s.NameErrorClass)
	s.ZeroDivisionErrorClass = newClass("ZeroDivisionError", s.StandardErrorClass)
	s.LocalJumpErrorClass = newClass("LocalJumpError", s.StandardErrorClass)
	s.NoMatchingPatternErrorClass = newClass("NoMatchingPatternError", s.StandardErrorClass)
	s.IndexErrorClass = newClass("IndexError", s.StandardErrorClass)
	s.StopIterationClass = newClass("StopIteration", s.IndexErrorClass)
	s.KeyErrorClass = newClass("KeyError", s.IndexErrorClass)
	s.NotImplementedErrorClass = newClass("NotImplementedError", s.StandardErrorClass)
	s.RangeErrorClass = newClass("RangeError", s.StandardErrorClass)
	s.FloatDomainErrorClass = newClass("FloatDomainError", s.RangeErrorClass)
	s.FrozenErrorClass = newClass("FrozenError", s.RuntimeErrorClass)
	s.RegexpErrorClass = newClass("RegexpError", s.StandardErrorClass)
	s.SecurityErrorClass = newClass("SecurityError", s.StandardErrorClass)
	s.IOErrorClass = newClass("IOError", s.StandardErrorClass)
	s.FiberErrorClass = newClass("FiberError", s.StandardErrorClass)
	s.ScriptErrorClass = newClass("ScriptError", s.ExceptionClass)
	s.LoadErrorClass = newClass("LoadError", s.ScriptErrorClass)
	s.SyntaxErrorClass = newClass("SyntaxError", s.ScriptErrorClass)
	s.SystemStackErrorClass = newClass("SystemStackError", s.ExceptionClass)
	s.SystemCallErrorClass = newClass("SystemCallError", s.StandardErrorClass)
	s.ErrnoModule = newClass("Errno", nil)
	s.ErrnoModule.isModule = true
	s.ProcessModule = newClass("Process", nil)
	s.ProcessModule.isModule = true
	s.ProcessStatusClass = newClass("Process::Status", s.ObjectClass)
	s.errnoClasses = make(map[int64]*Class)

	for _, class := range []*Class{
		s.BasicObjectClass, s.ObjectClass, s.ModuleClass, s.ClassClass,
		s.NumericClass, s.NilClass,
		s.TrueClass, s.FalseClass, s.IntegerClass, s.FloatClass,
		s.StringClass, s.SymbolClass, s.ArrayClass, s.HashClass,
		s.RangeClass, s.ProcClass, s.EnumerableClass, s.EnumeratorClass,
		s.ComparableClass, s.GCClass, s.ObjectSpaceModule, s.RandomClass, s.TimeClass, s.JSONClass,
		s.IOClass, s.FileClass, s.RegexpClass, s.MatchDataClass, s.FiberClass,
		s.ExceptionClass, s.StandardErrorClass, s.RuntimeErrorClass,
		s.ArgumentErrorClass, s.TypeErrorClass, s.NameErrorClass,
		s.NoMethodErrorClass, s.ZeroDivisionErrorClass, s.LocalJumpErrorClass,
		s.NoMatchingPatternErrorClass,
		s.IndexErrorClass, s.StopIterationClass, s.KeyErrorClass,
		s.NotImplementedErrorClass, s.RangeErrorClass, s.FloatDomainErrorClass,
		s.FrozenErrorClass,
		s.SecurityErrorClass, s.IOErrorClass, s.FiberErrorClass,
		s.RegexpErrorClass, s.ScriptErrorClass, s.SyntaxErrorClass,
		s.SystemStackErrorClass, s.SystemCallErrorClass, s.ErrnoModule,
		s.ProcessModule, s.ProcessStatusClass,
	} {
		s.ensureClassObject(class)
	}
	// Pre-size method/constant tables for the core classes that install many
	// methods during state setup. Growing these maps step by step accounts
	// for a large share of New's allocations.
	type reserveEntry struct {
		class        *Class
		methods      int
		classMethods int
		constants    int
	}
	for _, entry := range []reserveEntry{
		{s.StringClass, 136, 0, 0},
		{s.ArrayClass, 134, 1, 0},
		{s.HashClass, 116, 1, 0},
		{s.SetClass, 104, 1, 0},
		{s.ObjectClass, 84, 4, 80},
		{s.ModuleClass, 72, 1, 0},
		{s.StructClass, 72, 2, 0},
		{s.RangeClass, 66, 0, 0},
		{s.EnumeratorClass, 65, 2, 4},
		{s.IntegerClass, 62, 2, 0},
		{s.EnumerableClass, 55, 0, 0},
		{s.TimeClass, 51, 6, 0},
		{s.ClassClass, 47, 0, 0},
		{s.FloatClass, 38, 0, 2},
		{s.RationalClass, 31, 1, 0},
		{s.ComplexClass, 28, 3, 0},
		{s.MatchDataClass, 26, 0, 0},
		{s.MethodClass, 23, 1, 0},
		{s.SymbolClass, 23, 0, 0},
		{s.ProcClass, 19, 2, 0},
		{s.RegexpClass, 19, 5, 7},
		{s.UnboundMethodClass, 17, 1, 0},
		{s.DataClass, 16, 1, 0},
		{s.KernelClass, 12, 27, 0},
		{s.MathClass, 0, 27, 3},
		{s.ObjectSpaceModule, 0, 7, 2},
		{s.GCClass, 0, 12, 0},
	} {
		if entry.class.methods == nil && entry.methods > 0 {
			entry.class.methods = make(map[string]*method, entry.methods)
		}
		if entry.class.classMethods == nil && entry.classMethods > 0 {
			entry.class.classMethods = make(map[string]*method, entry.classMethods)
		}
		if entry.class.constants == nil && entry.constants > 0 {
			entry.class.constants = make(map[string]Value, entry.constants)
		}
	}

	s.BasicObjectClass.define("__id__", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 || !kw.IsNil() {
			return Nil, argumentCountError(s, len(args), "0")
		}
		return IntValue(s.objectID(self)), nil
	})
	s.BasicObjectClass.define("__send__", s.objectSendMethod)
	s.ClassClass.define("new", s.classNewMethod)
	s.classNewMethodMethod, _ = s.ClassClass.lookup("new")
	s.ClassClass.define("allocate", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class")}
		}
		if class == s.MatchDataClass || s.classIsSubclass(class, s.MatchDataClass) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NoMethodErrorClass, "undefined method 'allocate' for Class")}
		}
		if s.classIsSubclass(class, s.StringClass) {
			return Value{kind: KindString, obj: &Object{class: class, data: &stringData{}}}, nil
		}
		if s.classIsSubclass(class, s.ArrayClass) {
			return ObjectValue(&Object{class: class, data: &arrayData{}}), nil
		}
		if s.classIsSubclass(class, s.HashClass) {
			return ObjectValue(&Object{class: class, data: &hashData{}}), nil
		}
		return ObjectValue(&Object{class: class}), nil
	})
	s.ClassClass.define("superclass", s.classSuperclassMethod)
	s.ModuleClass.define("name", s.classDisplayNameMethod)
	s.ClassClass.define("name", s.classNameMethod)
	s.ModuleClass.define("to_s", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return StringValue(self.ToS()), nil
		}
		text, err := s.classDisplayValue(ctx, class)
		if err != nil {
			return Nil, err
		}
		return StringValue(text), nil
	})
	s.ModuleClass.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return StringValue(self.Inspect()), nil
		}
		text, err := s.classDisplayValue(ctx, class)
		if err != nil {
			return Nil, err
		}
		return StringValue(text), nil
	})
	s.ModuleClass.define("autoload", s.moduleAutoloadMethod)
	s.ModuleClass.define("autoload?", s.moduleAutoloadQueryMethod)
	s.ClassClass.define("include", s.classIncludeMethod)
	s.ClassClass.define("include?", s.classIncludePredicateMethod)
	s.ClassClass.define("class_eval", s.classEvalMethod)
	s.ClassClass.define("module_eval", s.classEvalMethod)
	s.ClassClass.define("class_exec", s.classEvalMethod)
	s.ClassClass.define("alias_method", s.classAliasMethod)
	s.ClassClass.define("remove_method", s.classRemoveMethod)
	s.ClassClass.define("private", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 0 {
			if err := s.ensureMutable(self); err != nil {
				return Nil, err
			}
		}
		if class, ok := s.asClass(self); ok {
			if len(args) == 0 {
				class.defaultVisibility = "private"
				class.moduleFunction = false
			}
			for _, arg := range flattenNames(args) {
				if arg.Kind() != KindString && arg.Kind() != KindSymbol {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
				}
				name := arg.String()
				s.noteOperatorVisibility(name)
				if class.singletonOf != nil {
					if !class.singletonOf.privateClassMethods[name] {
						class.singletonOf.ensurePrivateClassMethods()[name] = true
						s.classPrivateCount++
					}
					continue
				}
				s.copyInheritedMethod(class, name)
				if !class.privateMethods[name] {
					class.ensurePrivateMethods()[name] = true
					s.privateMethodCount++
				}
				if class.protectedMethods[name] {
					delete(class.protectedMethods, name)
					if s.protectedCount > 0 {
						s.protectedCount--
					}
				}
			}
		}
		s.methodGeneration++
		return namesResult(args), nil
	})
	s.ClassClass.define("protected", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 0 {
			if err := s.ensureMutable(self); err != nil {
				return Nil, err
			}
		}
		if class, ok := s.asClass(self); ok {
			if len(args) == 0 {
				class.defaultVisibility = "protected"
				class.moduleFunction = false
			}
			for _, arg := range flattenNames(args) {
				if arg.Kind() != KindString && arg.Kind() != KindSymbol {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
				}
				name := arg.String()
				s.noteOperatorVisibility(name)
				if class.singletonOf != nil {
					class.singletonOf.ensureProtectedClassMethods()[name] = true
					delete(class.singletonOf.privateClassMethods, name)
					continue
				}
				s.copyInheritedMethod(class, name)
				if !class.protectedMethods[name] {
					class.ensureProtectedMethods()[name] = true
					s.protectedCount++
				}
				if class.privateMethods[name] {
					delete(class.privateMethods, name)
					if s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0 {
						s.privateMethodCount--
					}
				}
			}
		}
		s.methodGeneration++
		return namesResult(args), nil
	})
	s.ClassClass.define("public", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) > 0 {
			if err := s.ensureMutable(self); err != nil {
				return Nil, err
			}
		}
		if class, ok := s.asClass(self); ok {
			if len(args) == 0 {
				class.defaultVisibility = "public"
				class.moduleFunction = false
			}
			for _, arg := range flattenNames(args) {
				if arg.Kind() != KindString && arg.Kind() != KindSymbol {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
				}
				name := arg.String()
				if class.singletonOf != nil {
					if class.singletonOf.privateClassMethods[name] {
						delete(class.singletonOf.privateClassMethods, name)
						if s.classPrivateCount > 0 {
							s.classPrivateCount--
						}
					}
					delete(class.singletonOf.protectedClassMethods, name)
					continue
				}
				s.copyInheritedMethod(class, name)
				if class.privateMethods[name] {
					delete(class.privateMethods, name)
					if s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0 {
						s.privateMethodCount--
					}
				}
				if class.protectedMethods[name] {
					delete(class.protectedMethods, name)
					if s.protectedCount > 0 {
						s.protectedCount--
					}
				}
			}
		}
		s.methodGeneration++
		return namesResult(args), nil
	})
	s.ClassClass.define("module_function", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return Nil, nil
		}
		if len(args) == 0 {
			class.moduleFunction = true
			return Nil, nil
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
			}
			name := arg.String()
			m, ok := class.lookup(name)
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+name+"'")}
			}
			class.ensureClassMethods()[name] = m
			s.methodGeneration++
			s.noteOperatorVisibility(name)
			if !class.privateMethods[name] {
				class.ensurePrivateMethods()[name] = true
				s.privateMethodCount++
			}
		}
		return namesResult(args), nil
	})
	s.ClassClass.define("prepend", s.classPrependMethod)
	s.ClassClass.define("remove_const", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok || len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "remove_const expects one name")}
		}
		name := args[0].String()
		if !validConstSegment(name) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+name)}
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		value, found := class.constants[name]
		if !found {
			if _, pending := class.autoloads[name]; pending {
				delete(class.autoloads, name)
				return Nil, nil
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "constant "+name+" not defined")}
		}
		delete(class.constants, name)
		delete(class.privateConstants, name)
		delete(class.deprecatedConstants, name)
		delete(s.constants, name)
		s.constantGeneration++
		return value, nil
	})
	s.ClassClass.define("undef_method", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
			}
			name := arg.String()
			if _, found := class.lookup(name); !found {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+name+"'")}
			}
			delete(class.methods, name)
			class.ensureUndefMethods()[name] = true
			s.methodGeneration++
		}
		return self, nil
	})

	s.ClassClass.define("private_class_method", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
			}
			name := arg.String()
			_, classFound := class.lookupClassMethod(name)
			if !classFound {
				_, classFound = s.classOf(s.classValue(class)).lookup(name)
			}
			if !classFound {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+name+"' for class")}
			}
			if !class.privateClassMethods[name] {
				class.ensurePrivateClassMethods()[name] = true
				s.classPrivateCount++
			}
		}
		s.methodGeneration++
		return self, nil
	})
	s.ClassClass.define("public_class_method", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
			}
			name := arg.String()
			_, classFound := class.lookupClassMethod(name)
			if !classFound {
				_, classFound = s.classOf(s.classValue(class)).lookup(name)
			}
			if !classFound {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+name+"' for class")}
			}
			if class.privateClassMethods[name] {
				delete(class.privateClassMethods, name)
				if s.classPrivateCount > 0 {
					s.classPrivateCount--
				}
			}
		}
		s.methodGeneration++
		return self, nil
	})

	s.ClassClass.define("define_method", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok || len(args) < 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "define_method expects a name")}
		}
		name := args[0].String()
		var body Value = block
		if len(args) > 1 {
			body = args[1]
		}
		if len(args) > 1 {
			if body.Kind() != KindObject || body.obj == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "wrong argument type (expected Proc)")}
			}
			if _, ok := body.obj.data.(*blockData); !ok {
				if _, ok := body.obj.data.(*methodObjectData); !ok {
					if _, ok := body.obj.data.(*nativeBlockData); !ok {
						return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "wrong argument type (expected Proc)")}
					}
				}
			}
		} else if body.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no block given")}
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		if _, ok := body.obj.data.(*methodObjectData); ok {
			copied, err := s.methodFromBody(body, class, name)
			if err != nil {
				return Nil, err
			}
			s.methodGeneration++
			if class.singletonOf != nil {
				class.singletonOf.ensureClassMethods()[name] = copied
				if class.defaultVisibility == "private" {
					class.singletonOf.ensurePrivateClassMethods()[name] = true
				} else if class.defaultVisibility == "protected" {
					class.singletonOf.ensureProtectedClassMethods()[name] = true
				}
			} else {
				class.ensureMethods()[name] = copied
				delete(class.undefMethods, name)
				class.applyVisibility(name)
			}
			if err := s.notifyMethodDefinition(ctx, class, name); err != nil {
				return Nil, err
			}
			return SymbolValue(name), nil
		}
		if data, ok := body.obj.data.(*blockData); ok {
			copyData := *data
			copyData.mid = name
			methodValue := &method{owner: class, name: name, irep: data.irep, body: &copyData}
			s.methodGeneration++
			if class.singletonOf != nil {
				class.singletonOf.ensureClassMethods()[name] = methodValue
				if class.defaultVisibility == "private" {
					class.singletonOf.ensurePrivateClassMethods()[name] = true
				} else if class.defaultVisibility == "protected" {
					class.singletonOf.ensureProtectedClassMethods()[name] = true
				}
			} else {
				class.ensureMethods()[name] = methodValue
				delete(class.undefMethods, name)
				class.applyVisibility(name)
			}
		} else {
			class.define(name, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
				return s.callBlockWithSelfAndBlock(ctx, body, self, args, kw, block)
			})
		}
		if err := s.notifyMethodDefinition(ctx, class, name); err != nil {
			return Nil, err
		}
		return SymbolValue(name), nil
	})
	s.ClassClass.define("private_constant", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
			}
			name := arg.String()
			if !validConstSegment(name) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+name)}
			}
			if _, found := class.constants[name]; !found {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "constant "+name+" not defined")}
			}
			class.ensurePrivateConstants()[name] = true
		}
		return self, nil
	})
	s.ClassClass.define("public_constant", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
			}
			name := arg.String()
			if _, found := class.constants[name]; !found {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "constant "+name+" not defined")}
			}
			delete(class.privateConstants, name)
		}
		return self, nil
	})
	s.ClassClass.define("deprecate_constant", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return self, nil
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		for _, arg := range flattenNames(args) {
			if arg.Kind() != KindString && arg.Kind() != KindSymbol {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
			}
			name := arg.String()
			if _, found := class.constants[name]; !found {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "constant "+name+" not defined")}
			}
			class.ensureDeprecatedConstants()[name] = true
		}
		return self, nil
	})
	s.ClassClass.define("append_features", s.classAppendFeaturesMethod)
	s.ClassClass.define("prepend_features", s.classPrependFeaturesMethod)
	s.ClassClass.define("extend_object", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		module, ok := s.asClass(self)
		if !ok || len(args) != 1 || args[0].obj == nil {
			return args[0], nil
		}
		target := args[0]
		var methodMap map[string]*method
		var constantScope *Class
		if class, ok := s.asClass(target); ok {
			s.ensureSingletonOfClass(class)
			methodMap = class.ensureClassMethods()
			constantScope = class.singleton
		} else {
			if target.obj.singleton == nil {
				original := s.classOf(target)
				target.obj.singleton = newClass("#<Class:"+original.name+">", original)
				target.obj.singleton.isSingleton = true
				s.ensureClassObject(target.obj.singleton)
			}
			methodMap = target.obj.singleton.ensureMethods()
			constantScope = target.obj.singleton
		}
		for name, m := range module.methods {
			if _, exists := methodMap[name]; !exists {
				methodMap[name] = m
			}
		}
		found := false
		for _, included := range constantScope.included {
			if included == module {
				found = true
				break
			}
		}
		if !found {
			constantScope.included = append(constantScope.included, module)
			s.ancestryGeneration++
			s.methodGeneration++
		}
		return target, nil
	})
	s.ClassClass.define("extended", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.ClassClass.define("inherited", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.ClassClass.define("included", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.ClassClass.define("prepended", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.ClassClass.define("===", s.classCaseEqMethod)
	s.ClassClass.define("attr_reader", s.classAttrReaderMethod)
	s.ClassClass.define("attr", s.classAttrReaderMethod)
	s.ClassClass.define("attr_writer", s.classAttrWriterMethod)
	s.ClassClass.define("attr_accessor", s.classAttrAccessorMethod)
	s.ClassClass.define("const_defined?", s.classConstDefinedMethod)
	s.ClassClass.define("method_defined?", s.classMethodDefinedMethod)
	s.ModuleClass.define("__define_notimplement__", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class")}
		}
		for _, arg := range args {
			name := arg.String()
			fn := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NotImplementedErrorClass, name+"() function is unimplemented on this machine")}
			}
			instance := &method{owner: class, name: name, native: fn, notImplemented: true}
			class.ensureMethods()[name] = instance
			class.ensureClassMethods()[name] = &method{owner: class, name: name, native: fn, notImplemented: true}
			s.methodGeneration++
		}
		return Nil, nil
	})
	s.ClassClass.define("const_get", s.classConstGetMethod)
	s.ClassClass.define("const_set", s.classConstSetMethod)
	s.ClassClass.define("ancestors", s.classAncestorsMethod)
	s.ObjectClass.define("class", s.objectClassMethod)
	s.ObjectClass.define("singleton_class", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if class, ok := s.asClass(self); ok {
			return s.classValue(s.ensureSingletonOfClass(class)), nil
		}
		if self.obj == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't define singleton")}
		}
		if self.obj.singleton == nil {
			original := s.classOf(self)
			self.obj.singleton = newClass("#<Class:"+original.name+">", original)
			self.obj.singleton.isSingleton = true
			s.ensureClassObject(self.obj.singleton)
		}
		if self.obj.frozen && self.obj.singleton.object != nil {
			self.obj.singleton.object.frozen = true
		}
		return s.classValue(self.obj.singleton), nil
	})
	s.ObjectClass.define("extend", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		switch self.Kind() {
		case KindNil, KindTrue, KindFalse, KindInt, KindFloat, KindSymbol, KindBigInt:
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't define singleton")}
		}
		if self.obj == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't define singleton")}
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		for _, arg := range args {
			if _, ok := s.asClass(arg); !ok {
				continue
			}
			if _, err := s.call(ctx, arg, "extend_object", []Value{self}, Nil, Nil); err != nil {
				return Nil, err
			}
			if _, err := s.call(ctx, arg, "extended", []Value{self}, Nil, Nil); err != nil {
				return Nil, err
			}
		}
		return self, nil
	})
	s.ObjectClass.define("freeze", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			self.obj.frozen = true
			if self.obj.singleton != nil && self.obj.singleton.object != nil {
				self.obj.singleton.object.frozen = true
			}
			if class, ok := self.obj.data.(*Class); ok {
				if class.object != nil {
					class.object.frozen = true
				}
			}
		}
		return self, nil
	})
	s.ObjectClass.define("frozen?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		switch self.Kind() {
		case KindNil, KindTrue, KindFalse, KindInt, KindFloat, KindSymbol, KindBigInt:
			return True, nil
		}
		return BoolValue(self.obj != nil && self.obj.frozen), nil
	})
	s.ObjectClass.define("iterator?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		for i := len(s.frames) - 1; i >= 0; i-- {
			env := s.frames[i].env
			for ; env != nil; env = env.parent {
				if !env.block.IsNil() {
					return True, nil
				}
			}
			break
		}
		return False, nil
	})
	s.ObjectClass.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return Nil, nil
	})
	if !s.ObjectClass.privateMethods["initialize"] {
		s.ObjectClass.ensurePrivateMethods()["initialize"] = true
		s.privateMethodCount++
	}
	s.ObjectClass.define("respond_to_missing?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return False, nil
	})
	if !s.ObjectClass.privateMethods["respond_to_missing?"] {
		s.ObjectClass.ensurePrivateMethods()["respond_to_missing?"] = true
		s.privateMethodCount++
	}

	for name, class := range map[string]*Class{
		"BasicObject": s.BasicObjectClass, "Object": s.ObjectClass,
		"Module": s.ModuleClass, "Class": s.ClassClass,
		"Numeric":  s.NumericClass,
		"NilClass": s.NilClass, "TrueClass": s.TrueClass, "FalseClass": s.FalseClass,
		"Integer": s.IntegerClass,
		"Float":   s.FloatClass, "String": s.StringClass, "Symbol": s.SymbolClass,
		"Array": s.ArrayClass, "Hash": s.HashClass, "Range": s.RangeClass,
		"Rational": s.RationalClass, "Complex": s.ComplexClass, "Math": s.MathClass, "Set": s.SetClass, "Struct": s.StructClass, "Data": s.DataClass, "Proc": s.ProcClass, "Method": s.MethodClass, "UnboundMethod": s.UnboundMethodClass, "Enumerable": s.EnumerableClass,
		"Enumerator":  s.EnumeratorClass,
		"Comparable":  s.ComparableClass,
		"GC":          s.GCClass,
		"ObjectSpace": s.ObjectSpaceModule,
		"Random":      s.RandomClass,
		"Time":        s.TimeClass,
		"JSON":        s.JSONClass,
		"IO":          s.IOClass,
		"File":        s.FileClass,
		"Regexp":      s.RegexpClass,
		"MatchData":   s.MatchDataClass,
		"Fiber":       s.FiberClass, "Binding": s.BindingClass,
		"Exception":     s.ExceptionClass,
		"StandardError": s.StandardErrorClass, "RuntimeError": s.RuntimeErrorClass,
		"ArgumentError": s.ArgumentErrorClass, "TypeError": s.TypeErrorClass,
		"NameError": s.NameErrorClass, "NoMethodError": s.NoMethodErrorClass,
		"ZeroDivisionError":      s.ZeroDivisionErrorClass,
		"LocalJumpError":         s.LocalJumpErrorClass,
		"NoMatchingPatternError": s.NoMatchingPatternErrorClass,
		"IndexError":             s.IndexErrorClass,
		"StopIteration":          s.StopIterationClass,
		"KeyError":               s.KeyErrorClass,
		"NotImplementedError":    s.NotImplementedErrorClass,
		"RangeError":             s.RangeErrorClass,
		"FloatDomainError":       s.FloatDomainErrorClass,
		"FrozenError":            s.FrozenErrorClass,
		"SecurityError":          s.SecurityErrorClass,
		"IOError":                s.IOErrorClass,
		"FiberError":             s.FiberErrorClass,
		"RegexpError":            s.RegexpErrorClass,
		"ScriptError":            s.ScriptErrorClass,
		"LoadError":              s.LoadErrorClass,
		"SyntaxError":            s.SyntaxErrorClass,
		"SystemStackError":       s.SystemStackErrorClass,
		"SystemCallError":        s.SystemCallErrorClass,
		"Errno":                  s.ErrnoModule,
		"Process":                s.ProcessModule,
	} {
		value := s.classValue(class)
		s.ensureConstants()[name] = value
		s.ObjectClass.ensureConstants()[name] = value
	}

	s.FloatClass.ensureConstants()["INFINITY"] = FloatValue(math.Inf(1))
	s.FloatClass.ensureConstants()["NAN"] = FloatValue(math.NaN())
	s.ensureConstants()["RUBY_VERSION"] = frozenString("4.1")
	s.ensureConstants()["RUBY_ENGINE_VERSION"] = frozenString("4.1.1")
	s.ensureConstants()["MRUBY_VERSION"] = frozenString("4.1.1")
	s.ensureConstants()["MRUBY_RELEASE_NO"] = IntValue(40101)
	s.ensureConstants()["MRUBY_RELEASE_DATE"] = frozenString("2026-12-10")
	s.ensureConstants()["MRUBY_REVISION"] = frozenString("HEAD")
	s.ensureConstants()["MRUBY_PLATFORM"] = frozenString(runtime.GOARCH + "-" + runtime.GOOS)
	s.ensureConstants()["MRUBY_DESCRIPTION"] = frozenString("mruby 4.1.1 (2026-12-10)")
	s.ensureConstants()["MRUBY_COPYRIGHT"] = frozenString("mruby - Copyright (c) 2010-2026 mruby developers")
	s.TopSelf = ObjectValue(&Object{class: s.ObjectClass})
	s.ObjectClass.define("puts", s.kernelPuts)
	s.ObjectClass.define("print", s.kernelPrint)
	s.ObjectClass.define("p", s.kernelP)
	s.ObjectClass.define("raise", s.kernelRaise)
	s.ObjectClass.define("fail", s.kernelRaise)
	s.ExceptionClass.ensureClassMethods()["exception"] = &method{owner: s.ExceptionClass, name: "exception", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			class = s.ExceptionClass
		}
		message := ""
		if len(args) > 0 {
			message = args[0].ToS()
		}
		return newException(class, message), nil
	}}
	s.ExceptionClass.define("exception", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) == 0 || (len(args) == 1 && args[0].obj == self.obj) {
			return self, nil
		}
		message := exceptionMessage(self)
		if len(args) > 0 && !args[0].IsNil() {
			message = args[0].ToS()
		}
		return newException(s.classOf(self), message), nil
	})
	s.ExceptionClass.define("message", s.exceptionMessageMethod)
	s.ExceptionClass.define("to_s", s.exceptionMessageMethod)
	s.ExceptionClass.define("inspect", s.exceptionInspectMethod)
	s.ExceptionClass.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				if len(args) > 0 {
					data.message = args[0].ToS()
				}
				return self, nil
			}
		}
		return self, nil
	})
	s.ExceptionClass.define("set_backtrace", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil && len(args) > 0 {
			if data, ok := self.obj.data.(*exceptionData); ok {
				data.backtrace = nil
				data.backtraceValue = Nil
				if array, ok := args[0].obj.data.(*arrayData); ok {
					for _, item := range array.values {
						data.backtrace = append(data.backtrace, item.ToS())
					}
				}
			}
		}
		return args[0], nil
	})
	s.ExceptionClass.define("full_message", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		text := self.Inspect()
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok && len(data.backtrace) > 0 {
				for _, line := range data.backtrace {
					text += "\n\tfrom " + line
				}
			}
		}
		return StringValue(text), nil
	})
	s.ExceptionClass.define("backtrace", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				if data.backtraceValue.obj == nil {
					values := make([]Value, len(data.backtrace))
					for i, line := range data.backtrace {
						values[i] = StringValue(line)
					}
					data.backtraceValue = ArrayValue(values)
				}
				return data.backtraceValue, nil
			}
		}
		return ArrayValue(nil), nil
	})
	s.NameErrorClass.define("name", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				return data.name, nil
			}
		}
		return Nil, nil
	})
	s.NameErrorClass.define("receiver", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				if data.receiverSet {
					return data.receiver, nil
				}
			}
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no receiver is available")}
	})
	s.NoMethodErrorClass.define("args", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				return data.args, nil
			}
		}
		return Nil, nil
	})
	s.ExceptionClass.define("cause", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj != nil {
			if data, ok := self.obj.data.(*exceptionData); ok {
				return data.cause, nil
			}
		}
		return Nil, nil
	})

	s.ArrayClass.define("[]", s.arrayIndexMethod)
	s.arrayIndexBuiltin = s.ArrayClass.methods["[]"]
	s.ArrayClass.define("+", s.arrayPlusMethod)
	s.ArrayClass.define("*", s.arrayRepeatMethod)
	s.ArrayClass.ensureClassMethods()["[]"] = &method{owner: s.ArrayClass, name: "[]", native: s.arrayClassBracketMethod}
	s.ArrayClass.define("length", s.arrayLengthMethod)
	s.ArrayClass.define("size", s.arrayLengthMethod)
	s.ArrayClass.define("to_a", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.HashClass.define("[]", s.hashIndexMethod)
	s.HashClass.define("length", s.hashLengthMethod)
	s.HashClass.define("size", s.hashLengthMethod)
	s.HashClass.define("deconstruct_keys", s.hashDeconstructKeysMethod)
	s.HashClass.define("__pat_values", s.hashPatValuesMethod)
	s.HashClass.define("__except", s.hashExceptMethod)
	s.RangeClass.define("to_a", s.rangeToAMethod)
	s.RangeClass.define("===", s.rangeCaseEqMethod)
	s.RangeClass.define("include?", s.rangeCaseEqMethod)
	s.RangeClass.define("member?", s.rangeCaseEqMethod)
	s.RangeClass.define("each", s.rangeEachMethod)
	s.StringClass.define("length", s.stringLengthMethod)
	s.StringClass.define("size", s.stringLengthMethod)
	s.StringClass.define("upcase", s.stringUpcaseMethod)
	s.StringClass.define("downcase", s.stringDowncaseMethod)
	s.ArrayClass.define("each", s.arrayEachMethod)
	s.ArrayClass.define("deconstruct", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return self, nil
	})
	s.ArrayClass.define("map", s.arrayMapMethod)
	s.ArrayClass.define("sort", s.arraySortMethod)
	s.ArrayClass.define("sort!", s.arraySortBangMethod)
	s.ArrayClass.define("__case_eqq", s.arrayCaseEqMethod)
	s.ArrayClass.define("__svalue", s.arraySValueMethod)
	s.ArrayClass.define("__svalue_eq", s.arraySValueEqMethod)
	s.ArrayClass.define("<<", s.arrayPushMethod)
	s.ArrayClass.define("push", s.arrayPushMethod)
	s.ArrayClass.define("[]=", s.arraySetMethod)
	s.arraySetBuiltin = s.ArrayClass.ensureMethods()["[]="]
	s.HashClass.define("[]=", s.hashSetMethod)
	s.ProcClass.define("call", s.procCallMethod)
	s.ProcClass.ensureClassMethods()["new"] = &method{owner: s.ProcClass, name: "new", native: s.kernelProcMethod}
	s.ObjectClass.define("respond_to?", s.objectRespondToMethod)
	s.ObjectClass.define("dup", s.objectDupMethod)
	s.ObjectClass.define("nil?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return BoolValue(self.IsNil()), nil
	})
	s.ObjectClass.define("block_given?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		for i := len(s.frames) - 1; i >= 0; i-- {
			frame := &s.frames[i]
			for env := frame.env; env != nil; env = env.parent {
				if !env.block.IsNil() {
					return True, nil
				}
			}
			break
		}
		return False, nil
	})
	s.ObjectClass.define("instance_variables", s.objectInstanceVariablesMethod)
	s.ObjectClass.define("instance_variable_get", s.objectInstanceVariableGetMethod)
	s.ObjectClass.define("instance_variable_set", s.objectInstanceVariableSetMethod)
	s.ObjectClass.define("remove_instance_variable", s.objectRemoveInstanceVariableMethod)
	s.ObjectClass.define("__iv_set_hidden", s.objectIVSetHiddenMethod)
	s.ObjectClass.define("instance_variable_defined?", s.objectInstanceVariableDefinedMethod)
	s.ObjectClass.define("methods", s.objectMethodsMethod)
	s.ObjectClass.define("public_methods", s.objectMethodsMethod)
	s.ObjectClass.define("private_methods", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return ArrayValue(nil), nil
	})
	s.ObjectClass.define("clone", s.objectCloneMethod)
	s.ObjectClass.define("__ENCODING__", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return StringValue("UTF-8"), nil
	})
	s.ObjectClass.define("proc", s.kernelProcMethod)
	s.ObjectClass.define("lambda", s.kernelLambdaMethod)

	s.installEnumerableLibrary()
	s.installEnumeratorLibrary()
	s.installComparableLibrary()
	includeModule(s.NumericClass, s.ComparableClass)
	includeModule(s.StringClass, s.ComparableClass)
	includeModule(s.EnumeratorClass, s.EnumerableClass)
	for _, class := range []*Class{s.ArrayClass, s.HashClass, s.RangeClass} {
		includeModule(class, s.EnumerableClass)
	}
	s.installImmediateLibrary()
	s.installCoreLibrary()
	s.installTimeClass()
	s.installEnvLibrary()
	s.installSignalLibrary()
	s.installErrnoLibrary()
	s.installProcessLibrary()
	s.installJSONModule()
	s.installGCLibrary()
	s.installObjectSpaceLibrary()
	s.installWeakMapLibrary()
	s.installRandomLibrary()
	s.installIOLibrary()
	s.installFileLibrary()
	s.installRegexpClass()
	s.installMatchDataClass()
	s.installStringRegexpLibrary()
	s.installStringBitopsLibrary()
	s.installFiberClass()
	s.installFiberStorage()
	s.installEvalLibrary()
	s.installNumericOperatorMethods()
	s.installMetaprogLibrary()
	s.installDefinedHelpers()
	s.installBacktraceLibrary()
	s.installKernelModuleFunctions()
	s.installMethodClasses()
	s.installRationalLibrary()
	s.installComplexLibrary()
	s.installMathLibrary()
	s.installSetLibrary()
	s.installStructLibrary()
	s.installDataLibrary()
	s.installDataInstanceMethods()
	s.installModuleExtensionLibrary()
	s.markBuiltinOperatorMethods()
	s.bopRedefined = false
	s.operatorVisibilityDirty = false
	s.stringPlusBuiltin = s.StringClass.methods["+"]
	s.objectEqBuiltin = s.ObjectClass.methods["=="]
	for name, m := range s.ClassClass.methods {
		if name == "new" {
			continue
		}
		if _, ok := s.ModuleClass.methods[name]; !ok {
			s.ModuleClass.ensureMethods()[name] = m
		}
	}
	rootData := &fiberData{ch: make(chan fiberEvent), status: fiberRunning, storage: makeHashValue(nil)}
	s.RootFiber = ObjectValue(&Object{class: s.FiberClass, data: rootData})
	rootData.self = s.RootFiber
	s.rootFiber = rootData
	s.fiberSwitchCh = make(chan fiberSwitchRequest)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if panicValue := recover(); panicValue != nil {
				s.recordPanic(panicValue)
			}
		}()
		s.fiberScheduler()
	}()
	if opts.LoadMrblib {
		irep, err := mrblibIrep()
		if err == nil {
			_, err = s.Execute(context.Background(), irep)
		}
		if err == nil {
			// mrblib's string.rb redefines sub/gsub/sub!/gsub! for String
			// patterns only. Restore the regexp-aware natives so Regexp
			// patterns keep working with LoadMrblib enabled.
			s.installStringRegexpSubstitutionMethods()
		}
		s.initErr = err
	}
	if s.initErr == nil {
		ireps, err := extensionIreps()
		if err == nil {
			for _, irep := range ireps {
				if _, err = s.Execute(context.Background(), irep); err != nil {
					break
				}
			}
		}
		s.initErr = err
	}
	if s.initErr == nil {
		s.installEnumChainCompat()
	}
	// Init code (bundled mrblib/extensions) may define operator methods.
	// Re-mark builtins and reset the coarse redefinition flag so opcode
	// fast paths remain active for primitive types.
	s.markBuiltinOperatorMethods()
	s.bopRedefined = false
	s.hashIndexBuiltin = s.HashClass.methods["[]"]
	s.hashSetBuiltin = s.HashClass.ensureMethods()["[]="]
	s.stringIndexBuiltin = s.StringClass.methods["[]"]
	s.stringSetBuiltin = s.StringClass.ensureMethods()["[]="]
	s.stringPlusBuiltin = s.StringClass.methods["+"]
	s.instructionCount = 0
	s.startTime = time.Now()
	return s
}

func validConstSegment(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			if i == 0 && r >= 'a' && r <= 'z' {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func (s *State) constLookupPath(ctx context.Context, root *Class, path string, inherit, loadAutoload bool) (Value, bool, error) {
	if strings.HasPrefix(path, "::") {
		root = s.ObjectClass
		path = strings.TrimPrefix(path, "::")
	}
	segments := strings.Split(path, "::")
	for _, segment := range segments {
		if !validConstSegment(segment) {
			return Nil, false, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+path)}
		}
	}
	current := root
	for index, segment := range segments {
		searchInherit := inherit || index > 0
		value, found := findConstantValue(current, segment, searchInherit)
		if !found {
			owner, autoloadPath, pending := findAutoload(current, segment, searchInherit)
			if pending {
				if !loadAutoload {
					// const_defined? answers true for a pending autoload even
					// though nothing has been loaded yet.
					if index == len(segments)-1 {
						return Nil, true, nil
					}
					return Nil, true, nil
				}
				if err := s.resolveAutoload(ctx, owner, segment, autoloadPath); err != nil {
					return Nil, false, err
				}
				value, found = findConstantValue(current, segment, searchInherit)
			}
		}
		if !found {
			return Nil, false, nil
		}
		if index == len(segments)-1 {
			return value, true, nil
		}
		next, ok := s.asClass(value)
		if !ok {
			return Nil, false, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, value.Inspect()+" is not a class/module")}
		}
		current = next
	}
	return Nil, false, nil
}

func findConstantValue(class *Class, name string, inherit bool) (Value, bool) {
	if class == nil {
		return Nil, false
	}
	if inherit {
		for _, current := range classAncestors(class) {
			if value, ok := current.constants[name]; ok {
				return value, true
			}
		}
		return Nil, false
	}
	value, ok := class.constants[name]
	return value, ok
}

func findAutoload(class *Class, name string, inherit bool) (*Class, string, bool) {
	if class == nil {
		return nil, "", false
	}
	if inherit {
		for _, current := range classAncestors(class) {
			if path, ok := current.autoloads[name]; ok {
				return current, path, true
			}
		}
		return nil, "", false
	}
	if path, ok := class.autoloads[name]; ok {
		return class, path, true
	}
	return nil, "", false
}

func (s *State) moduleAutoloadMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) != 2 {
		return Nil, argumentCountError(s, len(args), "2")
	}
	if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
	}
	name := args[0].String()
	if !validConstSegment(name) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+name)}
	}
	if args[1].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "autoload path must be a String")}
	}
	path := args[1].String()
	if path == "" {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "empty file name")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if _, found := findConstantValue(class, name, true); found {
		return Nil, nil
	}
	class.ensureAutoloads()[name] = path
	return Nil, nil
}

func (s *State) moduleAutoloadQueryMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) != 1 {
		return Nil, argumentCountError(s, len(args), "1")
	}
	if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
	}
	name := args[0].String()
	if owner, path, found := findAutoload(class, name, true); found && owner != nil {
		return StringValue(path), nil
	}
	return Nil, nil
}

func constantPath(class *Class, name string) string {
	if class == nil {
		return name
	}
	prefix := classDisplayName(class)
	if prefix == "" || prefix == "#<Class>" || prefix == "#<Module>" {
		return name
	}
	return prefix + "::" + name
}

// resolveAutoload loads a pending autoload. The entry is removed before
// require runs, so the constant is visibly absent while its file loads, and
// restored if the file raises. A successful load that does not define the
// name leaves no entry behind.
func (s *State) resolveAutoload(ctx context.Context, owner *Class, name, path string) error {
	delete(owner.autoloads, name)
	if _, found := s.classOf(s.TopSelf).lookup("require"); !found {
		owner.ensureAutoloads()[name] = path
		return &unwindSignal{
			kind:  unwindException,
			value: newException(s.NotImplementedErrorClass, "no Kernel#require to load "+constantPath(owner, name)),
		}
	}
	if _, err := s.call(ctx, s.TopSelf, "require", []Value{StringValue(path)}, Nil, Nil); err != nil {
		owner.ensureAutoloads()[name] = path
		return err
	}
	if _, found := findConstantValue(owner, name, true); !found {
		if _, _, pending := findAutoload(owner, name, true); pending {
			// The file only registered another autoload. Leave it pending and
			// do not follow it in this lookup.
			return &unwindSignal{kind: unwindException, value: s.newConstError(name, s.classValue(owner))}
		}
		return &unwindSignal{kind: unwindException, value: s.newConstError(name, s.classValue(owner))}
	}
	return nil
}

func (s *State) classConstDefinedMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return False, nil
	}
	if len(args) < 1 || len(args) > 2 {
		return Nil, argumentCountError(s, len(args), "1..2")
	}
	if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
	}
	inherit := true
	if len(args) == 2 {
		inherit = args[1].IsTruthy()
	}
	_, found, err := s.constLookupPath(ctx, class, args[0].String(), inherit, false)
	if err != nil {
		return Nil, err
	}
	if !found && inherit && !strings.Contains(args[0].String(), "::") &&
		(class.isModule || class.singletonOf != nil || s.classIsSubclass(class, s.ObjectClass)) {
		_, found, err = s.constLookupPath(ctx, s.ObjectClass, args[0].String(), true, false)
		if err != nil {
			return Nil, err
		}
	}
	return BoolValue(found), nil
}

func validAttrName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func (s *State) classAttrReaderMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: attr_reader receiver is not a class")
	}
	names := make([]Value, 0, len(args))
	for _, arg := range args {
		name := arg.String()
		if !validAttrName(name) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "invalid attribute name '"+name+"'")}
		}
		ivar := "@" + strings.TrimPrefix(name, "@")
		class.define(name, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
			if len(args) != 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
			}
			if self.obj == nil {
				return Nil, nil
			}
			return self.obj.ivar(ivar), nil
		})
		if class.moduleFunction {
			delete(class.classMethods, name)
		}
		names = append(names, SymbolValue(name))
	}
	return ArrayValue(names), nil
}

func (s *State) classAttrWriterMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: attr_writer receiver is not a class")
	}
	names := make([]Value, 0, len(args))
	for _, arg := range args {
		name := arg.String()
		if !validAttrName(name) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "invalid attribute name '"+name+"'")}
		}
		ivar := "@" + strings.TrimPrefix(name, "@")
		setter := name + "="
		class.define(setter, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
			if len(args) != 1 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
			}
			if self.obj != nil {
				if _, isRange := self.obj.data.(*rangeData); isRange {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "can't modify frozen Range")}
				}
				if err := s.ensureMutable(self); err != nil {
					return Nil, err
				}
				self.obj.setIvar(ivar, args[0])
			}
			return args[0], nil
		})
		if class.moduleFunction {
			delete(class.classMethods, setter)
		}
		names = append(names, SymbolValue(setter))
	}
	return ArrayValue(names), nil
}

func (s *State) classAttrAccessorMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	readers, err := s.classAttrReaderMethod(ctx, self, args, kw, block)
	if err != nil {
		return Nil, err
	}
	writers, err := s.classAttrWriterMethod(ctx, self, args, kw, block)
	if err != nil {
		return Nil, err
	}
	result := make([]Value, 0, len(args)*2)
	for i := range args {
		result = append(result, readers.obj.data.(*arrayData).values[i])
		result = append(result, writers.obj.data.(*arrayData).values[i])
	}
	return ArrayValue(result), nil
}

func includeModule(class, module *Class) {
	for name, method := range module.methods {
		if _, exists := class.methods[name]; !exists {
			class.ensureMethods()[name] = method
		}
	}
	for name, value := range module.constants {
		if _, exists := class.constants[name]; !exists {
			class.ensureConstants()[name] = value
			if class.state != nil {
				class.state.constantGeneration++
			}
		}
	}
	found := false
	for _, included := range class.included {
		if included == module {
			found = true
			break
		}
	}
	if !found {
		class.included = append(class.included, module)
		if class.state != nil {
			class.state.ancestryGeneration++
			class.state.methodGeneration++
		}
	}
}

func (s *State) copyInheritedMethod(class *Class, name string) {
	if _, own := class.methods[name]; own {
		return
	}
	if m, found := class.lookup(name); found {
		copied := *m
		copied.owner = class
		class.ensureMethods()[name] = &copied
		s.methodGeneration++
	}
}

func (s *State) classMethodDefinedMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) < 1 {
		return False, nil
	}
	if len(args) > 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	if class.singletonOf != nil {
		if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
		}
		name := args[0].String()
		if _, found := class.singletonOf.lookupClassMethod(name); !found {
			return False, nil
		}
		return BoolValue(!class.singletonOf.privateClassMethods[name]), nil
	}
	if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
	}
	name := args[0].String()
	inherit := true
	if len(args) == 2 {
		inherit = args[1].IsTruthy()
	}
	if !inherit {
		m, found := class.methods[name]
		if !found || m.notImplemented {
			return False, nil
		}
		return BoolValue(!class.privateMethods[name] && m != nil), nil
	}
	m, found := class.lookup(name)
	if !found || m.notImplemented {
		return False, nil
	}
	owner := m.owner
	if owner == nil {
		owner = class
	}
	if (name == "initialize" || name == "method_missing") && (owner == s.ObjectClass || owner == s.BasicObjectClass) {
		return False, nil
	}
	return BoolValue(!owner.privateMethods[name]), nil
}

func (s *State) classIncludePredicateMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) != 1 {
		return False, nil
	}
	module, ok := s.asClass(args[0])
	if !ok {
		return False, nil
	}
	for _, current := range classAncestors(class) {
		for _, included := range current.included {
			if included == module {
				return True, nil
			}
		}
		for _, prepended := range current.prepended {
			if prepended == module {
				return True, nil
			}
		}
	}
	return False, nil
}

func (s *State) arrayClassBracketMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	values := append([]Value(nil), args...)
	class, ok := s.asClass(self)
	if ok && class != s.ArrayClass {
		return ObjectValue(&Object{class: class, data: &arrayData{values: values}}), nil
	}
	return ArrayValue(values), nil
}

func (s *State) arrayPlusMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "Array#+ expects one argument")}
	}
	left := arrayValues(self)
	right := arrayValues(args[0])
	if err := s.checkArraySize(len(left) + len(right)); err != nil {
		return Nil, err
	}
	values := append([]Value(nil), left...)
	values = append(values, right...)
	return ArrayValue(values), nil
}

func (s *State) arrayRepeatMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "Array#* expects one argument")}
	}
	values := arrayValues(self)
	if args[0].Kind() == KindInt {
		count := args[0].Int()
		if count < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative argument")}
		}
		if count != 0 && int64(len(values)) > (int64(^uint(0)>>1))/count {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "array size too big")}
		}
		total := int64(len(values)) * count
		if total > int64(^uint(0)>>1) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "array size too big")}
		}
		if err := s.checkArraySize(int(total)); err != nil {
			return Nil, err
		}
		result := make([]Value, 0, int(total))
		for i := int64(0); i < count; i++ {
			result = append(result, values...)
		}
		return ArrayValue(result), nil
	}
	joined, err := s.joinArrayValues(ctx, arrayDataOfValue(self), args[0].ToS())
	if err != nil {
		return Nil, err
	}
	if err := s.checkStringSize(len(joined)); err != nil {
		return Nil, err
	}
	return StringValue(joined), nil
}

func (s *State) joinArrayValues(ctx context.Context, data *arrayData, separator string) (string, error) {
	// Arrays of plain strings (the common Array#join case) can fill an
	// exactly sized buffer directly, avoiding both the parts slice and
	// builder regrowth.
	if estimate, ok := joinStringEstimate(data, separator); ok {
		if estimate == 0 {
			return "", nil
		}
		buf := make([]byte, estimate)
		pos := 0
		sepLen := len(separator)
		for i := 0; i < len(data.values); i++ {
			if i > 0 && sepLen > 0 {
				pos += copy(buf[pos:], separator)
			}
			data := data.values[i].obj.data.(*stringData)
			if data.buffer != nil {
				pos += copy(buf[pos:], data.str())
			} else {
				pos += copy(buf[pos:], data.raw)
			}
		}
		return unsafe.String(unsafe.SliceData(buf), len(buf)), nil
	}
	var builder strings.Builder
	var seen map[*arrayData]bool
	if err := s.appendJoinedArray(ctx, &builder, data, separator, &seen); err != nil {
		return "", err
	}
	return builder.String(), nil
}

// joinStringEstimate returns the exact joined length when every element is a
// plain string; nested arrays and objects need to_s and fall back to growth.
func joinStringEstimate(data *arrayData, separator string) (int, bool) {
	n := len(data.values)
	if n == 0 {
		return 0, true
	}
	total := (n - 1) * len(separator)
	for i := 0; i < n; i++ {
		value := data.values[i]
		if value.Kind() != KindString || value.obj == nil {
			return 0, false
		}
		text, ok := value.obj.data.(*stringData)
		if !ok {
			return 0, false
		}
		total += text.len()
	}
	return total, true
}

func (s *State) appendJoinedArray(ctx context.Context, builder *strings.Builder, data *arrayData, separator string, seen *map[*arrayData]bool) error {
	for i := 0; i < len(data.values); i++ {
		if i > 0 {
			builder.WriteString(separator)
		}
		value := data.values[i]
		if value.obj != nil {
			if nested, ok := value.obj.data.(*arrayData); ok {
				if *seen == nil {
					*seen = make(map[*arrayData]bool)
				}
				if (*seen)[nested] {
					return &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "recursive array join")}
				}
				(*seen)[nested] = true
				err := s.appendJoinedArray(ctx, builder, nested, separator, seen)
				delete(*seen, nested)
				if err != nil {
					return err
				}
				continue
			}
			if value.Kind() == KindString {
				if text, ok := value.obj.data.(*stringData); ok {
					builder.WriteString(text.str())
					continue
				}
			}
		}
		if value.Kind() == KindObject {
			text, err := s.call(ctx, value, "to_s", nil, Nil, Nil)
			if err != nil {
				return err
			}
			builder.WriteString(text.ToS())
			continue
		}
		builder.WriteString(value.ToS())
	}
	return nil
}

func arrayDataOfValue(value Value) *arrayData {
	if value.obj == nil {
		return &arrayData{}
	}
	if data, ok := value.obj.data.(*arrayData); ok {
		return data
	}
	return &arrayData{}
}

func normalizeIvarName(name string) string {
	if strings.HasPrefix(name, "@") {
		return name
	}
	return "@" + name
}

func (s *State) objectInstanceVariablesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return ArrayValue(nil), nil
	}
	names := make([]Value, 0, len(self.obj.ivars))
	for _, iv := range self.obj.ivars {
		if !strings.HasPrefix(iv.name, "@") {
			continue
		}
		names = append(names, SymbolValue(iv.name))
	}
	return ArrayValue(names), nil
}

func (s *State) objectInstanceVariableGetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil || len(args) != 1 {
		return Nil, nil
	}
	return self.obj.ivar(normalizeIvarName(args[0].String())), nil
}

func (s *State) objectInstanceVariableSetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "instance_variable_set expects two arguments")}
	}
	if self.obj == nil {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.FrozenErrorClass, "can't modify frozen object")}
	}
	if _, ok := self.obj.data.(*rangeData); ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "can't modify frozen Range")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	name := normalizeIvarName(args[0].String())
	self.obj.setIvar(name, args[1])
	return args[1], nil
}

func (s *State) objectRemoveInstanceVariableMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, argumentCountError(s, len(args), "1")
	}
	if self.obj == nil {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.FrozenErrorClass, "can't modify frozen object")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	name := args[0].String()
	if !strings.HasPrefix(name, "@") {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "invalid instance variable name")}
	}
	value, found := self.obj.deleteIvar(name)
	if !found {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "instance variable "+name+" not defined")}
	}
	return value, nil
}

func (s *State) objectIVSetHiddenMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 || self.obj == nil {
		return Nil, argumentCountError(s, len(args), "2")
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	self.obj.setIvar(args[0].String(), args[1])
	return args[1], nil
}

func (s *State) objectInstanceVariableDefinedMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil || len(args) != 1 {
		return False, nil
	}
	name := normalizeIvarName(args[0].String())
	return BoolValue(self.obj.hasIvar(name)), nil
}

func (s *State) objectMethodsMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	names := make(map[string]bool)
	if class, ok := s.asClass(self); ok {
		for current := class; current != nil; current = current.super {
			for name := range current.classMethods {
				names[name] = true
			}
		}
		for name := range s.ClassClass.methods {
			names[name] = true
		}
	} else {
		for _, current := range classAncestors(s.classOf(self)) {
			for name := range current.methods {
				names[name] = true
			}
		}
	}
	values := make([]Value, 0, len(names))
	for name := range names {
		values = append(values, SymbolValue(name))
	}
	return ArrayValue(values), nil
}

func (s *State) classConstGetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) < 1 || len(args) > 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "const_get expects a name")}
	}
	if args[0].Kind() != KindString && args[0].Kind() != KindSymbol {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "constant name must be a Symbol or String")}
	}
	inherit := true
	if len(args) == 2 {
		inherit = args[1].IsTruthy()
	}
	if len(args) > 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
	}
	value, found, err := s.constLookupPath(ctx, class, args[0].String(), inherit, true)
	if err != nil {
		return Nil, err
	}
	if !found && inherit && (class.isModule || class.singletonOf != nil || s.classIsSubclass(class, s.ObjectClass)) {
		value, found, err = s.constLookupPath(ctx, s.ObjectClass, args[0].String(), true, true)
		if err != nil {
			return Nil, err
		}
	}
	if !found {
		return s.constGetMissingPath(ctx, class, args[0].String(), inherit)
	}
	return value, nil
}

func (s *State) constGetMissingPath(ctx context.Context, class *Class, path string, inherit bool) (Value, error) {
	segments := strings.Split(path, "::")
	current := class
	var value Value
	for index, segment := range segments {
		if !validConstSegment(segment) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+path)}
		}
		foundValue, found, err := s.constLookupPath(ctx, current, segment, inherit || index > 0, true)
		if err != nil {
			return Nil, err
		}
		if !found {
			hook, ok := current.lookupClassMethod("const_missing")
			if !ok {
				prefix := ""
				if index > 0 {
					prefix = strings.Join(segments[:index], "::") + "::"
				}
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "uninitialized constant "+prefix+segment)}
			}
			missing, err := s.invoke(ctx, hook, s.classValue(current), []Value{SymbolValue(segment)}, Nil, Nil)
			if err != nil {
				return Nil, err
			}
			foundValue = missing
		}
		value = foundValue
		if index < len(segments)-1 {
			next, ok := s.asClass(value)
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, value.Inspect()+" is not a class/module")}
			}
			current = next
		}
	}
	return value, nil
}

func (s *State) classConstSetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "const_set expects a name and a value")}
	}
	if len(args) != 2 {
		return Nil, argumentCountError(s, len(args), "2")
	}
	name := args[0].String()
	if !validConstSegment(name) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "wrong constant name "+name)}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if target, ok := s.asClass(args[1]); ok {
		if target.name == "" || target.name == "#<Module>" || target.name == "#<Class>" {
			path := name
			if class != s.ObjectClass {
				path = classDisplayName(class) + "::" + name
			}
			s.renameClassConstant(target, path)
		}
	}
	class.ensureConstants()[name] = args[1]
	if class == s.ObjectClass {
		s.ensureConstants()[name] = args[1]
	}
	s.constantGeneration++
	return args[1], nil
}

func (s *State) classAncestorsMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return ArrayValue(nil), nil
	}
	ancestors := classAncestors(class)
	values := make([]Value, len(ancestors))
	for i, ancestor := range ancestors {
		values[i] = s.classValue(ancestor)
	}
	return ArrayValue(values), nil
}

func frozenString(text string) Value {
	value := StringValue(text)
	if value.obj != nil {
		value.obj.frozen = true
	}
	return value
}

const (
	newKindUnknown uint8 = iota
	newKindError
	newKindSingletonError
	newKindModule
	newKindClass
	newKindRange
	newKindArray
	newKindHash
	newKindString
	newKindException
	newKindObject
)

// classifyNew computes how Class#new allocates an instance of class. The
// result only depends on the class hierarchy (and the class's own flags), so
// it is cached against the ancestry generation.
func (s *State) classifyNew(class *Class) uint8 {
	if class.newKind != newKindUnknown && class.newKindGen == s.ancestryGeneration {
		return class.newKind
	}
	kind := newKindObject
	switch {
	case class == s.MatchDataClass || s.classIsSubclass(class, s.MatchDataClass):
		kind = newKindError
	case class == s.BindingClass:
		kind = newKindError
	case s.ProcessStatusClass != nil && s.classIsSubclass(class, s.ProcessStatusClass):
		kind = newKindError
	case class.singletonOf != nil || class.isSingleton:
		kind = newKindSingletonError
	case class == s.ModuleClass:
		kind = newKindModule
	case class == s.ClassClass:
		kind = newKindClass
	case s.classIsSubclass(class, s.RangeClass):
		kind = newKindRange
	case s.classIsSubclass(class, s.ArrayClass):
		kind = newKindArray
	case s.classIsSubclass(class, s.HashClass):
		kind = newKindHash
	case s.classIsSubclass(class, s.StringClass):
		kind = newKindString
	case s.classIsSubclass(class, s.ExceptionClass):
		kind = newKindException
	}
	class.newKind = kind
	class.newKindGen = s.ancestryGeneration
	return kind
}

func (s *State) classNewMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: Class#new receiver is not a class")
	}
	kind := s.classifyNew(class)
	switch kind {
	case newKindError:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NoMethodErrorClass, "undefined method 'new' for Class")}
	case newKindSingletonError:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't create instance of singleton class")}
	case newKindModule:
		created := newClass("#<Module>", nil)
		created.isModule = true
		s.ensureClassObject(created)
		createdValue := s.classValue(created)
		if !block.IsNil() {
			saved := created.defaultVisibility
			_, err := s.callBlockWithSelf(ctx, block, createdValue, []Value{createdValue}, Nil)
			created.defaultVisibility = saved
			if err != nil {
				return Nil, err
			}
		}
		return createdValue, nil
	case newKindClass:
		super := s.ObjectClass
		if len(args) > 0 {
			parent, ok := s.asClass(args[0])
			if !ok {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
					fmt.Sprintf("%s is not class/module", args[0].Inspect()))}
			}
			if parent != s.BasicObjectClass && parent.super == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
					fmt.Sprintf("superclass must be a Class (%s given)", args[0].Inspect()))}
			}
			super = parent
		}
		created := newClass("#<Class>", super)
		s.ensureClassObject(created)
		s.registerSubclass(created, super)
		createdValue := s.classValue(created)
		if super != nil {
			if _, err := s.call(ctx, s.classValue(super), "inherited", []Value{createdValue}, Nil, Nil); err != nil {
				return Nil, err
			}
		}
		if !block.IsNil() {
			saved := created.defaultVisibility
			_, err := s.callBlockWithSelf(ctx, block, createdValue, []Value{createdValue}, Nil)
			created.defaultVisibility = saved
			if err != nil {
				return Nil, err
			}
		}
		return createdValue, nil

	case newKindRange:
		if len(args) < 2 || len(args) > 3 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		exclusive := len(args) == 3 && args[2].IsTruthy()
		if err := s.validateRangeBound(args[0], args[1]); err != nil {
			return Nil, err
		}
		instance := RangeValue(args[0], args[1], exclusive)
		if class != s.RangeClass {
			instance.obj.class = class
		}
		return instance, nil
	}

	var instance Value
	switch kind {
	case newKindArray:
		values := []Value(nil)
		if len(args) == 1 {
			if args[0].Kind() == KindInt {
				count := args[0].Int()
				if count < 0 {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative array size")}
				}
				values = make([]Value, count)
				if !block.IsNil() {
					for i := range values {
						item, err := s.callBlock1(ctx, block, IntValue(int64(i)), Nil)
						if err != nil {
							return Nil, err
						}
						values[i] = item
					}
				}
			} else if argValues := arrayValues(args[0]); args[0].obj != nil {
				if _, ok := args[0].obj.data.(*arrayData); ok {
					values = append([]Value(nil), argValues...)
				}
			}
		} else if len(args) >= 2 && args[0].Kind() == KindInt {
			count := args[0].Int()
			if count < 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "negative array size")}
			}
			values = make([]Value, count)
			for i := range values {
				values[i] = args[1]
			}
		}
		instance = ObjectValue(&Object{class: class, data: &arrayData{values: values}})
	case newKindHash:
		if len(args) > 1 || (!block.IsNil() && len(args) > 0) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		data := &hashData{}
		if !block.IsNil() {
			data.defaultProc = block
		} else if len(args) > 0 {
			data.defaultValue = args[0]
		}
		instance = ObjectValue(&Object{class: class, data: data})
	case newKindString:
		value := ""
		if len(args) > 0 {
			value = args[0].ToS()
		}
		instance = Value{kind: KindString, obj: &Object{class: class, data: &stringData{raw: value}}}
	case newKindException:
		message := ""
		if len(args) > 0 {
			message = args[0].ToS()
		}
		instance = newException(class, message)
		if data, ok := instance.obj.data.(*exceptionData); ok {
			if s.classIsSubclass(class, s.NameErrorClass) && len(args) > 1 {
				data.name = args[1]
			}
			if s.classIsSubclass(class, s.NoMethodErrorClass) && len(args) > 2 {
				data.args = args[2]
			}
			if kw.Kind() == KindObject && kw.obj != nil {
				if hash, ok := kw.obj.data.(*hashData); ok {
					if index, found, err := s.hashLookupKey(ctx, hash, SymbolValue("receiver")); err == nil && found {
						data.receiver = hash.entries[index].value
						data.receiverSet = true
					}
				}
			}
			if kw.Kind() == KindObject && kw.obj != nil {
				if entries, ok := kw.obj.data.(*hashData); ok {
					for _, entry := range entries.entries {
						if entry.key.Kind() == KindSymbol && entry.key.String() == "receiver" {
							data.receiver = entry.value
							data.receiverSet = true
						} else {
							return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unknown keyword: "+entry.key.Inspect())}
						}
					}
				}
			}
		}
	default:
		initMethod := s.cachedInitMethod(class)
		instance = newPlainObject(class, class.initIvarHint)
		if initMethod != nil {
			if writes, req, ok := s.fastInitFor(initMethod); ok && kw.IsNil() && len(args) == req {
				for i := range writes {
					instance.obj.setIvar(writes[i].name, args[writes[i].arg])
				}
				return instance, nil
			}
			if kw.IsNil() && block.IsNil() {
				if simple, ok, err := s.simpleInit(ctx, class, initMethod, args); ok {
					if err != nil {
						return Nil, err
					}
					return simple, nil
				}
			}
			if _, err := s.invoke(ctx, initMethod, instance, args, kw, block); err != nil {
				return Nil, err
			}
		}
		return instance, nil
	}
	initMethod := s.cachedInitMethod(class)
	if initMethod != nil {
		if writes, req, ok := s.fastInitFor(initMethod); ok && kw.IsNil() && len(args) == req {
			for i := range writes {
				instance.obj.setIvar(writes[i].name, args[writes[i].arg])
			}
			return instance, nil
		}
		if _, err := s.invoke(ctx, initMethod, instance, args, kw, block); err != nil {
			return Nil, err
		}
	}
	return instance, nil
}

// simpleInit executes a small initialize body without creating a full call
// frame. It supports the common constructor shape used by benchmarks and
// ordinary classes: literals, constants, Vec-style nested `new`, MOVE, SETIV
// and RETURN. It returns (instance, true, nil) on success; (Nil, false, nil)
// when the body uses an unsupported instruction, so the caller can fall
// back to the normal interpreter.
func (s *State) simpleInit(ctx context.Context, class *Class, m *method, args []Value) (Value, bool, error) {
	if m == nil || m.native != nil || m.body != nil || m.irep == nil || len(m.irep.Catch) != 0 {
		return Nil, false, nil
	}
	irep := m.irep
	program, err := s.program(irep)
	if err != nil {
		return Nil, false, nil
	}
	ins := program.instructions
	if len(ins) == 0 || ins[0].Op != bytecode.OpENTER {
		return Nil, false, nil
	}
	aspec := ins[0].Operands[0]
	req := int((aspec >> 18) & 0x1f)
	opt := int((aspec >> 13) & 0x1f)
	hasRest := (aspec>>12)&1 != 0
	post := int((aspec >> 7) & 0x1f)
	key := int((aspec >> 2) & 0x1f)
	kdict := (aspec>>1)&1 != 0
	hasBlock := aspec&1 != 0
	noBlock := (aspec>>23)&1 != 0
	if opt != 0 || hasRest || post != 0 || key != 0 || kdict || hasBlock || noBlock || len(args) != req {
		return Nil, false, nil
	}
	nregs := int(irep.Nregs)
	if nlocals := int(irep.Nlocals); nlocals > nregs {
		nregs = nlocals
	}
	if nregs < req+1 {
		return Nil, false, nil
	}
	regs := make([]Value, nregs+2)
	for i := 0; i < req; i++ {
		regs[1+i] = args[i]
	}
	cref := m.cref
	if cref == nil {
		cref = m.owner
	}
	instance := newPlainObject(class, class.initIvarHint)
	for pc := 1; pc < len(ins); pc++ {
		in := &ins[pc]
		switch in.Op {
		case bytecode.OpNOP:
		case bytecode.OpMOVE:
			dst, src := int(in.Operands[0]), int(in.Operands[1])
			if dst >= len(regs) || src >= len(regs) {
				return Nil, false, nil
			}
			regs[dst] = regs[src]
		case bytecode.OpLOADNIL:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = Nil
		case bytecode.OpLOADTRUE:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = True
		case bytecode.OpLOADFALSE:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = False
		case bytecode.OpLOADI_0, bytecode.OpLOADI_1, bytecode.OpLOADI_2, bytecode.OpLOADI_3,
			bytecode.OpLOADI_4, bytecode.OpLOADI_5, bytecode.OpLOADI_6, bytecode.OpLOADI_7:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = IntValue(int64(in.Op - bytecode.OpLOADI_0))
		case bytecode.OpLOADI__1:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = IntValue(-1)
		case bytecode.OpLOADI8:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = IntValue(int64(int8(in.Operands[1])))
		case bytecode.OpLOADI16:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = IntValue(int64(int16(in.Operands[1])))
		case bytecode.OpLOADI32:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = IntValue(int64(in.Operands[1]))
		case bytecode.OpLOADL:
			if int(in.Operands[0]) >= len(regs) {
				return Nil, false, nil
			}
			value, err := s.poolValue(irep, int(in.Operands[1]))
			if err != nil {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = value
		case bytecode.OpGETCONST:
			if int(in.Operands[0]) >= len(regs) || int(in.Operands[1]) >= len(program.syms) {
				return Nil, false, nil
			}
			name := program.syms[in.Operands[1]]
			value, found := lookupLexicalConstant(cref, name)
			if !found {
				if candidate, ok := s.ObjectClass.constants[name]; ok {
					value, found = candidate, true
				}
			}
			if !found {
				if builtin, ok := s.constants[name]; ok {
					value, found = builtin, true
				}
			}
			if !found {
				return Nil, false, nil
			}
			regs[in.Operands[0]] = value
		case bytecode.OpSEND, bytecode.OpSSEND:
			a := int(in.Operands[0])
			if a+1 >= len(regs) {
				return Nil, false, nil
			}
			name := ""
			if int(in.Operands[1]) < len(program.syms) {
				name = program.syms[in.Operands[1]]
			}
			if name != "new" {
				return Nil, false, nil
			}
			recv := regs[a]
			if in.Op == bytecode.OpSSEND {
				recv = s.classValue(class) // best effort; usually unused
			}
			_, ok := s.asClass(recv)
			if !ok {
				return Nil, false, nil
			}
			argInfo := in.Operands[2]
			n := int(argInfo & 0x0f)
			k := int((argInfo >> 4) & 0x0f)
			if n == 15 || k != 0 || (argInfo>>12)&1 != 0 {
				return Nil, false, nil
			}
			args2 := make([]Value, n)
			copy(args2, regs[a+1:a+1+n])
			value, err := s.classNewMethod(ctx, recv, args2, Nil, Nil)
			if err != nil {
				return Nil, false, err
			}
			regs[a] = value
		case bytecode.OpSETIV:
			src, sym := int(in.Operands[0]), int(in.Operands[1])
			if src >= len(regs) || sym >= len(irep.Syms) {
				return Nil, false, nil
			}
			instance.obj.setIvar(program.syms[sym], regs[src])
		case bytecode.OpRETURN:
			if pc != len(ins)-1 {
				return Nil, false, nil
			}
		default:
			return Nil, false, nil
		}
	}
	return instance, true, nil
}

// cachedInitMethod resolves Class#new's initialize method and caches it until
// the next method definition. It also estimates how many inline ivar slots an
// instance will need by counting distinct SETIV targets in the body.
func (s *State) cachedInitMethod(class *Class) *method {
	if class.initCacheValid && class.initGen == s.methodGeneration {
		return class.initMethod
	}
	initMethod, _ := class.lookup("initialize")
	class.initMethod = initMethod
	class.initGen = s.methodGeneration
	class.initCacheValid = true
	hint := 0
	if initMethod != nil && initMethod.native == nil && initMethod.body == nil && initMethod.irep != nil && len(initMethod.irep.Catch) == 0 {
		if program, err := s.program(initMethod.irep); err == nil {
			var seen [4]uint32
			unique := 0
			for i := range program.instructions {
				in := &program.instructions[i]
				if in.Op != bytecode.OpSETIV {
					continue
				}
				sym := in.Operands[1]
				dup := false
				for j := 0; j < unique; j++ {
					if seen[j] == sym {
						dup = true
						break
					}
				}
				if dup {
					continue
				}
				if unique < len(seen) {
					seen[unique] = sym
					unique++
				}
				hint = unique
				if unique == 4 {
					break
				}
			}
			if hint > 4 {
				hint = 4
			}
		}
	}
	class.initIvarHint = hint
	return initMethod
}

// fastInitFor reports whether m is an initialize-style method whose body only
// copies its positional arguments into instance variables. The class-new path
// can then skip creating a frame and environment for the call.
func (s *State) fastInitFor(m *method) ([]fastInitIvar, int, bool) {
	switch m.fastInitKind {
	case methodFastInitReady:
		return m.fastInitIvars, int(m.fastInitReq), true
	case methodFastInitNone:
		return nil, 0, false
	}
	m.fastInitKind = methodFastInitNone
	if m.native != nil || m.body != nil || m.irep == nil || len(m.irep.Catch) != 0 {
		return nil, 0, false
	}
	irep := m.irep
	program, err := s.program(irep)
	if err != nil {
		return nil, 0, false
	}
	ins := program.instructions
	if len(ins) < 2 {
		return nil, 0, false
	}
	enter := ins[0]
	if enter.Op != bytecode.OpENTER {
		return nil, 0, false
	}
	aspec := enter.Operands[0]
	req := int((aspec >> 18) & 0x1f)
	opt := int((aspec >> 13) & 0x1f)
	hasRest := (aspec>>12)&1 != 0
	post := int((aspec >> 7) & 0x1f)
	key := int((aspec >> 2) & 0x1f)
	kdict := (aspec>>1)&1 != 0
	hasBlock := aspec&1 != 0
	noBlock := (aspec>>23)&1 != 0
	if opt != 0 || hasRest || post != 0 || key != 0 || kdict || hasBlock || noBlock {
		return nil, 0, false
	}
	nregs := int(irep.Nregs)
	if nlocals := int(irep.Nlocals); nlocals > nregs {
		nregs = nlocals
	}
	if nregs < req+1 {
		return nil, 0, false
	}
	origins := make([]int, nregs)
	for i := range origins {
		origins[i] = -1
	}
	for i := 0; i < req; i++ {
		origins[1+i] = i
	}
	var writes []fastInitIvar
	for i := 1; i < len(ins); i++ {
		in := ins[i]
		switch in.Op {
		case bytecode.OpNOP:
		case bytecode.OpMOVE:
			dst, src := int(in.Operands[0]), int(in.Operands[1])
			if dst >= nregs || src >= nregs {
				return nil, 0, false
			}
			origins[dst] = origins[src]
		case bytecode.OpSETIV:
			src := int(in.Operands[0])
			sym := int(in.Operands[1])
			if src >= nregs || sym >= len(irep.Syms) {
				return nil, 0, false
			}
			origin := origins[src]
			if origin < 0 || origin >= req {
				return nil, 0, false
			}
			name := program.syms[sym]
			merged := false
			for j := range writes {
				if writes[j].name == name {
					writes[j].arg = uint8(origin)
					merged = true
					break
				}
			}
			if !merged {
				writes = append(writes, fastInitIvar{name: name, arg: uint8(origin)})
			}
		case bytecode.OpRETURN:
			if i != len(ins)-1 {
				return nil, 0, false
			}
			m.fastInitIvars = writes
			m.fastInitReq = uint8(req)
			m.fastInitKind = methodFastInitReady
			return writes, req, true
		default:
			return nil, 0, false
		}
	}
	return nil, 0, false
}

func (s *State) classEvalMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return self, nil
	}
	if class, ok := s.asClass(self); ok {
		saved := class.defaultVisibility
		savedModuleFunction := class.moduleFunction
		class.defaultVisibility = ""
		class.moduleFunction = false
		defer func() {
			class.defaultVisibility = saved
			class.moduleFunction = savedModuleFunction
		}()
	}
	return s.callBlockWithSelf(ctx, block, self, args, Nil)
}

func (s *State) classAliasMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) != 2 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "alias_method expects two names")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	newName := args[0].String()
	oldName := args[1].String()
	if class.singletonOf != nil {
		m, ok := class.singletonOf.lookupClassMethod(oldName)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+oldName+"'")}
		}
		class.singletonOf.ensureClassMethods()[newName] = m
		s.methodGeneration++
		s.noteOperatorDefinition(newName)
		s.noteOperatorDefinition(oldName)
		return self, nil
	}
	m, ok := class.lookup(oldName)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+oldName+"'")}
	}
	owner := m.owner
	if owner == nil {
		owner = class
	}
	class.ensureMethods()[newName] = m
	s.methodGeneration++
	if owner.privateMethods[oldName] {
		class.ensurePrivateMethods()[newName] = true
	} else if owner.protectedMethods[oldName] {
		class.ensureProtectedMethods()[newName] = true
	}
	s.noteOperatorDefinition(newName)
	s.noteOperatorDefinition(oldName)
	return self, nil
}

func argumentCountError(s *State, given int, expected string) error {
	return &unwindSignal{
		kind:  unwindException,
		value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected %s)", given, expected)),
	}
}

func (s *State) notifyMethodDefinition(ctx context.Context, class *Class, name string) error {
	if class == nil || name == "method_added" || name == "singleton_method_added" {
		return nil
	}
	if class.isSingleton || class.singletonOf != nil {
		owner := class.singletonOwner
		if class.singletonOf != nil {
			owner = s.classValue(class.singletonOf)
		}
		if owner.IsNil() {
			return nil
		}
		return s.notifySingletonMethodAdded(ctx, owner, name)
	}
	if _, ok := class.lookupClassMethod("method_added"); !ok {
		return nil
	}
	_, err := s.call(ctx, s.classValue(class), "method_added", []Value{SymbolValue(name)}, Nil, Nil)
	return err
}

func (s *State) notifySingletonMethodAdded(ctx context.Context, recv Value, name string) error {
	if name == "method_added" || name == "singleton_method_added" {
		return nil
	}
	if class, ok := s.asClass(recv); ok {
		if _, found := class.lookupClassMethod("singleton_method_added"); !found {
			return nil
		}
	} else if _, found := s.classOf(recv).lookup("singleton_method_added"); !found {
		return nil
	}
	_, err := s.call(ctx, recv, "singleton_method_added", []Value{SymbolValue(name)}, Nil, Nil)
	return err
}

func (s *State) classRemoveMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) < 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "remove_method expects at least one name")}
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	names := flattenNames(args)
	for _, nameValue := range names {
		name := nameValue.String()
		if _, ok := class.methods[name]; !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "method '"+name+"' not defined in "+class.name)}
		}
	}
	for _, nameValue := range names {
		name := nameValue.String()
		delete(class.methods, name)
		s.methodGeneration++
		s.noteOperatorDefinition(name)
	}
	return self, nil
}

func (s *State) classIsSubclass(class, super *Class) bool {
	for _, current := range classAncestors(class) {
		if current == super {
			return true
		}
	}
	return false
}

func (s *State) classSuperclassMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: Class#superclass receiver is not a class")
	}
	if class.super == nil {
		return Nil, nil
	}
	return s.classValue(class.super), nil
}

func (s *State) classDisplayValue(ctx context.Context, class *Class) (string, error) {
	if class == nil {
		return "", nil
	}
	if class.isSingleton || class.singletonOf != nil || class.singletonOwner.obj != nil {
		owner := ""
		var attached Value
		switch {
		case class.singletonOwner.obj != nil:
			attached = class.singletonOwner
		case class.singletonOf != nil:
			attached = s.classValue(class.singletonOf)
		}
		if attached.obj != nil {
			value, err := s.call(ctx, attached, "inspect", nil, Nil, Nil)
			if err != nil {
				return "", err
			}
			owner = value.ToS()
		}
		if owner != "" {
			return "#<Class:" + owner + ">", nil
		}
	}
	return classDisplayName(class), nil
}

func classDisplayName(class *Class) string {
	if class == nil {
		return ""
	}
	if class.name == "#<Module>" || class.name == "#<Class>" || class.name == "" {
		kind := "Class"
		if class.isModule {
			kind = "Module"
		}
		return fmt.Sprintf("#<%s:%p>", kind, class)
	}
	return class.name
}

func (s *State) classDisplayNameMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: Class#name receiver is not a class")
	}
	if class.name == "#<Module>" || class.name == "#<Class>" || class.name == "" || strings.HasPrefix(class.name, "#<") {
		return Nil, nil
	}
	value := StringValue(class.name)
	if value.obj != nil {
		value.obj.frozen = true
	}
	return value, nil
}

func (s *State) classNameMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: Class#name receiver is not a class")
	}
	if class.name == "" || strings.HasPrefix(class.name, "#<") {
		return Nil, nil
	}
	value := StringValue(class.name)
	if value.obj != nil {
		value.obj.frozen = true
	}
	return value, nil
}

func (s *State) classCaseEqMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok || len(args) != 1 {
		return False, nil
	}
	return BoolValue(s.isA(args[0], class)), nil
}

func (s *State) isA(value Value, class *Class) bool {
	for _, current := range classAncestors(s.classOf(value)) {
		if current == class {
			return true
		}
	}
	return false
}

// classOp implements OP_CLASS / OP_MODULE: resolve the outer namespace,
// create or reopen the class, and validate the superclass.
func (s *State) classOp(ctx context.Context, outerValue, superValue Value, name string, isClass bool) (Value, error) {
	outer := s.ObjectClass
	if !outerValue.IsNil() {
		class, ok := s.asClass(outerValue)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				fmt.Sprintf("%s is not class/module", outerValue.Inspect()))}
		}
		outer = class
	}
	super := s.ObjectClass
	if !isClass {
		super = nil
	}
	if isClass && !superValue.IsNil() {
		class, ok := s.asClass(superValue)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				fmt.Sprintf("superclass must be a Class (%s given)", superValue.Inspect()))}
		}
		if class.isModule {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				fmt.Sprintf("superclass must be a Class (%s given)", superValue.Inspect()))}
		}
		super = class
	}
	if owner, path, pending := findAutoload(outer, name, true); pending {
		if err := s.resolveAutoload(ctx, owner, name, path); err != nil {
			return Nil, err
		}
	}
	var class *Class
	if existing, found := findConstantValue(outer, name, true); found {
		c, ok := s.asClass(existing)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				name+" is not a class/module")}
		}
		if isClass && c.isModule {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				name+" is not a class")}
		}
		if !isClass && !c.isModule {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				name+" is not a module")}
		}
		class = c
	}
	if isClass && class != nil && !superValue.IsNil() {
		candidate, ok := s.asClass(superValue)
		if ok && candidate == class {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "superclass must not be the class itself")}
		}
		if class.super != super {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass,
				"superclass mismatch for class "+name)}
		}
	}
	if class == nil {
		className := name
		if outer != s.ObjectClass {
			className = classDisplayName(outer) + "::" + name
		}
		class = newClass(className, super)
		class.isModule = !isClass
		if outer != s.ObjectClass {
			class.lexicalOuter = outer
		}
		s.ensureClassObject(class)
		outer.ensureConstants()[name] = s.classValue(class)
		if outer == s.ObjectClass {
			s.ensureConstants()[name] = s.classValue(class)
		}
		s.constantGeneration++
		if isClass && super != nil {
			if _, err := s.call(ctx, s.classValue(super), "inherited", []Value{s.classValue(class)}, Nil, Nil); err != nil {
				return Nil, err
			}
		}
	}
	return s.classValue(class), nil
}

func flattenNames(args []Value) []Value {
	var result []Value
	for _, arg := range args {
		if arg.Kind() == KindObject && arg.obj != nil {
			if data, ok := arg.obj.data.(*arrayData); ok {
				result = append(result, flattenNames(data.values)...)
				continue
			}
		}
		result = append(result, arg)
	}
	return result
}

func namesResult(args []Value) Value {
	if len(args) == 0 {
		return Nil
	}
	if len(args) == 1 {
		return args[0]
	}
	return ArrayValue(append([]Value(nil), args...))
}

func (s *State) classIncludeMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class, ok := s.asClass(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: Class#include receiver is not a class")
	}
	if len(args) == 0 {
		return Nil, fmt.Errorf("mrbvm: include expects a module")
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	for i := len(args) - 1; i >= 0; i-- {
		arg := args[i]
		if _, ok := s.asClass(arg); !ok {
			return Nil, fmt.Errorf("mrbvm: include expects a module")
		}
		if _, err := s.call(ctx, arg, "append_features", []Value{s.classValue(class)}, Nil, Nil); err != nil {
			return Nil, err
		}
		if _, err := s.call(ctx, arg, "included", []Value{s.classValue(class)}, Nil, Nil); err != nil {
			return Nil, err
		}
	}
	return self, nil
}

func (s *State) classAppendFeaturesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	module, ok := s.asClass(self)
	if !ok || len(args) != 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "append_features expects one argument")}
	}
	base, ok := s.asClass(args[0])
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class")}
	}
	s.includeFeatures(base, module, false)
	return args[0], nil
}

func (s *State) classPrependFeaturesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	module, ok := s.asClass(self)
	if !ok || len(args) != 1 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "prepend_features expects one argument")}
	}
	base, ok := s.asClass(args[0])
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class")}
	}
	for _, ancestor := range classAncestors(module) {
		if ancestor == base {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "cyclic prepend detected")}
		}
	}
	s.includeFeatures(base, module, true)
	return args[0], nil
}

func (s *State) classPrependMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if _, ok := s.asClass(self); !ok {
		return Nil, fmt.Errorf("mrbvm: prepend receiver is not a class")
	}
	if len(args) == 0 {
		return Nil, fmt.Errorf("mrbvm: prepend expects a module")
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	for i := len(args) - 1; i >= 0; i-- {
		if _, ok := s.asClass(args[i]); !ok {
			return Nil, fmt.Errorf("mrbvm: prepend expects a module")
		}
		if _, err := s.call(ctx, args[i], "prepend_features", []Value{self}, Nil, Nil); err != nil {
			return Nil, err
		}
		if _, err := s.call(ctx, args[i], "prepended", []Value{self}, Nil, Nil); err != nil {
			return Nil, err
		}
	}
	return self, nil
}

func (s *State) includeFeatures(base, module *Class, prepend bool) {
	if len(module.privateMethods) > 0 {
		for name := range module.privateMethods {
			if !base.privateMethods[name] {
				base.ensurePrivateMethods()[name] = true
				s.noteOperatorVisibility(name)
				s.methodGeneration++
			}
		}
	}
	if prepend {
		for _, included := range base.included {
			if included == module {
				return
			}
		}
		for _, current := range base.prepended {
			if current == module {
				return
			}
		}
		base.prepended = append(base.prepended, module)
		s.ancestryGeneration++
		s.methodGeneration++
		return
	}
	for _, prepended := range base.prepended {
		if prepended == module {
			return
		}
	}
	for _, included := range base.included {
		if included == module {
			return
		}
	}
	base.included = append(base.included, module)
	s.ancestryGeneration++
	s.methodGeneration++
}

func (s *State) objectClassMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class := s.classOf(self)
	for class != nil && class.isSingleton && class.super != nil {
		class = class.super
	}
	return s.classValue(class), nil
}

func (s *State) index(ctx context.Context, recv, index Value) (Value, error) {
	if recv.obj != nil {
		switch data := recv.obj.data.(type) {
		case *arrayData:
			if index.Kind() == KindObject && index.obj != nil {
				if rangeIndex, ok := index.obj.data.(*rangeData); ok {
					return sliceArray(data.values, rangeIndex), nil
				}
			}
			pos, err := s.indexInteger(index)
			if err != nil {
				return Nil, err
			}
			if pos < 0 {
				pos += len(data.values)
			}
			if pos < 0 || pos >= len(data.values) {
				return Nil, nil
			}
			return data.values[pos], nil
		case *hashData:
			if i, ok, err := s.hashLookupKey(ctx, data, index); err != nil {
				return Nil, err
			} else if ok {
				return data.entries[i].value, nil
			}
			return s.call(ctx, recv, "default", []Value{index}, Nil, Nil)
		case *stringData:
			if index.Kind() == KindObject && index.obj != nil {
				if rangeIndex, ok := index.obj.data.(*rangeData); ok {
					return sliceStringChars(data.str(), rangeIndex), nil
				}
			}
			pos, err := s.indexInteger(index)
			if err != nil {
				return Nil, err
			}
			text := data.str()
			count := stringCharCount(text)
			if pos < 0 {
				pos += count
			}
			if pos < 0 || pos >= count {
				return Nil, nil
			}
			span, ok := stringCharAt(text, pos)
			if !ok {
				return Nil, nil
			}
			return StringValue(text[span.start:span.end]), nil
		}
	}
	return Nil, fmt.Errorf("mrbvm: %s is not indexable", recv.Inspect())
}

func sliceArray(values []Value, data *rangeData) Value {
	length := len(values)
	low := 0
	high := length
	originalLow := 0
	if !data.low.IsNil() {
		if data.low.Kind() == KindInt {
			originalLow = int(data.low.Int())
			low = originalLow
			if low < 0 {
				low += length
			}
		}
	}
	if !data.high.IsNil() {
		if data.high.Kind() == KindInt {
			high = int(data.high.Int())
			if high < 0 {
				high += length
			}
			if data.exclusive {
				high--
			}
		}
	}
	if originalLow < -length || originalLow > length {
		return Nil
	}
	if low < 0 {
		low = 0
	}
	if high >= length {
		high = length - 1
	}
	if high < low {
		return ArrayValue(nil)
	}
	result := make([]Value, high-low+1)
	copy(result, values[low:high+1])
	return ArrayValue(result)
}

func (s *State) indexInteger(index Value) (int, error) {
	switch index.Kind() {
	case KindInt:
		return int(index.Int()), nil
	case KindFloat:
		f := index.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) || f >= math.MaxInt64 || f <= math.MinInt64 {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float out of range")}
		}
		return int(f), nil
	default:
		return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "index must be an integer")}
	}
}

func (s *State) arrayIndexMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	switch len(args) {
	case 0:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments (given 0, expected 1..2)")}
	case 1:
		return s.index(ctx, self, args[0])
	case 2:
		start, err := s.indexInteger(args[0])
		if err != nil {
			return Nil, err
		}
		length, err := s.indexInteger(args[1])
		if err != nil {
			return Nil, err
		}
		return s.arraySliceAt(self, start, length)
	default:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 1..2)", len(args)))}
	}
}

func (s *State) arraySliceAt(self Value, start, length int) (Value, error) {
	values := arrayValues(self)
	if length < 0 {
		return Nil, nil
	}
	if start < 0 {
		start += len(values)
	}
	if start < 0 || start > len(values) {
		return Nil, nil
	}
	end := start + length
	if end > len(values) {
		end = len(values)
	}
	if end < start {
		end = start
	}
	return ArrayValue(append([]Value(nil), values[start:end]...)), nil
}

func (s *State) hashIndexMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return Nil, fmt.Errorf("mrbvm: Hash#[] expects one argument")
	}
	return s.index(ctx, self, args[0])
}

func (s *State) arrayLengthMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return IntValue(0), nil
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	return IntValue(int64(len(data.values))), nil
}

func (s *State) hashLengthMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return IntValue(0), nil
	}
	data, ok := self.obj.data.(*hashData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a hash")
	}
	return IntValue(int64(len(data.entries))), nil
}

func (s *State) stringLengthMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	return IntValue(int64(stringCharCount(self.String()))), nil
}

func hashHasKey(hash Value, name string) bool {
	if hash.Kind() != KindObject || hash.obj == nil {
		return false
	}
	data, ok := hash.obj.data.(*hashData)
	if !ok {
		return false
	}
	key := SymbolValue(name)
	for _, entry := range data.entries {
		if valuesEqual(entry.key, key) {
			return true
		}
	}
	return false
}

func hashDeleteKey(hash Value, name string) (Value, bool) {
	if hash.Kind() != KindObject || hash.obj == nil {
		return Nil, false
	}
	data, ok := hash.obj.data.(*hashData)
	if !ok {
		return Nil, false
	}
	key := SymbolValue(name)
	for i, entry := range data.entries {
		if valuesEqual(entry.key, key) {
			data.entries = append(data.entries[:i], data.entries[i+1:]...)
			data.version++
			return entry.value, true
		}
	}
	return Nil, false
}

func (s *State) hashModifiedError() error {
	return &unwindSignal{
		kind:  unwindException,
		value: newException(s.RuntimeErrorClass, "hash modified during iteration"),
	}
}

func hashDataOf(self Value) (*hashData, bool) {
	if self.Kind() != KindObject || self.obj == nil {
		return nil, false
	}
	data, ok := self.obj.data.(*hashData)
	return data, ok
}

func (s *State) hashEntries(self Value) ([]hashEntry, bool) {
	if self.Kind() != KindObject || self.obj == nil {
		return nil, false
	}
	data, ok := self.obj.data.(*hashData)
	if !ok {
		return nil, false
	}
	return data.entries, true
}

func (s *State) hashInspectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if _, ok := hashDataOf(self); !ok {
		return StringValue(self.Inspect()), nil
	}
	return s.hashInspectValue(ctx, self, make(map[*Object]bool))
}

func (s *State) hashInspectValue(ctx context.Context, self Value, seen map[*Object]bool) (Value, error) {
	data, ok := hashDataOf(self)
	if !ok {
		return StringValue(self.Inspect()), nil
	}
	if self.obj != nil {
		if seen[self.obj] {
			return StringValue("{...}"), nil
		}
		seen[self.obj] = true
		defer delete(seen, self.obj)
	}
	parts := make([]string, 0, len(data.entries))
	for _, entry := range data.entries {
		version := data.version
		var keyText string
		if entry.key.Kind() == KindSymbol {
			keyText = entry.key.String() + ": "
		} else {
			key, err := s.hashInspectPart(ctx, entry.key, seen)
			if err != nil {
				return Nil, err
			}
			keyText = key + " => "
		}
		value, err := s.hashInspectPart(ctx, entry.value, seen)
		if err != nil {
			return Nil, err
		}
		if data.version != version {
			return Nil, s.hashModifiedError()
		}
		parts = append(parts, keyText+value)
	}
	return StringValue("{" + strings.Join(parts, ", ") + "}"), nil
}

func (s *State) hashInspectPart(ctx context.Context, value Value, seen map[*Object]bool) (string, error) {
	if value.Kind() == KindObject && value.obj != nil {
		if _, ok := value.obj.data.(*hashData); ok {
			inspected, err := s.hashInspectValue(ctx, value, seen)
			if err != nil {
				return "", err
			}
			return inspected.String(), nil
		}
		if _, ok := value.obj.data.(*arrayData); ok {
			return value.Inspect(), nil
		}
		result, err := s.call(ctx, value, "inspect", nil, Nil, Nil)
		if err != nil {
			return "", err
		}
		return result.ToS(), nil
	}
	return value.Inspect(), nil
}

func (s *State) hashDeconstructKeysMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	entries, ok := s.hashEntries(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a hash")
	}
	if len(args) != 1 {
		return Nil, fmt.Errorf("mrbvm: deconstruct_keys expects one argument")
	}
	if args[0].IsNil() {
		return makeHashValue(append([]hashEntry(nil), entries...)), nil
	}
	if args[0].Kind() != KindObject || args[0].obj == nil {
		return Nil, fmt.Errorf("mrbvm: deconstruct_keys expects an array or nil")
	}
	if _, ok := args[0].obj.data.(*arrayData); !ok {
		return Nil, fmt.Errorf("mrbvm: deconstruct_keys expects an array or nil")
	}
	// mruby returns the whole hash; pattern matching filters the requested
	// keys through __pat_values and computes **rest from the same hash.
	return makeHashValue(append([]hashEntry(nil), entries...)), nil
}

func (s *State) hashPatValuesMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if _, ok := s.hashEntries(self); !ok {
		return Nil, fmt.Errorf("mrbvm: not a hash")
	}
	if len(args) != 1 || args[0].Kind() != KindObject || args[0].obj == nil {
		return Nil, fmt.Errorf("mrbvm: __pat_values expects an array")
	}
	keys, ok := args[0].obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: __pat_values expects an array")
	}
	data, ok := hashDataOf(self)
	if !ok {
		return False, nil
	}
	values := make([]Value, 0, len(keys.values))
	for _, key := range keys.values {
		index, found, err := s.hashLookupKey(ctx, data, key)
		if err != nil {
			return Nil, err
		}
		if !found {
			return False, nil
		}
		values = append(values, data.entries[index].value)
	}
	return ArrayValue(values), nil
}

func (s *State) hashExceptMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	entries, ok := s.hashEntries(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a hash")
	}
	if len(args) != 1 || args[0].Kind() != KindObject || args[0].obj == nil {
		return Nil, fmt.Errorf("mrbvm: __except expects an array")
	}
	keys, ok := args[0].obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: __except expects an array")
	}
	var result []hashEntry
	snapshot := append([]hashEntry(nil), entries...)
	for _, entry := range snapshot {
		// The pair is copied into the snapshot before the key gets a chance
		// to take itself out of the source hash.
		if _, err := s.hashCode(ctx, entry.key); err != nil {
			return Nil, err
		}
		excluded := false
		for _, key := range keys.values {
			version := dataVersion(self)
			equal, err := s.call(ctx, entry.key, "eql?", []Value{key}, Nil, Nil)
			if err != nil {
				return Nil, err
			}
			if dataVersion(self) != version {
				return Nil, s.hashModifiedError()
			}
			if equal.IsTruthy() {
				excluded = true
				break
			}
		}
		if !excluded {
			result = append(result, entry)
		}
	}
	return makeHashValue(result), nil
}

func dataVersion(self Value) uint64 {
	if data, ok := hashDataOf(self); ok {
		return data.version
	}
	return 0
}

func (s *State) rangeCaseEqMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 || self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: Range#=== expects one argument")
	}
	data, ok := self.obj.data.(*rangeData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a range")
	}
	if !data.low.IsNil() {
		if low, ok := binaryValue(args[0], ">=", data.low); !ok || !low.IsTruthy() {
			return False, nil
		}
	}
	if !data.high.IsNil() {
		op := "<="
		if data.exclusive {
			op = "<"
		}
		if high, ok := binaryValue(args[0], op, data.high); ok {
			return high, nil
		}
		return False, nil
	}
	return True, nil
}

func (s *State) stringUpcaseMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	converted, err := convertCase(self.String(), unicodeUpper, false)
	if err != nil {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	return StringValue(converted), nil
}

func (s *State) stringDowncaseMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	converted, err := convertCase(self.String(), unicodeLower, false)
	if err != nil {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	return StringValue(converted), nil
}

func (s *State) rangeToAMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not a range")
	}
	data, ok := self.obj.data.(*rangeData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a range")
	}
	if data.high.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot convert endless range to an array")}
	}
	if data.low.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate")}
	}
	values := make([]Value, 0)
	if data.low.Kind() != KindInt {
		current := data.low
		for {
			cmp, err := s.compareValues(ctx, current, data.high, Nil)
			if err != nil {
				return Nil, err
			}
			if cmp > 0 || (data.exclusive && cmp == 0) {
				break
			}
			values = append(values, current)
			next, err := s.call(ctx, current, "succ", nil, Nil, Nil)
			if err != nil {
				return Nil, err
			}
			if valuesEqual(next, current) {
				break
			}
			current = next
		}
		return ArrayValue(values), nil
	}
	start := data.low.Int()
	switch data.high.Kind() {
	case KindInt:
		high := data.high.Int()
		for i := start; ; i++ {
			if data.exclusive && i >= high {
				break
			}
			if !data.exclusive && i > high {
				break
			}
			values = append(values, IntValue(i))
			if i == math.MaxInt64 {
				break
			}
		}
	case KindFloat:
		upper := data.high.Float()
		if math.IsInf(upper, 1) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "cannot convert endless range to an array")}
		}
		if math.IsInf(upper, -1) || math.IsNaN(upper) {
			return ArrayValue(values), nil
		}
		if upper < -9223372036854775808.0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float domain error")}
		}
		if data.exclusive && upper <= -9223372036854775808.0 {
			return ArrayValue(values), nil
		}
		var maxInt int64
		if data.exclusive {
			if upper == 9223372036854775808.0 {
				maxInt = math.MaxInt64
			} else {
				if upper > 9223372036854775808.0 {
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float domain error")}
				}
				maxInt = int64(math.Ceil(upper)) - 1
			}
		} else {
			if upper >= 9223372036854775808.0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "float domain error")}
			}
			maxInt = int64(math.Floor(upper))
		}
		for i := start; i <= maxInt; i++ {
			values = append(values, IntValue(i))
			if i == math.MaxInt64 {
				break
			}
		}
	default:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate")}
	}
	return ArrayValue(values), nil
}

// LoadBytecode parses a RITE 04.00 binary.
func (s *State) LoadBytecode(data []byte) (*Irep, error) {
	return DecodeBytecode(data)
}

// Run loads and executes a RITE 04.00 binary.
//
// The call returns ErrStateClosed after Close, the recorded ErrStatePanicked
// error after a recovered panic, ctx.Err() if the context is canceled, and
// plain Go errors for resource-limit violations. Resource-limit and context
// errors are not Ruby exceptions and cannot be rescued by Ruby code. A Ruby
// exception that escapes the top level is returned as an error implementing
// the VM's exception unwinding signal.
func (s *State) Run(ctx context.Context, data []byte) (result Value, err error) {
	if s.isClosed() {
		return Nil, ErrStateClosed
	}
	if err := s.statePanicErr(); err != nil {
		return Nil, err
	}
	defer s.recoverPanic(&result, &err)
	irep, err := s.LoadBytecode(data)
	if err != nil {
		return Nil, err
	}
	result, err = s.Execute(ctx, irep)
	if err == nil && s.outputBudget != nil && s.outputBudget.exceeded {
		return result, errOutputLimit
	}
	return result, err
}

// Allowed reports whether the embedding's policy permits capability.
func (s *State) Allowed(capability sandbox.Capability) bool {
	return s.policy.Allowed(capability)
}

// Execute runs a top-level irep with the same lifecycle, context, panic, and
// error contract as Run. Execution limits and MaxMemory are reset for each
// Execute call (and therefore for each Run call).
func (s *State) Execute(ctx context.Context, irep *Irep) (result Value, err error) {
	if s.isClosed() {
		return Nil, ErrStateClosed
	}
	if err := s.statePanicErr(); err != nil {
		return Nil, err
	}
	if s.initErr != nil {
		return Nil, s.initErr
	}
	if irep == nil {
		return Nil, fmt.Errorf("mrbvm: nil irep")
	}
	defer s.recoverPanic(&result, &err)
	s.resetLimits()
	result, err = s.executeFrame(ctx, irep, s.TopSelf, s.ObjectClass, nil, Nil, Nil, nil, "", nil, s.ObjectClass, nil, false)
	if err == nil && s.outputBudget != nil && s.outputBudget.exceeded {
		err = errOutputLimit
	}
	return result, err
}

const (
	hashInitialSize = 8
	fnvOffset       = 14695981039346656037
	fnvPrime        = 1099511628211
)

// indexableHashKey returns a table key for primitive hash keys. Other kinds
// fall back to a linear scan so that Ruby-level eql?/hash can be honoured.
func indexableHashKey(value Value) (hashKey, bool) {
	key := hashKey{kind: value.Kind()}
	switch value.Kind() {
	case KindNil, KindTrue, KindFalse:
	case KindInt:
		key.i = value.Int()
	case KindFloat:
		// mruby treats 0.0 and -0.0 as the same hash key.
		if value.Float() == 0 {
			key.bits = 0
		} else {
			key.bits = value.bits
		}
	case KindString, KindSymbol:
		if value.obj != nil {
			if data, ok := value.obj.data.(*stringData); ok {
				key.str = data.str()
				key.hashv = uint64(data.cachedHash())
				break
			}
		}
		key.str = value.String()
	default:
		return hashKey{}, false
	}
	return key, true
}

const kindHashSalt = 0x9e3779b97f4a7c15

// hash returns the table position hash. String payloads arrive with the
// cached FNV-1a hash already mixed over every byte, so the finalizer only
// needs a cheap kind separation; primitive keys are mixed the same way.
func (k hashKey) hash() uint64 {
	salt := uint64(k.kind) * kindHashSalt
	switch k.kind {
	case KindString, KindSymbol:
		h := k.hashv
		if h == 0 {
			h = 2166136261
			for i := 0; i < len(k.str); i++ {
				h ^= uint64(k.str[i])
				h *= fnvPrime
			}
		}
		return h ^ salt
	case KindFloat:
		return k.bits ^ salt
	default:
		return uint64(k.i) ^ salt
	}
}

const hashIndexMinEntries = 8

func ensureHashIndex(data *hashData) {
	if data.index != nil && data.indexBuilt == len(data.entries) {
		return
	}
	if len(data.entries) < hashIndexMinEntries {
		data.index = nil
		data.indexBuilt = len(data.entries)
		return
	}
	size := hashInitialSize
	for size < len(data.entries)*2 {
		size <<= 1
	}
	table := make([]int32, size)
	for i := range table {
		table[i] = -1
	}
	mask := size - 1
	for i := range data.entries {
		key, ok := indexableHashKey(data.entries[i].key)
		if !ok {
			continue
		}
		pos := int(key.hash()) & mask
		for table[pos] != -1 {
			pos = (pos + 1) & mask
		}
		table[pos] = int32(i)
	}
	data.index = table
	data.indexBuilt = len(data.entries)
}

func addHashIndex(data *hashData, index int) {
	if len(data.entries) < hashIndexMinEntries {
		data.index = nil
		data.indexBuilt = len(data.entries)
		return
	}
	if data.index == nil || len(data.entries)*2 > len(data.index) {
		// Rebuild once the table would exceed a 50% load factor. Equality is
		// allowed: a table of size 2n already holds n entries and rebuilding
		// at that point would allocate the same size again.
		ensureHashIndex(data)
		return
	}
	if key, ok := indexableHashKey(data.entries[index].key); ok {
		mask := len(data.index) - 1
		pos := int(key.hash()) & mask
		for data.index[pos] != -1 {
			pos = (pos + 1) & mask
		}
		data.index[pos] = int32(index)
	}
	data.indexBuilt = len(data.entries)
}

// appendHashEntry grows the entry slice geometrically. Go's append switches to
// a ~1.25x growth factor for large element sizes, which makes the cumulative
// allocation much larger than the final slice.
func appendHashEntry(entries []hashEntry, entry hashEntry) []hashEntry {
	if len(entries) == cap(entries) {
		capacity := cap(entries) * 2
		if capacity < 4 {
			capacity = 4
		}
		grown := make([]hashEntry, len(entries), capacity)
		copy(grown, entries)
		entries = grown
	}
	return append(entries, entry)
}

func hashLookup(data *hashData, key Value) (int, bool) {
	ensureHashIndex(data)
	if tableKey, ok := indexableHashKey(key); ok {
		if data.index == nil {
			for i := range data.entries {
				if hashPrimitiveEqual(data.entries[i].key, key) {
					return i, true
				}
			}
			return -1, false
		}
		mask := len(data.index) - 1
		pos := int(tableKey.hash()) & mask
		for {
			index := data.index[pos]
			if index < 0 {
				return -1, false
			}
			if hashPrimitiveEqual(data.entries[index].key, key) {
				return int(index), true
			}
			pos = (pos + 1) & mask
		}
	}
	for i := range data.entries {
		if valuesEqual(data.entries[i].key, key) {
			return i, true
		}
	}
	return -1, false
}

func hashPrimitiveEqual(left, right Value) bool {
	if left.Kind() != right.Kind() {
		return false
	}
	switch left.Kind() {
	case KindString, KindSymbol:
		if left.obj != nil && right.obj != nil {
			if leftData, ok := left.obj.data.(*stringData); ok {
				if rightData, ok := right.obj.data.(*stringData); ok {
					return leftData.str() == rightData.str()
				}
			}
		}
		return valuesEqual(left, right)
	case KindFloat:
		lf, rf := left.Float(), right.Float()
		if math.IsNaN(lf) || math.IsNaN(rf) {
			return math.IsNaN(lf) && math.IsNaN(rf) && left.bits == right.bits
		}
		return lf == rf
	case KindInt:
		return left.Int() == right.Int()
	case KindNil, KindTrue, KindFalse:
		return true
	case KindBigInt:
		return valuesEqual(left, right)
	}
	return valuesEqual(left, right)
}

func identityEqual(left, right Value) bool {
	if left.Kind() != right.Kind() {
		return false
	}
	switch left.Kind() {
	case KindObject, KindString, KindBigInt:
		return left.obj == right.obj
	case KindSymbol:
		return left.String() == right.String()
	default:
		return identicalValue(left, right)
	}
}

// hashValueFast uses the cached fast-constant result for trivial hash
// methods, falling back to a normal call otherwise.
func (s *State) hashValueFast(ctx context.Context, value Value) (Value, error) {
	if m, ok := s.classOf(value).lookup("hash"); ok {
		if v, ok2 := s.fastConstantValue(m); ok2 {
			return v, nil
		}
	}
	return s.call(ctx, value, "hash", nil, Nil, Nil)
}

// eqlValue uses the cached fast-constant result for trivial eql? methods,
// falling back to a normal call otherwise.
func (s *State) eqlValue(ctx context.Context, key, stored Value) (Value, error) {
	if m, ok := s.classOf(key).lookup("eql?"); ok {
		if v, ok2 := s.fastConstantValue(m); ok2 {
			return v, nil
		}
	}
	return s.call(ctx, key, "eql?", []Value{stored}, Nil, Nil)
}

func (s *State) hashCode(ctx context.Context, value Value) (int64, error) {
	result, err := s.hashValueFast(ctx, value)
	if err != nil {
		return 0, err
	}
	if result.Kind() != KindInt {
		return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "hash must return an Integer")}
	}
	return result.Int(), nil
}

func (s *State) hashCompare(ctx context.Context, left, right Value, strict bool) (bool, error) {
	leftData, leftOK := hashDataOf(left)
	rightData, rightOK := hashDataOf(right)
	if !leftOK || !rightOK || len(leftData.entries) != len(rightData.entries) {
		return false, nil
	}
	if leftData.identity != rightData.identity && len(leftData.entries) > 0 {
		return false, nil
	}
	if left.obj != nil && right.obj != nil {
		if left.obj == right.obj {
			return true, nil
		}
		pair := objectPair{left: left.obj, right: right.obj}
		if s.eqSeen[pair] {
			return true, nil
		}
		s.eqSeen[pair] = true
		defer delete(s.eqSeen, pair)
	}
	leftVersion, rightVersion := leftData.version, rightData.version
	for _, entry := range leftData.entries {
		if leftData.version != leftVersion || rightData.version != rightVersion {
			return false, s.hashModifiedError()
		}
		index, found, err := s.hashLookupKey(ctx, rightData, entry.key)
		if err != nil {
			return false, err
		}
		if leftData.version != leftVersion || rightData.version != rightVersion {
			return false, s.hashModifiedError()
		}
		if !found {
			return false, nil
		}
		other := rightData.entries[index].value
		var equal bool
		if strict {
			equal, err = s.rubyEql(ctx, entry.value, other)
		} else {
			equal, err = s.rubyEqual(ctx, entry.value, other)
		}
		if err != nil {
			return false, err
		}
		if leftData.version != leftVersion || rightData.version != rightVersion {
			return false, s.hashModifiedError()
		}
		if !equal {
			return false, nil
		}
	}
	return true, nil
}

func (s *State) hashLookupObject(ctx context.Context, data *hashData, key Value) (int, bool, error) {
	version := data.version
	_, err := s.hashCode(ctx, key)
	if err != nil {
		return -1, false, err
	}
	if data.version != version {
		return -1, false, s.hashModifiedError()
	}
	limit := len(data.entries)
	for i := 0; i < limit && i < len(data.entries); i++ {
		stored := data.entries[i].key
		version = data.version
		equal, err := s.eqlValue(ctx, key, stored)
		if err != nil {
			return -1, false, err
		}
		if data.version != version {
			return -1, false, s.hashModifiedError()
		}
		if equal.IsTruthy() {
			if i >= len(data.entries) {
				return -1, false, nil
			}
			return i, true, nil
		}
	}
	return -1, false, nil
}

// hashLookupKey resolves a hash key. Primitive keys use the open-addressed
// index; object keys call Ruby hash/eql? so user-defined key semantics work.
func (s *State) hashLookupKey(ctx context.Context, data *hashData, key Value) (int, bool, error) {
	if data.identity {
		for i := range data.entries {
			if identityEqual(data.entries[i].key, key) {
				return i, true, nil
			}
		}
		return -1, false, nil
	}
	// String keys dominate hash lookups in typical programs. Probe the
	// primitive index directly without constructing a generic hashKey.
	if key.kind == KindString && key.obj != nil {
		if keyData, ok := key.obj.data.(*stringData); ok &&
			data.index != nil && data.indexBuilt == len(data.entries) {
			keyText := keyData.str()
			index := data.index
			salt := uint64(kindHashSalt)
			salt *= uint64(KindString)
			mask := len(index) - 1
			position := int(uint64(keyData.cachedHash())^salt) & mask
			for {
				entryIndex := index[position]
				if entryIndex < 0 {
					return -1, false, nil
				}
				entryKey := data.entries[entryIndex].key
				if entryKey.kind == KindString && entryKey.obj != nil {
					if entryData, ok := entryKey.obj.data.(*stringData); ok && entryData.str() == keyText {
						return int(entryIndex), true, nil
					}
				} else if hashPrimitiveEqual(entryKey, key) {
					return int(entryIndex), true, nil
				}
				position = (position + 1) & mask
			}
		}
	}
	if tableKey, ok := indexableHashKey(key); ok {
		ensureHashIndex(data)
		if data.index == nil {
			for i := range data.entries {
				if hashPrimitiveEqual(data.entries[i].key, key) {
					return i, true, nil
				}
			}
			return -1, false, nil
		}
		mask := len(data.index) - 1
		position := int(tableKey.hash()) & mask
		for {
			index := data.index[position]
			if index < 0 {
				return -1, false, nil
			}
			if hashPrimitiveEqual(data.entries[index].key, key) {
				return int(index), true, nil
			}
			position = (position + 1) & mask
		}
	}
	return s.hashLookupObject(ctx, data, key)
}

func (s *State) setIndex(ctx context.Context, recv, index, value Value) (Value, error) {
	if recv.kind == KindObject && recv.obj != nil {
		switch data := recv.obj.data.(type) {
		case *arrayData:
			if err := s.ensureMutable(recv); err != nil {
				return Nil, err
			}
			if index.Kind() == KindObject && index.obj != nil {
				if rangeIndex, ok := index.obj.data.(*rangeData); ok {
					start, length := rangeBounds(rangeIndex, len(data.values))
					return s.arrayAssign(data, start, length, value)
				}
			}
			pos, err := s.indexInteger(index)
			if err != nil {
				return Nil, err
			}
			if pos < 0 {
				pos += len(data.values)
			}
			if pos < 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, fmt.Sprintf("index %d too small for array", pos))}
			}
			if err := s.checkArraySize(pos + 1); err != nil {
				return Nil, err
			}
			for len(data.values) <= pos {
				data.values = append(data.values, Nil)
			}
			data.values[pos] = value
			return value, nil
		case *hashData:
			if err := s.ensureMutable(recv); err != nil {
				return Nil, err
			}
			if i, ok, err := s.hashLookupKey(ctx, data, index); err != nil {
				return Nil, err
			} else if ok {
				data.entries[i].value = value
				return value, nil
			}
			if err := s.checkHashSize(len(data.entries) + 1); err != nil {
				return Nil, err
			}
			if index.Kind() == KindString && !data.identity {
				if index.obj == nil || !index.obj.frozen {
					copied := StringValue(index.String())
					copied.obj.frozen = true
					index = copied
				}
			}
			ensureHashIndex(data)
			data.entries = appendHashEntry(data.entries, hashEntry{key: index, value: value})
			data.version++
			addHashIndex(data, len(data.entries)-1)
			return value, nil
		}
	}
	return Nil, fmt.Errorf("mrbvm: %s does not support index assignment", recv.Inspect())
}

func (s *State) kernelP(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	for _, arg := range args {
		fmt.Fprintln(s.stdout, arg.Inspect())
	}
	switch len(args) {
	case 0:
		return Nil, nil
	case 1:
		return args[0], nil
	default:
		// args may be a pooled buffer owned by the caller.
		return ArrayValue(append([]Value(nil), args...)), nil
	}
}

func (s *State) validateRangeBound(low, high Value) error {
	if low.IsNil() || high.IsNil() {
		return nil
	}
	if (low.Kind() == KindFloat && math.IsNaN(low.Float())) ||
		(high.Kind() == KindFloat && math.IsNaN(high.Float())) {
		return &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "bad value for range")}
	}
	return nil
}

func (s *State) rangeEachWithBlock(ctx context.Context, data *rangeData, block Value) (Value, error) {
	if data.low.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate")}
	}
	yield := func(value Value) (bool, error) {
		if _, err := s.callBlock1(ctx, block, value, Nil); err != nil {
			if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
				return false, err
			}
			return false, err
		}
		return true, nil
	}
	if data.low.Kind() == KindInt && (data.high.IsNil() || data.high.Kind() == KindInt) {
		high := int64(0)
		if !data.high.IsNil() {
			high = data.high.Int()
		}
		for i := data.low.Int(); ; i++ {
			if !data.high.IsNil() {
				if data.exclusive && i >= high {
					break
				}
				if !data.exclusive && i > high {
					break
				}
			}
			more, err := yield(IntValue(i))
			if err != nil {
				return Nil, err
			}
			if !more {
				break
			}
			if i == math.MaxInt64 {
				break
			}
		}
		return Nil, nil
	}
	current := data.low
	for {
		if !data.high.IsNil() {
			cmp, err := s.compareValues(ctx, current, data.high, Nil)
			if err != nil {
				return Nil, err
			}
			if cmp > 0 || (data.exclusive && cmp == 0) {
				break
			}
		}
		more, err := yield(current)
		if err != nil {
			return Nil, err
		}
		if !more {
			break
		}
		next, err := s.call(ctx, current, "succ", nil, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		if valuesEqual(next, current) {
			break
		}
		current = next
	}
	return Nil, nil
}

func (s *State) rangeEachMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "each", nil), nil
	}
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not a range")
	}
	data, ok := self.obj.data.(*rangeData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not a range")
	}
	if data.low.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't iterate")}
	}
	yield := func(value Value) (bool, error) {
		if _, err := s.callBlock1(ctx, block, value, Nil); err != nil {
			if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}
	if data.low.Kind() == KindInt && (data.high.IsNil() || data.high.Kind() == KindInt) {
		high := int64(0)
		if !data.high.IsNil() {
			high = data.high.Int()
		}
		for i := data.low.Int(); ; i++ {
			if !data.high.IsNil() {
				if data.exclusive && i >= high {
					break
				}
				if !data.exclusive && i > high {
					break
				}
			}
			more, err := yield(IntValue(i))
			if err != nil {
				return Nil, err
			}
			if !more {
				break
			}
			if i == math.MaxInt64 {
				break
			}
		}
		return self, nil
	}
	current := data.low
	for {
		if !data.high.IsNil() {
			cmp, err := s.compareValues(ctx, current, data.high, Nil)
			if err != nil {
				return Nil, err
			}
			if cmp > 0 || (data.exclusive && cmp == 0) {
				break
			}
		}
		more, err := yield(current)
		if err != nil {
			return Nil, err
		}
		if !more {
			break
		}
		next, err := s.call(ctx, current, "succ", nil, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		if valuesEqual(next, current) {
			break
		}
		current = next
	}
	return self, nil
}

func (s *State) arrayPushMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	need := len(data.values) + len(args)
	if err := s.checkArraySize(need); err != nil {
		return Nil, err
	}
	if len(args) == 1 {
		if err := s.appendArrayValue(data, args[0]); err != nil {
			return Nil, err
		}
		return self, nil
	}
	values := data.values
	if need > cap(values) {
		newCap := cap(values) * 2
		if newCap < 4 {
			newCap = 4
		}
		if newCap < need {
			newCap = need
		}
		grown := make([]Value, len(values), newCap)
		copy(grown, values)
		values = grown
	}
	data.values = append(values, args...)
	return self, nil
}

func (s *State) appendArrayValue(data *arrayData, value Value) error {
	need := len(data.values) + 1
	if err := s.checkArraySize(need); err != nil {
		return err
	}
	values := data.values
	if need > cap(values) {
		newCap := cap(values) * 2
		if newCap < 4 {
			newCap = 4
		}
		grown := make([]Value, len(values), newCap)
		copy(grown, values)
		values = grown
	}
	data.values = append(values, value)
	return nil
}

func (s *State) arraySetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	data, ok := arrayDataOf(self)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	switch len(args) {
	case 0:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments (given 0, expected 2..3)")}
	case 2:
		if rangeData, ok := rangeDataOf(args[0]); ok {
			start, length := rangeBounds(rangeData, len(data.values))
			return s.arrayAssign(data, start, length, args[1])
		}
		return s.setIndex(ctx, self, args[0], args[1])
	case 3:
		start, err := s.indexInteger(args[0])
		if err != nil {
			return Nil, err
		}
		length, err := s.indexInteger(args[1])
		if err != nil {
			return Nil, err
		}
		return s.arrayAssign(data, start, length, args[2])
	default:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 2..3)", len(args)))}
	}
}

func arrayDataOf(value Value) (*arrayData, bool) {
	if value.obj == nil {
		return nil, false
	}
	data, ok := value.obj.data.(*arrayData)
	return data, ok
}

func rangeBounds(data *rangeData, length int) (int, int) {
	start := 0
	end := length - 1
	if !data.low.IsNil() && data.low.Kind() == KindInt {
		start = int(data.low.Int())
		if start < 0 {
			start += length
		}
	}
	if !data.high.IsNil() && data.high.Kind() == KindInt {
		end = int(data.high.Int())
		if end < 0 {
			end += length
		}
		if data.exclusive {
			end--
		}
	}
	if end >= length {
		end = length - 1
	}
	sliceLength := end - start + 1
	if sliceLength < 0 {
		sliceLength = 0
	}
	return start, sliceLength
}

func (s *State) arrayAssign(data *arrayData, start, length int, value Value) (Value, error) {
	if length < 0 {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "negative length")}
	}
	if start < 0 {
		start += len(data.values)
		if start < 0 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index too small for array")}
		}
	}
	var replacement []Value
	if replacementData, ok := arrayDataOf(value); ok {
		replacement = append([]Value(nil), replacementData.values...)
	} else {
		replacement = []Value{value}
	}
	if start > len(data.values) {
		if start-len(data.values) > 1<<20 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.IndexErrorClass, "index too big for array")}
		}
		if err := s.checkArraySize(start); err != nil {
			return Nil, err
		}
		for len(data.values) < start {
			data.values = append(data.values, Nil)
		}
	}
	end := len(data.values)
	if start <= len(data.values) && length <= len(data.values)-start {
		end = start + length
	}
	if end < start {
		end = start
	}
	if err := s.checkArraySize(len(data.values) - (end - start) + len(replacement)); err != nil {
		return Nil, err
	}
	result := make([]Value, 0, len(data.values)-(end-start)+len(replacement))
	result = append(result, data.values[:start]...)
	result = append(result, replacement...)
	result = append(result, data.values[end:]...)
	data.values = result
	return value, nil
}

func (s *State) hashSetMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 {
		return Nil, fmt.Errorf("mrbvm: Hash#[]= expects two arguments")
	}
	return s.setIndex(ctx, self, args[0], args[1])
}

func copyClassMap(source map[string]*method) map[string]*method {
	if len(source) == 0 {
		return nil
	}
	target := make(map[string]*method, len(source))
	for name, m := range source {
		target[name] = m
	}
	return target
}

func copyOwnedClassMap(source map[string]*method, owner *Class) map[string]*method {
	if len(source) == 0 {
		return nil
	}
	target := make(map[string]*method, len(source))
	for name, m := range source {
		copied := *m
		copied.owner = owner
		target[name] = &copied
	}
	return target
}

func copyBoolMap(source map[string]bool) map[string]bool {
	if len(source) == 0 {
		return nil
	}
	target := make(map[string]bool, len(source))
	for name, value := range source {
		target[name] = value
	}
	return target
}

func copyConstants(source map[string]Value) map[string]Value {
	if len(source) == 0 {
		return nil
	}
	target := make(map[string]Value, len(source))
	for name, value := range source {
		target[name] = value
	}
	return target
}

func (s *State) duplicateClass(source *Class) *Class {
	name := "#<Class>"
	if source.isModule {
		name = "#<Module>"
	}
	super := source.super
	if source == s.ArrayClass || source == s.StringClass || source == s.HashClass ||
		source == s.RangeClass || source == s.RegexpClass || source == s.ExceptionClass ||
		source == s.ProcClass || source == s.TimeClass || source == s.FiberClass {
		super = source
	}
	duplicate := newClass(name, super)
	duplicate.isModule = source.isModule
	duplicate.methods = copyOwnedClassMap(source.methods, duplicate)
	duplicate.classMethods = copyOwnedClassMap(source.classMethods, duplicate)
	duplicate.constants = copyConstants(source.constants)
	duplicate.classVars = copyConstants(source.classVars)
	duplicate.privateMethods = copyBoolMap(source.privateMethods)
	duplicate.protectedMethods = copyBoolMap(source.protectedMethods)
	duplicate.privateClassMethods = copyBoolMap(source.privateClassMethods)
	duplicate.protectedClassMethods = copyBoolMap(source.protectedClassMethods)
	duplicate.undefMethods = copyBoolMap(source.undefMethods)
	duplicate.privateConstants = copyBoolMap(source.privateConstants)
	duplicate.deprecatedConstants = copyBoolMap(source.deprecatedConstants)
	duplicate.lexicalOuter = source.lexicalOuter
	duplicate.included = append([]*Class(nil), source.included...)
	duplicate.prepended = append([]*Class(nil), source.prepended...)
	s.ensureClassObject(duplicate)
	return duplicate
}

func copyObjectIvars(obj *Object) []ivarEntry {
	if len(obj.ivars) == 0 {
		return nil
	}
	return append([]ivarEntry(nil), obj.ivars...)
}

func (s *State) objectDupMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil || self.Kind() == KindSymbol || self.Kind() == KindBigInt {
		return self, nil
	}
	var duplicate Value
	switch data := self.obj.data.(type) {
	case *stringData:
		duplicate = StringValue(data.str())
	case *arrayData:
		duplicate = ArrayValue(append([]Value(nil), data.values...))
	case *hashData:
		duplicate = makeHashValue(append([]hashEntry(nil), data.entries...))
		if copyData, ok := duplicate.obj.data.(*hashData); ok {
			copyData.defaultValue = data.defaultValue
			copyData.defaultProc = data.defaultProc
			copyData.identity = data.identity
		}
	case *rangeData:
		duplicate = RangeValue(data.low, data.high, data.exclusive)
	case *timeData:
		duplicate = s.newTimeValue(data.value)
	case *exceptionData:
		copyData := *data
		copyData.backtrace = append([]string(nil), data.backtrace...)
		duplicate = ObjectValue(&Object{class: self.obj.class, data: &copyData})
	case *Class:
		duplicate = s.classValue(s.duplicateClass(data))
	case *blockData:
		copyData := *data
		duplicate = ObjectValue(&Object{data: &copyData})
	case *setData:
		copyData := newSetData()
		copyData.entries.entries = append([]hashEntry(nil), data.entries.entries...)
		duplicate = ObjectValue(&Object{class: self.obj.class, data: copyData})
	case *structData:
		duplicate = ObjectValue(&Object{class: self.obj.class, data: &structData{values: append([]Value(nil), data.values...)}})
	case *bindingData:
		copyData := *data
		copyData.env = copyEnvironmentChain(data.env)
		duplicate = ObjectValue(&Object{class: self.obj.class, data: &copyData})
	case *matchData:
		// MatchData#dup leaves the copy without match data; inspect still
		// answers about the object while the other readers raise.
		duplicate = ObjectValue(&Object{class: self.obj.class})
	default:
		duplicate = ObjectValue(&Object{class: self.obj.class})
	}
	if duplicate.obj != nil {
		duplicate.obj.class = self.obj.class
		duplicate.obj.ivars = copyObjectIvars(self.obj)
		if classIsData(self.obj.class) {
			duplicate.obj.frozen = true
		}
	}
	return duplicate, nil
}

func (s *State) objectRespondToMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) < 1 || len(args) > 2 {
		return Nil, argumentCountError(s, len(args), "1..2")
	}
	if args[0].Kind() != KindSymbol && args[0].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "method name must be a Symbol or String")}
	}
	name := args[0].String()
	includePrivate := len(args) == 2 && args[1].IsTruthy()
	if class, ok := s.asClass(self); ok {
		if m, found := class.lookupClassMethod(name); found && !m.notImplemented {
			if includePrivate || (!class.privateClassMethods[name] && !class.protectedClassMethods[name]) {
				return True, nil
			}
		}
		singleton := s.classOf(self)
		if m, found := singleton.lookup(name); found && !m.notImplemented {
			owner := m.owner
			if owner == nil {
				owner = singleton
			}
			if includePrivate || (!owner.privateMethods[name] && !owner.protectedMethods[name]) {
				return True, nil
			}
		}
	} else {
		class := s.classOf(self)
		m, found := class.lookup(name)
		if found {
			if m.notImplemented {
				return False, nil
			}
			owner := m.owner
			if owner == nil {
				owner = class
			}
			if includePrivate || (!owner.privateMethods[name] && !owner.protectedMethods[name]) {
				return True, nil
			}
		}
	}
	if hook, found := s.classOf(self).lookup("respond_to_missing?"); found && !hook.notImplemented {
		result, err := s.invoke(ctx, hook, self, []Value{SymbolValue(name), BoolValue(includePrivate)}, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		return BoolValue(result.IsTruthy()), nil
	}
	return False, nil
}

func (s *State) methodMissingDefined(class *Class) bool {
	_, found := class.lookup("method_missing")
	return found
}

func (s *State) kernelLambdaMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.Kind() == KindObject && block.obj != nil {
		if data, ok := block.obj.data.(*blockData); ok {
			copyData := *data
			copyData.strict = true
			return makeBlockValue(copyData), nil
		}
	}
	return s.kernelProcMethod(ctx, self, args, kw, block)
}

func (s *State) kernelProcMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no block given")}
	}
	if class, ok := s.asClass(self); ok && class != s.ProcClass && s.classIsSubclass(class, s.ProcClass) {
		var data any
		switch payload := block.obj.data.(type) {
		case *blockData:
			copyData := *payload
			data = &copyData
		case *nativeBlockData:
			copyData := *payload
			data = &copyData
		default:
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "block is not a Proc")}
		}
		instance := ObjectValue(&Object{class: class, data: data})
		if m, ok := class.lookup("initialize"); ok {
			if _, err := s.invoke(ctx, m, instance, args, kw, block); err != nil {
				return Nil, err
			}
		}
		return instance, nil
	}
	return block, nil
}

func (s *State) procArityMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.Kind() == KindObject && self.obj != nil {
		switch data := self.obj.data.(type) {
		case *blockData:
			return IntValue(procArity(data)), nil
		case *nativeBlockData:
			if data.hasArity {
				return IntValue(int64(data.arity)), nil
			}
		}
	}
	return IntValue(-1), nil
}

func procArity(data *blockData) int64 {
	if data.irep == nil {
		return 0
	}
	first, err := bytecode.DecodeInstruction(data.irep.Code, 0)
	if err != nil || first.Op != bytecode.OpENTER || len(first.Operands) == 0 {
		return 0
	}
	aspec := first.Operands[0]
	req := int64((aspec >> 18) & 0x1f)
	opt := int64((aspec >> 13) & 0x1f)
	rest := (aspec>>12)&1 != 0
	post := int64((aspec >> 7) & 0x1f)
	key := int64((aspec >> 2) & 0x1f)
	kdict := (aspec>>1)&1 != 0
	min := req + post
	if key > 0 && procHasRequiredKeyword(data.irep, first, int(opt), int(key)) {
		min++
	}
	if rest {
		return -(min + 1)
	}
	kw := int64(0)
	if key > 0 || kdict {
		kw = 1
	}
	if data.strict && req+opt+post+kw != min {
		return -(min + 1)
	}
	return min
}

func procHasRequiredKeyword(irep *Irep, enter bytecode.Instruction, opt, key int) bool {
	pc := enter.Offset + enter.Size
	if opt > 0 {
		pc += opt * 3
		jump, err := bytecode.DecodeInstruction(irep.Code, pc)
		if err != nil || jump.Op != bytecode.OpJMP {
			return false
		}
		target, err := bytecode.JumpTarget(jump)
		if err != nil {
			return false
		}
		pc = target
	}
	for i := 0; i < key; i++ {
		in, err := bytecode.DecodeInstruction(irep.Code, pc)
		if err != nil {
			return false
		}
		if in.Op == bytecode.OpKARG {
			return true
		}
		if in.Op != bytecode.OpKEY_P {
			return false
		}
		pc += in.Size
		in, err = bytecode.DecodeInstruction(irep.Code, pc)
		if err != nil || in.Op != bytecode.OpJMPIF || len(in.Operands) < 2 {
			return false
		}
		target := in.Offset + in.Size + int(int16(uint16(in.Operands[1])))
		pc = target
		in, err = bytecode.DecodeInstruction(irep.Code, pc)
		if err != nil || in.Op != bytecode.OpKARG {
			return false
		}
		pc += in.Size
	}
	return false
}

func procBlockData(value Value) (*blockData, bool) {
	if value.Kind() == KindObject && value.obj != nil {
		data, ok := value.obj.data.(*blockData)
		return data, ok
	}
	return nil, false
}

func (s *State) procEqualMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return False, nil
	}
	left, leftOK := procBlockData(self)
	right, rightOK := procBlockData(args[0])
	if !leftOK || !rightOK {
		return BoolValue(identicalValue(self, args[0])), nil
	}
	return BoolValue(left.irep == right.irep && left.env == right.env), nil
}

func (s *State) procHashMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if data, ok := procBlockData(self); ok {
		return IntValue(fnvString(fmt.Sprintf("%p/%p", data.irep, data.env), 1469598103934665603, 1099511628211)), nil
	}
	return IntValue(hashValue(self, map[*Object]bool{})), nil
}

func (s *State) invokeMethodMissing(ctx context.Context, recv Value, name string, args []Value, kw Value, block Value) (Value, error) {
	if name != "method_missing" {
		if m, found := s.classOf(recv).lookup("method_missing"); found {
			callArgs := make([]Value, 0, len(args)+1)
			callArgs = append(callArgs, SymbolValue(name))
			callArgs = append(callArgs, args...)
			return s.invoke(ctx, m, recv, callArgs, kw, block)
		}
	}
	return Nil, &unwindSignal{kind: unwindException, value: s.newMethodError(name, recv, args)}
}

func (s *State) newMethodError(name string, recv Value, args []Value) Value {
	message := fmt.Sprintf("undefined method '%s' for %s", name, s.classOf(recv).name)
	exception := newException(s.NoMethodErrorClass, message)
	if data, ok := exception.obj.data.(*exceptionData); ok {
		data.name = SymbolValue(name)
		data.receiver = recv
		data.receiverSet = true
		data.args = ArrayValue(append([]Value(nil), args...))
	}
	s.attachImplicitCause(exception)
	return exception
}

func constantOwner(class *Class, name string) *Class {
	for _, current := range classAncestors(class) {
		if _, found := current.constants[name]; found {
			return current
		}
	}
	return nil
}

func (s *State) renameClassConstant(class *Class, path string) {
	s.renameClassConstantPermanent(class, path, true)
}

func (s *State) renameClassConstantPermanent(class *Class, path string, permanent bool) {
	class.name = path
	class.temporaryName = !permanent
	class.permanentName = permanent
	for name, value := range class.constants {
		child, ok := s.asClass(value)
		if !ok {
			continue
		}
		s.renameClassConstantPermanent(child, path+"::"+name, permanent)
	}
}

func (s *State) nameClassConstant(value Value, outer *Class, name string) {
	class, ok := s.asClass(value)
	if !ok {
		return
	}
	if class.permanentName {
		return
	}
	path := name
	if outer != nil && outer != s.ObjectClass {
		path = classDisplayName(outer) + "::" + name
	}
	permanent := outer == nil || outer == s.ObjectClass || outer.permanentName
	s.renameClassConstantPermanent(class, path, permanent)
}

func (s *State) newPrivateConstError(name string, recv Value) Value {
	class, _ := s.asClass(recv)
	path := name
	if class != nil {
		path = classDisplayName(class) + "::" + name
	}
	exception := newException(s.NameErrorClass, "private constant "+path+" referenced")
	if data, ok := exception.obj.data.(*exceptionData); ok {
		data.name = SymbolValue(name)
		data.receiver = recv
		data.receiverSet = true
	}
	return exception
}

func (s *State) newConstError(name string, recv Value) Value {
	exception := newException(s.NameErrorClass, "uninitialized constant "+name)
	if data, ok := exception.obj.data.(*exceptionData); ok {
		data.name = SymbolValue(name)
		data.receiver = recv
		data.receiverSet = true
	}
	return exception
}

func (s *State) newNameError(name string, recv Value) Value {
	exception := newException(s.NameErrorClass, "undefined method '"+name+"'")
	if data, ok := exception.obj.data.(*exceptionData); ok {
		data.name = SymbolValue(name)
		data.receiver = recv
		data.receiverSet = true
	}
	s.attachImplicitCause(exception)
	return exception
}

func (s *State) attachImplicitCause(exception Value) {
	if s.currentException.IsNil() || s.currentException.obj == exception.obj {
		return
	}
	if data, ok := exception.obj.data.(*exceptionData); ok {
		if data.cause.IsNil() && !causeChainContains(s.currentException, exception) {
			data.cause = s.currentException
		}
	}
}

func (s *State) kernelRaise(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	causeGiven := false
	cause := Nil
	otherKeywords := false
	if kw.Kind() == KindObject && kw.obj != nil {
		if entries, ok := kw.obj.data.(*hashData); ok {
			for _, entry := range entries.entries {
				if entry.key.Kind() == KindSymbol && entry.key.String() == "cause" {
					cause = entry.value
					causeGiven = true
				} else {
					otherKeywords = true
				}
			}
		}
	}
	if len(args) == 0 {
		if !causeGiven && !s.currentException.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: s.currentException}
		}
		if causeGiven && s.currentException.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "only cause is given with no arguments")}
		}
		if !s.currentException.IsNil() {
			return Nil, &unwindSignal{kind: unwindException, value: s.currentException}
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.RuntimeErrorClass, "")}
	}

	var class *Class
	var message string
	var exception Value
	switch {
	case len(args) == 1:
		if argClass, ok := s.asClass(args[0]); ok {
			class = argClass
			message = argClass.name
			if otherKeywords {
				message = kw.ToS()
			}
		} else if args[0].Kind() == KindObject && args[0].obj != nil {
			if _, ok := args[0].obj.data.(*exceptionData); ok {
				exception = args[0]
			} else {
				class = s.RuntimeErrorClass
				message = args[0].ToS()
			}
		} else {
			class = s.RuntimeErrorClass
			message = args[0].ToS()
		}
	default:
		argClass, ok := s.asClass(args[0])
		if !ok {
			return Nil, fmt.Errorf("mrbvm: exception class or instance expected")
		}
		class = argClass
		message = args[1].ToS()
	}
	if exception.IsNil() {
		exception = newException(class, message)
	}
	data, ok := exception.obj.data.(*exceptionData)
	if !ok {
		return Nil, &unwindSignal{kind: unwindException, value: exception}
	}
	if exception.obj.frozen {
		return Nil, &unwindSignal{kind: unwindException, value: exception}
	}
	if causeGiven && !cause.IsNil() {
		if cause.obj == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "exception object expected")}
		}
		if _, ok := cause.obj.data.(*exceptionData); !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "exception object expected")}
		}
		if cause.obj == exception.obj {
			cause = Nil
		} else {
			if causeChainContains(cause, exception) {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "circular causes")}
			}
			data.cause = cause
		}
	} else if !causeGiven {
		if data.cause.IsNil() && !s.currentException.IsNil() && s.currentException.obj != exception.obj &&
			!causeChainContains(s.currentException, exception) {
			data.cause = s.currentException
		}
	}
	return Nil, &unwindSignal{kind: unwindException, value: exception}
}

func causeChainContains(cause, exception Value) bool {
	seen := make(map[*Object]bool)
	for current := cause; !current.IsNil(); {
		if current.obj == nil {
			break
		}
		if current.obj == exception.obj {
			return true
		}
		if seen[current.obj] {
			break
		}
		seen[current.obj] = true
		data, ok := current.obj.data.(*exceptionData)
		if !ok {
			break
		}
		current = data.cause
	}
	return false
}

func (s *State) exceptionMessageMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	return StringValue(exceptionMessage(self)), nil
}

func (s *State) exceptionInspectMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	class := s.classOf(self)
	message := exceptionMessage(self)
	if message == "" {
		return StringValue(class.name), nil
	}
	return StringValue("#<" + class.name + ": " + message + ">"), nil
}

func (s *State) captureBacktrace() []string {
	if len(s.frames) == 0 {
		return nil
	}
	lines := make([]string, 0, len(s.frames))
	for i := len(s.frames) - 1; i >= 0; i-- {
		// Frames usually raise from the same line repeatedly, so cache the
		// formatted file:line instead of building it on every exception.
		frame := &s.frames[i]
		if frame.lineText == "" || frame.lineTextFor != frame.line {
			file := frame.irep.Filename
			if file == "" {
				file = "unknown"
			}
			frame.lineText = file + ":" + strconv.Itoa(frame.line)
			if frame.method != "" {
				frame.lineText += ":in " + frame.method
			}
			frame.lineTextFor = frame.line
		}
		lines = append(lines, frame.lineText)
	}
	return lines
}

func (s *State) ensureBacktrace(value Value) {
	if value.obj == nil {
		return
	}
	if data, ok := value.obj.data.(*exceptionData); ok && len(data.backtrace) == 0 {
		data.backtrace = s.captureBacktrace()
	}
}

func (s *State) arraySortMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	values := make([]Value, len(data.values))
	copy(values, data.values)
	copyValue := ArrayValue(values)
	return s.arraySortBangMethod(ctx, copyValue, args, kw, block)
}

func (s *State) arraySortBangMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if err := s.ensureMutable(self); err != nil {
		return Nil, err
	}
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	for i := 1; i < len(data.values); i++ {
		for j := i; j > 0; j-- {
			cmp, err := s.compareValues(ctx, data.values[j-1], data.values[j], block)
			if err != nil {
				return Nil, err
			}
			if cmp <= 0 {
				break
			}
			data.values[j-1], data.values[j] = data.values[j], data.values[j-1]
		}
	}
	return self, nil
}

func (s *State) compareValues(ctx context.Context, left, right Value, block Value) (int, error) {
	if !block.IsNil() {
		result, err := s.callBlock2(ctx, block, left, right, Nil)
		if err != nil {
			return 0, err
		}
		return s.orderingResult(ctx, left, right, result)
	}
	if !s.bopRedefined {
		if cmp, ok := compareNative(left, right); ok {
			return cmp, nil
		}
	}
	args := s.acquireValues(1)
	args[0] = right
	result, err := s.call(ctx, left, "<=>", args, Nil, Nil)
	s.releaseValues(args)
	if err != nil {
		return 0, err
	}
	return s.orderingResult(ctx, left, right, result)
}

func (s *State) orderingResult(ctx context.Context, left, right, result Value) (int, error) {
	switch result.Kind() {
	case KindInt:
		return compareSign(result.Int()), nil
	case KindBigInt:
		value, _ := result.BigInt()
		return value.Sign(), nil
	case KindFloat:
		value := result.Float()
		if math.IsNaN(value) {
			return 0, nil
		}
		switch {
		case value < 0:
			return -1, nil
		case value > 0:
			return 1, nil
		default:
			return 0, nil
		}
	case KindNil:
		return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass,
			"comparison of "+s.classOf(left).name+" with "+s.classOf(right).name+" failed")}
	case KindObject:
		greater, err := s.call(ctx, result, ">", []Value{IntValue(0)}, Nil, Nil)
		if err != nil {
			return 0, err
		}
		if greater.IsTruthy() {
			return 1, nil
		}
		less, err := s.call(ctx, result, "<", []Value{IntValue(0)}, Nil, Nil)
		if err != nil {
			return 0, err
		}
		if less.IsTruthy() {
			return -1, nil
		}
		return 0, nil
	default:
		return 0, nil
	}
}

func compareSign(value int64) int {
	switch {
	case value < 0:
		return -1
	case value > 0:
		return 1
	default:
		return 0
	}
}

func (s *State) arraySValueMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.obj == nil {
		return Nil, nil
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return self, nil
	}
	switch len(data.values) {
	case 0:
		return Nil, nil
	case 1:
		return data.values[0], nil
	default:
		return self, nil
	}
}

func (s *State) arraySValueEqMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 {
		return False, nil
	}
	value, err := s.arraySValueMethod(ctx, self, nil, Nil, Nil)
	if err != nil {
		return Nil, err
	}
	return BoolValue(valuesEqual(value, args[0])), nil
}

func (s *State) arrayCaseEqMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 1 || self.obj == nil {
		return False, nil
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return False, nil
	}
	for _, value := range data.values {
		if class, ok := s.asClass(value); ok && s.isA(args[0], class) {
			return True, nil
		}
		if valuesEqual(value, args[0]) {
			return True, nil
		}
	}
	return False, nil
}

func (s *State) arrayMapMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "map", nil), nil
	}
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	values := make([]Value, 0, len(data.values))
	for _, value := range data.values {
		result, err := s.callBlock1(ctx, block, value, Nil)
		if err != nil {
			if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
				return br.value, nil
			}
			return Nil, err
		}
		values = append(values, result)
	}
	return ArrayValue(values), nil
}

func (s *State) arrayEachMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if block.IsNil() {
		return s.toEnum(self, "each", nil), nil
	}
	if self.obj == nil {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	data, ok := self.obj.data.(*arrayData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: not an array")
	}
	// A plain blockData block is by far the most common case for Array#each.
	// Invoke it directly so the loop does not go through callBlock1/callBlock
	// and their symbol/native dispatch on every element.
	if block.Kind() == KindObject && block.obj != nil {
		if blockBody, ok := block.obj.data.(*blockData); ok {
			var arg [1]Value
			for _, value := range data.values {
				arg[0] = value
				_, err := s.executeFrame(ctx, blockBody.irep, blockBody.self, blockBody.targetClass, arg[:], Nil, Nil, blockBody.env, blockBody.mid, blockBody.owner, blockBody.cref, blockBody.program, blockBody.strict)
				if err != nil {
					if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
						return br.value, nil
					}
					return Nil, err
				}
			}
			return self, nil
		}
	}
	for _, value := range data.values {
		_, err := s.callBlock1(ctx, block, value, Nil)
		if err != nil {
			if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
				return br.value, nil
			}
			return Nil, err
		}
	}
	return self, nil
}

func (s *State) procCallMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if self.Kind() == KindObject && self.obj != nil {
		if data, ok := self.obj.data.(*blockData); ok {
			if data.strict && data.targetClass != nil && data.visibility != blockVisibilityInherit {
				saved := data.targetClass.defaultVisibility
				data.targetClass.defaultVisibility = data.visibility.String()
				defer func() { data.targetClass.defaultVisibility = saved }()
			}
			result, err := s.executeFrame(ctx, data.irep, data.self, data.targetClass, args, kw, block, data.env, data.mid, data.owner, data.cref, data.program, data.strict)
			if sig, ok := err.(*unwindSignal); ok && sig.kind == unwindBreak && sig.target == nil {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "break from proc-closure")}
			}
			return result, err
		}
	}
	if self.obj != nil {
		if native, ok := self.obj.data.(*nativeBlockData); ok && native.fnFull != nil {
			return native.fnFull(ctx, args, kw, block)
		}
	}
	return s.callBlock(ctx, self, args, kw)
}

func (s *State) callBlockWithSelfAndBlock(ctx context.Context, block Value, self Value, args []Value, kw Value, passedBlock Value) (Value, error) {
	if block.Kind() == KindObject && block.obj != nil {
		if data, ok := block.obj.data.(*blockData); ok {
			copyData := *data
			copyData.self = self
			if target, ok := s.asClass(self); ok {
				copyData.targetClass = target
			} else if self.obj != nil {
				if self.obj.singleton == nil {
					original := s.classOf(self)
					self.obj.singleton = newClass("#<Class>", original)
					s.ensureClassObject(self.obj.singleton)
				}
				copyData.targetClass = self.obj.singleton
			}
			return s.executeFrame(ctx, copyData.irep, self, copyData.targetClass, args, kw, passedBlock, copyData.env, copyData.mid, copyData.owner, copyData.cref, copyData.program, copyData.strict)
		}
	}
	return s.callBlock(ctx, block, args, kw)
}

func (s *State) callBlockWithSelf(ctx context.Context, block Value, self Value, args []Value, kw Value) (Value, error) {
	if block.Kind() == KindObject && block.obj != nil {
		if data, ok := block.obj.data.(*blockData); ok {
			copyData := *data
			copyData.self = self
			if target, ok := s.asClass(self); ok {
				copyData.targetClass = target
			} else if self.obj != nil {
				if self.obj.singleton == nil {
					original := s.classOf(self)
					self.obj.singleton = newClass("#<Class>", original)
					s.ensureClassObject(self.obj.singleton)
				}
				copyData.targetClass = self.obj.singleton
			}
			return s.executeFrame(ctx, copyData.irep, self, copyData.targetClass, args, kw, Nil, copyData.env, copyData.mid, copyData.owner, copyData.cref, copyData.program, copyData.strict)
		}
	}
	return s.callBlock(ctx, block, args, kw)
}

// callBlock1 invokes a block with one argument without heap-allocating an
// argument slice for the common case.
// callHashPairBlock invokes a block for a Hash entry. Hash iteration yields
// a single [key, value] pair; a block with |k, v| destructures it.
func (s *State) callHashPairBlock(ctx context.Context, block Value, entry hashEntry, kw Value) (Value, error) {
	var buffer [1]Value
	buffer[0] = ArrayValue([]Value{entry.key, entry.value})
	return s.callBlock(ctx, block, buffer[:], kw)
}

func (s *State) callBlock1(ctx context.Context, block Value, arg Value, kw Value) (Value, error) {
	var buffer [1]Value
	buffer[0] = arg
	if block.Kind() == KindObject && block.obj != nil {
		if data, ok := block.obj.data.(*blockData); ok {
			return s.executeFrame(ctx, data.irep, data.self, data.targetClass, buffer[:], kw, Nil, data.env, data.mid, data.owner, data.cref, data.program, data.strict)
		}
	}
	return s.callBlock(ctx, block, buffer[:], kw)
}

// callBlock2 invokes a block with two arguments without heap-allocating an
// argument slice for the common case.
func (s *State) callBlock2(ctx context.Context, block Value, first, second Value, kw Value) (Value, error) {
	var buffer [2]Value
	buffer[0] = first
	buffer[1] = second
	if block.Kind() == KindObject && block.obj != nil {
		if data, ok := block.obj.data.(*blockData); ok {
			return s.executeFrame(ctx, data.irep, data.self, data.targetClass, buffer[:], kw, Nil, data.env, data.mid, data.owner, data.cref, data.program, data.strict)
		}
	}
	return s.callBlock(ctx, block, buffer[:], kw)
}

func (s *State) callBlock(ctx context.Context, block Value, args []Value, kw Value) (Value, error) {
	if block.Kind() == KindSymbol {
		proc, err := s.call(ctx, block, "to_proc", nil, Nil, Nil)
		if err != nil {
			return Nil, err
		}
		return s.callBlock(ctx, proc, args, kw)
	}
	if block.Kind() != KindObject || block.obj == nil {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "no block given (yield)")}
	}
	if data, ok := block.obj.data.(*nativeBlockData); ok {
		// Native blocks may retain the slice; callers such as callBlock1
		// pass stack-backed buffers.
		if data.fnFull != nil {
			return data.fnFull(ctx, append([]Value(nil), args...), kw, Nil)
		}
		return data.fn(ctx, append([]Value(nil), args...))
	}
	data, ok := block.obj.data.(*blockData)
	if !ok {
		return Nil, fmt.Errorf("mrbvm: value is not a block")
	}
	return s.executeFrame(ctx, data.irep, data.self, data.targetClass, args, kw, Nil, data.env, data.mid, data.owner, data.cref, data.program, data.strict)
}

func (s *State) kernelPrint(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	for _, arg := range args {
		fmt.Fprint(s.stdout, arg.ToS())
		if s.outputBudget != nil && s.outputBudget.exceeded {
			return Nil, errOutputLimit
		}
	}
	return Nil, nil
}

func (s *State) kernelPuts(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) == 0 {
		fmt.Fprintln(s.stdout)
		return Nil, nil
	}
	for _, arg := range args {
		if arg.Kind() == KindObject && arg.obj != nil {
			if value, ok := arg.obj.data.(*arrayData); ok {
				for _, item := range value.values {
					fmt.Fprintln(s.stdout, item.ToS())
				}
				continue
			}
		}
		fmt.Fprintln(s.stdout, arg.ToS())
	}
	if s.outputBudget != nil && s.outputBudget.exceeded {
		return Nil, errOutputLimit
	}
	return Nil, nil
}

func (s *State) newVisibilityError(kind, name string, recv Value) Value {
	exception := newException(s.NoMethodErrorClass, fmt.Sprintf("%s method '%s' called for %s", kind, name, s.classOf(recv).name))
	if data, ok := exception.obj.data.(*exceptionData); ok {
		data.name = SymbolValue(name)
		data.receiver = recv
		data.receiverSet = true
	}
	return exception
}

// methodVisibilityCouldFail reports whether visibilityErrorForMethod could
// reject this send. The common case (a public method on a receiver different
// from self) has empty private/protected tables on the method's owner.
// methodVisibilityMightFail reports whether methodVisibilityCouldFail can
// ever return true for m, independent of the receiver and caller values.
func (s *State) methodVisibilityMightFail(m *method) bool {
	if s.privateMethodCount == 0 && s.protectedCount == 0 {
		return false
	}
	owner := m.owner
	if owner == nil {
		return true
	}
	if len(owner.privateMethods) != 0 {
		return true
	}
	return s.protectedCount > 0 && len(owner.protectedMethods) != 0
}

func (s *State) methodVisibilityCouldFail(m *method, recv, self Value) bool {
	if s.privateMethodCount == 0 && s.protectedCount == 0 {
		return false
	}
	if self.obj != nil && recv.obj == self.obj {
		return false
	}
	owner := m.owner
	if owner == nil {
		return true
	}
	if len(owner.privateMethods) != 0 {
		return true
	}
	return s.protectedCount > 0 && len(owner.protectedMethods) != 0
}

func (s *State) visibilityErrorForMethod(m *method, recv, self Value, name string) error {
	if s.privateMethodCount == 0 && s.protectedCount == 0 {
		return nil
	}
	if self.obj != nil && recv.obj == self.obj {
		return nil
	}
	owner := m.owner
	if owner == nil {
		owner = s.classOf(recv)
	}
	if owner.privateMethods[name] {
		return &unwindSignal{kind: unwindException, value: s.newVisibilityError("private", name, recv)}
	}
	if s.protectedCount > 0 && owner.protectedMethods[name] {
		callerClass := s.classOf(self)
		if callerClass != owner && !s.classIsSubclass(callerClass, owner) {
			return &unwindSignal{kind: unwindException, value: s.newVisibilityError("protected", name, recv)}
		}
	}
	return nil
}

func (s *State) privateCallError(recv, self Value, name string) error {
	if s.privateMethodCount == 0 && s.protectedCount == 0 && s.classPrivateCount == 0 {
		return nil
	}
	if self.obj != nil && recv.obj == self.obj {
		return nil
	}
	if class, ok := s.asClass(recv); ok {
		callerClass, _ := s.asClass(self)
		class = attachedClass(class)
		callerClass = attachedClass(callerClass)
		for _, current := range classAncestors(class) {
			if current.privateClassMethods[name] && current.singletonOf == nil {
				if self.obj == nil || self.obj != recv.obj {
					return &unwindSignal{kind: unwindException, value: s.newVisibilityError("private", name, recv)}
				}
			}
			if current.protectedClassMethods[name] {
				allowed := callerClass != nil && (callerClass == current || s.classIsSubclass(callerClass, current))
				if !allowed {
					return &unwindSignal{kind: unwindException, value: s.newVisibilityError("protected", name, recv)}
				}
			}
		}
		if class.privateClassMethods[name] {
			return &unwindSignal{kind: unwindException, value: s.newVisibilityError("private", name, recv)}
		}
		if _, found := class.lookupClassMethod(name); found {
			return nil
		}
	}
	class := s.classOf(recv)
	m, found := class.lookup(name)
	if !found {
		return nil
	}
	owner := m.owner
	if owner == nil {
		owner = class
	}
	if owner.privateMethods[name] {
		return &unwindSignal{kind: unwindException, value: s.newVisibilityError("private", name, recv)}
	}
	if owner.protectedMethods[name] {
		callerClass := s.classOf(self)
		allowed := callerClass == owner || s.classIsSubclass(callerClass, owner)
		if allowed {
			return nil
		}
		return &unwindSignal{kind: unwindException, value: s.newVisibilityError("protected", name, recv)}
	}
	return nil
}

func (s *State) installEnumChainCompat() {
	lazyVal := s.EnumeratorClass.constants["Lazy"]
	if lazyClass, ok := s.asClass(lazyVal); ok && lazyClass != nil {
		toEnum := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
			meth := "each"
			rest := []Value(nil)
			if len(args) > 0 {
				meth = args[0].String()
				rest = append([]Value(nil), args[1:]...)
			}
			return ObjectValue(&Object{class: lazyClass, data: &enumeratorData{
				collect: func(ctx context.Context, yield func([]Value) (Value, error)) (Value, error) {
					blk := nativeBlockValue(s.ProcClass, func(ctx context.Context, raw []Value) (Value, error) {
						return yield(raw)
					})
					return s.call(ctx, self, meth, rest, Nil, blk)
				},
			}}), nil
		}
		lazyClass.define("to_enum", toEnum)
		lazyClass.define("enum_for", toEnum)
	}
	chainVal := s.EnumeratorClass.constants["Chain"]
	chainClass, ok := s.asClass(chainVal)
	if !ok || chainClass == nil {
		return
	}
	chainClass.define("each", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if block.IsNil() {
			return s.toEnum(self, "each", nil), nil
		}
		enumsVal := Nil
		if self.obj != nil {
			enumsVal = self.obj.ivar("@enums")
		}
		enums, ok := arrayDataOf(enumsVal)
		if !ok {
			return self, nil
		}
		for i := 0; i < len(enums.values); i++ {
			if self.obj != nil {
				self.obj.setIvar("@pos", IntValue(int64(i)))
			}
			e := enums.values[i]
			if ad, ok := arrayDataOf(e); ok {
				for _, v := range ad.values {
					if _, err := s.callBlock1(ctx, block, v, Nil); err != nil {
						if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
							return br.value, nil
						}
						return Nil, err
					}
				}
				continue
			}
			if rd, ok := rangeDataOf(e); ok {
				_, err := s.rangeEachWithBlock(ctx, rd, block)
				if err != nil {
					if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
						return br.value, nil
					}
					return Nil, err
				}
				continue
			}
			_, err := s.call(ctx, e, "each", nil, Nil, block)
			if err != nil {
				if br, ok := err.(*unwindSignal); ok && br.kind == unwindBreak {
					return br.value, nil
				}
				return Nil, err
			}
		}
		return self, nil
	})
	chainClass.define("rewind", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		enumsVal := Nil
		if self.obj != nil {
			enumsVal = self.obj.ivar("@enums")
		}
		enums, ok := arrayDataOf(enumsVal)
		if !ok {
			return self, nil
		}
		posVal := Nil
		if self.obj != nil {
			posVal = self.obj.ivar("@pos")
		}
		pos := -1
		if posVal.Kind() == KindInt {
			pos = int(posVal.Int())
		}
		for pos >= 0 && pos < len(enums.values) {
			e := enums.values[pos]
			if _, found := s.classOf(e).lookup("rewind"); found {
				if _, err := s.call(ctx, e, "rewind", nil, Nil, Nil); err != nil {
					return Nil, err
				}
			}
			pos--
		}
		if self.obj != nil {
			self.obj.setIvar("@pos", IntValue(int64(pos)))
		}
		return self, nil
	})
	chainClass.define("size", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		enumsVal := Nil
		if self.obj != nil {
			enumsVal = self.obj.ivar("@enums")
		}
		enums, ok := arrayDataOf(enumsVal)
		if !ok {
			return Nil, nil
		}
		total := int64(0)
		for _, e := range enums.values {
			if _, ok := rangeDataOf(e); ok {
				return Nil, nil
			}
			if _, found := s.classOf(e).lookup("size"); !found {
				return Nil, nil
			}
			sz, err := s.call(ctx, e, "size", nil, Nil, Nil)
			if err != nil {
				return Nil, err
			}
			if sz.IsNil() {
				return Nil, nil
			}
			if sz.Kind() != KindInt {
				return Nil, nil
			}
			total += sz.Int()
		}
		return IntValue(total), nil
	})
}

func attachedClass(class *Class) *Class {
	for class != nil && class.singletonOf != nil {
		class = class.singletonOf
	}
	return class
}

func (s *State) ensureMutable(value Value) error {
	if value.obj != nil && value.obj.frozen {
		return &unwindSignal{kind: unwindException, value: newException(s.FrozenErrorClass, "can't modify frozen object")}
	}
	return nil
}

func (s *State) usesBuiltinMethod(recv Value, name string, builtin *method) bool {
	if builtin == nil {
		return false
	}
	m, ok := s.classOf(recv).lookup(name)
	return ok && m == builtin
}

type methodCacheEntry struct {
	class  *Class
	method *method
	gen    uint64
	valid  bool
}

func (s *State) refreshIndexBuiltins() {
	s.indexBuiltinGen = s.methodGeneration
	m, ok := s.ArrayClass.lookup("[]")
	s.arrayIndexOK = ok && m == s.arrayIndexBuiltin
	m, ok = s.HashClass.lookup("[]")
	s.hashIndexOK = ok && m == s.hashIndexBuiltin
	m, ok = s.StringClass.lookup("[]")
	s.stringIndexOK = ok && m == s.stringIndexBuiltin
	m, ok = s.ArrayClass.lookup("[]=")
	s.arraySetOK = ok && m == s.arraySetBuiltin
	m, ok = s.HashClass.lookup("[]=")
	s.hashSetOK = ok && m == s.hashSetBuiltin
	m, ok = s.StringClass.lookup("[]=")
	s.stringSetOK = ok && m == s.stringSetBuiltin
}

func (s *State) builtinIndexCall(recvClass *Class) (*method, bool) {
	if s.methodGeneration != s.indexBuiltinGen {
		s.refreshIndexBuiltins()
	}
	switch recvClass {
	case s.ArrayClass:
		if s.arrayIndexOK {
			return s.arrayIndexBuiltin, true
		}
	case s.HashClass:
		if s.hashIndexOK {
			return s.hashIndexBuiltin, true
		}
	case s.StringClass:
		if s.stringIndexOK {
			return s.stringIndexBuiltin, true
		}
	}
	return nil, false
}

func (s *State) builtinSetIndexCall(recvClass *Class) (*method, bool) {
	if s.methodGeneration != s.indexBuiltinGen {
		s.refreshIndexBuiltins()
	}
	switch recvClass {
	case s.ArrayClass:
		if s.arraySetOK {
			return s.arraySetBuiltin, true
		}
	case s.HashClass:
		if s.hashSetOK {
			return s.hashSetBuiltin, true
		}
	case s.StringClass:
		if s.stringSetOK {
			return s.stringSetBuiltin, true
		}
	}
	return nil, false
}

func (s *State) indexOp(ctx context.Context, recv, index Value) (Value, error) {
	// Arrays and hashes built by the VM have no per-object class or singleton,
	// so their [] lookup resolves directly to the builtin while the method
	// table is unchanged. Skip the generic class lookup on this hot path.
	if recv.kind == KindObject && recv.obj != nil && recv.obj.class == nil && recv.obj.singleton == nil && s.methodGeneration == s.indexBuiltinGen {
		switch recv.obj.data.(type) {
		case *arrayData:
			if s.arrayIndexOK {
				return s.index(ctx, recv, index)
			}
		case *hashData:
			if s.hashIndexOK {
				return s.index(ctx, recv, index)
			}
		}
	}
	if _, isClass := s.asClass(recv); !isClass {
		recvClass := s.classOf(recv)
		if b, ok := s.builtinIndexCall(recvClass); ok {
			if b == s.arrayIndexBuiltin || b == s.hashIndexBuiltin {
				return s.index(ctx, recv, index)
			}
		}
		cache := &s.indexOpCache
		if !cache.valid || cache.gen != s.methodGeneration || cache.class != recvClass {
			m, ok := recvClass.lookup("[]")
			if !ok {
				m = nil
			}
			cache.class = recvClass
			cache.method = m
			cache.gen = s.methodGeneration
			cache.valid = true
		}
		if cache.method == s.arrayIndexBuiltin || cache.method == s.hashIndexBuiltin {
			return s.index(ctx, recv, index)
		}
		if cache.method != nil {
			args := s.acquireValues(1)
			args[0] = index
			result, err := s.invoke(ctx, cache.method, recv, args, Nil, Nil)
			s.releaseValues(args)
			return result, err
		}
	}
	args := s.acquireValues(1)
	args[0] = index
	result, err := s.call(ctx, recv, "[]", args, Nil, Nil)
	s.releaseValues(args)
	return result, err
}

func (s *State) setIndexOp(ctx context.Context, recv, index, value Value) (Value, error) {
	if recv.kind == KindObject && recv.obj != nil && recv.obj.class == nil && recv.obj.singleton == nil && s.methodGeneration == s.indexBuiltinGen {
		switch recv.obj.data.(type) {
		case *arrayData:
			if s.arraySetOK {
				return s.setIndex(ctx, recv, index, value)
			}
		case *hashData:
			if s.hashSetOK {
				return s.setIndex(ctx, recv, index, value)
			}
		}
	}
	if _, isClass := s.asClass(recv); !isClass {
		recvClass := s.classOf(recv)
		if b, ok := s.builtinSetIndexCall(recvClass); ok {
			if b == s.arraySetBuiltin || b == s.hashSetBuiltin {
				return s.setIndex(ctx, recv, index, value)
			}
		}
		cache := &s.setIndexOpCache
		if !cache.valid || cache.gen != s.methodGeneration || cache.class != recvClass {
			m, ok := recvClass.lookup("[]=")
			if !ok {
				m = nil
			}
			cache.class = recvClass
			cache.method = m
			cache.gen = s.methodGeneration
			cache.valid = true
		}
		if cache.method == s.arraySetBuiltin || cache.method == s.hashSetBuiltin {
			return s.setIndex(ctx, recv, index, value)
		}
		if cache.method != nil {
			args := s.acquireValues(2)
			args[0] = index
			args[1] = value
			result, err := s.invoke(ctx, cache.method, recv, args, Nil, Nil)
			s.releaseValues(args)
			return result, err
		}
	}
	args := s.acquireValues(2)
	args[0] = index
	args[1] = value
	result, err := s.call(ctx, recv, "[]=", args, Nil, Nil)
	s.releaseValues(args)
	return result, err
}
func (s *State) objectCloneMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	switch self.Kind() {
	case KindNil, KindTrue, KindFalse, KindInt, KindSymbol:
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't clone immutable value")}
	}
	duplicate, err := s.objectDupMethod(ctx, self, args, kw, block)
	if err != nil {
		return Nil, err
	}
	if duplicate.obj != nil && self.obj != nil {
		duplicate.obj.frozen = self.obj.frozen
		if self.obj.singleton != nil {
			duplicate.obj.singleton = s.duplicateClass(self.obj.singleton)
		}
	}
	return duplicate, nil
}

func (s *State) installKernelModuleFunctions() {
	names := []string{"raise", "fail", "block_given?", "iterator?", "loop", "proc", "lambda",
		"Integer", "Float", "String", "Array", "Hash", "rand", "srand", "__method__", "__callee__", "sprintf", "format"}
	for _, name := range names {
		if m, ok := s.ObjectClass.methods[name]; ok {
			s.KernelClass.ensureClassMethods()[name] = m
			if !s.ObjectClass.privateMethods[name] {
				s.ObjectClass.ensurePrivateMethods()[name] = true
				s.privateMethodCount++
			}
		}
	}
}

func (s *State) registerSubclass(class, super *Class) {
	if class == nil || super == nil {
		return
	}
	for _, existing := range super.subclasses {
		if existing == class {
			return
		}
	}
	super.subclasses = append(super.subclasses, class)
}

func (s *State) ensureSingletonOfClass(class *Class) *Class {
	if class.singleton != nil {
		return class.singleton
	}
	super := s.ClassClass
	if class.super != nil {
		super = s.ensureSingletonOfClass(class.super)
	}
	singleton := newClass("#<Class:"+class.name+">", super)
	singleton.singletonOf = class
	singleton.isSingleton = true
	singleton.lexicalOuter = class
	s.ensureClassObject(singleton)
	class.singleton = singleton
	return singleton
}

func (s *State) installModuleExtensionLibrary() {
	s.ClassClass.define("module_exec", s.classEvalMethod)
	s.ClassClass.define("subclasses", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class")}
		}
		values := make([]Value, len(class.subclasses))
		for i, child := range class.subclasses {
			values[i] = s.classValue(child)
		}
		return ArrayValue(values), nil
	})
	s.ClassClass.define("attached_object", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok || (!class.isSingleton && class.singletonOf == nil) {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a singleton class")}
		}
		if class.singletonOf != nil {
			return s.classValue(class.singletonOf), nil
		}
		if !class.singletonOwner.IsNil() {
			return class.singletonOwner, nil
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a singleton class")}
	})
	s.ModuleClass.define("singleton_class?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		return BoolValue(ok && (class.isSingleton || class.singletonOf != nil)), nil
	})
	relation := func(ctx context.Context, self Value, args []Value, op byte) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		other, ok := s.asClass(args[0])
		if !ok {
			if op == 'c' {
				return Nil, nil
			}
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "compared with non class/module")}
		}
		class, ok := s.asClass(self)
		if !ok {
			return Nil, nil
		}
		contains := func(container, target *Class) bool {
			for _, ancestor := range classAncestors(container) {
				if ancestor == target {
					return true
				}
			}
			return false
		}
		selfInOther := class != other && contains(class, other)
		otherInSelf := class != other && contains(other, class)
		switch op {
		case '<':
			if class == other {
				return False, nil
			}
			if selfInOther {
				return True, nil
			}
			if otherInSelf {
				return False, nil
			}
			return Nil, nil
		case 'l':
			if class == other {
				return True, nil
			}
			if selfInOther {
				return True, nil
			}
			if otherInSelf {
				return False, nil
			}
			return Nil, nil
		case '>':
			if class == other {
				return False, nil
			}
			if otherInSelf {
				return True, nil
			}
			if selfInOther {
				return False, nil
			}
			return Nil, nil
		case 'g':
			if class == other {
				return True, nil
			}
			if otherInSelf {
				return True, nil
			}
			if selfInOther {
				return False, nil
			}
			return Nil, nil
		default:
			if class == other {
				return IntValue(0), nil
			}
			if selfInOther {
				return IntValue(-1), nil
			}
			if otherInSelf {
				return IntValue(1), nil
			}
			return Nil, nil
		}
	}
	s.ModuleClass.define("<", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return relation(ctx, self, args, '<')
	})
	s.ModuleClass.define("<=", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return relation(ctx, self, args, 'l')
	})
	s.ModuleClass.define(">", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return relation(ctx, self, args, '>')
	})
	s.ModuleClass.define(">=", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return relation(ctx, self, args, 'g')
	})
	s.ModuleClass.define("<=>", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return relation(ctx, self, args, 'c')
	})
	s.ModuleClass.define("set_temporary_name", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a class/module")}
		}
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		if class.permanentName {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.RuntimeErrorClass, "can't set a temporary name on a named module")}
		}
		if args[0].IsNil() {
			class.name = ""
			class.temporaryName = false
			return Nil, nil
		}
		if args[0].Kind() != KindString {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "temporary name must be a String")}
		}
		name := args[0].String()
		parts := strings.Split(name, "::")
		if name == "" {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid temporary name")}
		}
		allConstants := true
		for _, part := range parts {
			if !validConstSegment(part) || part == "" || part[0] < 'A' || part[0] > 'Z' {
				allConstants = false
			}
		}
		if allConstants {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "invalid temporary name")}
		}
		class.name = name
		class.temporaryName = true
		return self, nil
	})
}
