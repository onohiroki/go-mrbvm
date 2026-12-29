package mrbvm

import (
	"context"
	"runtime"
)

type signalEntry struct {
	name string
	num  int64
}

func signalTable() []signalEntry {
	switch runtime.GOOS {
	case "darwin":
		return []signalEntry{
			{"EXIT", 0}, {"HUP", 1}, {"INT", 2}, {"QUIT", 3}, {"ILL", 4},
			{"TRAP", 5}, {"ABRT", 6}, {"EMT", 7}, {"FPE", 8}, {"KILL", 9},
			{"BUS", 10}, {"SEGV", 11}, {"SYS", 12}, {"PIPE", 13}, {"ALRM", 14},
			{"TERM", 15}, {"URG", 16}, {"STOP", 17}, {"TSTP", 18}, {"CONT", 19},
			{"CHLD", 20}, {"TTIN", 21}, {"TTOU", 22}, {"IO", 23}, {"XCPU", 24},
			{"XFSZ", 25}, {"VTALRM", 26}, {"PROF", 27}, {"WINCH", 28}, {"INFO", 29},
			{"USR1", 30}, {"USR2", 31},
		}
	case "windows":
		return []signalEntry{
			{"EXIT", 0}, {"INT", 2}, {"ILL", 4}, {"FPE", 8}, {"SEGV", 11},
			{"TERM", 15}, {"ABRT", 22},
		}
	default: // linux and other POSIX
		return []signalEntry{
			{"EXIT", 0}, {"HUP", 1}, {"INT", 2}, {"QUIT", 3}, {"ILL", 4},
			{"TRAP", 5}, {"ABRT", 6}, {"BUS", 7}, {"FPE", 8}, {"KILL", 9},
			{"USR1", 10}, {"SEGV", 11}, {"USR2", 12}, {"PIPE", 13}, {"ALRM", 14},
			{"TERM", 15}, {"STKFLT", 16}, {"CHLD", 17}, {"CONT", 18}, {"STOP", 19},
			{"TSTP", 20}, {"TTIN", 21}, {"TTOU", 22}, {"URG", 23}, {"XCPU", 24},
			{"XFSZ", 25}, {"VTALRM", 26}, {"PROF", 27}, {"WINCH", 28}, {"IO", 29},
			{"PWR", 30}, {"SYS", 31},
		}
	}
}

func (s *State) installSignalLibrary() {
	module := newClass("Signal", nil)
	module.isModule = true
	s.ensureClassObject(module)
	value := s.classValue(module)
	s.ensureConstants()["Signal"] = value
	s.ObjectClass.ensureConstants()["Signal"] = value

	module.ensureClassMethods()["signame"] = &method{owner: module, name: "signame", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return Nil, argumentCountError(s, len(args), "1")
		}
		if args[0].Kind() != KindInt {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
		}
		num := args[0].Int()
		for _, entry := range signalTable() {
			if entry.num == num {
				return StringValue(entry.name), nil
			}
		}
		return Nil, nil
	}}
	module.ensureClassMethods()["list"] = &method{owner: module, name: "list", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		entries := signalTable()
		pairs := make([]hashEntry, len(entries))
		for i, entry := range entries {
			pairs[i] = hashEntry{key: StringValue(entry.name), value: IntValue(entry.num)}
		}
		return makeHashValue(pairs), nil
	}}
}
