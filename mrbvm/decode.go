package mrbvm

import (
	"fmt"

	"github.com/onohiroki/go-mrbc/bytecode"
)

func operandWidths(kind bytecode.OperandKind) (widths [3]int, count int) {
	switch kind {
	case bytecode.OperandB:
		return [3]int{1}, 1
	case bytecode.OperandBB:
		return [3]int{1, 1}, 2
	case bytecode.OperandBBB:
		return [3]int{1, 1, 1}, 3
	case bytecode.OperandBS:
		return [3]int{1, 2}, 2
	case bytecode.OperandBSS:
		return [3]int{1, 2, 2}, 3
	case bytecode.OperandS:
		return [3]int{2}, 1
	case bytecode.OperandW:
		return [3]int{3}, 1
	default:
		return widths, 0
	}
}

// decodeVMInstructions decodes RITE code directly into the interpreter's
// compact instruction form. Decoding through bytecode.Decode allocates an
// operand slice for every instruction, which is costly because each state
// decodes its ireps when they are first executed.
func decodeVMInstructions(code []byte) (instructions []vmInstruction, offsets []int, err error) {
	// Most instructions are 2-4 bytes, so code/3 is a reasonable initial
	// capacity that avoids repeated growth for typical ireps.
	capacity := len(code) / 3
	if capacity < 4 {
		capacity = 4
	}
	instructions = make([]vmInstruction, 0, capacity)
	offsets = make([]int, 0, capacity)
	for pc := 0; pc < len(code); {
		start := pc
		prefix := bytecode.OpNOP
		op := bytecode.Opcode(code[pc])
		pc++
		if op == bytecode.OpEXT1 || op == bytecode.OpEXT2 || op == bytecode.OpEXT3 {
			prefix = op
			if pc >= len(code) {
				return nil, nil, fmt.Errorf("bytecode: truncated EXT prefix at %d", start)
			}
			op = bytecode.Opcode(code[pc])
			pc++
		}
		if !op.Valid() {
			return nil, nil, fmt.Errorf("bytecode: unknown opcode %d at %d", uint8(op), start)
		}
		widths, count := operandWidths(op.OperandKind())
		in := vmInstruction{Op: op, n: uint8(count)}
		for i := 0; i < count; i++ {
			width := widths[i]
			if (prefix == bytecode.OpEXT1 || prefix == bytecode.OpEXT3) && i == 0 {
				width = 2
			}
			if (prefix == bytecode.OpEXT2 || prefix == bytecode.OpEXT3) && i == 1 {
				width = 2
			}
			if pc+width > len(code) {
				return nil, nil, fmt.Errorf("bytecode: truncated %s at %d", op, start)
			}
			var value uint32
			for j := 0; j < width; j++ {
				value = value<<8 | uint32(code[pc+j])
			}
			pc += width
			in.Operands[i] = value
		}
		instructions = append(instructions, in)
		offsets = append(offsets, start)
	}
	return instructions, offsets, nil
}
