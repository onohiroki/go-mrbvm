package mrbvm

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	"github.com/onohiroki/go-mrbc/bytecode"
)

func (s *State) executeIrep(ctx context.Context, irep *Irep, self Value) (Value, error) {
	return s.executeFrame(ctx, irep, self, s.ObjectClass, nil, Nil, Nil, nil, "", nil, s.ObjectClass, nil, false)
}

const (
	vmOpFusedBinary bytecode.Opcode = 200
	vmOpSend0Move   bytecode.Opcode = 201
	noFuseReg       uint32          = 0xffffffff
)

type sendCacheEntry struct {
	class     *Class
	method    *method
	gen       uint64
	classRecv bool
	visSafe   bool
	visCheck  bool
}

// vmInstruction is a compact decoded instruction used by the interpreter
// hot loop. Keeping operands inline avoids copying a slice header on every
// dispatch and removes a pointer indirection for each operand access.
type vmInstruction struct {
	Op       bytecode.Opcode
	n        uint8
	Operands [3]uint32
}

type constCacheEntry struct {
	cref        *Class
	value       Value
	gen         uint64
	ancestryGen uint32
}

type irepProgram struct {
	syms         []string
	ivarAt       []int32
	constCache   []constCacheEntry
	instructions []vmInstruction
	offsets      []int
	lineAt       []int32
	jumpAt       []int32
	binaryOps    []binaryOp
	fastCall     []uint8
	definedAfter []bool
	sendCache    []sendCacheEntry
	hasBlocks    bool
}

type callFrame struct {
	irep        *Irep
	file        string
	line        int
	method      string
	lineText    string
	lineTextFor int
	env         *environment
	cref        *Class
	superStart  int
	superBase   *Class
	self        Value
	targetClass *Class
	owner       *Class
	args        []Value
	inlineArgs  [4]Value
	inlineArgc  uint8
	hasInlined  bool
	kw          Value
	// evalForward carries the caller's arguments, keywords and block for a
	// forwarding super in evaluated source.
	evalForward *evalForward
}

type evalForward struct {
	args  []Value
	kw    Value
	block Value
	// frameEnv is the frame the evaluated source ran in. The evaluator keeps
	// it so later writes through the same binding reach procs it made.
	frameEnv *environment
}

type exceptionScope struct {
	prev   Value
	exitPC int
	kind   uint8
}

// fuseMoveBinary folds operand-shuffling MOVE instructions immediately before
// a binary arithmetic/comparison op into one pseudo-instruction.
func fuseMoveBinary(instructions []vmInstruction, jumpAt []int32, hasCatch bool) {
	if hasCatch || len(instructions) < 2 {
		return
	}
	n := len(instructions)
	target := make([]bool, n)
	for _, t := range jumpAt {
		if t > 0 && int(t) < n {
			target[int(t)] = true
		}
	}
	consumed := make([]bool, n)
	for j := 1; j < n; j++ {
		if consumed[j] {
			continue
		}
		op := instructions[j].Op
		switch op {
		case bytecode.OpADD, bytecode.OpSUB, bytecode.OpMUL, bytecode.OpDIV,
			bytecode.OpEQ, bytecode.OpLT, bytecode.OpLE, bytecode.OpGT, bytecode.OpGE:
		default:
			continue
		}
		a := instructions[j].Operands[0]
		if j >= 2 && instructions[j-2].Op == bytecode.OpMOVE && instructions[j-1].Op == bytecode.OpMOVE &&
			!consumed[j-2] && !consumed[j-1] && !target[j-1] && !target[j] {
			m1, m2 := instructions[j-2], instructions[j-1]
			d1, d2 := m1.Operands[0], m2.Operands[0]
			var leftSrc, rightSrc uint32 = noFuseReg, noFuseReg
			if d1 != d2 && (d1 == a || d1 == a+1) && (d2 == a || d2 == a+1) {
				if d1 == a {
					leftSrc = m1.Operands[1]
					rightSrc = m2.Operands[1]
				} else {
					leftSrc = m2.Operands[1]
					rightSrc = m1.Operands[1]
				}
				instructions[j-2] = vmInstruction{Op: vmOpFusedBinary, n: uint8(op), Operands: [3]uint32{a, leftSrc, rightSrc}}
				instructions[j-1] = vmInstruction{Op: bytecode.OpNOP}
				instructions[j] = vmInstruction{Op: bytecode.OpNOP}
				consumed[j-2] = true
				consumed[j-1] = true
				consumed[j] = true
				continue
			}
		}
		if instructions[j-1].Op == bytecode.OpMOVE && !consumed[j-1] && !target[j] {
			m := instructions[j-1]
			d := m.Operands[0]
			if d == a || d == a+1 {
				var leftSrc, rightSrc uint32 = noFuseReg, noFuseReg
				if d == a {
					leftSrc = m.Operands[1]
				} else {
					rightSrc = m.Operands[1]
				}
				instructions[j-1] = vmInstruction{Op: vmOpFusedBinary, n: uint8(op), Operands: [3]uint32{a, leftSrc, rightSrc}}
				instructions[j] = vmInstruction{Op: bytecode.OpNOP}
				consumed[j-1] = true
				consumed[j] = true
			}
		}
	}
}

// fuseMoveSend0 folds a receiver MOVE immediately before SEND0.
func fuseMoveSend0(instructions []vmInstruction, jumpAt []int32, fastCall []uint8, binaryOps []binaryOp, definedAfter []bool, hasCatch bool) {
	if hasCatch || len(instructions) < 2 {
		return
	}
	n := len(instructions)
	target := make([]bool, n)
	for _, t := range jumpAt {
		if t > 0 && int(t) < n {
			target[int(t)] = true
		}
	}
	for j := 1; j < n; j++ {
		in := instructions[j]
		if in.Op != bytecode.OpSEND0 || fastCall[j] == 0 || binaryOps[j] != 0 || definedAfter[j] || target[j] {
			continue
		}
		prev := instructions[j-1]
		if prev.Op != bytecode.OpMOVE || prev.Operands[0] != in.Operands[0] {
			continue
		}
		instructions[j-1] = vmInstruction{Op: vmOpSend0Move, Operands: [3]uint32{in.Operands[0], in.Operands[1], prev.Operands[1]}}
	}
}

func (s *State) program(irep *Irep) (*irepProgram, error) {
	if program, ok := s.programs[irep]; ok {
		return program, nil
	}
	if irep.Nlocals > irep.Nregs {
		return nil, fmt.Errorf("mrbvm: irep has nlocals=%d > nregs=%d", irep.Nlocals, irep.Nregs)
	}
	instructions, offsets, err := decodeVMInstructions(irep.Code)
	if err != nil {
		return nil, err
	}
	lineAt := make([]int32, len(instructions))
	lineEntry := 0
	line := int32(0)
	for i, offset := range offsets {
		for lineEntry < len(irep.Lines) && int(irep.Lines[lineEntry].Offset) <= offset {
			line = int32(irep.Lines[lineEntry].Line)
			lineEntry++
		}
		lineAt[i] = line
	}
	hasBlocks := false
	for _, in := range instructions {
		if in.Op == bytecode.OpBLOCK || in.Op == bytecode.OpLAMBDA {
			hasBlocks = true
			break
		}
	}
	jumpAt := make([]int32, len(instructions))
	for i := range jumpAt {
		jumpAt[i] = -1
	}
	for i, in := range instructions {
		switch in.Op {
		case bytecode.OpJMP, bytecode.OpJMPUW, bytecode.OpJMPIF, bytecode.OpJMPNOT, bytecode.OpJMPNIL:
			target, err := jumpTargetVM(in, i, offsets, len(irep.Code))
			if err != nil {
				return nil, err
			}
			jumpAt[i] = int32(target)
		}
	}
	for i, handler := range irep.Catch {
		if handler.Begin >= handler.End || int(handler.End) > len(irep.Code) {
			return nil, fmt.Errorf("mrbvm: catch handler %d has invalid range [%d,%d)", i, handler.Begin, handler.End)
		}
		if _, ok := instructionAtOffset(offsets, int(handler.Target)); !ok {
			return nil, fmt.Errorf("mrbvm: catch handler %d target %d is not an instruction boundary", i, handler.Target)
		}
	}
	syms := make([]string, len(irep.Syms))
	for i, name := range irep.Syms {
		if interned, ok := s.symIntern[name]; ok {
			syms[i] = interned
		} else {
			if s.symIntern == nil {
				s.symIntern = make(map[string]string)
			}
			s.symIntern[name] = name
			syms[i] = name
		}
	}
	binaryOps := make([]binaryOp, len(instructions))
	for i, in := range instructions {
		if in.Op != bytecode.OpSEND && in.Op != bytecode.OpSSEND {
			continue
		}
		argInfo := in.Operands[2]
		if argInfo&0x0f != 1 || (argInfo>>4)&0x0f != 0 {
			continue
		}
		if sym := int(in.Operands[1]); sym < len(syms) {
			binaryOps[i] = binaryOpForName(syms[sym])
		}
	}
	fastCall := make([]uint8, len(instructions))
	definedAfter := make([]bool, len(instructions))
	for i, in := range instructions {
		switch in.Op {
		case bytecode.OpSEND, bytecode.OpSSEND, bytecode.OpSEND0, bytecode.OpSSEND0, bytecode.OpSENDB, bytecode.OpSSENDB:
			sym := int(in.Operands[1])
			if sym < len(syms) {
				name := syms[sym]
				if binaryOpsByName[name] == binNone && name != "==" && name != "===" && name != "<=>" && name != "nil?" && name != "!" && name != "-@" && name != "~" {
					fastCall[i] = 1
				}
			}
			if (in.Op == bytecode.OpSEND || in.Op == bytecode.OpSSEND || in.Op == bytecode.OpSEND0 || in.Op == bytecode.OpSSEND0) && definedCallAfter(instructions, i, int(in.Operands[0]), syms) {
				definedAfter[i] = true
			}
		}
	}
	hasIvars := false
	for i := range instructions {
		op := instructions[i].Op
		if op == bytecode.OpGETIV || op == bytecode.OpSETIV {
			hasIvars = true
			break
		}
	}
	var ivarAt []int32
	if hasIvars {
		ivarAt = make([]int32, len(instructions))
	}
	fuseMoveBinary(instructions, jumpAt, len(irep.Catch) != 0)
	fuseMoveSend0(instructions, jumpAt, fastCall, binaryOps, definedAfter, len(irep.Catch) != 0)
	program := &irepProgram{
		syms:         syms,
		ivarAt:       ivarAt,
		constCache:   make([]constCacheEntry, len(instructions)),
		instructions: instructions,
		offsets:      offsets,
		lineAt:       lineAt,
		jumpAt:       jumpAt,
		binaryOps:    binaryOps,
		fastCall:     fastCall,
		definedAfter: definedAfter,
		sendCache:    make([]sendCacheEntry, len(instructions)),
		hasBlocks:    hasBlocks,
	}
	s.programs[irep] = program
	return program, nil
}

// leaveFrame undoes executeFrame's bookkeeping in one deferred call. Using a
// single defer keeps the per-frame defer overhead low.
func leaveFrame(s *State, entryException Value, regs []Value, env *environment, pooled bool) {
	s.frames = s.frames[:len(s.frames)-1]
	s.currentException = entryException
	if pooled {
		if env != nil && !env.pinned {
			s.releaseEnvironment(env)
			s.releaseSlice(&s.regFree, regs)
		}
	}
	s.callDepth--
}

// cleanupFrame runs the deferred teardown of an executed frame. Keeping it as a
// named method lets defer invoke it without allocating a closure over the
// frame's locals.
func (s *State) cleanupFrame(entryException Value, regs []Value, env *environment, pooled, strict bool) {
	if env != nil && env.evalScope != nil {
		captured := make(map[string]Value, len(env.names))
		for index, name := range env.names {
			if name != "" && index < len(regs) {
				captured[name] = regs[index]
			}
		}
		env.evalScope.captured = captured
	}
	if strict {
		s.strictDepth--
	}
	leaveFrame(s, entryException, regs, env, pooled)
}

// fastGetterIvar reports the instance-variable name when m is a trivial
// accessor whose whole body is ENTER; GETIV; RETURN. Such accessors can run
// without allocating a frame or environment.
func (s *State) fastGetterIvar(m *method) (string, bool) {
	switch m.fastKind {
	case methodFastGetter:
		return m.fastIvar, true
	case methodFastNone:
		return "", false
	}
	m.fastKind = methodFastNone
	if m.native != nil || m.body != nil || m.irep == nil || len(m.irep.Catch) != 0 {
		return "", false
	}
	program, err := s.program(m.irep)
	if err != nil || len(program.instructions) != 3 {
		return "", false
	}
	enter := program.instructions[0]
	get := program.instructions[1]
	ret := program.instructions[2]
	if enter.Op != bytecode.OpENTER || enter.Operands[0] != 0 ||
		get.Op != bytecode.OpGETIV || int(get.Operands[1]) >= len(program.syms) ||
		ret.Op != bytecode.OpRETURN || ret.Operands[0] != get.Operands[0] {
		return "", false
	}
	m.fastKind = methodFastGetter
	m.fastIvar = program.syms[get.Operands[1]]
	return m.fastIvar, true
}

// fastSetterIvar reports the instance-variable name when m is a trivial
// writer whose body only assigns its single argument to one ivar.
func (s *State) fastSetterIvar(m *method) (string, bool) {
	switch m.fastKind {
	case methodFastSetter:
		return m.fastIvar, true
	case methodFastNone:
		return "", false
	case methodFastGetter:
		return "", false
	}
	m.fastKind = methodFastNone
	if m.native != nil || m.body != nil || m.irep == nil || len(m.irep.Catch) != 0 {
		return "", false
	}
	program, err := s.program(m.irep)
	if err != nil {
		return "", false
	}
	ins := program.instructions
	if len(ins) < 3 || len(ins) > 12 {
		return "", false
	}
	enter := ins[0]
	if enter.Op != bytecode.OpENTER || enter.Operands[0] != 1<<18 {
		return "", false
	}
	nregs := int(m.irep.Nregs)
	if nlocals := int(m.irep.Nlocals); nlocals > nregs {
		nregs = nlocals
	}
	if nregs < 2 {
		return "", false
	}
	origins := make([]int8, nregs)
	origins[1] = 1
	ivar := ""
	sets := 0
	for i := 1; i < len(ins)-1; i++ {
		in := ins[i]
		switch in.Op {
		case bytecode.OpNOP:
		case bytecode.OpMOVE:
			dst, src := int(in.Operands[0]), int(in.Operands[1])
			if dst >= nregs || src >= nregs {
				return "", false
			}
			origins[dst] = origins[src]
		case bytecode.OpSETIV:
			src, sym := int(in.Operands[0]), int(in.Operands[1])
			if src >= nregs || sym >= len(program.syms) || origins[src] != 1 {
				return "", false
			}
			if sets == 0 {
				ivar = program.syms[sym]
			}
			sets++
		default:
			return "", false
		}
	}
	ret := ins[len(ins)-1]
	if ret.Op != bytecode.OpRETURN || sets != 1 {
		return "", false
	}
	r := int(ret.Operands[0])
	if r >= nregs || origins[r] != 1 {
		return "", false
	}
	m.fastKind = methodFastSetter
	m.fastIvar = ivar
	return ivar, true
}

// classSendVisibilitySafe reports whether privateCallError can be skipped for
// a class-receiver call resolving to m. Visibility maps are only mutated on
// methodGeneration bumps, so the answer can be cached in the send cache.
func (s *State) classSendVisibilitySafe(class *Class, name string, m *method, fromClassClass bool) bool {
	if s.privateMethodCount == 0 && s.protectedCount == 0 && s.classPrivateCount == 0 {
		return true
	}
	if class.singletonOf != nil || class.isSingleton || attachedClass(class) != class {
		return false
	}
	for _, current := range classAncestors(class) {
		if current.privateClassMethods[name] && current.singletonOf == nil {
			return false
		}
		if current.protectedClassMethods[name] {
			return false
		}
	}
	if class.privateClassMethods[name] {
		return false
	}
	if !fromClassClass {
		return true
	}
	// Class#new and friends live on ClassClass. After the class-method
	// lookup misses, privateCallError falls through to instance-method
	// visibility on the class object's class.
	owner := m.owner
	if owner == nil {
		owner = s.ClassClass
	}
	if owner.privateMethods[name] || owner.protectedMethods[name] {
		return false
	}
	return true
}

func (s *State) executeFrame(ctx context.Context, irep *Irep, self Value, targetClass *Class, args []Value, kw Value, block Value, capturedEnv *environment, mid string, owner *Class, cref *Class, program *irepProgram, strict bool) (Value, error) {
	superStart := s.pendingSuperStart
	s.pendingSuperStart = -1
	superBase := s.pendingSuperBase
	s.pendingSuperBase = nil
	s.callDepth++
	if s.maxDepth > 0 && s.callDepth > s.maxDepth {
		s.callDepth--
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.SystemStackErrorClass, "stack level too deep")}
	}
	if program == nil {
		var err error
		program, err = s.program(irep)
		if err != nil {
			s.callDepth--
			return Nil, err
		}
	}
	syms := program.syms
	ivarAt := program.ivarAt
	instructions := program.instructions
	offsets := program.offsets
	nregs := int(irep.Nregs)
	if nlocals := int(irep.Nlocals); nlocals > nregs {
		nregs = nlocals
	}
	if nregs < 1 {
		nregs = 1
	}
	// Some mruby compiler outputs use a register just past nregs for
	// method/class definition results. Keep a small guard area.
	nregs += 2
	pooled := !program.hasBlocks
	var regs []Value
	if pooled {
		regs = s.acquireSlice(&s.regFree, nregs)
	} else {
		regs = make([]Value, nregs)
	}
	regs[0] = self
	frameArgs := args
	frameKw := kw
	frameBlock := block
	var frameEnv *environment
	if pooled {
		frameEnv = s.acquireEnvironment()
		frameEnv.parent = capturedEnv
		frameEnv.regs = regs
		frameEnv.block = block
		frameEnv.methodFrame = strict
		frameEnv.names = irep.LocalNames
	} else {
		frameEnv = &environment{parent: capturedEnv, regs: regs, block: block, methodFrame: strict, names: irep.LocalNames}
	}
	_ = frameEnv
	keywordSlot := -1
	_ = keywordSlot
	lineAt := program.lineAt
	jumpAt := program.jumpAt
	binaryOps := program.binaryOps
	fastCall := program.fastCall
	definedAfter := program.definedAfter
	sendCache := program.sendCache
	constCache := program.constCache
	evalForward := s.pendingEvalForward
	s.pendingEvalForward = nil
	// The prologue consumes the keyword hash with OPKARG, so a forwarding
	// super or an eval needs the entries as they arrived. Only clone when a
	// frame can actually forward, which keeps the common call allocation-free.
	kwSnapshot := kw
	if evalForward != nil {
		frameEnv.evalForward = evalForward
		evalForward.frameEnv = frameEnv
		if data, ok := hashDataOf(kw); ok {
			kwSnapshot = makeHashValue(append([]hashEntry(nil), data.entries...))
		}
	}
	frameEnv.kw = kwSnapshot
	frame := callFrame{irep: irep, file: irep.Filename, method: mid, env: frameEnv, cref: cref, superStart: superStart, superBase: superBase, self: self, targetClass: targetClass, owner: owner, kw: kwSnapshot, evalForward: evalForward}
	if len(args) <= len(frame.inlineArgs) {
		copy(frame.inlineArgs[:], args)
		frame.inlineArgc = uint8(len(args))
		frame.hasInlined = true
	} else {
		frame.args = append([]Value(nil), args...)
	}
	frameEnv.evalScope = nil
	for i := len(s.evalScopes) - 1; i >= 0; i-- {
		scope := s.evalScopes[i]
		if scope.irep == irep && !scope.applied {
			scope.applied = true
			frameEnv.evalScope = scope
			for index, name := range irep.LocalNames {
				if index < len(regs) {
					if value, ok := scope.initial[name]; ok {
						regs[index] = value
					}
				}
			}
			break
		}
	}
	entryException := s.currentException
	var exceptionScopes []exceptionScope
	s.frames = append(s.frames, frame)
	if strict {
		s.strictDepth++
	}
	defer s.cleanupFrame(entryException, regs, frameEnv, pooled, strict)

	// caught holds the signal that transferred control into an ensure or
	// rescue handler. OP_EXCEPT turns it back into a register value.
	var caught *unwindSignal

	handle := func(sig *unwindSignal, offset int) (int, Value, bool, error) {
		switch sig.kind {
		case unwindJump:
			for len(exceptionScopes) > 0 && exceptionScopes[len(exceptionScopes)-1].kind == bytecode.CatchEnsure && sig.jumpTarget >= exceptionScopes[len(exceptionScopes)-1].exitPC {
				scope := exceptionScopes[len(exceptionScopes)-1]
				exceptionScopes = exceptionScopes[:len(exceptionScopes)-1]
				s.currentException = scope.prev
			}
			jumpOffset := -1
			if sig.jumpTarget >= 0 && sig.jumpTarget < len(instructions) {
				jumpOffset = offsets[sig.jumpTarget]
			}
			if handler := catchEnsureAt(irep, offset, jumpOffset); handler != nil {
				target, err := catchTargetPC(offsets, handler)
				if err != nil {
					return 0, Nil, false, err
				}
				exceptionScopes = pushExceptionScope(s, exceptionScopes, handler, target, instructions, offsets, len(irep.Code))
				caught = sig
				return target, Nil, false, nil
			}
			return sig.jumpTarget, Nil, false, nil
		case unwindException:
			if pc, ok := instructionAtOffset(offsets, offset); ok {
				if line := lineAt[pc]; line != 0 {
					s.frames[len(s.frames)-1].line = int(line)
				}
			}
			s.ensureBacktrace(sig.value)
			if handler := catchHandlerAt(irep, offset); handler != nil {
				target, err := catchTargetPC(offsets, handler)
				if err != nil {
					return 0, Nil, false, err
				}
				exceptionScopes = pushExceptionScope(s, exceptionScopes, handler, target, instructions, offsets, len(irep.Code))
				caught = sig
				return target, Nil, false, nil
			}
			return 0, Nil, false, sig
		case unwindReturn:
			if handler := catchEnsureAt(irep, offset, -1); handler != nil {
				target, err := catchTargetPC(offsets, handler)
				if err != nil {
					return 0, Nil, false, err
				}
				exceptionScopes = pushExceptionScope(s, exceptionScopes, handler, target, instructions, offsets, len(irep.Code))
				caught = sig
				return target, Nil, false, nil
			}
			if sig.target == frameEnv {
				return 0, sig.value, true, nil
			}
			return 0, Nil, false, sig
		case unwindBreak:
			if handler := catchEnsureAt(irep, offset, -1); handler != nil {
				target, err := catchTargetPC(offsets, handler)
				if err != nil {
					return 0, Nil, false, err
				}
				exceptionScopes = pushExceptionScope(s, exceptionScopes, handler, target, instructions, offsets, len(irep.Code))
				caught = sig
				return target, Nil, false, nil
			}
			if sig.target == frameEnv {
				return 0, sig.value, true, nil
			}
			return 0, Nil, false, sig
		}
		return 0, Nil, false, sig
	}
	dispatch := func(err error, offset int) (int, Value, bool, error) {
		sig, ok := err.(*unwindSignal)
		if !ok {
			return 0, Nil, false, err
		}
		return handle(sig, offset)
	}
	ctxDone := ctx.Done()
	ins := instructions
	limitsEnabled := s.limitsEnabled
	for pc := 0; pc < len(ins); pc++ {
		if pc&1023 == 0 && ctxDone != nil {
			if err := ctx.Err(); err != nil {
				return Nil, err
			}
		}
		if limitsEnabled {
			if err := s.checkExecutionLimits(); err != nil {
				return Nil, err
			}
		}
		if len(exceptionScopes) > 0 {
			for len(exceptionScopes) > 0 && pc == exceptionScopes[len(exceptionScopes)-1].exitPC {
				scope := exceptionScopes[len(exceptionScopes)-1]
				exceptionScopes = exceptionScopes[:len(exceptionScopes)-1]
				s.currentException = scope.prev
			}
		}
		in := &ins[pc]
		switch in.Op {
		case bytecode.OpNOP:
			// no-op

		case bytecode.OpMOVE:
			regs[in.Operands[0]] = regs[in.Operands[1]]

		case bytecode.OpKEY_P:
			a := int(in.Operands[0])
			if keywordSlot < 0 {
				regs[a] = False
				continue
			}
			regs[a] = BoolValue(hashHasKey(regs[keywordSlot], syms[in.Operands[1]]))
		case bytecode.OpKARG:
			a := int(in.Operands[0])
			name := syms[in.Operands[1]]
			value, ok := hashDeleteKey(regs[keywordSlot], name)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: missing keyword: %s", name)
			}
			regs[a] = value
		case bytecode.OpKEYEND:
			if keywordSlot >= 0 && regs[keywordSlot].Kind() == KindObject && regs[keywordSlot].obj != nil {
				if hash, ok := regs[keywordSlot].obj.data.(*hashData); ok && len(hash.entries) > 0 {
					return Nil, fmt.Errorf("mrbvm: unknown keyword: %s", hash.entries[0].key.Inspect())
				}
			}

		case bytecode.OpENTER:
			aspec := in.Operands[0]
			req := int((aspec >> 18) & 0x1f)
			opt := int((aspec >> 13) & 0x1f)
			hasRest := (aspec>>12)&1 != 0
			post := int((aspec >> 7) & 0x1f)
			key := int((aspec >> 2) & 0x1f)
			kdict := (aspec>>1)&1 != 0
			hasBlock := aspec&1 != 0
			noBlock := (aspec>>23)&1 != 0
			if noBlock && !frameBlock.IsNil() {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "no block accepted")}
			}
			// A keyword dictionary passed to a method without keyword
			// parameters becomes the last positional argument.
			if key == 0 && !kdict && !frameKw.IsNil() {
				if hash, ok := frameKw.obj.data.(*hashData); ok && len(hash.entries) > 0 {
					frameArgs = append(append([]Value(nil), frameArgs...), frameKw)
				}
				frameKw = Nil
			}
			argCount := req + opt + post
			if hasRest {
				argCount++
			}
			if !strict && argCount > 1 && len(frameArgs) == 1 && frameArgs[0].obj != nil {
				if array, ok := frameArgs[0].obj.data.(*arrayData); ok {
					frameArgs = array.values
				}
			}
			// A non-strict block drops extra arguments rather than letting
			// them shift the post parameters; a rest parameter still takes
			// the middle.
			if !strict && !hasRest && len(frameArgs) > req+opt+post {
				frameArgs = frameArgs[:req+opt+post]
			}
			provided := len(frameArgs)
			if strict && provided < req+post {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected %d)", provided, req+post))}
			}
			optional := provided - req - post
			if optional < 0 {
				optional = 0
			}
			if optional > opt {
				optional = opt
			}
			for i := 0; i < req; i++ {
				if i < provided {
					regs[1+i] = frameArgs[i]
				} else {
					regs[1+i] = Nil
				}
			}
			for i := 0; i < optional; i++ {
				regs[1+req+i] = frameArgs[req+i]
			}
			restCount := provided - req - optional - post
			if restCount < 0 {
				restCount = 0
			}
			if strict && !hasRest && restCount > 0 {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected %d)", provided, req+opt+post))}
			}
			restSlot := 1 + req + opt
			if hasRest {
				rest := make([]Value, restCount)
				if restCount > 0 {
					start := req + optional
					copy(rest, frameArgs[start:start+restCount])
				}
				regs[restSlot] = ArrayValue(rest)
			}
			postStart := restSlot
			if hasRest {
				postStart++
			}
			if provided >= req+post {
				for i := 0; i < post; i++ {
					regs[postStart+i] = frameArgs[provided-post+i]
				}
			} else {
				// Fewer arguments than the required and post slots: the
				// available tail fills the first post slots and the rest are
				// nil, as in `|a,b,*c,d,e|.call(1,2,3)`.
				for i := 0; i < post; i++ {
					if req+i < provided {
						regs[postStart+i] = frameArgs[req+i]
					} else {
						regs[postStart+i] = Nil
					}
				}
			}
			positional := req + opt
			if hasRest {
				positional++
			}
			positional += post
			keywordSlot = -1
			blockSlot := 1 + positional
			if key > 0 || kdict {
				keywordSlot = 1 + positional
				if keywordSlot < len(regs) {
					if kdict && frameKw.IsNil() {
						regs[keywordSlot] = makeHashValue(nil)
					} else {
						regs[keywordSlot] = frameKw
					}
				}
				blockSlot = keywordSlot + 1
			}
			if hasBlock && blockSlot < len(regs) {
				regs[blockSlot] = frameBlock
			}
			// The next opt+1 instructions are the optional-default jump table.
			pc += optional

		case bytecode.OpALIAS:
			a := syms[in.Operands[0]]
			b := syms[in.Operands[1]]
			if m, ok := targetClass.lookup(b); ok {
				targetClass.ensureMethods()[a] = m
				s.methodGeneration++
			} else {
				sig := &unwindSignal{kind: unwindException, value: s.newNameError(b, s.classValue(targetClass))}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
		case bytecode.OpUNDEF:
			name := syms[in.Operands[0]]
			if _, ok := targetClass.methods[name]; !ok {
				if _, ok := targetClass.lookup(name); !ok {
					sig := &unwindSignal{kind: unwindException, value: newException(s.NameErrorClass, "undefined method '"+name+"'")}
					np, rv, done, fatal := dispatch(sig, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			delete(targetClass.methods, name)
			targetClass.ensureUndefMethods()[name] = true
			s.methodGeneration++

		case bytecode.OpSCLASS:
			a := int(in.Operands[0])
			if class, ok := s.asClass(regs[a]); ok {
				regs[a] = s.classValue(s.ensureSingletonOfClass(class))
				break
			}
			if regs[a].obj == nil {
				kind := regs[a].Kind()
				if kind == KindNil || kind == KindTrue || kind == KindFalse {
					if s.immediateSingletons == nil {
						s.immediateSingletons = make(map[Kind]*Class)
					}
					singleton := s.immediateSingletons[kind]
					if singleton == nil {
						singleton = newClass("#<Class:"+s.classOf(regs[a]).name+">", s.classOf(regs[a]))
						singleton.isSingleton = true
						s.ensureClassObject(singleton)
						s.immediateSingletons[kind] = singleton
					}
					regs[a] = s.classValue(singleton)
					break
				}
				sig := &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't define singleton")}
				np, rv, done, fatal := dispatch(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			obj := regs[a].obj
			if obj.singleton == nil {
				original := s.classOf(regs[a])
				obj.singleton = newClass("#<Class:"+original.name+">", original)
				obj.singleton.singletonOwner = regs[a]
				obj.singleton.isSingleton = true
				s.ensureClassObject(obj.singleton)
			}
			if obj.frozen && obj.singleton.object != nil {
				obj.singleton.object.frozen = true
			}
			regs[a] = s.classValue(obj.singleton)
		case bytecode.OpTCLASS:
			a := int(in.Operands[0])
			if targetClass == nil {
				return Nil, fmt.Errorf("mrbvm: TCLASS outside a class")
			}
			regs[a] = s.classValue(targetClass)

		case bytecode.OpTDEF:
			a := int(in.Operands[0])
			name := syms[in.Operands[1]]
			childIndex := int(in.Operands[2])
			if childIndex < 0 || childIndex >= len(irep.Reps) {
				return Nil, fmt.Errorf("mrbvm: TDEF child irep %d out of range", childIndex)
			}
			if err := s.ensureMutable(s.classValue(targetClass)); err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			savedModuleFunction := targetClass.moduleFunction
			if strict {
				targetClass.moduleFunction = false
			}
			targetClass.defineIrep(name, irep.Reps[childIndex])
			if targetClass == s.ObjectClass && s.TopSelf.obj != nil && self.obj == s.TopSelf.obj {
				if !targetClass.privateMethods[name] {
					targetClass.ensurePrivateMethods()[name] = true
					s.privateMethodCount++
				}
				delete(targetClass.protectedMethods, name)
			}
			if targetClass.bodyMethods != nil {
				targetClass.ensureBodyMethods()[name] = true
			}
			if err := s.notifyMethodDefinition(ctx, targetClass, name); err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			methodCref := cref
			if targetClass.singletonOf != nil {
				if m, ok := targetClass.singletonOf.classMethods[name]; ok {
					m.cref = targetClass
				}
			} else if m, ok := targetClass.methods[name]; ok {
				m.cref = methodCref
			}
			targetClass.moduleFunction = savedModuleFunction
			regs[a] = SymbolValue(name)

		case bytecode.OpLOADNIL:
			regs[in.Operands[0]] = Nil
		case bytecode.OpLOADTRUE:
			regs[in.Operands[0]] = True
		case bytecode.OpLOADFALSE:
			regs[in.Operands[0]] = False
		case bytecode.OpLOADSELF:
			regs[in.Operands[0]] = self

		case bytecode.OpLOADI_0, bytecode.OpLOADI_1, bytecode.OpLOADI_2,
			bytecode.OpLOADI_3, bytecode.OpLOADI_4, bytecode.OpLOADI_5,
			bytecode.OpLOADI_6, bytecode.OpLOADI_7:
			regs[in.Operands[0]] = IntValue(int64(in.Op - bytecode.OpLOADI_0))
		case bytecode.OpLOADI__1:
			regs[in.Operands[0]] = IntValue(-1)
		case bytecode.OpLOADI8:
			regs[in.Operands[0]] = IntValue(int64(uint8(in.Operands[1])))
		case bytecode.OpLOADINEG:
			regs[in.Operands[0]] = IntValue(-int64(in.Operands[1]))
		case bytecode.OpLOADI16:
			regs[in.Operands[0]] = IntValue(int64(int16(in.Operands[1])))
		case bytecode.OpLOADI32:
			raw := uint32(in.Operands[1])<<16 | uint32(in.Operands[2])
			regs[in.Operands[0]] = IntValue(int64(int32(raw)))

		case bytecode.OpLOADSYM:
			regs[in.Operands[0]] = SymbolValue(syms[in.Operands[1]])
		case bytecode.OpSYMBOL:
			regs[in.Operands[0]] = SymbolValue(irep.Pool[in.Operands[1]].String)
		case bytecode.OpINTERN:
			regs[in.Operands[0]] = SymbolValue(regs[in.Operands[0]].String())
		case bytecode.OpSTRCAT:
			a := int(in.Operands[0])
			leftText := regs[a].ToS()
			right := regs[a+1]
			rightText := right.ToS()
			if right.Kind() == KindObject {
				converted, err := s.call(ctx, right, "to_s", nil, Nil, Nil)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				if converted.Kind() == KindString {
					rightText = converted.String()
				}
			}
			regs[a] = StringValue(leftText + rightText)

		case bytecode.OpGETGV:
			name := syms[in.Operands[1]]
			if name == "$!" {
				regs[in.Operands[0]] = s.currentException
			} else {
				regs[in.Operands[0]] = s.globals[name]
			}
			s.definedKind = "global-variable"
			s.definedSet = true
			s.definedNil = regs[in.Operands[0]].IsNil()
		case bytecode.OpSETGV:
			name := syms[in.Operands[1]]
			if name == "$!" {
				s.currentException = regs[in.Operands[0]]
			} else if name == "$~" && !regs[in.Operands[0]].IsNil() {
				class := s.classOf(regs[in.Operands[0]])
				if class != s.MatchDataClass && !s.classIsSubclass(class, s.MatchDataClass) {
					sig := &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "wrong argument type "+class.name+" (expected MatchData)")}
					np, rv, done, fatal := dispatch(sig, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np
					continue
				}
				s.globals[name] = regs[in.Operands[0]]
			} else {
				s.globals[name] = regs[in.Operands[0]]
			}
		case bytecode.OpGETIV:
			value := self.obj.ivarCached(syms[in.Operands[1]], &ivarAt[pc])
			regs[in.Operands[0]] = value
			s.definedKind = "instance-variable"
			s.definedSet = true
			s.definedNil = value.IsNil()
		case bytecode.OpSETIV:
			if self.obj != nil {
				if _, isRange := self.obj.data.(*rangeData); isRange {
					sig := &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "can't modify frozen Range")}
					np, rv, done, fatal := dispatch(sig, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				if err := s.ensureMutable(self); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				self.obj.setIvarCached(syms[in.Operands[1]], regs[in.Operands[0]], &ivarAt[pc])
			}
		case bytecode.OpOCLASS:
			regs[in.Operands[0]] = s.classValue(s.ObjectClass)
		case bytecode.OpGETCV:
			varClass := cref
			if varClass == nil {
				varClass = targetClass
			}
			regs[in.Operands[0]] = lookupClassVar(classVarTarget(varClass), syms[in.Operands[1]])
			s.definedKind = "class variable"
			s.definedSet = true
			s.definedNil = regs[in.Operands[0]].IsNil()
		case bytecode.OpSETCV:
			varClass := cref
			if varClass == nil {
				varClass = targetClass
			}
			if err := s.setClassVar(classVarTarget(varClass), syms[in.Operands[1]], regs[in.Operands[0]]); err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
		case bytecode.OpGETCONST:
			name := syms[in.Operands[1]]
			cached := &constCache[pc]
			if cached.gen == s.constantGeneration && cached.ancestryGen == s.ancestryGeneration && cached.cref == cref {
				regs[in.Operands[0]] = cached.value
				s.definedKind, s.definedSet, s.definedNil = "constant", true, false
				continue
			}
			value, found := lookupLexicalConstant(cref, name)
			if !found && cref != nil && cref.singletonOf != nil && !strict {
				for _, current := range classAncestors(cref.singletonOf) {
					if candidate, ok := current.constants[name]; ok {
						value, found = candidate, true
						break
					}
				}
			}
			if !found {
				if owner, path, pending := findAutoloadLexical(cref, name); pending {
					if definedNext(instructions, pc, syms) {
						regs[in.Operands[0]] = Nil
						s.definedKind, s.definedSet, s.definedNil = "constant", true, false
						continue
					}
					if err := s.resolveAutoload(ctx, owner, name, path); err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					value, found = lookupLexicalConstant(cref, name)
				}
			}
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
			if found {
				*cached = constCacheEntry{cref: cref, value: value, gen: s.constantGeneration, ancestryGen: s.ancestryGeneration}
				regs[in.Operands[0]] = value
				s.definedKind, s.definedSet, s.definedNil = "constant", true, false
			} else if definedNext(instructions, pc, syms) {
				regs[in.Operands[0]] = Nil
				s.definedKind, s.definedSet, s.definedNil = "constant", true, true
			} else if constAssignedSoon(instructions, pc, in.Operands[1]) {
				regs[in.Operands[0]] = Nil
			} else if cref != nil {
				if hook, ok := cref.lookupClassMethod("const_missing"); ok {
					missing, err := s.invoke(ctx, hook, s.classValue(cref), []Value{SymbolValue(name)}, Nil, Nil)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[in.Operands[0]] = missing
				} else {
					sig := &unwindSignal{kind: unwindException, value: s.newConstError(name, s.classValue(cref))}
					np, rv, done, fatal := handle(sig, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			} else {
				sig := &unwindSignal{kind: unwindException, value: s.newConstError(name, s.classValue(s.ObjectClass))}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}

		case bytecode.OpSETCONST:
			name := syms[in.Operands[1]]
			constTarget := cref
			if constTarget == nil {
				constTarget = targetClass
			}
			if constTarget == nil {
				constTarget = s.ObjectClass
			}
			s.nameClassConstant(regs[in.Operands[0]], constTarget, name)
			if constTarget == s.ObjectClass {
				s.ensureConstants()[name] = regs[in.Operands[0]]
			}
			constTarget.ensureConstants()[name] = regs[in.Operands[0]]
			delete(constTarget.autoloads, name)
			s.constantGeneration++
			s.definedKind, s.definedSet, s.definedNil = "assignment", true, false
		case bytecode.OpGETMCNST:
			a := int(in.Operands[0])
			class, ok := s.asClass(regs[a])
			if !ok {
				return Nil, fmt.Errorf("mrbvm: GETMCNST receiver is not a class")
			}
			name := syms[in.Operands[1]]
			if owner := constantOwner(class, name); owner != nil && owner.privateConstants[name] {
				if definedNext(instructions, pc, syms) {
					regs[a] = Nil
					s.definedKind, s.definedSet, s.definedNil = "constant", true, true
					continue
				}
				if hook, found := class.lookupClassMethod("const_missing"); found {
					missing, err := s.invoke(ctx, hook, s.classValue(class), []Value{SymbolValue(name)}, Nil, Nil)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[a] = missing
					continue
				}
				sig := &unwindSignal{kind: unwindException, value: s.newPrivateConstError(name, s.classValue(owner))}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			value, found := findConstantValue(class, name, true)
			if !found {
				if owner, path, pending := findAutoload(class, name, true); pending {
					if definedNext(instructions, pc, syms) {
						regs[a] = Nil
						s.definedKind, s.definedSet, s.definedNil = "constant", true, false
						continue
					}
					if err := s.resolveAutoload(ctx, owner, name, path); err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					value, found = findConstantValue(class, name, true)
				}
			}
			if !found {
				if definedNext(instructions, pc, syms) {
					regs[a] = Nil
					s.definedKind, s.definedSet, s.definedNil = "constant", true, true
					continue
				}
				sig := &unwindSignal{kind: unwindException, value: s.newConstError(name, s.classValue(class))}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = value
			s.definedKind, s.definedSet, s.definedNil = "constant", true, false
		case bytecode.OpSETMCNST:
			a := int(in.Operands[0])
			class, ok := s.asClass(regs[a+1])
			if !ok {
				return Nil, fmt.Errorf("mrbvm: SETMCNST receiver is not a class")
			}
			name := syms[in.Operands[1]]
			s.nameClassConstant(regs[a], class, name)
			class.ensureConstants()[name] = regs[a]
			delete(class.autoloads, name)
			s.constantGeneration++
			s.definedKind, s.definedSet, s.definedNil = "assignment", true, false

		case bytecode.OpMODULE, bytecode.OpCLASS:
			a := int(in.Operands[0])
			var super Value = Nil
			if in.Op == bytecode.OpCLASS && a+1 < len(regs) {
				super = regs[a+1]
			}
			outer := regs[a]
			if outer.IsNil() {
				if targetClass != nil && targetClass.singletonOf != nil {
					outer = s.classValue(targetClass)
				} else if cref != nil {
					outer = s.classValue(cref)
				} else if targetClass != nil {
					outer = s.classValue(targetClass)
				}
			}
			outerWasNil := regs[a].IsNil()
			value, err := s.classOp(ctx, outer, super, syms[in.Operands[1]], in.Op == bytecode.OpCLASS)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			if created, ok := s.asClass(value); ok && (!outerWasNil || owner != nil) {
				outerCref := cref
				if outerCref != nil && outerCref.singletonOf != nil {
					outerCref = outerCref.singletonOf
				}
				created.lexicalOuter = outerCref
			}
			regs[a] = value

		case bytecode.OpEXEC:
			a := int(in.Operands[0])
			childIndex := int(in.Operands[1])
			if childIndex < 0 || childIndex >= len(irep.Reps) {
				return Nil, fmt.Errorf("mrbvm: EXEC child irep %d out of range", childIndex)
			}
			class, ok := s.asClass(regs[a])
			if !ok {
				return Nil, fmt.Errorf("mrbvm: EXEC target is not a class")
			}
			savedVisibility := class.defaultVisibility
			savedEscaped := class.visibilityEscaped
			class.visibilityEscaped = false
			savedBodyMethods := class.bodyMethods
			class.bodyMethods = make(map[string]bool)
			result, err := s.executeFrame(ctx, irep.Reps[childIndex], regs[a], class, nil, Nil, Nil, nil, "", class, class, nil, false)
			finalVisibility := class.defaultVisibility
			for name := range class.bodyMethods {
				if m, ok := class.methods[name]; ok {
					m.bodyVisibility = finalVisibility
					m.hasBodyVisibility = true
				}
			}
			escaped := class.visibilityEscaped
			class.bodyMethods = savedBodyMethods
			class.visibilityEscaped = savedEscaped
			if !escaped {
				class.defaultVisibility = savedVisibility
			}
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = result

		case bytecode.OpSDEF:
			a := int(in.Operands[0])
			name := syms[in.Operands[1]]
			childIndex := int(in.Operands[2])
			if childIndex < 0 || childIndex >= len(irep.Reps) {
				return Nil, fmt.Errorf("mrbvm: SDEF child irep %d out of range", childIndex)
			}
			if class, ok := s.asClass(regs[a]); ok {
				class.defineClassIrep(name, irep.Reps[childIndex])
				if m, ok := class.classMethods[name]; ok {
					m.cref = cref
				}
				if err := s.notifySingletonMethodAdded(ctx, regs[a], name); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			} else if regs[a].obj != nil {
				obj := regs[a].obj
				if obj.singleton == nil {
					original := s.classOf(regs[a])
					obj.singleton = newClass("#<Class>", original)
					obj.singleton.singletonOwner = regs[a]
					obj.singleton.isSingleton = true
					s.ensureClassObject(obj.singleton)
				}
				obj.singleton.defineIrep(name, irep.Reps[childIndex])
				if m, ok := obj.singleton.methods[name]; ok {
					// Nested `def`s use the lexical class the receiver method
					// was written in, not the receiver's singleton class.
					if targetClass != nil {
						m.owner = targetClass
					}
					m.cref = cref
				}
				if err := s.notifySingletonMethodAdded(ctx, regs[a], name); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			} else {
				return Nil, fmt.Errorf("mrbvm: singleton method definition on an immediate value is not supported")
			}
			regs[a] = SymbolValue(name)

		case bytecode.OpLOADL:
			value, err := s.poolValue(irep, int(in.Operands[1]))
			if err != nil {
				return Nil, err
			}
			regs[in.Operands[0]] = value

		case bytecode.OpSTRING:
			value, err := s.poolValue(irep, int(in.Operands[1]))
			if err != nil {
				return Nil, err
			}
			regs[in.Operands[0]] = value

		case bytecode.OpGETUPVAR:
			a := int(in.Operands[0])
			slot := int(in.Operands[1])
			level := int(in.Operands[2])
			adjust := strict && mid != "" && pc+1 < len(instructions) && instructions[pc+1].Op == bytecode.OpSUPER
			env := resolveUpvar(frameEnv, level, adjust)
			if env == nil || slot < 0 || slot >= len(env.regs) {
				return Nil, fmt.Errorf("mrbvm: upvar slot %d out of range", slot)
			}
			regs[a] = env.regs[slot]
		case bytecode.OpSETUPVAR:
			a := int(in.Operands[0])
			slot := int(in.Operands[1])
			level := int(in.Operands[2])
			env := resolveUpvar(frameEnv, level, false)
			if env == nil || slot < 0 || slot >= len(env.regs) {
				return Nil, fmt.Errorf("mrbvm: upvar slot %d out of range", slot)
			}
			env.regs[slot] = regs[a]

		case bytecode.OpBLOCK, bytecode.OpLAMBDA:
			a := int(in.Operands[0])
			childIndex := int(in.Operands[1])
			if childIndex < 0 || childIndex >= len(irep.Reps) {
				return Nil, fmt.Errorf("mrbvm: block irep %d out of range", childIndex)
			}
			visibility := blockVisibilityInherit
			if targetClass != nil {
				visibility = blockVisibilityOf(targetClass.defaultVisibility)
			}
			blockIrep := irep.Reps[childIndex]
			blockProgram, err := s.program(blockIrep)
			if err != nil {
				return Nil, err
			}
			regs[a] = makeBlockValue(blockData{
				irep:        blockIrep,
				program:     blockProgram,
				env:         frameEnv,
				self:        self,
				targetClass: targetClass,
				strict:      in.Op == bytecode.OpLAMBDA,
				mid:         mid,
				owner:       owner,
				visibility:  visibility,
				cref:        cref,
			})
		case bytecode.OpBLKPUSH:
			a := int(in.Operands[0])
			level := int(in.Operands[1] & 0x0f)
			env := frameEnv
			for i := 0; i < level; i++ {
				if env == nil {
					return Nil, fmt.Errorf("mrbvm: broken block environment")
				}
				env = env.parent
			}
			if env == nil {
				return Nil, fmt.Errorf("mrbvm: broken block environment")
			}
			regs[a] = env.block
		case bytecode.OpBLKCALL:
			a := int(in.Operands[0])
			if definedCallAfter(instructions, pc, a, syms) {
				s.definedKind, s.definedSet = "yield", true
				s.definedNil = frameBlock.IsNil()
				if s.definedNil {
					s.definedKind = ""
				}
				regs[a] = Nil
				continue
			}
			n := int(in.Operands[1])
			args := s.acquireValues(n)
			copy(args, regs[a+1:a+1+n])
			if line := lineAt[pc]; line != 0 {
				s.frames[len(s.frames)-1].line = int(line)
			}
			result, err := s.callBlock(ctx, regs[a], args, Nil)
			s.releaseValues(args)
			if err != nil {
				if sig, ok := err.(*unwindSignal); ok && sig.kind == unwindBreak && sig.target == nil {
					copySig := *sig
					copySig.target = frameEnv
					err = &copySig
				}
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = result
		case bytecode.OpMATCHERR:
			if !regs[in.Operands[0]].IsTruthy() {
				sig := &unwindSignal{kind: unwindException, value: newException(s.NoMatchingPatternErrorClass, "pattern not matched")}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
			}

		case bytecode.OpEXCEPT:
			a := int(in.Operands[0])
			if caught != nil {
				if caught.kind == unwindException {
					regs[a] = caught.value
					s.currentException = caught.value
				} else {
					regs[a] = signalValue(caught)
				}
				caught = nil
			} else {
				regs[a] = Nil
			}
		case bytecode.OpRESCUE:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			if sig, ok := asSignal(regs[a]); ok && sig.kind != unwindException {
				regs[b] = False
				break
			}
			class, ok := s.asClass(regs[b])
			if !ok {
				return Nil, fmt.Errorf("mrbvm: class or module required for rescue clause")
			}
			regs[b] = BoolValue(s.isA(regs[a], class))
		case bytecode.OpRAISEIF:
			value := regs[in.Operands[0]]
			if value.IsNil() {
				break
			}
			sig, ok := asSignal(value)
			if !ok {
				sig = &unwindSignal{kind: unwindException, value: value}
			}
			if len(exceptionScopes) > 0 {
				scope := exceptionScopes[len(exceptionScopes)-1]
				pop := scope.exitPC == pc+1
				if scope.kind == bytecode.CatchRescue {
					pop = false
					for j := pc + 1; j < len(instructions); j++ {
						if instructions[j].Op == bytecode.OpJMP {
							if target, err := jumpTargetVM(instructions[j], j, offsets, len(irep.Code)); err == nil && target == scope.exitPC {
								pop = true
							}
							break
						}
					}
				}
				if pop {
					exceptionScopes = exceptionScopes[:len(exceptionScopes)-1]
					s.currentException = scope.prev
				}
			}
			np, rv, done, fatal := handle(sig, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1

		case bytecode.OpBREAK:
			value := regs[in.Operands[0]]
			sig := &unwindSignal{kind: unwindBreak, value: value}
			if strict {
				sig = &unwindSignal{kind: unwindReturn, value: value, target: frameEnv}
			}
			np, rv, done, fatal := handle(sig, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpRETURN_BLK:
			value := regs[in.Operands[0]]
			var target *environment
			if strict {
				target = frameEnv
			} else {
				target = nearestMethodEnv(capturedEnv)
			}
			if target == nil {
				sig := &unwindSignal{kind: unwindException, value: newException(s.LocalJumpErrorClass, "unexpected return")}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: value, target: target}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1

		case bytecode.OpSENDB, bytecode.OpSSENDB:
			recv := self
			if in.Op == bytecode.OpSENDB {
				recv = regs[in.Operands[0]]
			}
			args, kw, block, err := s.sendArguments(ctx, irep, regs, int(in.Operands[0]), in.Operands[2], true)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			name := syms[in.Operands[1]]
			if fastCall[pc] != 0 {
				entry := &sendCache[pc]
				var m *method
				var isClassRecv bool
				if class, isClass := s.asClass(recv); isClass {
					isClassRecv = true
					if entry.gen == s.methodGeneration && entry.classRecv && entry.class == class {
						m = entry.method
					} else if found, ok := class.lookupClassMethod(name); ok {
						m = found
						entry.class = class
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = true
						entry.visSafe = s.classSendVisibilitySafe(class, name, found, false)
					} else if found, ok := s.ClassClass.lookup(name); ok {
						m = found
						entry.class = class
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = true
						entry.visSafe = s.classSendVisibilitySafe(class, name, found, true)
					}
				} else {
					recvClass := s.classOf(recv)
					if entry.gen == s.methodGeneration && !entry.classRecv && entry.class == recvClass {
						m = entry.method
					} else if found, ok := recvClass.lookup(name); ok {
						m = found
						entry.class = recvClass
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = false
						entry.visCheck = s.methodVisibilityMightFail(found)
					}
				}
				if m != nil {
					if isClassRecv {
						if !entry.visSafe && (s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0) {
							if err := s.privateCallError(recv, self, name); err != nil {
								np, rv, done, fatal := dispatch(err, offsets[pc])
								if fatal != nil {
									return Nil, fatal
								}
								if done {
									return rv, nil
								}
								pc = np - 1
								continue
							}
						}
					} else if entry.visCheck && s.methodVisibilityCouldFail(m, recv, self) {
						if err := s.visibilityErrorForMethod(m, recv, self, name); err != nil {
							np, rv, done, fatal := dispatch(err, offsets[pc])
							if fatal != nil {
								return Nil, fatal
							}
							if done {
								return rv, nil
							}
							pc = np - 1
							continue
						}
					}
					if line := lineAt[pc]; line != 0 {
						s.frames[len(s.frames)-1].line = int(line)
					}
					var result Value
					var err error
					if m.native != nil {
						result, err = m.native(ctx, recv, args, kw, block)
					} else {
						result, err = s.invokeIrep(ctx, m, recv, args, kw, block)
					}
					s.releaseValues(args)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[in.Operands[0]] = result
					continue
				}
				// method_missing: fall through to slow path
			}
			if s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0 {
				if err := s.privateCallError(recv, self, name); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			if line := lineAt[pc]; line != 0 {
				s.frames[len(s.frames)-1].line = int(line)
			}
			result, err := s.call(ctx, recv, name, args, kw, block)
			s.releaseValues(args)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[in.Operands[0]] = result

		case bytecode.OpARGARY:
			a := int(in.Operands[0])
			spec := in.Operands[1]
			m1 := int((spec >> 11) & 0x3f)
			hasRest := (spec>>10)&1 != 0
			m2 := int((spec >> 5) & 0x1f)
			hasKeyword := (spec>>4)&1 != 0
			level := int(spec & 0x0f)
			env := frameEnv
			for i := 0; i < level; i++ {
				if env == nil {
					return Nil, fmt.Errorf("mrbvm: broken ARGARY environment")
				}
				env = env.parent
			}
			if env == nil {
				return Nil, fmt.Errorf("mrbvm: broken ARGARY environment")
			}
			source := env.regs
			values := make([]Value, 0, m1+m2)
			for i := 0; i < m1; i++ {
				values = append(values, source[1+i])
			}
			if hasRest {
				if rest, ok := source[1+m1].obj.data.(*arrayData); ok {
					values = append(values, rest.values...)
				}
			}
			base := 1 + m1
			if hasRest {
				base++
			}
			for i := 0; i < m2; i++ {
				values = append(values, source[base+i])
			}
			regs[a] = ArrayValue(values)
			keywordIndex := base + m2
			if keywordIndex < len(source) {
				regs[a+1] = source[keywordIndex]
			}
			if hasKeyword && keywordIndex+1 < len(source) {
				regs[a+2] = source[keywordIndex+1]
			}

		case bytecode.OpSUPER:
			a := int(in.Operands[0])
			if definedCallAfter(instructions, pc, a, syms) {
				found := s.superMethodExists(self, owner, mid, superStart, superBase)
				if found {
					s.definedKind = "super"
					s.definedNil = false
				} else {
					s.definedKind = ""
					s.definedNil = true
				}
				s.definedSet = true
				regs[a] = Nil
				continue
			}
			argInfo := in.Operands[1]
			if owner == nil {
				sig := &unwindSignal{kind: unwindException, value: newException(s.NoMethodErrorClass, "super called outside of method")}
				np, rv, done, fatal := handle(sig, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			var m *method
			var ok bool
			superIndex := -1
			if _, isClassMethod := owner.classMethods[mid]; isClassMethod {
				if owner.super != nil {
					m, ok = owner.super.lookupClassMethod(mid)
				}
				if !ok {
					m, ok = s.classOf(self).lookup(mid)
				}
			} else {
				chainClass := s.classOf(self)
				if superBase != nil {
					chainClass = superBase
				}
				chain := classAncestors(chainClass)
				start := 0
				if superStart >= 0 {
					start = superStart + 1
				} else {
					for i, ancestor := range chain {
						if ancestor == owner {
							start = i + 1
							break
						}
					}
				}
				for i := start; i < len(chain); i++ {
					if candidate, found := chain[i].methods[mid]; found {
						m, ok = candidate, true
						superIndex = i
						break
					}
				}
			}
			if !ok {
				if _, hasMissing := s.classOf(self).lookup("method_missing"); hasMissing {
					missingValue, missingErr := s.invokeMethodMissing(ctx, self, mid, args, kw, block)
					if missingErr == nil {
						regs[in.Operands[0]] = missingValue
						continue
					}
					sig, _ := missingErr.(*unwindSignal)
					if sig == nil {
						return Nil, missingErr
					}
					np, rv, done, fatal := handle(sig, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				superException := newException(s.NoMethodErrorClass,
					fmt.Sprintf("no superclass method '%s' for %s", mid, s.classOf(self).name))
				if data, ok := superException.obj.data.(*exceptionData); ok {
					data.name = SymbolValue(mid)
					data.receiver = self
					data.receiverSet = true
					data.args = ArrayValue(append([]Value(nil), args...))
				}
				missingErr := &unwindSignal{kind: unwindException, value: superException}
				np, rv, done, fatal := handle(missingErr, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			var args []Value
			var kw Value
			var block Value
			if argInfo&evalSuperForwardArgInfo != 0 {
				evalForward := frame.evalForward
				for env := frame.env; evalForward == nil && env != nil; env = env.parent {
					evalForward = env.evalForward
				}
				if evalForward != nil {
					args = append([]Value(nil), evalForward.args...)
					kw = refreshForwardKeywords(evalForward.kw, frame.env)
					block = evalForward.block
				} else {
					kw = Nil
				}
			} else {
				var err error
				args, kw, block, err = s.sendArguments(ctx, irep, regs, a, argInfo, true)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			if line := lineAt[pc]; line != 0 {
				s.frames[len(s.frames)-1].line = int(line)
			}
			if superIndex >= 0 {
				s.pendingSuperStart = superIndex
			}
			if superBase != nil {
				s.pendingSuperBase = superBase
			}
			var result Value
			var err error
			if m.native != nil {
				result, err = m.native(ctx, self, args, kw, block)
			} else {
				result, err = s.invokeIrep(ctx, m, self, args, kw, block)
			}
			s.pendingSuperStart = -1
			s.pendingSuperBase = nil
			s.releaseValues(args)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = result

		case vmOpSend0Move:
			a := int(in.Operands[0])
			recv := regs[in.Operands[2]]
			regs[a] = recv
			entry := &sendCache[pc]
			if recv.Kind() == KindObject && recv.obj != nil && recv.obj.singleton == nil {
				if _, isClassObject := recv.obj.data.(*Class); !isClassObject && recv.obj.class != nil {
					var m *method
					if entry.gen == s.methodGeneration && !entry.classRecv && entry.class == recv.obj.class {
						m = entry.method
					} else if found, ok := recv.obj.class.lookup(syms[in.Operands[1]]); ok {
						m = found
						entry.class = recv.obj.class
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = false
						entry.visCheck = s.methodVisibilityMightFail(found)
					}
					if m != nil && !entry.visCheck {
						ivarName := ""
						okGetter := false
						if m.fastKind == methodFastGetter {
							ivarName, okGetter = m.fastIvar, true
						} else if m.fastKind == methodFastUnknown {
							ivarName, okGetter = s.fastGetterIvar(m)
						}
						if okGetter {
							obj := recv.obj
							idx := int(m.fastIvarIndex) - 1
							var value Value
							if idx >= 0 && idx < len(obj.ivars) && obj.ivars[idx].name == ivarName {
								value = obj.ivars[idx].value
							} else {
								for i := range obj.ivars {
									if obj.ivars[i].name == ivarName {
										m.fastIvarIndex = int32(i + 1)
										value = obj.ivars[i].value
										break
									}
								}
							}
							regs[a] = value
							s.definedKind = "instance-variable"
							s.definedSet = true
							s.definedNil = value.IsNil()
							pc++
							continue
						}
						if value, ok := s.fastConstantValue(m); ok {
							regs[a] = value
							pc++
							continue
						}
						if m.fastKind == methodFastConstant {
							regs[a] = m.fastValue
							pc++
							continue
						}
					}
				}
			}

		case bytecode.OpSEND0, bytecode.OpSSEND0:
			a := int(in.Operands[0])
			recv := self
			if in.Op == bytecode.OpSEND0 {
				recv = regs[a]
			}
			if definedAfter[pc] {
				name := syms[in.Operands[1]]
				s.definedKind, s.definedSet = "method", true
				s.definedNil = !s.methodDefinedFor(recv, name)
				if s.definedNil {
					s.definedKind = ""
				}
				regs[a] = Nil
				continue
			}
			if fastCall[pc] != 0 {
				name := syms[in.Operands[1]]
				entry := &sendCache[pc]
				var m *method
				var isClassRecv bool
				if entry.gen == s.methodGeneration && !entry.classRecv && entry.class != nil &&
					recv.Kind() == KindObject && recv.obj != nil && recv.obj.singleton == nil && recv.obj.class == entry.class {
					if _, isClassObject := recv.obj.data.(*Class); !isClassObject {
						m = entry.method
					}
				}
				if m == nil {
					if class, isClass := s.asClass(recv); isClass {
						isClassRecv = true
						if entry.gen == s.methodGeneration && entry.classRecv && entry.class == class {
							m = entry.method
						} else if found, ok := class.lookupClassMethod(name); ok {
							m = found
							entry.class = class
							entry.method = found
							entry.gen = s.methodGeneration
							entry.classRecv = true
							entry.visSafe = s.classSendVisibilitySafe(class, name, found, false)
						} else if found, ok := s.ClassClass.lookup(name); ok {
							m = found
							entry.class = class
							entry.method = found
							entry.gen = s.methodGeneration
							entry.classRecv = true
							entry.visSafe = s.classSendVisibilitySafe(class, name, found, true)
						}
					} else {
						recvClass := s.classOf(recv)
						if entry.gen == s.methodGeneration && !entry.classRecv && entry.class == recvClass {
							m = entry.method
						} else if found, ok := recvClass.lookup(name); ok {
							m = found
							entry.class = recvClass
							entry.method = found
							entry.gen = s.methodGeneration
							entry.classRecv = false
							entry.visCheck = s.methodVisibilityMightFail(found)
						}
					}
				}
				if m != nil {
					if isClassRecv {
						if !entry.visSafe && (s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0) {
							if err := s.privateCallError(recv, self, name); err != nil {
								np, rv, done, fatal := dispatch(err, offsets[pc])
								if fatal != nil {
									return Nil, fatal
								}
								if done {
									return rv, nil
								}
								pc = np - 1
								continue
							}
						}
					} else if entry.visCheck && s.methodVisibilityCouldFail(m, recv, self) {
						if err := s.visibilityErrorForMethod(m, recv, self, name); err != nil {
							np, rv, done, fatal := dispatch(err, offsets[pc])
							if fatal != nil {
								return Nil, fatal
							}
							if done {
								return rv, nil
							}
							pc = np - 1
							continue
						}
					}
					if m == s.classNewMethodMethod {
						if class, isClass := s.asClass(recv); isClass && s.classifyNew(class) == newKindObject {
							initMethod := s.cachedInitMethod(class)
							if initMethod == nil {
								regs[in.Operands[0]] = newPlainObject(class, class.initIvarHint)
								continue
							}
							if writes, req, ok := s.fastInitFor(initMethod); ok && req == 0 {
								instance := newPlainObject(class, class.initIvarHint)
								for i := range writes {
									instance.obj.ivars = append(instance.obj.ivars, ivarEntry{name: writes[i].name, value: Nil})
								}
								regs[in.Operands[0]] = instance
								continue
							}
						}
					}
					if m.fastKind == methodFastGetter && recv.obj != nil {
						value := recv.obj.ivarCached(m.fastIvar, &m.fastIvarIndex)
						regs[in.Operands[0]] = value
						s.definedKind = "instance-variable"
						s.definedSet = true
						s.definedNil = value.IsNil()
						continue
					}
					if m.fastKind == methodFastUnknown {
						if ivarName, ok := s.fastGetterIvar(m); ok && recv.obj != nil {
							value := recv.obj.ivarCached(ivarName, &m.fastIvarIndex)
							regs[in.Operands[0]] = value
							s.definedKind = "instance-variable"
							s.definedSet = true
							s.definedNil = value.IsNil()
							continue
						}
					}
					if m.fastKind == methodFastConstant {
						regs[in.Operands[0]] = m.fastValue
						continue
					}
					if m.fastKind == methodFastUnknown || m.fastKind == methodFastNone {
						if value, ok := s.fastConstantValue(m); ok {
							regs[in.Operands[0]] = value
							continue
						}
					}
					if line := lineAt[pc]; line != 0 {
						s.frames[len(s.frames)-1].line = int(line)
					}
					var result Value
					var err error
					if m.native != nil {
						result, err = m.native(ctx, recv, nil, Nil, Nil)
					} else {
						result, err = s.invokeIrep(ctx, m, recv, nil, Nil, Nil)
					}
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[in.Operands[0]] = result
					continue
				}
			}
			if s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0 {
				if err := s.privateCallError(recv, self, syms[in.Operands[1]]); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			if line := lineAt[pc]; line != 0 {
				s.frames[len(s.frames)-1].line = int(line)
			}
			result, err := s.call(ctx, recv, syms[in.Operands[1]], nil, Nil, Nil)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[in.Operands[0]] = result

		case bytecode.OpSEND, bytecode.OpSSEND:
			a := int(in.Operands[0])
			recv := self
			if in.Op == bytecode.OpSEND {
				recv = regs[a]
			}
			if definedAfter[pc] {
				name := syms[in.Operands[1]]
				s.definedKind, s.definedSet = "method", true
				s.definedNil = !s.methodDefinedFor(recv, name)
				if s.definedNil {
					s.definedKind = ""
				}
				regs[a] = Nil
				continue
			}
			// Operators on built-in values are the hottest sends. Evaluate
			// them directly instead of marshalling a one-element argument
			// slice; fall through for user-defined behaviour or errors.
			if op := binaryOps[pc]; op != binNone && !s.operatorVisibilityDirty && !s.bopRedefined {
				right := regs[a+1]
				if recv.Kind() == KindInt && right.Kind() == KindInt {
					if result, ok := intBinaryOp(recv.Int(), right.Int(), op); ok {
						regs[a] = result
						continue
					}
				}
				if result, ok := binaryValueOp(recv, op, right); ok {
					regs[a] = result
					continue
				}
				if op == binShl && recv.Kind() == KindObject && recv.obj != nil && !recv.obj.frozen {
					if data, ok := recv.obj.data.(*arrayData); ok {
						if err := s.appendArrayValue(data, right); err != nil {
							np, rv, done, fatal := dispatch(err, offsets[pc])
							if fatal != nil {
								return Nil, fatal
							}
							if done {
								return rv, nil
							}
							pc = np - 1
							continue
						}
						regs[a] = recv
						continue
					}
				}
			}
			var args []Value
			kw := Nil
			block := Nil
			var err error
			switch in.Operands[2] {
			case 1:
				args = s.acquireValues(1)
				args[0] = regs[a+1]
			case 2:
				args = s.acquireValues(2)
				copy(args, regs[a+1:a+3])
			default:
				args, kw, block, err = s.sendArguments(ctx, irep, regs, a, in.Operands[2], false)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			name := syms[in.Operands[1]]
			if fastCall[pc] != 0 {
				entry := &sendCache[pc]
				var m *method
				var isClassRecv bool
				if class, isClass := s.asClass(recv); isClass {
					isClassRecv = true
					if entry.gen == s.methodGeneration && entry.classRecv && entry.class == class {
						m = entry.method
					} else if found, ok := class.lookupClassMethod(name); ok {
						m = found
						entry.class = class
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = true
						entry.visSafe = s.classSendVisibilitySafe(class, name, found, false)
					} else if found, ok := s.ClassClass.lookup(name); ok {
						m = found
						entry.class = class
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = true
						entry.visSafe = s.classSendVisibilitySafe(class, name, found, true)
					}
				} else {
					recvClass := s.classOf(recv)
					if entry.gen == s.methodGeneration && !entry.classRecv && entry.class == recvClass {
						m = entry.method
					} else if found, ok := recvClass.lookup(name); ok {
						m = found
						entry.class = recvClass
						entry.method = found
						entry.gen = s.methodGeneration
						entry.classRecv = false
						entry.visCheck = s.methodVisibilityMightFail(found)
					}
				}
				if m != nil {
					if isClassRecv {
						if !entry.visSafe && (s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0) {
							if err := s.privateCallError(recv, self, name); err != nil {
								np, rv, done, fatal := dispatch(err, offsets[pc])
								if fatal != nil {
									return Nil, fatal
								}
								if done {
									return rv, nil
								}
								pc = np - 1
								continue
							}
						}
					} else if entry.visCheck && s.methodVisibilityCouldFail(m, recv, self) {
						if err := s.visibilityErrorForMethod(m, recv, self, name); err != nil {
							np, rv, done, fatal := dispatch(err, offsets[pc])
							if fatal != nil {
								return Nil, fatal
							}
							if done {
								return rv, nil
							}
							pc = np - 1
							continue
						}
					}
					if m == s.classNewMethodMethod && kw.IsNil() && block.IsNil() {
						if class, isClass := s.asClass(recv); isClass && s.classifyNew(class) == newKindObject {
							initMethod := s.cachedInitMethod(class)
							if initMethod == nil {
								regs[in.Operands[0]] = newPlainObject(class, class.initIvarHint)
								s.releaseValues(args)
								continue
							}
							if writes, req, ok := s.fastInitFor(initMethod); ok && len(args) == req {
								instance := newPlainObject(class, class.initIvarHint)
								for i := range writes {
									instance.obj.ivars = append(instance.obj.ivars, ivarEntry{name: writes[i].name, value: args[writes[i].arg]})
								}
								regs[in.Operands[0]] = instance
								s.releaseValues(args)
								continue
							}
						}
					}
					if len(args) == 1 && recv.obj != nil && !recv.obj.frozen &&
						(m.fastKind == methodFastSetter || m.fastKind == methodFastUnknown) {
						ivarName := m.fastIvar
						ok := m.fastKind == methodFastSetter
						if !ok {
							ivarName, ok = s.fastSetterIvar(m)
						}
						if ok {
							if _, isRange := recv.obj.data.(*rangeData); !isRange {
								recv.obj.setIvarCached(ivarName, args[0], &m.fastIvarIndex)
								regs[in.Operands[0]] = args[0]
								s.releaseValues(args)
								continue
							}
						}
					}
					if line := lineAt[pc]; line != 0 {
						s.frames[len(s.frames)-1].line = int(line)
					}
					var result Value
					var err error
					if m.native != nil {
						result, err = m.native(ctx, recv, args, kw, block)
					} else {
						result, err = s.invokeIrep(ctx, m, recv, args, kw, block)
					}
					s.releaseValues(args)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[in.Operands[0]] = result
					continue
				}
				// method_missing: fall through to slow path
			}
			if s.privateMethodCount > 0 || s.protectedCount > 0 || s.classPrivateCount > 0 {
				if err := s.privateCallError(recv, self, name); err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
			}
			if line := lineAt[pc]; line != 0 {
				s.frames[len(s.frames)-1].line = int(line)
			}
			result, err := s.call(ctx, recv, name, args, kw, block)
			s.releaseValues(args)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[in.Operands[0]] = result

		case bytecode.OpJMP:
			target := jumpAt[pc]
			if target < 0 {
				return Nil, fmt.Errorf("mrbvm: %s has an invalid jump target", in.Op)
			}
			pc = int(target) - 1
		case bytecode.OpJMPUW:
			target := int(jumpAt[pc])
			if target < 0 {
				return Nil, fmt.Errorf("mrbvm: %s has an invalid jump target", in.Op)
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindJump, jumpTarget: target}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpJMPIF:
			if regs[in.Operands[0]].IsTruthy() {
				target := jumpAt[pc]
				if target < 0 {
					return Nil, fmt.Errorf("mrbvm: %s has an invalid jump target", in.Op)
				}
				pc = int(target) - 1
			}
		case bytecode.OpJMPNOT:
			if !regs[in.Operands[0]].IsTruthy() {
				target := jumpAt[pc]
				if target < 0 {
					return Nil, fmt.Errorf("mrbvm: %s has an invalid jump target", in.Op)
				}
				pc = int(target) - 1
			}
		case bytecode.OpJMPNIL:
			if regs[in.Operands[0]].IsNil() {
				target := jumpAt[pc]
				if target < 0 {
					return Nil, fmt.Errorf("mrbvm: %s has an invalid jump target", in.Op)
				}
				pc = int(target) - 1
			}

		case vmOpFusedBinary:
			a := int(in.Operands[0])
			skip := 1
			if x := in.Operands[1]; x != noFuseReg {
				regs[a] = regs[x]
			}
			if y := in.Operands[2]; y != noFuseReg {
				regs[a+1] = regs[y]
			}
			if in.Operands[1] != noFuseReg && in.Operands[2] != noFuseReg {
				skip = 2
			}
			left := regs[a]
			right := regs[a+1]
			op := bytecode.Opcode(in.n)
			if !s.bopRedefined {
				if left.Kind() == KindInt && right.Kind() == KindInt {
					l, r := left.Int(), right.Int()
					switch op {
					case bytecode.OpADD:
						if sum, ok := addInt64(l, r); ok {
							regs[a] = IntValue(sum)
							pc += skip
							continue
						}
					case bytecode.OpSUB:
						if diff, ok := subInt64(l, r); ok {
							regs[a] = IntValue(diff)
							pc += skip
							continue
						}
					case bytecode.OpMUL:
						if product, ok := mulInt64(l, r); ok {
							regs[a] = IntValue(product)
							pc += skip
							continue
						}
					case bytecode.OpDIV:
						if r != 0 && !(l == math.MinInt64 && r == -1) {
							regs[a] = IntValue(floorDiv(l, r))
							pc += skip
							continue
						}
					case bytecode.OpEQ:
						regs[a] = BoolValue(l == r)
						pc += skip
						continue
					case bytecode.OpLT:
						regs[a] = BoolValue(l < r)
						pc += skip
						continue
					case bytecode.OpLE:
						regs[a] = BoolValue(l <= r)
						pc += skip
						continue
					case bytecode.OpGT:
						regs[a] = BoolValue(l > r)
						pc += skip
						continue
					case bytecode.OpGE:
						regs[a] = BoolValue(l >= r)
						pc += skip
						continue
					}
				} else if left.Kind() == KindFloat && right.Kind() == KindFloat {
					l, r := left.Float(), right.Float()
					switch op {
					case bytecode.OpADD:
						regs[a] = FloatValue(l + r)
						pc += skip
						continue
					case bytecode.OpSUB:
						regs[a] = FloatValue(l - r)
						pc += skip
						continue
					case bytecode.OpMUL:
						regs[a] = FloatValue(l * r)
						pc += skip
						continue
					case bytecode.OpDIV:
						regs[a] = FloatValue(l / r)
						pc += skip
						continue
					case bytecode.OpEQ:
						regs[a] = BoolValue(l == r)
						pc += skip
						continue
					case bytecode.OpLT:
						regs[a] = BoolValue(l < r)
						pc += skip
						continue
					case bytecode.OpLE:
						regs[a] = BoolValue(l <= r)
						pc += skip
						continue
					case bytecode.OpGT:
						regs[a] = BoolValue(l > r)
						pc += skip
						continue
					case bytecode.OpGE:
						regs[a] = BoolValue(l >= r)
						pc += skip
						continue
					}
				}
				if op == bytecode.OpEQ && s.builtinIdentityEqual(left, right) {
					regs[a] = True
					pc += skip
					continue
				}
				needDispatch := false
				if (op == bytecode.OpADD || op == bytecode.OpEQ) && left.Kind() == KindString {
					if op == bytecode.OpADD {
						leftClass := s.classOf(left)
						if leftClass != s.stringPlusClass || s.stringPlusGen != s.methodGeneration {
							m, ok := leftClass.lookup("+")
							s.stringPlusClass = leftClass
							s.stringPlusOK = ok && m == s.stringPlusBuiltin
							s.stringPlusGen = s.methodGeneration
						}
						if !s.stringPlusOK {
							needDispatch = true
						}
					} else if m, ok := s.classOf(left).lookup("=="); ok && m != s.objectEqBuiltin {
						needDispatch = true
					}
				}
				if needDispatch {
					result, err := s.call(ctx, left, bytecodeArithName(op), []Value{right}, Nil, Nil)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc+skip])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[a] = result
					pc += skip
					continue
				}
				value, ok := binaryValueOp(left, bytecodeArithOp(op), right)
				if ok {
					regs[a] = value
					pc += skip
					continue
				}
			} else if op == bytecode.OpEQ && s.builtinIdentityEqual(left, right) {
				regs[a] = True
				pc += skip
				continue
			}
			result, err := s.call(ctx, left, bytecodeArithName(op), []Value{right}, Nil, Nil)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc+skip])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = result
			pc += skip

		case bytecode.OpADD, bytecode.OpSUB, bytecode.OpMUL, bytecode.OpDIV,
			bytecode.OpEQ, bytecode.OpLT, bytecode.OpLE, bytecode.OpGT, bytecode.OpGE:
			a := int(in.Operands[0])
			left := regs[a]
			right := regs[a+1]
			if !s.bopRedefined {
				if left.Kind() == KindInt && right.Kind() == KindInt {
					l, r := left.Int(), right.Int()
					switch in.Op {
					case bytecode.OpADD:
						if sum, ok := addInt64(l, r); ok {
							regs[a] = IntValue(sum)
							continue
						}
					case bytecode.OpSUB:
						if diff, ok := subInt64(l, r); ok {
							regs[a] = IntValue(diff)
							continue
						}
					case bytecode.OpMUL:
						if product, ok := mulInt64(l, r); ok {
							regs[a] = IntValue(product)
							continue
						}
					case bytecode.OpDIV:
						if r != 0 && !(l == math.MinInt64 && r == -1) {
							regs[a] = IntValue(floorDiv(l, r))
							continue
						}
					case bytecode.OpEQ:
						regs[a] = BoolValue(l == r)
						continue
					case bytecode.OpLT:
						regs[a] = BoolValue(l < r)
						continue
					case bytecode.OpLE:
						regs[a] = BoolValue(l <= r)
						continue
					case bytecode.OpGT:
						regs[a] = BoolValue(l > r)
						continue
					case bytecode.OpGE:
						regs[a] = BoolValue(l >= r)
						continue
					}
				} else if left.Kind() == KindFloat && right.Kind() == KindFloat {
					l, r := left.Float(), right.Float()
					switch in.Op {
					case bytecode.OpADD:
						regs[a] = FloatValue(l + r)
						continue
					case bytecode.OpSUB:
						regs[a] = FloatValue(l - r)
						continue
					case bytecode.OpMUL:
						regs[a] = FloatValue(l * r)
						continue
					case bytecode.OpDIV:
						regs[a] = FloatValue(l / r)
						continue
					case bytecode.OpEQ:
						regs[a] = BoolValue(l == r)
						continue
					case bytecode.OpLT:
						regs[a] = BoolValue(l < r)
						continue
					case bytecode.OpLE:
						regs[a] = BoolValue(l <= r)
						continue
					case bytecode.OpGT:
						regs[a] = BoolValue(l > r)
						continue
					case bytecode.OpGE:
						regs[a] = BoolValue(l >= r)
						continue
					}
				}
				if in.Op == bytecode.OpEQ && s.builtinIdentityEqual(left, right) {
					regs[a] = True
					continue
				}
				needDispatch := false
				if (in.Op == bytecode.OpADD || in.Op == bytecode.OpEQ) && left.Kind() == KindString {
					if in.Op == bytecode.OpADD {
						leftClass := s.classOf(left)
						if leftClass != s.stringPlusClass || s.stringPlusGen != s.methodGeneration {
							m, ok := leftClass.lookup("+")
							s.stringPlusClass = leftClass
							s.stringPlusOK = ok && m == s.stringPlusBuiltin
							s.stringPlusGen = s.methodGeneration
						}
						if !s.stringPlusOK {
							needDispatch = true
						}
					} else if m, ok := s.classOf(left).lookup("=="); ok && m != s.objectEqBuiltin {
						needDispatch = true
					}
				}
				if needDispatch {
					result, err := s.call(ctx, left, bytecodeArithName(in.Op), []Value{right}, Nil, Nil)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					regs[a] = result
					continue
				}
				value, ok := binaryValueOp(left, bytecodeArithOp(in.Op), right)
				if ok {
					regs[a] = value
					continue
				}
			} else {
				if in.Op == bytecode.OpEQ && s.builtinIdentityEqual(left, right) {
					regs[a] = True
					continue
				}
			}
			result, err := s.call(ctx, left, bytecodeArithName(in.Op), []Value{right}, Nil, Nil)
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = result
		case bytecode.OpADDI, bytecode.OpSUBI:
			a := int(in.Operands[0])
			name := "+"
			if in.Op == bytecode.OpSUBI {
				name = "-"
			}
			if s.bopRedefined {
				result, err := s.call(ctx, regs[a], name, []Value{IntValue(int64(in.Operands[1]))}, Nil, Nil)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				regs[a] = result
				continue
			}
			if left := regs[a]; left.Kind() == KindInt {
				immediate := int64(in.Operands[1])
				if in.Op == bytecode.OpADDI {
					if sum, ok := addInt64(left.Int(), immediate); ok {
						regs[a] = IntValue(sum)
						continue
					}
				} else {
					if diff, ok := subInt64(left.Int(), immediate); ok {
						regs[a] = IntValue(diff)
						continue
					}
				}
			}
			left := regs[a]
			value, ok := binaryValue(left, name, IntValue(int64(in.Operands[1])))
			if !ok {
				result, err := s.call(ctx, left, name, []Value{IntValue(int64(in.Operands[1]))}, Nil, Nil)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				value = result
			}
			regs[in.Operands[0]] = value
		case bytecode.OpADDILV, bytecode.OpSUBILV:
			a := int(in.Operands[0])
			name := "+"
			if in.Op == bytecode.OpSUBILV {
				name = "-"
			}
			if s.bopRedefined {
				result, err := s.call(ctx, regs[a], name, []Value{IntValue(int64(in.Operands[2]))}, Nil, Nil)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				regs[a] = result
				continue
			}
			if left := regs[a]; left.Kind() == KindInt {
				immediate := int64(in.Operands[2])
				if in.Op == bytecode.OpADDILV {
					if sum, ok := addInt64(left.Int(), immediate); ok {
						regs[a] = IntValue(sum)
						continue
					}
				} else {
					if diff, ok := subInt64(left.Int(), immediate); ok {
						regs[a] = IntValue(diff)
						continue
					}
				}
			}
			left := regs[a]
			value, ok := binaryValue(left, name, IntValue(int64(in.Operands[2])))
			if !ok {
				result, err := s.call(ctx, left, name, []Value{IntValue(int64(in.Operands[2]))}, Nil, Nil)
				if err != nil {
					np, rv, done, fatal := dispatch(err, offsets[pc])
					if fatal != nil {
						return Nil, fatal
					}
					if done {
						return rv, nil
					}
					pc = np - 1
					continue
				}
				value = result
			}
			regs[in.Operands[0]] = value

		case bytecode.OpARRAY:
			a := int(in.Operands[0])
			n := int(in.Operands[1])
			values := make([]Value, n)
			copy(values, regs[a:a+n])
			regs[a] = ArrayValue(values)
		case bytecode.OpARRAY2:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			n := int(in.Operands[2])
			values := make([]Value, n)
			copy(values, regs[b:b+n])
			regs[a] = ArrayValue(values)
		case bytecode.OpRANGE_INC, bytecode.OpRANGE_EXC:
			a := int(in.Operands[0])
			if err := s.validateRangeBound(regs[a], regs[a+1]); err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = RangeValue(regs[a], regs[a+1], in.Op == bytecode.OpRANGE_EXC)
		case bytecode.OpHASH:
			a := int(in.Operands[0])
			n := int(in.Operands[1])
			entries := make([]hashEntry, n)
			for i := 0; i < n; i++ {
				entries[i] = hashEntry{key: regs[a+2*i], value: regs[a+2*i+1]}
			}
			regs[a] = makeHashValue(entries)
		case bytecode.OpGETIDX:
			a := int(in.Operands[0])
			value, err := s.indexOp(ctx, regs[a], regs[a+1])
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = value
		case bytecode.OpARYPUSH:
			a := int(in.Operands[0])
			n := int(in.Operands[1])
			data, ok := regs[a].obj.data.(*arrayData)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: ARYPUSH receiver is not an array")
			}
			if err := s.checkArraySize(len(data.values) + n); err != nil {
				return Nil, err
			}
			for i := 0; i < n; i++ {
				data.values = append(data.values, regs[a+1+i])
			}
		case bytecode.OpARYCAT:
			a := int(in.Operands[0])
			if regs[a].IsNil() {
				regs[a] = ArrayValue(nil)
			}
			dst, ok := regs[a].obj.data.(*arrayData)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: ARYCAT receiver is not an array")
			}
			srcValue := regs[a+1]
			if srcValue.IsNil() {
				break
			}
			if srcValue.obj != nil {
				if src, ok := srcValue.obj.data.(*arrayData); ok {
					dst.values = append(dst.values, src.values...)
					break
				}
				if _, ok := s.classOf(srcValue).lookup("to_a"); ok {
					converted, err := s.call(ctx, srcValue, "to_a", nil, Nil, Nil)
					if err != nil {
						np, rv, done, fatal := dispatch(err, offsets[pc])
						if fatal != nil {
							return Nil, fatal
						}
						if done {
							return rv, nil
						}
						pc = np - 1
						continue
					}
					if converted.obj != nil {
						if src, ok := converted.obj.data.(*arrayData); ok {
							dst.values = append(dst.values, src.values...)
							break
						}
					}
				}
			}
			dst.values = append(dst.values, srcValue)
		case bytecode.OpARYSPLAT:
			a := int(in.Operands[0])
			if regs[a].obj != nil {
				if data, ok := regs[a].obj.data.(*arrayData); ok {
					values := make([]Value, len(data.values))
					copy(values, data.values)
					regs[a] = ArrayValue(values)
					break
				}
			}
			if regs[a].IsNil() {
				regs[a] = ArrayValue(nil)
			} else {
				regs[a] = ArrayValue([]Value{regs[a]})
			}
		case bytecode.OpAREF:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			c := int64(in.Operands[2])
			isArray := false
			if regs[b].Kind() == KindObject && regs[b].obj != nil {
				_, isArray = regs[b].obj.data.(*arrayData)
			}
			if !isArray {
				if c == 0 {
					regs[a] = regs[b]
				} else {
					regs[a] = Nil
				}
				continue
			}
			value, err := s.index(ctx, regs[b], IntValue(c))
			if err != nil {
				return Nil, err
			}
			regs[a] = value
		case bytecode.OpASET:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			c := int64(in.Operands[2])
			if _, err := s.setIndex(ctx, regs[b], IntValue(c), regs[a]); err != nil {
				return Nil, err
			}
		case bytecode.OpAPOST:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			c := int(in.Operands[2])
			var values []Value
			if data, ok := regs[a].obj.data.(*arrayData); ok {
				values = data.values
			} else {
				values = []Value{regs[a]}
			}
			data := &arrayData{values: values}
			if b < 0 || b > len(data.values) {
				return Nil, fmt.Errorf("mrbvm: APOST index out of range")
			}
			postStart := len(data.values) - c
			if postStart < b {
				postStart = b
			}
			rest := append([]Value(nil), data.values[b:postStart]...)
			regs[a] = ArrayValue(rest)
			for i := 0; i < c; i++ {
				regs[a+1+i] = data.values[postStart+i]
			}
		case bytecode.OpHASHADD:
			a := int(in.Operands[0])
			n := int(in.Operands[1])
			data, ok := regs[a].obj.data.(*hashData)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: HASHADD receiver is not a hash")
			}
			for i := 0; i < n; i++ {
				key := regs[a+1+2*i]
				value := regs[a+2+2*i]
				found := false
				for j := range data.entries {
					if valuesEqual(data.entries[j].key, key) {
						data.entries[j].value = value
						found = true
						break
					}
				}
				if !found {
					data.entries = append(data.entries, hashEntry{key: key, value: value})
					data.version++
				}
			}
		case bytecode.OpHASHCAT:
			a := int(in.Operands[0])
			dst, ok := regs[a].obj.data.(*hashData)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: HASHCAT receiver is not a hash")
			}
			src, ok := regs[a+1].obj.data.(*hashData)
			if !ok {
				return Nil, fmt.Errorf("mrbvm: HASHCAT source is not a hash")
			}
			for _, entry := range src.entries {
				found := false
				for j := range dst.entries {
					if valuesEqual(dst.entries[j].key, entry.key) {
						dst.entries[j].value = entry.value
						found = true
						break
					}
				}
				if !found {
					dst.entries = append(dst.entries, entry)
				}
			}

		case bytecode.OpSETIDX:
			a := int(in.Operands[0])
			if _, err := s.setIndexOp(ctx, regs[a], regs[a+1], regs[a+2]); err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}

		case bytecode.OpGETIDX0:
			a := int(in.Operands[0])
			b := int(in.Operands[1])
			value, err := s.indexOp(ctx, regs[b], IntValue(0))
			if err != nil {
				np, rv, done, fatal := dispatch(err, offsets[pc])
				if fatal != nil {
					return Nil, fatal
				}
				if done {
					return rv, nil
				}
				pc = np - 1
				continue
			}
			regs[a] = value

		case bytecode.OpRETURN:
			if len(irep.Catch) == 0 || catchEnsureAt(irep, offsets[pc], -1) == nil {
				return regs[in.Operands[0]], nil
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: regs[in.Operands[0]], target: frameEnv}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpRETNIL:
			if len(irep.Catch) == 0 || catchEnsureAt(irep, offsets[pc], -1) == nil {
				return Nil, nil
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: Nil, target: frameEnv}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpRETSELF:
			if len(irep.Catch) == 0 || catchEnsureAt(irep, offsets[pc], -1) == nil {
				return self, nil
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: self, target: frameEnv}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpRETTRUE:
			if len(irep.Catch) == 0 || catchEnsureAt(irep, offsets[pc], -1) == nil {
				return True, nil
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: True, target: frameEnv}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1
		case bytecode.OpRETFALSE:
			if len(irep.Catch) == 0 || catchEnsureAt(irep, offsets[pc], -1) == nil {
				return False, nil
			}
			np, rv, done, fatal := handle(&unwindSignal{kind: unwindReturn, value: False, target: frameEnv}, offsets[pc])
			if fatal != nil {
				return Nil, fatal
			}
			if done {
				return rv, nil
			}
			pc = np - 1

		case bytecode.OpSTOP:
			return Nil, nil

		default:
			return Nil, fmt.Errorf("mrbvm: opcode %s is not implemented yet", in.Op)
		}
	}
	return Nil, nil
}

// resolveUpvar maps an upvar level to an environment. mruby counts
// environments above the current proc, and a block's proc shares the stack of
// the scope where it was defined, so the search starts at the captured
// environment. Official mrbc emits one extra level for implicit super
// arguments inside a lambda; the caller compensates for that instruction.
func resolveUpvar(frameEnv *environment, level int, adjust bool) *environment {
	env := frameEnv
	if env != nil {
		env = env.parent
	}
	if adjust && level > 0 {
		level--
	}
	for i := 0; i < level; i++ {
		if env == nil {
			return nil
		}
		env = env.parent
	}
	return env
}

const evalSuperForwardArgInfo = uint32(0x100)

// refreshForwardKeywords reads the evaluated string's locals back into the
// keywords a forwarding super passes on. A keyword parameter changed by the
// string is the value the caller's own zsuper would forward.
func refreshForwardKeywords(kw Value, env *environment) Value {
	data, ok := hashDataOf(kw)
	if !ok {
		return kw
	}
	entries := append([]hashEntry(nil), data.entries...)
	for i, entry := range entries {
		if entry.key.Kind() != KindSymbol {
			continue
		}
		if value, ok := environmentLocal(env, entry.key.String()); ok {
			entries[i].value = value
		}
	}
	return makeHashValue(entries)
}

func environmentLocal(env *environment, name string) (Value, bool) {
	for current := env; current != nil; current = current.parent {
		for slot, localName := range current.names {
			if localName == name && slot < len(current.regs) {
				return current.regs[slot], true
			}
		}
	}
	return Nil, false
}

// superMethodExists answers defined?(super) without invoking anything.
func (s *State) superMethodExists(self Value, owner *Class, mid string, superStart int, superBase *Class) bool {
	if owner == nil {
		return false
	}
	if _, isClassMethod := owner.classMethods[mid]; isClassMethod {
		if owner.super != nil {
			if _, ok := owner.super.lookupClassMethod(mid); ok {
				return true
			}
		}
		_, ok := s.classOf(self).lookupClassMethod(mid)
		return ok
	}
	chainClass := s.classOf(self)
	if superBase != nil {
		chainClass = superBase
	}
	chain := classAncestors(chainClass)
	start := 0
	if superStart >= 0 {
		start = superStart + 1
	} else {
		for i, ancestor := range chain {
			if ancestor == owner {
				start = i + 1
				break
			}
		}
	}
	for i := start; i < len(chain); i++ {
		if _, ok := chain[i].methods[mid]; ok {
			return true
		}
	}
	return false
}

func nearestMethodEnv(env *environment) *environment {
	for current := env; current != nil; current = current.parent {
		if current.methodFrame {
			return current
		}
	}
	return nil
}

func classVarTarget(class *Class) *Class {
	for class != nil && class.singletonOf != nil {
		class = class.singletonOf
	}
	return class
}

func classVarOwner(class *Class, name string) *Class {
	if class == nil {
		return nil
	}
	for _, current := range classAncestors(class) {
		if current == class {
			continue
		}
		if _, ok := current.classVars[name]; ok {
			return current
		}
	}
	if _, ok := class.classVars[name]; ok {
		return class
	}
	return nil
}

func lookupClassVar(class *Class, name string) Value {
	if owner := classVarOwner(class, name); owner != nil {
		return owner.classVars[name]
	}
	return Nil
}

func (s *State) setClassVar(class *Class, name string, value Value) error {
	owner := classVarOwner(class, name)
	if owner == nil {
		owner = class
	}
	if err := s.ensureMutable(s.classValue(owner)); err != nil {
		return err
	}
	owner.ensureClassVars()[name] = value
	return nil
}

func lookupLexicalConstant(cref *Class, name string) (Value, bool) {
	if cref == nil {
		return Nil, false
	}
	// Constants referenced from top-level methods live directly on Object,
	// so check the starting scope before walking anything else.
	if value, ok := cref.constants[name]; ok {
		return value, true
	}
	var seen [8]*Class
	seen[0] = cref
	n := 1
	for current := cref.lexicalOuter; current != nil; current = current.lexicalOuter {
		duplicate := false
		for i := 0; i < n; i++ {
			if seen[i] == current {
				duplicate = true
				break
			}
		}
		if duplicate {
			return Nil, false
		}
		if n == len(seen) {
			return lookupLexicalConstantSlow(cref, current, name, seen[:])
		}
		seen[n] = current
		n++
		if value, ok := current.constants[name]; ok {
			return value, true
		}
	}
	for _, current := range classAncestors(cref) {
		if value, ok := current.constants[name]; ok {
			return value, true
		}
	}
	return Nil, false
}

// lookupLexicalConstantSlow handles lexical chains longer than the inline
// cycle-detection buffer.
func lookupLexicalConstantSlow(cref, current *Class, name string, prefix []*Class) (Value, bool) {
	visited := make(map[*Class]bool, len(prefix)+8)
	for _, class := range prefix {
		visited[class] = true
	}
	for ; current != nil; current = current.lexicalOuter {
		if visited[current] {
			break
		}
		visited[current] = true
		if value, ok := current.constants[name]; ok {
			return value, true
		}
	}
	for _, ancestor := range classAncestors(cref) {
		if value, ok := ancestor.constants[name]; ok {
			return value, true
		}
	}
	return Nil, false
}

func findAutoloadLexical(cref *Class, name string) (*Class, string, bool) {
	seen := make(map[*Class]bool)
	for current := cref; current != nil; current = current.lexicalOuter {
		if seen[current] {
			break
		}
		seen[current] = true
		if path, ok := current.autoloads[name]; ok {
			return current, path, true
		}
	}
	if cref != nil {
		for _, current := range classAncestors(cref) {
			if path, ok := current.autoloads[name]; ok {
				return current, path, true
			}
		}
	}
	return nil, "", false
}

func (s *State) lookupConstant(class *Class, name string) Value {
	for _, current := range classAncestors(class) {
		if value, ok := current.constants[name]; ok {
			return value
		}
	}
	return Nil
}

const freeSliceLimit = 64

// acquireSlice returns a zeroed slice of length n from the free list. Free
// lists avoid sync.Pool because storing a slice in an interface boxes its
// header, which allocates on every release.
func (s *State) acquireSlice(free *[][]Value, n int) []Value {
	if n <= 0 {
		return nil
	}
	if stack := *free; len(stack) > 0 {
		buffer := stack[len(stack)-1]
		*free = stack[:len(stack)-1]
		if cap(buffer) >= n {
			buffer = buffer[:n]
			clear(buffer)
			return buffer
		}
	}
	return make([]Value, n)
}

func (s *State) releaseSlice(free *[][]Value, values []Value) {
	if cap(values) == 0 || len(*free) >= freeSliceLimit {
		return
	}
	clear(values)
	*free = append(*free, values[:0])
}

func (s *State) acquireEnvironment() *environment {
	if n := len(s.envFree); n > 0 {
		env := s.envFree[n-1]
		s.envFree = s.envFree[:n-1]
		env.evalForward = nil
		env.evalScope = nil
		return env
	}
	return &environment{}
}

func (s *State) releaseEnvironment(env *environment) {
	if len(s.envFree) >= freeSliceLimit {
		return
	}
	env.parent = nil
	env.regs = nil
	env.block = Nil
	env.methodFrame = false
	env.evalForward = nil
	env.evalScope = nil
	s.envFree = append(s.envFree, env)
}

// acquireValues reuses an argument buffer without zeroing it: every caller
// overwrites the first n elements before reading.
func (s *State) acquireValues(n int) []Value {
	if n <= 0 {
		return nil
	}
	if stack := s.argFree; len(stack) > 0 {
		buffer := stack[len(stack)-1]
		s.argFree = stack[:len(stack)-1]
		if cap(buffer) >= n {
			return buffer[:n]
		}
	}
	return make([]Value, n)
}

func (s *State) releaseValues(values []Value) {
	if cap(values) == 0 || len(s.argFree) >= freeSliceLimit {
		return
	}
	s.argFree = append(s.argFree, values[:0])
}

func (s *State) sendArguments(ctx context.Context, irep *Irep, regs []Value, a int, argInfo uint32, hasBlock bool) ([]Value, Value, Value, error) {
	n := int(argInfo & 0x0f)
	k := int((argInfo >> 4) & 0x0f)
	var args []Value
	positionalRegs := n
	if n == 15 {
		positionalRegs = 1
		array := regs[a+1]
		data, ok := array.obj.data.(*arrayData)
		if !ok {
			return nil, Nil, Nil, fmt.Errorf("mrbvm: packed arguments are not an array")
		}
		args = s.acquireValues(len(data.values))
		copy(args, data.values)
	} else {
		args = s.acquireValues(n)
		copy(args, regs[a+1:a+1+n])
	}
	kwRegs := 0
	kw := Nil
	if k == 15 {
		kwRegs = 1
		kw = regs[a+1+positionalRegs]
	} else if k > 0 {
		kwRegs = 2 * k
		entries := make([]hashEntry, k)
		for i := 0; i < k; i++ {
			entries[i] = hashEntry{
				key:   regs[a+1+positionalRegs+2*i],
				value: regs[a+1+positionalRegs+2*i+1],
			}
		}
		kw = makeHashValue(entries)
	}
	block := Nil
	if hasBlock {
		block = regs[a+1+positionalRegs+kwRegs]
		var err error
		block, err = s.prepareBlockArgument(ctx, block)
		if err != nil {
			return nil, Nil, Nil, err
		}
	}
	return args, kw, block, nil
}

// prepareBlockArgument implements the `&obj` conversion: a Proc, nil, or a
// Symbol is used as is; anything else is asked for #to_proc.
func (s *State) prepareBlockArgument(ctx context.Context, block Value) (Value, error) {
	if block.IsNil() || block.Kind() == KindSymbol {
		return block, nil
	}
	if block.Kind() == KindObject && block.obj != nil {
		switch block.obj.data.(type) {
		case *blockData, *nativeBlockData:
			return block, nil
		}
	}
	proc, err := s.call(ctx, block, "to_proc", nil, Nil, Nil)
	if err != nil {
		name := "Object"
		if class := s.classOf(block); class != nil && class.name != "" {
			name = class.name
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "wrong argument type "+name+" (expected Proc)")}
	}
	if proc.Kind() != KindObject || proc.obj == nil {
		return Nil, s.blockToProcError(ctx, block)
	}
	switch proc.obj.data.(type) {
	case *blockData, *nativeBlockData:
		return proc, nil
	}
	return Nil, s.blockToProcError(ctx, block)
}

func (s *State) blockToProcError(ctx context.Context, block Value) error {
	text := block.ToS()
	if value, err := s.call(ctx, block, "to_s", nil, Nil, Nil); err == nil {
		text = value.ToS()
	}
	return &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, text+" cannot be converted to Proc by #to_proc")}
}

// builtinIdentityEqual is the `obj == obj` shortcut. It applies only while
// the resolved `==` is the builtin: a class that defines `==` decides the
// answer for itself, and a NaN is never equal to anything.
// coerceNumericArgument converts a Numeric subclass to Float through its
// to_f, as mruby's binary numeric helpers do. A plain Object that happens to
// define to_f is not converted.
func (s *State) coerceNumericArgument(ctx context.Context, value Value) (Value, bool, error) {
	if value.Kind() == KindInt || value.Kind() == KindFloat || value.Kind() == KindBigInt {
		return value, true, nil
	}
	if isRationalObject(value) || isComplexObject(value) {
		return value, true, nil
	}
	class := s.classOf(value)
	if class == nil || !s.classIsSubclass(class, s.NumericClass) {
		return Nil, false, nil
	}
	result, err := s.call(ctx, value, "to_f", nil, Nil, Nil)
	if err != nil || result.Kind() != KindFloat {
		name := "Object"
		if class != nil && class.name != "" {
			name = class.name
		}
		return Nil, true, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+name+" into Float")}
	}
	return result, true, nil
}

func (s *State) builtinIdentityEqual(left, right Value) bool {
	if !identicalValue(left, right) {
		return false
	}
	if left.Kind() == KindFloat && math.IsNaN(left.Float()) {
		return false
	}
	m, ok := s.classOf(left).lookup("==")
	return ok && m.builtin
}

func (s *State) call(ctx context.Context, recv Value, name string, args []Value, kw Value, block Value) (Value, error) {
	recvClass := s.classOf(recv)
	// A Ruby redefinition of an operator wins over the native fast paths
	// below. This is what makes send(:+), aliases, and method_missing agree
	// with normal method dispatch.
	if s.bopRedefined && builtinOperatorNames[name] {
		if m, ok := recvClass.lookup(name); ok && !m.builtin {
			return s.invoke(ctx, m, recv, args, kw, block)
		}
	}
	if name == "==" && len(args) == 1 && s.builtinIdentityEqual(recv, args[0]) {
		return True, nil
	}
	if len(args) == 0 {
		switch name {
		case "nil?":
			return BoolValue(recv.IsNil()), nil
		case "!":
			return BoolValue(!recv.IsTruthy()), nil
		case "-@":
			switch recv.Kind() {
			case KindInt:
				value := recv.Int()
				if value == math.MinInt64 {
					return normalizedBigInt(new(big.Int).Neg(big.NewInt(value))), nil
				}
				return IntValue(-value), nil
			case KindBigInt:
				value, _ := recv.BigInt()
				return normalizedBigInt(new(big.Int).Neg(value)), nil
			case KindFloat:
				return FloatValue(-recv.Float()), nil
			}
		case "~":
			switch recv.Kind() {
			case KindInt:
				return IntValue(^recv.Int()), nil
			case KindBigInt:
				value, _ := recv.BigInt()
				return normalizedBigInt(new(big.Int).Not(value)), nil
			}
		}
	}
	if class, ok := s.asClass(recv); ok {
		if m, ok := class.lookupClassMethod(name); ok {
			return s.invoke(ctx, m, recv, args, kw, block)
		}
	}
	if (name == "/" || name == "%") && len(args) == 1 && args[0].Kind() == KindInt && args[0].Int() == 0 &&
		(recv.Kind() == KindInt || recv.Kind() == KindBigInt) {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ZeroDivisionErrorClass, "divided by 0")}
	}
	if name == "<=>" && len(args) == 1 {
		if cmp, ok := compareNative(recv, args[0]); ok {
			return IntValue(int64(cmp)), nil
		}
	}
	if name == "===" && len(args) == 1 {
		if m, ok := recvClass.lookup(name); ok {
			return s.invoke(ctx, m, recv, args, kw, block)
		}
		return BoolValue(valuesEqual(recv, args[0])), nil
	}
	if binaryOpsByName[name] != binNone {
		skipBinary := false
		if _, isString := stringPayload(recv); isString {
			switch name {
			case "+":
				if m, ok := recvClass.lookup("+"); !ok || m != s.stringPlusBuiltin {
					skipBinary = true
				}
			case "==":
				if m, ok := recvClass.lookup("=="); ok && m != s.objectEqBuiltin {
					skipBinary = true
				}
			}
		}
		if !skipBinary {
			if result, ok := binaryCall(recv, name, args); ok {
				return result, nil
			}
		}
		if len(args) == 1 {
			if coerced, applicable, err := s.coerceNumericArgument(ctx, args[0]); err != nil {
				return Nil, err
			} else if applicable {
				if result, ok := binaryValue(recv, name, coerced); ok {
					return result, nil
				}
			}
		}
	}

	m, ok := recvClass.lookup(name)
	if !ok {
		return s.invokeMethodMissing(ctx, recv, name, args, kw, block)
	}
	return s.invoke(ctx, m, recv, args, kw, block)
}

func (s *State) invoke(ctx context.Context, m *method, recv Value, args []Value, kw Value, block Value) (Value, error) {
	// Callers may pass a pooled buffer that is reused once the call returns.
	// Native methods must copy the slice if they retain it; see kernelP and
	// DefineFunction. Checking native first keeps the common send path small
	// enough to inline into the interpreter loop.
	if m.native != nil {
		return m.native(ctx, recv, args, kw, block)
	}
	return s.invokeIrep(ctx, m, recv, args, kw, block)
}

func (s *State) invokeIrep(ctx context.Context, m *method, recv Value, args []Value, kw Value, block Value) (Value, error) {
	if m.body != nil {
		copyData := *m.body
		frameName := m.name
		if m.originalName != "" {
			frameName = m.originalName
		}
		copyData.mid = frameName
		return s.executeFrame(ctx, copyData.irep, recv, copyData.targetClass, args, kw, block, copyData.env, frameName, m.owner, copyData.cref, copyData.program, copyData.strict)
	}
	methodCref := m.cref
	if methodCref == nil {
		methodCref = m.owner
	}
	if m.program == nil && m.irep != nil {
		m.program, _ = s.program(m.irep)
	}
	frameName := m.name
	if m.originalName != "" {
		frameName = m.originalName
	}
	return s.executeFrame(ctx, m.irep, recv, m.owner, args, kw, block, nil, frameName, m.owner, methodCref, m.program, true)
}

type binaryOp uint8

const (
	binNone binaryOp = iota
	binEq
	binLt
	binLe
	binGt
	binGe
	binAdd
	binSub
	binMul
	binDiv
	binMod
	binPow
	binShl
	binShr
	binAnd
	binOr
	binXor
)

var binaryOpsByName = map[string]binaryOp{
	"==": binEq,
	"<":  binLt,
	"<=": binLe,
	">":  binGt,
	">=": binGe,
	"+":  binAdd,
	"-":  binSub,
	"*":  binMul,
	"/":  binDiv,
	"%":  binMod,
	"**": binPow,
	"<<": binShl,
	">>": binShr,
	"&":  binAnd,
	"|":  binOr,
	"^":  binXor,
}

func binaryOpForName(name string) binaryOp {
	return binaryOpsByName[name]
}

func binaryCall(recv Value, name string, args []Value) (Value, bool) {
	if len(args) != 1 {
		return Nil, false
	}
	return binaryValue(recv, name, args[0])
}

func addInt64(a, b int64) (int64, bool) {
	sum := a + b
	if (b > 0 && sum < a) || (b < 0 && sum > a) {
		return 0, false
	}
	return sum, true
}

func subInt64(a, b int64) (int64, bool) {
	diff := a - b
	if (b < 0 && diff < a) || (b > 0 && diff > a) {
		return 0, false
	}
	return diff, true
}

func mulInt64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if (a == math.MinInt64 && b == -1) || (b == math.MinInt64 && a == -1) {
		return 0, false
	}
	product := a * b
	if product/b != a {
		return 0, false
	}
	return product, true
}

// intBinaryOp evaluates the common integer/integer operators directly.
// Unsigned shifts and exponentiation fall back to the general path because
// they can produce big integers.
func shiftLeftInt64(left, right int64) (int64, bool) {
	if right < 0 || right >= 64 {
		return 0, false
	}
	if left == 0 {
		return 0, true
	}
	if left > 0 {
		if left > math.MaxInt64>>uint(right) {
			return 0, false
		}
	} else if left < math.MinInt64>>uint(right) {
		return 0, false
	}
	return left << uint(right), true
}

func shiftRightInt64(left, right int64) (int64, bool) {
	if right < 0 {
		return 0, false
	}
	if right >= 64 {
		if left < 0 {
			return -1, true
		}
		return 0, true
	}
	return left >> uint(right), true
}

func intBinaryOp(left, right int64, op binaryOp) (Value, bool) {
	switch op {
	case binAdd:
		if sum, ok := addInt64(left, right); ok {
			return IntValue(sum), true
		}
		return Nil, false
	case binSub:
		if diff, ok := subInt64(left, right); ok {
			return IntValue(diff), true
		}
		return Nil, false
	case binMul:
		if product, ok := mulInt64(left, right); ok {
			return IntValue(product), true
		}
		return Nil, false
	case binDiv:
		if right == 0 || (left == math.MinInt64 && right == -1) {
			return Nil, false
		}
		return IntValue(floorDiv(left, right)), true
	case binMod:
		if right == 0 {
			return Nil, false
		}
		rem := left % right
		if rem != 0 && (rem < 0) != (right < 0) {
			rem += right
		}
		return IntValue(rem), true
	case binEq:
		return BoolValue(left == right), true
	case binLt:
		return BoolValue(left < right), true
	case binLe:
		return BoolValue(left <= right), true
	case binGt:
		return BoolValue(left > right), true
	case binGe:
		return BoolValue(left >= right), true
	case binShl:
		if result, ok := shiftLeftInt64(left, right); ok {
			return IntValue(result), true
		}
	case binShr:
		if result, ok := shiftRightInt64(left, right); ok {
			return IntValue(result), true
		}
	}
	return Nil, false
}

func bytecodeArithName(op bytecode.Opcode) string {
	switch op {
	case bytecode.OpADD:
		return "+"
	case bytecode.OpSUB:
		return "-"
	case bytecode.OpMUL:
		return "*"
	case bytecode.OpDIV:
		return "/"
	case bytecode.OpEQ:
		return "=="
	case bytecode.OpLT:
		return "<"
	case bytecode.OpLE:
		return "<="
	case bytecode.OpGT:
		return ">"
	case bytecode.OpGE:
		return ">="
	}
	return ""
}

func bytecodeArithOp(op bytecode.Opcode) binaryOp {
	switch op {
	case bytecode.OpADD:
		return binAdd
	case bytecode.OpSUB:
		return binSub
	case bytecode.OpMUL:
		return binMul
	case bytecode.OpDIV:
		return binDiv
	case bytecode.OpEQ:
		return binEq
	case bytecode.OpLT:
		return binLt
	case bytecode.OpLE:
		return binLe
	case bytecode.OpGT:
		return binGt
	case bytecode.OpGE:
		return binGe
	}
	return binNone
}

func binaryValue(left Value, name string, right Value) (Value, bool) {
	return binaryValueOp(left, binaryOpForName(name), right)
}

func binaryValueOp(left Value, op binaryOp, right Value) (Value, bool) {
	switch op {
	case binEq:
		if cmp, ok := numericCompare(left, right); ok {
			return BoolValue(cmp == 0), true
		}
		if builtinComparable(left) && builtinComparable(right) {
			return BoolValue(valuesEqual(left, right)), true
		}
		return Nil, false
	case binLt, binLe, binGt, binGe:
		if left.Kind() == KindFloat && math.IsNaN(left.Float()) {
			return False, true
		}
		if right.Kind() == KindFloat && math.IsNaN(right.Float()) {
			return False, true
		}
		var cmp int
		if numeric, ok := numericCompare(left, right); ok {
			cmp = numeric
		} else if (left.Kind() == KindString || left.Kind() == KindSymbol) &&
			(right.Kind() == KindString || right.Kind() == KindSymbol) {
			cmp = strings.Compare(left.String(), right.String())
		} else {
			return Nil, false
		}
		switch op {
		case binLt:
			return BoolValue(cmp < 0), true
		case binLe:
			return BoolValue(cmp <= 0), true
		case binGt:
			return BoolValue(cmp > 0), true
		case binGe:
			return BoolValue(cmp >= 0), true
		}
	case binAdd:
		if left.Kind() == KindString && right.Kind() == KindString {
			return StringValue(left.String() + right.String()), true
		}
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).Add(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if sum, ok := addInt64(li, ri); ok {
				return IntValue(sum), true
			}
			return normalizedBigInt(new(big.Int).Add(big.NewInt(li), big.NewInt(ri))), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			return FloatValue(lf + rf), true
		}
	case binSub:
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).Sub(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if diff, ok := subInt64(li, ri); ok {
				return IntValue(diff), true
			}
			return normalizedBigInt(new(big.Int).Sub(big.NewInt(li), big.NewInt(ri))), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			return FloatValue(lf - rf), true
		}
	case binMul:
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).Mul(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if product, ok := mulInt64(li, ri); ok {
				return IntValue(product), true
			}
			return normalizedBigInt(new(big.Int).Mul(big.NewInt(li), big.NewInt(ri))), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			return FloatValue(lf * rf), true
		}
	case binMod:
		if li, ri, ok := bothBigInts(left, right); ok {
			if ri.Sign() == 0 {
				return Nil, false
			}
			rem := new(big.Int).Rem(li, ri)
			if rem.Sign() != 0 && rem.Sign() != ri.Sign() {
				rem.Add(rem, ri)
			}
			return normalizedBigInt(rem), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if ri == 0 {
				return Nil, false
			}
			rem := li % ri
			if rem != 0 && (rem < 0) != (ri < 0) {
				rem += ri
			}
			return IntValue(rem), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			if rf == 0 {
				return Nil, false
			}
			rem := math.Mod(lf, rf)
			if rem != 0 && (rem < 0) != (rf < 0) {
				rem += rf
			}
			return FloatValue(rem), true
		}
	case binAnd:
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).And(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			return IntValue(li & ri), true
		}
	case binOr:
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).Or(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			return IntValue(li | ri), true
		}
	case binXor:
		if li, ri, ok := bothBigInts(left, right); ok {
			return normalizedBigInt(new(big.Int).Xor(li, ri)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			return IntValue(li ^ ri), true
		}
	case binShl:
		if li, ri, ok := bothInts(left, right); ok {
			if result, ok := shiftLeftInt64(li, ri); ok {
				return IntValue(result), true
			}
		}
		if li, ok := integerBig(left); ok {
			if ri, ok := integerBig(right); ok && ri.Sign() >= 0 && ri.IsInt64() {
				return normalizedBigInt(new(big.Int).Lsh(li, uint(ri.Int64()))), true
			}
		}
	case binShr:
		if li, ri, ok := bothInts(left, right); ok {
			if result, ok := shiftRightInt64(li, ri); ok {
				return IntValue(result), true
			}
		}
		if li, ok := integerBig(left); ok {
			if ri, ok := integerBig(right); ok && ri.Sign() >= 0 && ri.IsInt64() {
				return normalizedBigInt(new(big.Int).Rsh(li, uint(ri.Int64()))), true
			}
		}
	case binPow:
		if li, ri, ok := bothBigInts(left, right); ok {
			if ri.Sign() < 0 {
				return Nil, false
			}
			return normalizedBigInt(new(big.Int).Exp(li, ri, nil)), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if ri < 0 {
				return FloatValue(math.Pow(float64(li), float64(ri))), true
			}
			return normalizedBigInt(new(big.Int).Exp(big.NewInt(li), big.NewInt(ri), nil)), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			return FloatValue(math.Pow(lf, rf)), true
		}
	case binDiv:
		if li, ri, ok := bothBigInts(left, right); ok {
			if ri.Sign() == 0 {
				return Nil, false
			}
			q, r := new(big.Int).QuoRem(li, ri, new(big.Int))
			if r.Sign() != 0 && (r.Sign() < 0) != (ri.Sign() < 0) {
				q.Sub(q, big.NewInt(1))
			}
			return normalizedBigInt(q), true
		}
		if li, ri, ok := bothInts(left, right); ok {
			if ri == 0 {
				return Nil, false
			}
			if li == math.MinInt64 && ri == -1 {
				return normalizedBigInt(new(big.Int).Quo(big.NewInt(li), big.NewInt(ri))), true
			}
			return IntValue(floorDiv(li, ri)), true
		}
		if lf, rf, ok := bothFloats(left, right); ok {
			return FloatValue(lf / rf), true
		}
	}
	return Nil, false
}

func builtinComparable(v Value) bool {
	if v.Kind() != KindObject {
		return true
	}
	if v.obj == nil {
		return true
	}
	switch v.obj.data.(type) {
	case *rangeData, *stringData:
		return true
	}
	return false
}

func integerBig(v Value) (*big.Int, bool) {
	switch v.Kind() {
	case KindInt:
		return big.NewInt(v.Int()), true
	case KindBigInt:
		return v.BigInt()
	}
	return nil, false
}

func bothBigInts(left, right Value) (*big.Int, *big.Int, bool) {
	if left.Kind() != KindBigInt && right.Kind() != KindBigInt {
		return nil, nil, false
	}
	li, ok1 := integerBig(left)
	ri, ok2 := integerBig(right)
	if !ok1 || !ok2 {
		return nil, nil, false
	}
	return li, ri, true
}

func normalizedBigInt(value *big.Int) Value {
	if value.IsInt64() {
		return IntValue(value.Int64())
	}
	return BigIntValue(value)
}

func compareNative(left, right Value) (int, bool) {
	if cmp, ok := numericCompare(left, right); ok {
		return cmp, true
	}
	if (left.Kind() == KindString || left.Kind() == KindSymbol) && (right.Kind() == KindString || right.Kind() == KindSymbol) {
		return strings.Compare(left.String(), right.String()), true
	}
	return 0, false
}

// numericCompare compares integers, big integers, and floats exactly. A float
// carries fewer significant bits than an int64, so converting both to float64
// would report an integer equal to a Float that stands for a different number.
func numericCompare(left, right Value) (int, bool) {
	if isComplexObject(left) || isComplexObject(right) {
		leftData, leftOK := complexOf(left)
		rightData, rightOK := complexOf(right)
		if leftOK && rightOK {
			if cmp, ok := numericCompare(leftData.imag, rightData.imag); !ok || cmp != 0 {
				return 0, false
			}
			return numericCompare(leftData.real, rightData.real)
		}
		if leftOK {
			if !complexValueImagZero(leftData.imag) {
				return 0, false
			}
			return numericCompare(leftData.real, right)
		}
		if !complexValueImagZero(rightData.imag) {
			return 0, false
		}
		return numericCompare(left, rightData.real)
	}
	if isRationalObject(left) || isRationalObject(right) {
		leftRat, leftOK := numericRat(left)
		rightRat, rightOK := numericRat(right)
		if !leftOK || !rightOK {
			return 0, false
		}
		if left.Kind() == KindFloat || right.Kind() == KindFloat {
			lf, _ := leftRat.Float64()
			rf, _ := rightRat.Float64()
			if math.IsNaN(lf) || math.IsNaN(rf) {
				return 0, false
			}
			switch {
			case lf < rf:
				return -1, true
			case lf > rf:
				return 1, true
			default:
				return 0, true
			}
		}
		return leftRat.Cmp(rightRat), true
	}
	switch left.Kind() {
	case KindFloat:
		switch right.Kind() {
		case KindFloat:
			lf, rf := left.Float(), right.Float()
			if math.IsNaN(lf) || math.IsNaN(rf) {
				return 0, false
			}
			switch {
			case lf < rf:
				return -1, true
			case lf > rf:
				return 1, true
			default:
				return 0, true
			}
		case KindInt:
			cmp, ok := intFloatCompare(right.Int(), left.Float())
			return -cmp, ok
		case KindBigInt:
			value, _ := right.BigInt()
			cmp, ok := bigIntFloatCompare(value, left.Float())
			return -cmp, ok
		}
	case KindInt:
		switch right.Kind() {
		case KindFloat:
			return intFloatCompare(left.Int(), right.Float())
		case KindInt:
			switch {
			case left.Int() < right.Int():
				return -1, true
			case left.Int() > right.Int():
				return 1, true
			default:
				return 0, true
			}
		}
	case KindBigInt:
		switch right.Kind() {
		case KindFloat:
			value, _ := left.BigInt()
			return bigIntFloatCompare(value, right.Float())
		}
	}
	if li, ri, ok := bothBigInts(left, right); ok {
		return li.Cmp(ri), true
	}
	return 0, false
}

func intFloatCompare(x int64, y float64) (int, bool) {
	if math.IsNaN(y) {
		return 0, false
	}
	if y < float64(math.MinInt64) {
		return 1, true
	}
	// The least int64 is exact as a Float; its negation is 2^63, which no
	// int64 reaches, so every y at or above it is greater than x.
	if y >= 9223372036854775808.0 {
		return -1, true
	}
	yi := int64(y)
	switch {
	case x > yi:
		return 1, true
	case x < yi:
		return -1, true
	}
	fy := float64(yi)
	switch {
	case y > fy:
		return -1, true
	case y < fy:
		return 1, true
	default:
		return 0, true
	}
}

func bigIntFloatCompare(x *big.Int, y float64) (int, bool) {
	if math.IsNaN(y) {
		return 0, false
	}
	if math.IsInf(y, 1) {
		return -1, true
	}
	if math.IsInf(y, -1) {
		return 1, true
	}
	xf := new(big.Float).SetInt(x)
	yf := new(big.Float).SetFloat64(y)
	return xf.Cmp(yf), true
}

func bothInts(left, right Value) (int64, int64, bool) {
	if left.Kind() == KindInt && right.Kind() == KindInt {
		return left.Int(), right.Int(), true
	}
	return 0, 0, false
}

func bothFloats(left, right Value) (float64, float64, bool) {
	li, lf, ok1 := numeric(left)
	ri, rf, ok2 := numeric(right)
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	_ = li
	_ = ri
	return lf, rf, true
}

func numeric(v Value) (int64, float64, bool) {
	switch v.Kind() {
	case KindInt:
		return v.Int(), float64(v.Int()), true
	case KindFloat:
		return 0, v.Float(), true
	default:
		return 0, 0, false
	}
}

type objectPair struct {
	left  *Object
	right *Object
}

func valuesEqual(left, right Value) bool {
	return valuesEqualSeen(left, right, make(map[objectPair]bool))
}

// identicalValue implements `equal?`: it compares the representation rather
// than dispatching `==`. Floats compare bit for bit, so 0.0 and -0.0 are two
// objects and two NaNs made apart stay distinct, while a copied NaN keeps its
// payload and its identity.
func identicalValue(left, right Value) bool {
	if left.Kind() != right.Kind() {
		return false
	}
	switch left.Kind() {
	case KindFloat:
		return left.bits == right.bits
	case KindSymbol:
		return left.String() == right.String()
	case KindObject, KindString, KindBigInt:
		return left.obj == right.obj
	case KindNil, KindTrue, KindFalse:
		return true
	case KindInt:
		return left.Int() == right.Int()
	}
	return left.bits == right.bits && left.obj == right.obj
}

func stringPayload(v Value) (string, bool) {
	if v.obj == nil {
		return "", false
	}
	switch v.Kind() {
	case KindString, KindSymbol, KindObject:
		if data, ok := v.obj.data.(*stringData); ok {
			return data.str(), true
		}
	}
	return "", false
}

func valuesEqualSeen(left, right Value, seen map[objectPair]bool) bool {
	if leftString, leftOK := stringPayload(left); leftOK {
		if rightString, rightOK := stringPayload(right); rightOK {
			if (left.Kind() == KindSymbol) != (right.Kind() == KindSymbol) {
				return false
			}
			return leftString == rightString
		}
	}
	if cmp, ok := numericCompare(left, right); ok {
		return cmp == 0
	}
	if left.Kind() != right.Kind() {
		return false
	}
	switch left.Kind() {
	case KindNil:
		return true
	case KindTrue, KindFalse:
		return true
	case KindInt:
		return left.Int() == right.Int()
	case KindBigInt:
		li, _ := left.BigInt()
		ri, _ := right.BigInt()
		return li.Cmp(ri) == 0
	case KindFloat:
		return left.Float() == right.Float()
	case KindString, KindSymbol:
		return left.String() == right.String()
	case KindObject:
		if left.obj == nil || right.obj == nil {
			return left.obj == right.obj
		}
		pair := objectPair{left: left.obj, right: right.obj}
		if seen[pair] {
			return true
		}
		switch ldata := left.obj.data.(type) {
		case *arrayData:
			rdata, ok := right.obj.data.(*arrayData)
			if !ok || len(ldata.values) != len(rdata.values) {
				return false
			}
			seen[pair] = true
			defer delete(seen, pair)
			for i := range ldata.values {
				if !valuesEqualSeen(ldata.values[i], rdata.values[i], seen) {
					return false
				}
			}
			return true
		case *hashData:
			rdata, ok := right.obj.data.(*hashData)
			if !ok || len(ldata.entries) != len(rdata.entries) {
				return false
			}
			seen[pair] = true
			defer delete(seen, pair)
			for _, entry := range ldata.entries {
				found := false
				for _, other := range rdata.entries {
					if valuesEqualSeen(entry.key, other.key, seen) && valuesEqualSeen(entry.value, other.value, seen) {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
			return true
		case *rangeData:
			rdata, ok := right.obj.data.(*rangeData)
			return ok && ldata.exclusive == rdata.exclusive &&
				valuesEqualSeen(ldata.low, rdata.low, seen) && valuesEqualSeen(ldata.high, rdata.high, seen)
		case *stringData:
			rdata, ok := right.obj.data.(*stringData)
			return ok && ldata.str() == rdata.str()
		default:
			return left.obj == right.obj
		}
	default:
		return false
	}
}

func constAssignedSoon(instructions []vmInstruction, pc int, symbol uint32) bool {
	limit := pc + 8
	if limit > len(instructions) {
		limit = len(instructions)
	}
	for i := pc + 1; i < limit; i++ {
		if instructions[i].Op == bytecode.OpSETCONST && instructions[i].Operands[1] == symbol {
			return true
		}
	}
	return false
}

func definedNext(instructions []vmInstruction, pc int, syms []string) bool {
	if pc+1 >= len(instructions) {
		return false
	}
	next := instructions[pc+1]
	switch next.Op {
	case bytecode.OpSEND, bytecode.OpSSEND, bytecode.OpSEND0, bytecode.OpSSEND0:
		index := int(next.Operands[1])
		return index >= 0 && index < len(syms) && syms[index] == "defined?"
	}
	return false
}

func definedCallAfter(instructions []vmInstruction, pc, dest int, syms []string) bool {
	reg := dest
	for i := pc + 1; i < len(instructions) && i <= pc+4; i++ {
		in := instructions[i]
		switch in.Op {
		case bytecode.OpMOVE:
			if int(in.Operands[1]) != reg {
				return false
			}
			reg = int(in.Operands[0])
		case bytecode.OpSEND, bytecode.OpSSEND:
			if in.n < 3 || in.Operands[2] != 1 {
				return false
			}
			if syms[in.Operands[1]] != "defined?" {
				return false
			}
			return int(in.Operands[0])+1 == reg
		default:
			return false
		}
	}
	return false
}

func (s *State) methodDefinedFor(recv Value, name string) bool {
	if class := s.classOf(recv); class != nil {
		_, ok := class.lookup(name)
		return ok
	}
	return false
}

func catchHandlerAt(irep *Irep, offset int) *bytecode.CatchHandler {
	for i := len(irep.Catch) - 1; i >= 0; i-- {
		handler := &irep.Catch[i]
		if offset >= int(handler.Begin) && offset < int(handler.End) {
			return handler
		}
	}
	return nil
}

func catchEnsureAt(irep *Irep, offset, target int) *bytecode.CatchHandler {
	for i := len(irep.Catch) - 1; i >= 0; i-- {
		handler := &irep.Catch[i]
		if handler.Type != bytecode.CatchEnsure {
			continue
		}
		if offset < int(handler.Begin) || offset >= int(handler.End) {
			continue
		}
		if target >= 0 && target >= int(handler.Begin) && target < int(handler.End) {
			return nil
		}
		return handler
	}
	return nil
}

// catchHandlerExit returns the pc where an ensure or rescue handler begins.
// It runs only while installing an exception scope, so it stays outside
// executeFrame to avoid constructing closures on every call.
func catchHandlerExit(handler *bytecode.CatchHandler, instructions []vmInstruction, offsets []int, codeLen int) int {
	start, ok := instructionAtOffset(offsets, int(handler.Target))
	if !ok {
		return len(instructions)
	}
	if handler.Type == bytecode.CatchEnsure {
		for i := start; i < len(instructions); i++ {
			if instructions[i].Op == bytecode.OpRAISEIF {
				return i + 1
			}
		}
		return len(instructions)
	}
	i := start
	if i < len(instructions) && instructions[i].Op == bytecode.OpEXCEPT {
		i++
	}
	for i < len(instructions) {
		for i < len(instructions) && instructions[i].Op != bytecode.OpJMPIF {
			i++
		}
		if i >= len(instructions) {
			break
		}
		bodyStart, err := jumpTargetVM(instructions[i], i, offsets, codeLen)
		if err != nil {
			break
		}
		j := i + 1
		for j < len(instructions) && instructions[j].Op != bytecode.OpJMP {
			j++
		}
		if j >= len(instructions) {
			break
		}
		nextClause, err := jumpTargetVM(instructions[j], j, offsets, codeLen)
		if err != nil {
			break
		}
		exit := -1
		for k := bodyStart; k < nextClause && k < len(instructions); k++ {
			if instructions[k].Op == bytecode.OpJMP {
				if target, err := jumpTargetVM(instructions[k], k, offsets, codeLen); err == nil && target > exit {
					exit = target
				}
			}
		}
		if exit >= 0 {
			return exit
		}
		if nextClause >= len(instructions) {
			break
		}
		i = nextClause
	}
	return start
}

func catchTargetPC(offsets []int, handler *bytecode.CatchHandler) (int, error) {
	target, ok := instructionAtOffset(offsets, int(handler.Target))
	if !ok {
		return 0, fmt.Errorf("mrbvm: catch target %d is not an instruction boundary", handler.Target)
	}
	return target, nil
}

func pushExceptionScope(s *State, scopes []exceptionScope, handler *bytecode.CatchHandler, target int, instructions []vmInstruction, offsets []int, codeLen int) []exceptionScope {
	for len(scopes) > 0 && target >= scopes[len(scopes)-1].exitPC {
		scope := scopes[len(scopes)-1]
		scopes = scopes[:len(scopes)-1]
		s.currentException = scope.prev
	}
	return append(scopes, exceptionScope{prev: s.currentException, exitPC: catchHandlerExit(handler, instructions, offsets, codeLen), kind: handler.Type})
}

// instructionAtOffset maps a byte-code offset to its instruction index.
// offsets is sorted, so cold-path lookups during handler setup and exception
// dispatch binary-search it instead of retaining a map per irep.
func instructionAtOffset(offsets []int, offset int) (int, bool) {
	i, found := slices.BinarySearch(offsets, offset)
	if !found {
		return 0, false
	}
	return i, true
}

func jumpTargetVM(in vmInstruction, pc int, offsets []int, codeLen int) (int, error) {
	index := 0
	if in.Op != bytecode.OpJMP && in.Op != bytecode.OpJMPUW {
		index = 1
	}
	if index >= int(in.n) {
		return 0, fmt.Errorf("mrbvm: %s has no jump operand", in.Op)
	}
	delta := int(int16(uint16(in.Operands[index])))
	next := codeLen
	if pc+1 < len(offsets) {
		next = offsets[pc+1]
	}
	targetOffset := next + delta
	target, ok := instructionAtOffset(offsets, targetOffset)
	if !ok {
		return 0, fmt.Errorf("mrbvm: jump target %d is not an instruction boundary", targetOffset)
	}
	return target, nil
}

func parseBigInt(payload []byte) (*big.Int, error) {
	if len(payload) < 2 {
		return nil, fmt.Errorf("mrbvm: malformed bigint pool entry")
	}
	length := int(payload[0])
	if len(payload) != length+2 {
		return nil, fmt.Errorf("mrbvm: malformed bigint payload length %d", length)
	}
	sign := int8(payload[1])
	if sign != 10 && sign != -10 {
		return nil, fmt.Errorf("mrbvm: unsupported bigint sign byte %d", payload[1])
	}
	value, ok := new(big.Int).SetString(string(payload[2:]), 10)
	if !ok {
		return nil, fmt.Errorf("mrbvm: invalid bigint digits")
	}
	if sign < 0 {
		value.Neg(value)
	}
	return value, nil
}

func (s *State) poolValue(irep *Irep, index int) (Value, error) {
	if index < 0 || index >= len(irep.Pool) {
		return Nil, fmt.Errorf("mrbvm: pool index %d out of range", index)
	}
	entry := irep.Pool[index]
	switch entry.Kind {
	case bytecode.PoolString:
		return StringValue(entry.String), nil
	case bytecode.PoolInt32, bytecode.PoolInt64:
		return IntValue(entry.Int), nil
	case bytecode.PoolFloat:
		return Value{kind: KindFloat, bits: math.Float64bits(entry.Float)}, nil
	case bytecode.PoolBigInt:
		value, err := parseBigInt(entry.BigInt)
		if err != nil {
			return Nil, err
		}
		return normalizedBigInt(value), nil
	default:
		return Nil, fmt.Errorf("mrbvm: unsupported pool entry kind %d", entry.Kind)
	}
}

// fastConstantValue reports a constant result when m is a trivial method whose
// whole body is ENTER; <value>; RETURN.
func (s *State) fastConstantValue(m *method) (Value, bool) {
	switch m.fastKind {
	case methodFastConstant:
		return m.fastValue, true
	case methodFastNone:
	}
	m.fastKind = methodFastNone
	if m.native != nil || m.body != nil || m.irep == nil || len(m.irep.Catch) != 0 {
		return Nil, false
	}
	program, err := s.program(m.irep)
	if err != nil {
		return Nil, false
	}
	if len(program.instructions) == 2 && program.instructions[0].Op == bytecode.OpENTER {
		var value Value
		switch program.instructions[1].Op {
		case bytecode.OpRETNIL:
			value = Nil
		case bytecode.OpRETTRUE:
			value = True
		case bytecode.OpRETFALSE:
			value = False
		default:
			return Nil, false
		}
		m.fastKind = methodFastConstant
		m.fastValue = value
		return value, true
	}
	if len(program.instructions) != 3 {
		return Nil, false
	}
	enter := program.instructions[0]
	valueIns := program.instructions[1]
	ret := program.instructions[2]
	if enter.Op != bytecode.OpENTER ||
		ret.Op != bytecode.OpRETURN || int(ret.Operands[0]) != int(valueIns.Operands[0]) {
		return Nil, false
	}
	var value Value
	switch valueIns.Op {
	case bytecode.OpLOADNIL:
		value = Nil
	case bytecode.OpLOADTRUE:
		value = True
	case bytecode.OpLOADFALSE:
		value = False
	case bytecode.OpLOADI__1:
		value = IntValue(-1)
	case bytecode.OpLOADI_0, bytecode.OpLOADI_1, bytecode.OpLOADI_2, bytecode.OpLOADI_3,
		bytecode.OpLOADI_4, bytecode.OpLOADI_5, bytecode.OpLOADI_6, bytecode.OpLOADI_7:
		value = IntValue(int64(valueIns.Op - bytecode.OpLOADI_0))
	case bytecode.OpLOADI8:
		value = IntValue(int64(uint8(valueIns.Operands[1])))
	case bytecode.OpLOADI16:
		value = IntValue(int64(int16(valueIns.Operands[1])))
	case bytecode.OpLOADI32:
		raw := uint32(valueIns.Operands[1])<<16 | uint32(valueIns.Operands[2])
		value = IntValue(int64(int32(raw)))
	case bytecode.OpLOADL:
		v, err := s.poolValue(m.irep, int(valueIns.Operands[1]))
		if err != nil {
			return Nil, false
		}
		value = v
	case bytecode.OpGETCONST:
		if int(valueIns.Operands[1]) >= len(program.syms) {
			return Nil, false
		}
		name := program.syms[valueIns.Operands[1]]
		foundValue, found := lookupLexicalConstant(m.cref, name)
		if !found && m.cref != nil && m.cref.singletonOf != nil {
			for _, current := range classAncestors(m.cref.singletonOf) {
				if candidate, ok := current.constants[name]; ok {
					foundValue, found = candidate, true
					break
				}
			}
		}
		if !found {
			if candidate, ok := s.ObjectClass.constants[name]; ok {
				foundValue, found = candidate, true
			}
		}
		if !found {
			if builtin, ok := s.constants[name]; ok {
				foundValue, found = builtin, true
			}
		}
		if !found {
			return Nil, false
		}
		value = foundValue
	default:
		return Nil, false
	}
	m.fastKind = methodFastConstant
	m.fastValue = value
	return value, true
}
