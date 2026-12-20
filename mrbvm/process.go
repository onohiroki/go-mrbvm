package mrbvm

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strings"
)

type processStatusData struct {
	pid int64
	raw int64
}

func processStatusOf(value Value) (*processStatusData, bool) {
	if value.obj == nil {
		return nil, false
	}
	data, ok := value.obj.data.(*processStatusData)
	return data, ok
}

func (s *State) newProcessStatus(pid, raw int64) Value {
	return ObjectValue(&Object{class: s.ProcessStatusClass, data: &processStatusData{pid: pid, raw: raw}})
}

func processInt32Arg(s *State, value Value, what string) (int64, error) {
	var v int64
	switch value.Kind() {
	case KindInt:
		v = value.Int()
	case KindBigInt:
		bi, _ := value.BigInt()
		if !bi.IsInt64() {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, what+" out of range")}
		}
		v = bi.Int64()
	case KindFloat:
		f := value.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) || f > float64(math.MaxInt32) || f < float64(math.MinInt32) {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, what+" out of range")}
		}
		v = int64(f)
	default:
		return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
	}
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, fmt.Sprintf("%s out of range: %d", what, v))}
	}
	return v, nil
}

func (s *State) processSignalNumber(sig Value) (int, error) {
	if sig.Kind() == KindInt {
		n := sig.Int()
		if n < 0 {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "signalling a process group is not supported")}
		}
		if n > math.MaxInt32 {
			return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, fmt.Sprintf("signal number out of range: %d", n))}
		}
		return int(n), nil
	}
	if sig.Kind() != KindString && sig.Kind() != KindSymbol {
		name := "Object"
		if c := s.classOf(sig); c != nil && c.name != "" {
			name = c.name
		}
		return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "bad signal type "+name)}
	}
	if sig.Kind() == KindBigInt {
		return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "bad signal type Integer")}
	}
	name := sig.String()
	if strings.IndexByte(name, 0) >= 0 {
		return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "signal name with null byte")}
	}
	if len(name) > 0 && name[0] == '-' {
		return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "signalling a process group is not supported")}
	}
	if strings.HasPrefix(name, "SIG") {
		name = name[3:]
	}
	for _, entry := range signalTable() {
		if entry.num == 0 {
			continue
		}
		if entry.name == name {
			return int(entry.num), nil
		}
	}
	return 0, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unsupported signal 'SIG"+name+"'")}
}

func signalNameForNumber(number int64) (string, bool) {
	for _, entry := range signalTable() {
		if entry.num == number && entry.num != 0 {
			return entry.name, true
		}
	}
	return "", false
}

func (s *State) defineProcessFunction(module *Class, name string, fn NativeFunc) {
	m := &method{owner: module, name: name, native: fn}
	module.ensureMethods()[name] = m
	if !module.privateMethods[name] {
		module.ensurePrivateMethods()[name] = true
		s.privateMethodCount++
	}
	module.ensureClassMethods()[name] = m
}

func (s *State) installProcessLibrary() {
	module := s.ProcessModule
	s.ensureClassObject(module)
	s.ensureClassObject(s.ProcessStatusClass)
	s.ProcessStatusClass.name = "Process::Status"
	module.ensureConstants()["Status"] = s.classValue(s.ProcessStatusClass)

	// Build Process::Tms as a real Struct subclass, as mruby-process does.
	tmsValue, err := s.structClassNewMethod(context.Background(), s.classValue(s.StructClass),
		[]Value{StringValue("Tms"), SymbolValue("utime"), SymbolValue("stime"), SymbolValue("cutime"), SymbolValue("cstime")}, Nil, Nil)
	if err == nil {
		if tmsClass, ok := s.asClass(tmsValue); ok {
			delete(s.StructClass.constants, "Tms")
			s.renameClassConstant(tmsClass, "Process::Tms")
			tmsClass.lexicalOuter = module
			module.ensureConstants()["Tms"] = tmsValue
			s.ProcessTmsClass = tmsClass
		}
	}

	module.ensureConstants()["WNOHANG"] = IntValue(1)
	module.ensureConstants()["WUNTRACED"] = IntValue(2)
	module.ensureConstants()["CLOCK_REALTIME"] = IntValue(0)
	module.ensureConstants()["CLOCK_MONOTONIC"] = IntValue(1)
	module.ensureConstants()["CLOCK_PROCESS_CPUTIME_ID"] = IntValue(2)
	module.ensureConstants()["CLOCK_THREAD_CPUTIME_ID"] = IntValue(3)

	pid := int64(osGetpid())
	s.globals["$$"] = IntValue(pid)
	s.globals["$?"] = Nil

	s.defineProcessFunction(module, "pid", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		return IntValue(int64(osGetpid())), nil
	})
	s.defineProcessFunction(module, "ppid", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		return IntValue(int64(osGetppid())), nil
	})
	s.defineProcessFunction(module, "times", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 0 {
			return Nil, argumentCountError(s, len(args), "0")
		}
		if s.ProcessTmsClass == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.NotImplementedErrorClass, "Process::Tms is not available")}
		}
		utime, stime, cutime, cstime := platformCPUTimes()
		return ObjectValue(&Object{class: s.ProcessTmsClass, data: &structData{values: []Value{
			FloatValue(utime), FloatValue(stime), FloatValue(cutime), FloatValue(cstime),
		}}}), nil
	})

	kill := func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 2 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments (given 1, expected 2+)")}
		}
		signo, err := s.processSignalNumber(args[0])
		if err != nil {
			return Nil, err
		}
		count := int64(0)
		for _, arg := range args[1:] {
			pid, err := processInt32Arg(s, arg, "pid")
			if err != nil {
				return Nil, err
			}
			if code := platformKill(int(pid), signo); code != 0 {
				return Nil, s.raiseErrno(code)
			}
			count++
		}
		return IntValue(count), nil
	}
	s.defineProcessFunction(module, "kill", kill)

	clockID := func(fn string, value Value) (int64, string, error) {
		display := ""
		switch value.Kind() {
		case KindInt:
			id := value.Int()
			display = fmt.Sprintf("%d", id)
			if id < 0 || id > 3 {
				message := fmt.Sprintf("%s(%s) - %s", fn, display, errnoMessage(22))
				return 0, display, &unwindSignal{kind: unwindException, value: s.newErrnoException(22, message)}
			}
			return id, display, nil
		case KindSymbol:
			name := value.String()
			display = ":" + name
			switch name {
			case "CLOCK_REALTIME":
				return 0, display, nil
			case "CLOCK_MONOTONIC":
				return 1, display, nil
			case "CLOCK_PROCESS_CPUTIME_ID":
				return 2, display, nil
			case "CLOCK_THREAD_CPUTIME_ID":
				return 3, display, nil
			default:
				message := fmt.Sprintf("%s(%s) - %s", fn, display, errnoMessage(22))
				return 0, display, &unwindSignal{kind: unwindException, value: s.newErrnoException(22, message)}
			}
		default:
			name := "Object"
			if c := s.classOf(value); c != nil && c.name != "" {
				name = c.name
			}
			return 0, display, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+name+" into Integer")}
		}
	}
	parseUnit := func(args []Value, res bool) (string, error) {
		unit := "float_second"
		if len(args) == 2 {
			if args[1].IsNil() {
				return unit, nil
			}
			if args[1].Kind() != KindSymbol {
				return "", &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unexpected unit")}
			}
			unit = args[1].String()
		} else if len(args) > 2 {
			return "", argumentCountError(s, len(args), "1..2")
		}
		switch unit {
		case "second", "millisecond", "microsecond", "nanosecond",
			"float_second", "float_millisecond", "float_microsecond":
			return unit, nil
		case "hertz":
			if res {
				return unit, nil
			}
		}
		return "", &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "unexpected unit")}
	}
	clockValue := func(sec, nsec int64, unit string, resolution bool) Value {
		if unit == "hertz" {
			return FloatValue(1e9 / float64(nsec))
		}
		if strings.HasPrefix(unit, "float_") {
			total := float64(sec) + float64(nsec)/1e9
			switch unit {
			case "float_second":
				return FloatValue(total)
			case "float_millisecond":
				return FloatValue(float64(sec)*1e3 + float64(nsec)/1e6)
			case "float_microsecond":
				return FloatValue(float64(sec)*1e6 + float64(nsec)/1e3)
			}
		}
		var integer *big.Int
		switch unit {
		case "second":
			integer = big.NewInt(sec)
		case "millisecond":
			integer = new(big.Int).Mul(big.NewInt(sec), big.NewInt(1000))
			integer.Add(integer, big.NewInt(nsec/1_000_000))
		case "microsecond":
			integer = new(big.Int).Mul(big.NewInt(sec), big.NewInt(1_000_000))
			integer.Add(integer, big.NewInt(nsec/1_000))
		case "nanosecond":
			integer = new(big.Int).Mul(big.NewInt(sec), big.NewInt(1_000_000_000))
			integer.Add(integer, big.NewInt(nsec))
		default:
			integer = big.NewInt(0)
		}
		_ = resolution
		if integer.IsInt64() {
			return IntValue(integer.Int64())
		}
		return BigIntValue(integer)
	}
	s.defineProcessFunction(module, "clock_gettime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 || len(args) > 2 {
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		id, display, err := clockID("clock_gettime", args[0])
		if err != nil {
			return Nil, err
		}
		unit, err := parseUnit(args, false)
		if err != nil {
			return Nil, err
		}
		sec, nsec, code := platformClockNow(id)
		if code != 0 {
			message := fmt.Sprintf("clock_gettime(%s) - %s", display, errnoMessage(int64(code)))
			return Nil, &unwindSignal{kind: unwindException, value: s.newErrnoException(int64(code), message)}
		}
		return clockValue(sec, nsec, unit, false), nil
	})
	s.defineProcessFunction(module, "clock_getres", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 || len(args) > 2 {
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		id, display, err := clockID("clock_getres", args[0])
		if err != nil {
			return Nil, err
		}
		unit, err := parseUnit(args, true)
		if err != nil {
			return Nil, err
		}
		resolution, code := platformClockResolution(id)
		if code != 0 {
			message := fmt.Sprintf("clock_getres(%s) - %s", display, errnoMessage(int64(code)))
			return Nil, &unwindSignal{kind: unwindException, value: s.newErrnoException(int64(code), message)}
		}
		return clockValue(0, resolution, unit, true), nil
	})

	if platformWaitAvailable() {
		waitFn := func(pair bool) NativeFunc {
			return func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
				if len(args) > 2 {
					return Nil, argumentCountError(s, len(args), "0..2")
				}
				pid := int64(-1)
				flags := int64(0)
				var err error
				if len(args) >= 1 {
					pid, err = processInt32Arg(s, args[0], "pid")
					if err != nil {
						return Nil, err
					}
				}
				if len(args) == 2 {
					flags, err = processInt32Arg(s, args[1], "flags")
					if err != nil {
						return Nil, err
					}
				}
				if flags < 0 || flags & ^int64(3) != 0 {
					return Nil, s.raiseErrno(22)
				}
				resultPID, rawStatus, code := platformWaitpid(int(pid), int(flags))
				if code != 0 {
					return Nil, s.raiseErrno(code)
				}
				if resultPID == 0 {
					s.globals["$?"] = Nil
					return Nil, nil
				}
				status := s.newProcessStatus(int64(resultPID), rawStatus)
				s.globals["$?"] = status
				if pair {
					return ArrayValue([]Value{IntValue(int64(resultPID)), status}), nil
				}
				return IntValue(int64(resultPID)), nil
			}
		}
		s.defineProcessFunction(module, "waitpid", waitFn(false))
		s.defineProcessFunction(module, "wait", waitFn(false))
		s.defineProcessFunction(module, "waitpid2", waitFn(true))
		s.defineProcessFunction(module, "wait2", waitFn(true))
	}

	// Process::Status
	statusClass := s.ProcessStatusClass
	requireStatus := func(self Value) (*processStatusData, error) {
		data, ok := processStatusOf(self)
		if !ok {
			return nil, &unwindSignal{kind: unwindException, value: newException(s.RuntimeErrorClass, "uninitialized Process::Status")}
		}
		return data, nil
	}
	statusClass.define("initialize", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 2 {
			return Nil, argumentCountError(s, len(args), "2")
		}
		pid, err := processInt32Arg(s, args[0], "pid")
		if err != nil {
			return Nil, err
		}
		raw, err := processInt32Arg(s, args[1], "status")
		if err != nil {
			return Nil, err
		}
		if err := s.ensureMutable(self); err != nil {
			return Nil, err
		}
		if self.obj == nil {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "not a Process::Status")}
		}
		self.obj.data = &processStatusData{pid: pid, raw: raw}
		if s.classOf(self) == statusClass {
			self.obj.frozen = true
		}
		return self, nil
	})
	statusClass.define("pid", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		return IntValue(data.pid), nil
	})
	statusClass.define("to_i", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		return IntValue(data.raw), nil
	})
	statusFlags := func(raw int64) (exited bool, exitStatus int64, signaled bool, termSig int64, stopped bool, stopSig int64, core bool) {
		low := raw & 0x7f
		if low == 0 {
			return true, (raw >> 8) & 0xff, false, 0, false, 0, false
		}
		if low == 0x7f {
			return false, 0, false, 0, true, (raw >> 8) & 0xff, false
		}
		return false, 0, true, low, false, 0, raw&0x80 != 0
	}
	statusClass.define("exited?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		exited, _, _, _, _, _, _ := statusFlags(data.raw)
		return BoolValue(exited), nil
	})
	statusClass.define("exitstatus", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		exited, code, _, _, _, _, _ := statusFlags(data.raw)
		if !exited {
			return Nil, nil
		}
		return IntValue(code), nil
	})
	statusClass.define("signaled?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		_, _, signaled, _, _, _, _ := statusFlags(data.raw)
		return BoolValue(signaled), nil
	})
	statusClass.define("termsig", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		_, _, signaled, sig, _, _, _ := statusFlags(data.raw)
		if !signaled {
			return Nil, nil
		}
		return IntValue(sig), nil
	})
	statusClass.define("stopped?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		_, _, _, _, stopped, _, _ := statusFlags(data.raw)
		return BoolValue(stopped), nil
	})
	statusClass.define("stopsig", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		_, _, _, _, stopped, sig, _ := statusFlags(data.raw)
		if !stopped {
			return Nil, nil
		}
		return IntValue(sig), nil
	})
	statusClass.define("coredump?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		_, _, signaled, _, _, _, core := statusFlags(data.raw)
		return BoolValue(signaled && core), nil
	})
	statusClass.define("success?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		exited, code, _, _, _, _, _ := statusFlags(data.raw)
		return BoolValue(exited && code == 0), nil
	})
	statusString := func(data *processStatusData) string {
		exited, code, signaled, sig, stopped, stopSig, core := statusFlags(data.raw)
		switch {
		case exited:
			return fmt.Sprintf("pid %d exit %d", data.pid, code)
		case signaled:
			text := fmt.Sprintf("pid %d", data.pid)
			if name, ok := signalNameForNumber(sig); ok {
				text += fmt.Sprintf(" SIG%s (signal %d)", name, sig)
			} else {
				text += fmt.Sprintf(" signal %d", sig)
			}
			if core {
				text += " (core dumped)"
			}
			return text
		case stopped:
			text := fmt.Sprintf("pid %d stopped", data.pid)
			if name, ok := signalNameForNumber(stopSig); ok {
				text += fmt.Sprintf(" SIG%s (signal %d)", name, stopSig)
			} else {
				text += fmt.Sprintf(" signal %d", stopSig)
			}
			return text
		}
		return fmt.Sprintf("pid %d status %d", data.pid, data.raw)
	}
	statusClass.define("to_s", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		return StringValue(statusString(data)), nil
	})
	statusClass.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		return StringValue("#<Process::Status: " + statusString(data) + ">"), nil
	})
	statusClass.define("==", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return False, nil
		}
		data, err := requireStatus(self)
		if err != nil {
			return Nil, err
		}
		if other, ok := processStatusOf(args[0]); ok {
			return BoolValue(data.raw == other.raw), nil
		}
		switch args[0].Kind() {
		case KindInt:
			return BoolValue(data.raw == args[0].Int()), nil
		case KindBigInt:
			bi, _ := args[0].BigInt()
			return BoolValue(bi.IsInt64() && data.raw == bi.Int64()), nil
		case KindFloat:
			return BoolValue(float64(data.raw) == args[0].Float()), nil
		}
		return False, nil
	})
}
