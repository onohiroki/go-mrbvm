package mrbvm

import "context"

// installDefinedHelpers adds the private Kernel helpers emitted by mruby
// 4.1's compiler for runtime-resolved `defined?` operands. They resolve
// against the caller's frame, which is the top frame because native methods
// do not push a call frame.
func (s *State) installDefinedHelpers() {
	helpers := map[string]NativeFunc{
		"__defined_method?":     s.kernelDefinedMethod,
		"__defined_ivar?":       s.kernelDefinedIvar,
		"__defined_const?":      s.kernelDefinedConst,
		"__defined_const_path?": s.kernelDefinedConstPath,
		"__defined_gvar?":       s.kernelDefinedGvar,
		"__defined_cvar?":       s.kernelDefinedCvar,
		"__defined_yield?":      s.kernelDefinedYield,
		"__defined_super?":      s.kernelDefinedSuper,
	}
	for name, fn := range helpers {
		s.KernelClass.ensureMethods()[name] = &method{owner: s.KernelClass, name: name, native: fn}
		if !s.KernelClass.privateMethods[name] {
			s.KernelClass.ensurePrivateMethods()[name] = true
			s.privateMethodCount++
		}
	}
}

func (s *State) definedCallerFrame() *callFrame {
	if len(s.frames) == 0 {
		return nil
	}
	return &s.frames[len(s.frames)-1]
}

func definedNameArg(s *State, args []Value) (string, error) {
	if len(args) != 1 {
		return "", argumentCountError(s, len(args), "1")
	}
	if args[0].Kind() != KindSymbol && args[0].Kind() != KindString {
		return "", &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "expected Symbol")}
	}
	return args[0].String(), nil
}

func (s *State) kernelDefinedMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	name, err := definedNameArg(s, args)
	if err != nil {
		return Nil, err
	}
	if s.methodDefinedFor(self, name) {
		return StringValue("method"), nil
	}
	return Nil, nil
}

func (s *State) kernelDefinedIvar(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	name, err := definedNameArg(s, args)
	if err != nil {
		return Nil, err
	}
	if self.obj == nil {
		return Nil, nil
	}
	if _, ok := self.obj.ivars[normalizeIvarName(name)]; ok {
		return StringValue("instance-variable"), nil
	}
	return Nil, nil
}

func (s *State) definedConstValue(cref *Class, name string) (Value, bool) {
	if cref != nil {
		if value, ok := lookupLexicalConstant(cref, name); ok {
			return value, true
		}
		if _, _, pending := findAutoloadLexical(cref, name); pending {
			return Nil, true
		}
	}
	if value, ok := s.ObjectClass.constants[name]; ok {
		return value, true
	}
	if value, ok := s.constants[name]; ok {
		return value, true
	}
	return Nil, false
}

func (s *State) kernelDefinedConst(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	name, err := definedNameArg(s, args)
	if err != nil {
		return Nil, err
	}
	cref := s.ObjectClass
	if frame := s.definedCallerFrame(); frame != nil && frame.cref != nil {
		cref = frame.cref
	}
	if _, ok := s.definedConstValue(cref, name); ok {
		return StringValue("constant"), nil
	}
	return Nil, nil
}

func (s *State) kernelDefinedConstPath(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) != 2 {
		return Nil, argumentCountError(s, len(args), "2")
	}
	if (args[0].Kind() != KindSymbol && args[0].Kind() != KindString) ||
		(args[1].Kind() != KindSymbol && args[1].Kind() != KindString) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "expected Symbol")}
	}
	parentName := args[0].String()
	childName := args[1].String()
	cref := s.ObjectClass
	if frame := s.definedCallerFrame(); frame != nil && frame.cref != nil {
		cref = frame.cref
	}
	parentValue, found := s.definedConstValue(cref, parentName)
	if !found {
		return Nil, nil
	}
	parent, ok := s.asClass(parentValue)
	if !ok {
		return Nil, nil
	}
	if _, ok := findConstantValue(parent, childName, true); ok {
		return StringValue("constant"), nil
	}
	if _, _, pending := findAutoload(parent, childName, true); pending {
		return StringValue("constant"), nil
	}
	return Nil, nil
}

func (s *State) kernelDefinedGvar(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	name, err := definedNameArg(s, args)
	if err != nil {
		return Nil, err
	}
	if _, ok := s.globals[name]; ok {
		return StringValue("global-variable"), nil
	}
	return Nil, nil
}

func (s *State) kernelDefinedCvar(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	name, err := definedNameArg(s, args)
	if err != nil {
		return Nil, err
	}
	frame := s.definedCallerFrame()
	if frame == nil {
		return Nil, nil
	}
	scopeClass := frame.cref
	if scopeClass == nil {
		scopeClass = frame.targetClass
	}
	if scopeClass == nil {
		return Nil, nil
	}
	if classVariableOwner(classVarTarget(scopeClass), name) != nil {
		return StringValue("class variable"), nil
	}
	return Nil, nil
}

func (s *State) kernelDefinedYield(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	frame := s.definedCallerFrame()
	if frame != nil {
		for env := frame.env; env != nil; env = env.parent {
			if !env.block.IsNil() {
				return StringValue("yield"), nil
			}
		}
	}
	return Nil, nil
}

func (s *State) kernelDefinedSuper(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	frame := s.definedCallerFrame()
	if frame == nil || frame.owner == nil || frame.method == "" {
		return Nil, nil
	}
	if s.superMethodExists(frame.self, frame.owner, frame.method, frame.superStart, frame.superBase) {
		return StringValue("super"), nil
	}
	return Nil, nil
}
