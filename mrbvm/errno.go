package mrbvm

import (
	"context"
	"fmt"
)

var errnoNames = []struct {
	code int64
	name string
}{
	{1, "EPERM"},
	{2, "ENOENT"},
	{3, "ESRCH"},
	{4, "EINTR"},
	{9, "EBADF"},
	{10, "ECHILD"},
	{11, "EAGAIN"},
	{13, "EACCES"},
	{17, "EEXIST"},
	{20, "ENOTDIR"},
	{21, "EISDIR"},
	{22, "EINVAL"},
	{38, "ENOSYS"},
	{39, "ENOTEMPTY"},
}

var errnoMessages = map[int64]string{
	1:  "Operation not permitted",
	2:  "No such file or directory",
	3:  "No such process",
	4:  "Interrupted system call",
	9:  "Bad file descriptor",
	10: "No child processes",
	11: "Resource temporarily unavailable",
	13: "Permission denied",
	17: "File exists",
	20: "Not a directory",
	21: "Is a directory",
	22: "Invalid argument",
	38: "Function not implemented",
	39: "Directory not empty",
}

func errnoMessage(code int64) string {
	if text, ok := errnoMessages[code]; ok {
		return text
	}
	return fmt.Sprintf("Unknown error %d", code)
}

func (s *State) newErrnoException(code int64, message string) Value {
	class := s.errnoClasses[code]
	if class == nil {
		class = s.SystemCallErrorClass
	}
	if message == "" {
		message = errnoMessage(code)
	}
	exception := newException(class, message)
	if exception.obj != nil {
		exception.obj.setIvar("@errno", IntValue(code))
	}
	return exception
}

func (s *State) raiseErrno(code int) error {
	return &unwindSignal{kind: unwindException, value: s.newErrnoException(int64(code), "")}
}

func (s *State) installErrnoLibrary() {
	module := s.ErrnoModule
	s.ensureClassObject(module)
	moduleValue := s.classValue(module)
	s.ensureConstants()["Errno"] = moduleValue
	s.ObjectClass.ensureConstants()["Errno"] = moduleValue

	s.ensureClassObject(s.SystemCallErrorClass)
	s.SystemCallErrorClass.define("errno", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if self.obj == nil {
			return Nil, nil
		}
		value := self.obj.ivar("@errno")
		if value.IsNil() {
			return Nil, nil
		}
		return value, nil
	})
	s.SystemCallErrorClass.ensureClassMethods()["new"] = &method{owner: s.SystemCallErrorClass, name: "new", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		class, ok := s.asClass(self)
		if !ok || !s.classIsSubclass(class, s.SystemCallErrorClass) {
			class = s.SystemCallErrorClass
		}
		var code int64
		message := ""
		switch len(args) {
		case 1:
			if args[0].Kind() == KindInt {
				code = args[0].Int()
			} else if args[0].Kind() == KindBigInt {
				bi, _ := args[0].BigInt()
				if bi.IsInt64() {
					code = bi.Int64()
				}
			} else {
				message = args[0].ToS()
			}
			if message == "" {
				message = errnoMessage(code)
			}
		case 2:
			message = args[0].ToS()
			if args[1].Kind() == KindInt {
				code = args[1].Int()
			} else if args[1].Kind() == KindBigInt {
				bi, _ := args[1].BigInt()
				if bi.IsInt64() {
					code = bi.Int64()
				}
			}
		default:
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		exception := newException(class, message)
		if exception.obj != nil {
			exception.obj.setIvar("@errno", IntValue(code))
		}
		return exception, nil
	}}

	for _, entry := range errnoNames {
		class := newClass("Errno::"+entry.name, s.SystemCallErrorClass)
		s.ensureClassObject(class)
		class.ensureConstants()["Errno"] = IntValue(entry.code)
		s.errnoClasses[entry.code] = class
		module.ensureConstants()[entry.name] = s.classValue(class)
	}
}
