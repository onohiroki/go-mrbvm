package mrbvm

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
)

func (s *State) installPackLibrary() {
	s.ArrayClass.define("pack", s.arrayPackMethod)
	s.StringClass.define("unpack", s.stringUnpackMethod)
	s.StringClass.define("unpack1", s.stringUnpack1Method)
}

func (s *State) arrayPackMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) < 1 || args[0].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into String")}
	}
	format := args[0].String()
	values := arrayValues(self)
	out, binary, err := s.packArray(values, format)
	if err != nil {
		if _, ok := err.(*unwindSignal); ok {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	if err := s.checkStringSize(len(out)); err != nil {
		return Nil, err
	}
	if binary {
		return BinaryStringValue(string(out)), nil
	}
	return StringValue(string(out)), nil
}

func (s *State) stringUnpackMethod(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) < 1 || args[0].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into String")}
	}
	format := args[0].String()
	data := []byte(self.String())
	vals, err := s.unpackString(data, format)
	if err != nil {
		if _, ok := err.(*unwindSignal); ok {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	return ArrayValue(vals), nil
}

func (s *State) stringUnpack1Method(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
	if len(args) < 1 || args[0].Kind() != KindString {
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into String")}
	}
	format := args[0].String()
	data := []byte(self.String())
	vals, err := s.unpackStringFirst(data, format)
	if err != nil {
		if _, ok := err.(*unwindSignal); ok {
			return Nil, err
		}
		return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, err.Error())}
	}
	if len(vals) == 0 {
		return Nil, nil
	}
	return vals[0], nil
}

func (s *State) packArray(values []Value, format string) ([]byte, bool, error) {
	var out []byte
	binaryResult := false
	hasUMMU := false
	hasOther := false
	idx := 0
	i := 0
	for i < len(format) {
		directive := format[i]
		i++
		if directive == ' ' || directive == '\t' || directive == '\n' || directive == '\r' || directive == '\v' || directive == '\f' {
			continue
		}
		// parse count
		count := 1
		star := false
		countGiven := false
		if i < len(format) {
			if format[i] == '*' {
				star = true
				countGiven = true
				i++
			} else if format[i] >= '0' && format[i] <= '9' {
				count = 0
				countGiven = true
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					count = count*10 + int(format[i]-'0')
					i++
				}
			}
		}

		isUMMU := directive == 'U' || directive == 'm' || directive == 'M' || directive == 'u'
		if isUMMU {
			hasUMMU = true
		} else {
			hasOther = true
		}
		if !isUMMU {
			binaryResult = true
		}

		switch directive {
		case 'C', 'c':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				if idx >= len(values) {
					break
				}
				v, err := s.packIntValue(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				out = append(out, byte(v))
			}
		case 'S', 's', 'n', 'v':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				if idx >= len(values) {
					break
				}
				v, err := s.packIntValue(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				var b [2]byte
				u := uint16(v)
				if directive == 'n' || directive == 'S' && !PACK_IS_LITTLE_ENDIAN_PACK() || directive == 's' && !PACK_IS_LITTLE_ENDIAN_PACK() {
					// n is big-endian network
				}
				if directive == 'n' {
					binary.BigEndian.PutUint16(b[:], u)
				} else if directive == 'v' {
					binary.LittleEndian.PutUint16(b[:], u)
				} else {
					// S,s native - detect
					if nativeLittleEndian() {
						binary.LittleEndian.PutUint16(b[:], u)
					} else {
						binary.BigEndian.PutUint16(b[:], u)
					}
				}
				out = append(out, b[:]...)
			}
		case 'L', 'l', 'N', 'V', 'I', 'i':
			size := 4
			if directive == 'I' || directive == 'i' {
				size = nativeIntSize()
			}
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				v, err := s.packInt64Value(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				out = appendPackInt(out, v, size, packEndian(directive))
			}
		case 'Q', 'q':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				v, err := s.packInt64Value(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				out = appendPackInt(out, v, 8, packEndian(directive))
			}
		case 'J', 'j':
			// intptr_t / uintptr_t - treat as 8 on 64-bit
			size := 8
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				v, err := s.packInt64Value(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				out = appendPackInt(out, v, size, packEndian(directive))
			}
		case 'f', 'F', 'e', 'g':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				fv, err := s.packFloatValue(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				bits := math.Float32bits(float32(fv))
				var b [4]byte
				if directive == 'e' || (directive == 'f' && nativeLittleEndian()) || (directive == 'F' && nativeLittleEndian()) {
					binary.LittleEndian.PutUint32(b[:], bits)
				} else if directive == 'g' {
					binary.BigEndian.PutUint32(b[:], bits)
				} else {
					binary.BigEndian.PutUint32(b[:], bits)
				}
				out = append(out, b[:]...)
			}
		case 'd', 'D', 'E', 'G':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				fv, err := s.packFloatValue(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				bits := math.Float64bits(fv)
				var b [8]byte
				if directive == 'E' || (directive == 'd' && nativeLittleEndian()) || (directive == 'D' && nativeLittleEndian()) {
					binary.LittleEndian.PutUint64(b[:], bits)
				} else if directive == 'G' {
					binary.BigEndian.PutUint64(b[:], bits)
				} else {
					binary.BigEndian.PutUint64(b[:], bits)
				}
				out = append(out, b[:]...)
			}
		case 'a', 'A', 'Z':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			bs := []byte(str)
			if star {
				count = len(bs)
				if directive == 'Z' {
					count++
				}
			}
			if len(bs) >= count {
				out = append(out, bs[:count]...)
			} else {
				out = append(out, bs...)
				pad := byte(0)
				if directive == 'A' {
					pad = ' '
				}
				for j := len(bs); j < count; j++ {
					out = append(out, pad)
				}
			}
		case 'x':
			out = append(out, make([]byte, count)...)
		case 'X':
			if count > len(out) {
				return nil, false, fmt.Errorf("X outside of string")
			}
			out = out[:len(out)-count]
		case '@':
			if count > len(out) {
				out = append(out, make([]byte, count-len(out))...)
			} else {
				out = out[:count]
			}
		case 'm':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			mcount := count
			if !countGiven || star {
				mcount = 45
			}
			out = append(out, s.packBase64([]byte(str), mcount)...)
		case 'M':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			mcount := 72
			if countGiven && !star {
				mcount = count
			}
			out = append(out, packQuotedPrintable([]byte(str), mcount)...)
		case 'u':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			ucount := count
			if !countGiven || star {
				ucount = 45
			}
			out = append(out, packUU([]byte(str), ucount)...)
		case 'B', 'b':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			out = append(out, packBits(str, directive, count, star)...)
		case 'H', 'h':
			if idx >= len(values) {
				return nil, false, fmt.Errorf("too few arguments")
			}
			str := packStringArg(values[idx])
			idx++
			out = append(out, packHex(str, directive, count, star)...)
		case 'w':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				if idx >= len(values) {
					break
				}
				bi, err := s.packBigIntValue(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				out = append(out, packBER(bi)...)
			}
		case 'U':
			if star {
				count = len(values) - idx
			}
			for n := 0; n < count; n++ {
				if idx >= len(values) {
					break
				}
				v, err := s.packInt64Value(values, idx)
				if err != nil {
					return nil, false, err
				}
				idx++
				if v < 0 || v > 0x7FFFFFFF {
					return nil, false, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "pack(U): value out of range")}
				}
				out = append(out, encodeUTF8Codepoint(uint32(v))...)
			}
		default:
			return nil, false, fmt.Errorf("unknown pack directive %c", directive)
		}
		_ = star
	}
	if hasUMMU && !hasOther {
		binaryResult = false
	}
	return out, binaryResult, nil
}

func nativeLittleEndian() bool         { return true }
func nativeIntSize() int               { return 8 }
func PACK_IS_LITTLE_ENDIAN_PACK() bool { return true }

func packEndian(d byte) binary.ByteOrder {
	switch d {
	case 'n', 'N', 'g', 'G':
		return binary.BigEndian
	case 'v', 'V', 'e', 'E':
		return binary.LittleEndian
	default:
		if nativeLittleEndian() {
			return binary.LittleEndian
		}
		return binary.BigEndian
	}
}

func appendPackInt(out []byte, v int64, size int, order binary.ByteOrder) []byte {
	b := make([]byte, 8)
	u := uint64(v)
	if order == binary.LittleEndian {
		binary.LittleEndian.PutUint64(b, u)
		out = append(out, b[:size]...)
	} else {
		binary.BigEndian.PutUint64(b, u)
		out = append(out, b[8-size:]...)
	}
	return out
}

func packStringArg(v Value) string {
	if v.Kind() == KindString {
		return v.String()
	}
	if v.obj != nil {
		if sd, ok := v.obj.data.(*stringData); ok {
			return sd.str()
		}
	}
	return v.ToS()
}

func (s *State) packIntValue(values []Value, idx int) (int64, error) {
	if idx >= len(values) {
		return 0, fmt.Errorf("too few arguments")
	}
	v := values[idx]
	switch v.Kind() {
	case KindInt:
		return v.Int(), nil
	case KindBigInt:
		bi, _ := v.BigInt()
		return bi.Int64(), nil
	case KindFloat:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, fmt.Errorf("can't convert float into Integer")
		}
		return int64(f), nil
	case KindNil:
		return 0, fmt.Errorf("no implicit conversion of nil into Integer")
	default:
		return 0, fmt.Errorf("no implicit conversion into Integer")
	}
}

func (s *State) packInt64Value(values []Value, idx int) (int64, error) {
	return s.packIntValue(values, idx)
}

func (s *State) packBigIntValue(values []Value, idx int) (*big.Int, error) {
	if idx >= len(values) {
		return nil, fmt.Errorf("too few arguments")
	}
	v := values[idx]
	switch v.Kind() {
	case KindInt:
		return big.NewInt(v.Int()), nil
	case KindBigInt:
		bi, _ := v.BigInt()
		return new(big.Int).Set(bi), nil
	default:
		n, err := s.packIntValue(values, idx)
		if err != nil {
			return nil, err
		}
		return big.NewInt(n), nil
	}
}

func (s *State) packFloatValue(values []Value, idx int) (float64, error) {
	if idx >= len(values) {
		return 0, fmt.Errorf("too few arguments")
	}
	v := values[idx]
	switch v.Kind() {
	case KindFloat:
		return v.Float(), nil
	case KindInt:
		return float64(v.Int()), nil
	case KindBigInt:
		bi, _ := v.BigInt()
		f, _ := new(big.Float).SetInt(bi).Float64()
		return f, nil
	default:
		return 0, fmt.Errorf("can't convert into Float")
	}
}

func encodeUTF8Codepoint(cp uint32) []byte {
	if cp <= 0x7F {
		return []byte{byte(cp)}
	}
	if cp <= 0x7FF {
		return []byte{byte(0xC0 | (cp >> 6)), byte(0x80 | (cp & 0x3F))}
	}
	if cp <= 0xFFFF {
		return []byte{byte(0xE0 | (cp >> 12)), byte(0x80 | ((cp >> 6) & 0x3F)), byte(0x80 | (cp & 0x3F))}
	}
	if cp <= 0x1FFFFF {
		return []byte{byte(0xF0 | (cp >> 18)), byte(0x80 | ((cp >> 12) & 0x3F)), byte(0x80 | ((cp >> 6) & 0x3F)), byte(0x80 | (cp & 0x3F))}
	}
	if cp <= 0x3FFFFFF {
		return []byte{byte(0xF8 | (cp >> 24)), byte(0x80 | ((cp >> 18) & 0x3F)), byte(0x80 | ((cp >> 12) & 0x3F)), byte(0x80 | ((cp >> 6) & 0x3F)), byte(0x80 | (cp & 0x3F))}
	}
	return []byte{byte(0xFC | (cp >> 30)), byte(0x80 | ((cp >> 24) & 0x3F)), byte(0x80 | ((cp >> 18) & 0x3F)), byte(0x80 | ((cp >> 12) & 0x3F)), byte(0x80 | ((cp >> 6) & 0x3F)), byte(0x80 | (cp & 0x3F))}
}

func (s *State) packBase64(data []byte, count int) []byte {
	if len(data) == 0 {
		return []byte{}
	}
	if count != 0 && count < 3 {
		count = 45
	} else if count >= 3 {
		count -= count % 3
	}
	enc := base64.StdEncoding.EncodeToString(data)
	if count == 0 {
		return []byte(enc)
	}
	lineLen := (count / 3) * 4
	if lineLen <= 0 {
		lineLen = 4
	}
	var out []byte
	for i := 0; i < len(enc); i += lineLen {
		end := i + lineLen
		if end > len(enc) {
			end = len(enc)
		}
		out = append(out, enc[i:end]...)
		out = append(out, '\n')
	}
	return out
}

func packQuotedPrintable(data []byte, count int) []byte {
	if count <= 1 {
		count = 72
	}
	var out []byte
	n := 0
	prev := -1
	for i := 0; i < len(data); i++ {
		b := data[i]
		encode := b < 33 || b > 126 || b == '='
		isSpaceTab := b == ' ' || b == '\t'
		isNL := b == '\n'
		if !encode || isSpaceTab {
			if isSpaceTab && i+1 < len(data) && data[i+1] == '\n' {
				out = append(out, '=')
				hex := fmt.Sprintf("%02X", b)
				out = append(out, hex[0], hex[1])
				n += 3
				prev = -1
			} else if !isNL {
				out = append(out, b)
				n++
				prev = int(b)
			} else {
				// newline
				if prev == int(' ') || prev == int('\t') {
					out = append(out, '=', '\n')
				}
				out = append(out, '\n')
				n = 0
				prev = int(b)
			}
		} else if isNL {
			if prev == int(' ') || prev == int('\t') {
				out = append(out, '=', '\n')
			}
			out = append(out, '\n')
			n = 0
			prev = int(b)
		} else {
			out = append(out, '=')
			hex := fmt.Sprintf("%02X", b)
			out = append(out, hex[0], hex[1])
			n += 3
			prev = -1
		}
		if n > count {
			out = append(out, '=', '\n')
			n = 0
			prev = int('\n')
		}
	}
	if n > 0 {
		out = append(out, '=', '\n')
	}
	return out
}

var uuEncodeTable = [64]byte{
	'`', '!', '"', '#', '$', '%', '&', '\'', '(', ')', '*', '+', ',', '-', '.', '/',
	'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ':', ';', '<', '=', '>', '?',
	'@', 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M', 'N', 'O',
	'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z', '[', '\\', ']', '^', '_',
}

func packUU(data []byte, count int) []byte {
	if len(data) == 0 {
		return []byte{}
	}
	if count <= 2 {
		count = 45
	} else if count > 63 {
		count = 63
	}
	count -= count % 3
	var out []byte
	for i := 0; i < len(data); i += count {
		end := i + count
		if end > len(data) {
			end = len(data)
		}
		chunk := data[i:end]
		out = append(out, uuEncodeTable[len(chunk)&0x3F])
		for j := 0; j < len(chunk); j += 3 {
			var c [3]byte
			for k := 0; k < 3; k++ {
				if j+k < len(chunk) {
					c[k] = chunk[j+k]
				}
			}
			group := uint32(c[0])<<16 | uint32(c[1])<<8 | uint32(c[2])
			out = append(out, uuEncodeTable[(group>>18)&0x3F])
			out = append(out, uuEncodeTable[(group>>12)&0x3F])
			out = append(out, uuEncodeTable[(group>>6)&0x3F])
			out = append(out, uuEncodeTable[group&0x3F])
		}
		out = append(out, '\n')
	}
	out = append(out, uuEncodeTable[0], '\n')
	return out
}

func packBits(str string, directive byte, count int, star bool) []byte {
	bits := []byte(str)
	if star {
		count = len(bits)
	}
	nbytes := (count + 7) / 8
	out := make([]byte, nbytes)
	for i := 0; i < count; i++ {
		bit := byte(0)
		if i < len(bits) && bits[i] == '1' {
			bit = 1
		}
		byteIdx := i / 8
		bitIdx := uint(i % 8)
		if directive == 'b' {
			out[byteIdx] |= bit << bitIdx
		} else {
			out[byteIdx] |= bit << (7 - bitIdx)
		}
	}
	return out
}

func packHex(str string, directive byte, count int, star bool) []byte {
	chars := []byte(str)
	if star {
		count = len(chars)
	}
	nbytes := (count + 1) / 2
	out := make([]byte, nbytes)
	for i := 0; i < count; i++ {
		c := byte(0)
		if i < len(chars) {
			c = hexVal(chars[i])
		}
		byteIdx := i / 2
		if directive == 'h' {
			if i%2 == 0 {
				out[byteIdx] |= c
			} else {
				out[byteIdx] |= c << 4
			}
		} else {
			if i%2 == 0 {
				out[byteIdx] |= c << 4
			} else {
				out[byteIdx] |= c
			}
		}
	}
	return out
}

func hexVal(c byte) byte {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	if c >= 'a' && c <= 'f' {
		return c - 'a' + 10
	}
	if c >= 'A' && c <= 'F' {
		return c - 'A' + 10
	}
	return 0
}

func packBER(bi *big.Int) []byte {
	if bi.Sign() <= 0 {
		return []byte{0}
	}
	var bytes []byte
	v := new(big.Int).Set(bi)
	mask := big.NewInt(0x7f)
	for v.Sign() > 0 {
		b := byte(new(big.Int).And(v, mask).Int64())
		bytes = append([]byte{b}, bytes...)
		v.Rsh(v, 7)
	}
	for i := 0; i < len(bytes)-1; i++ {
		bytes[i] |= 0x80
	}
	return bytes
}

func (s *State) unpackString(data []byte, format string) ([]Value, error) {
	vals, _, err := s.unpackStringInternal(data, format, false)
	return vals, err
}

func (s *State) unpackStringFirst(data []byte, format string) ([]Value, error) {
	vals, _, err := s.unpackStringInternal(data, format, true)
	return vals, err
}

func (s *State) unpackStringInternal(data []byte, format string, firstOnly bool) ([]Value, int, error) {
	var out []Value
	pos := 0
	i := 0
	for i < len(format) {
		directive := format[i]
		i++
		if directive == ' ' || directive == '\t' || directive == '\n' || directive == '\r' || directive == '\v' || directive == '\f' {
			continue
		}
		count := 1
		star := false
		countGiven := false
		if i < len(format) {
			if format[i] == '*' {
				star = true
				countGiven = true
				i++
			} else if format[i] >= '0' && format[i] <= '9' {
				count = 0
				countGiven = true
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					count = count*10 + int(format[i]-'0')
					i++
				}
			}
		}
		_ = countGiven

		emit := func(v Value) bool {
			out = append(out, v)
			return firstOnly && len(out) > 0
		}

		switch directive {
		case 'C':
			n := count
			if star {
				n = len(data) - pos
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos >= len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					out = append(out, IntValue(int64(data[pos])))
					pos++
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'c':
			n := count
			if star {
				n = len(data) - pos
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos >= len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					v := int64(int8(data[pos]))
					out = append(out, IntValue(v))
					pos++
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'S', 's', 'n', 'v':
			size := 2
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					u := unpackUint(data[pos:pos+size], size, packEndian(directive))
					if directive == 's' || directive == 'S' {
						// native
						u = unpackUint(data[pos:pos+size], size, packEndian(directive))
					}
					var val int64
					if directive == 's' {
						val = int64(int16(uint16(u)))
					} else {
						val = int64(uint16(u))
					}
					out = append(out, IntValue(val))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'L', 'l', 'N', 'V', 'I', 'i':
			size := 4
			if directive == 'I' || directive == 'i' {
				size = nativeIntSize()
			}
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					u := unpackUint(data[pos:pos+size], size, packEndian(directive))
					out = append(out, s.unpackIntValue(u, size, directive == 'l' || directive == 'i'))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'Q', 'q':
			size := 8
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					u := unpackUint(data[pos:pos+size], size, packEndian(directive))
					out = append(out, s.unpackIntValue(u, size, directive == 'q'))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'J', 'j':
			size := 8
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					u := unpackUint(data[pos:pos+size], size, packEndian(directive))
					out = append(out, s.unpackIntValue(u, size, directive == 'j'))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'f', 'F', 'e', 'g':
			size := 4
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					var bits uint32
					order := packEndian(directive)
					if order == binary.LittleEndian {
						bits = binary.LittleEndian.Uint32(data[pos : pos+size])
					} else {
						bits = binary.BigEndian.Uint32(data[pos : pos+size])
					}
					out = append(out, FloatValue(float64(math.Float32frombits(bits))))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'd', 'D', 'E', 'G':
			size := 8
			n := count
			if star {
				n = (len(data) - pos) / size
				if n < 0 {
					n = 0
				}
			}
			for k := 0; k < n; k++ {
				if pos+size > len(data) {
					if star {
						break
					}
					if !firstOnly {
						out = append(out, Nil)
					}
				} else {
					var bits uint64
					order := packEndian(directive)
					if order == binary.LittleEndian {
						bits = binary.LittleEndian.Uint64(data[pos : pos+size])
					} else {
						bits = binary.BigEndian.Uint64(data[pos : pos+size])
					}
					out = append(out, FloatValue(math.Float64frombits(bits)))
					pos += size
				}
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		case 'a', 'A', 'Z':
			n := count
			if star {
				n = len(data) - pos
				if n < 0 {
					n = 0
				}
			}
			if pos+n > len(data) {
				n = len(data) - pos
				if n < 0 {
					n = 0
				}
			}
			chunk := data[pos : pos+n]
			pos += n
			if directive == 'A' {
				// trim trailing nulls and spaces
				end := len(chunk)
				for end > 0 && (chunk[end-1] == 0 || chunk[end-1] == ' ') {
					end--
				}
				chunk = chunk[:end]
			} else if directive == 'Z' {
				if i0 := indexByte(chunk, 0); i0 >= 0 {
					chunk = chunk[:i0]
				}
			}
			out = append(out, BinaryStringValue(string(chunk)))
			if firstOnly {
				return out, pos, nil
			}
		case 'x':
			n := count
			if star {
				n = len(data) - pos
				if n < 0 {
					n = 0
				}
			}
			if pos+n > len(data) {
				return nil, pos, fmt.Errorf("x outside of string")
			}
			pos += n
		case 'X':
			n := count
			if pos-n < 0 {
				return nil, pos, fmt.Errorf("X outside of string")
			}
			pos -= n
		case '@':
			if count > len(data) {
				pos = len(data)
			} else {
				pos = count
			}
		case 'm':
			decoded, consumed := decodeBase64(data[pos:])
			pos += consumed
			out = append(out, BinaryStringValue(string(decoded)))
			if firstOnly {
				return out, pos, nil
			}
		case 'M':
			chunk := data[pos:]
			pos = len(data)
			decoded := decodeQuotedPrintable(chunk)
			out = append(out, BinaryStringValue(string(decoded)))
			if firstOnly {
				return out, pos, nil
			}
		case 'u':
			chunk := data[pos:]
			pos = len(data)
			decoded := decodeUU(chunk)
			out = append(out, BinaryStringValue(string(decoded)))
			if firstOnly {
				return out, pos, nil
			}
		case 'B', 'b':
			n := count
			if star {
				n = (len(data) - pos) * 8
				if n < 0 {
					n = 0
				}
			}
			bits := make([]byte, 0, n)
			for k := 0; k < n; k++ {
				byteIdx := pos + k/8
				if byteIdx >= len(data) {
					break
				}
				bitIdx := uint(k % 8)
				var bit byte
				if directive == 'b' {
					bit = (data[byteIdx] >> bitIdx) & 1
				} else {
					bit = (data[byteIdx] >> (7 - bitIdx)) & 1
				}
				if bit == 1 {
					bits = append(bits, '1')
				} else {
					bits = append(bits, '0')
				}
			}
			pos += (n + 7) / 8
			out = append(out, StringValue(string(bits)))
			if firstOnly {
				return out, pos, nil
			}
		case 'H', 'h':
			n := count
			if star {
				n = (len(data) - pos) * 2
				if n < 0 {
					n = 0
				}
			}
			chars := make([]byte, 0, n)
			for k := 0; k < n; k++ {
				byteIdx := pos + k/2
				if byteIdx >= len(data) {
					break
				}
				b := data[byteIdx]
				var nib byte
				if directive == 'h' {
					if k%2 == 0 {
						nib = b & 0xF
					} else {
						nib = (b >> 4) & 0xF
					}
				} else {
					if k%2 == 0 {
						nib = (b >> 4) & 0xF
					} else {
						nib = b & 0xF
					}
				}
				if nib < 10 {
					chars = append(chars, '0'+nib)
				} else {
					chars = append(chars, 'a'+nib-10)
				}
			}
			pos += (n + 1) / 2
			out = append(out, StringValue(string(chars)))
			if firstOnly {
				return out, pos, nil
			}
		case 'w':
			n := count
			if star {
				n = 1 << 30
			}
			for k := 0; k < n; k++ {
				if pos >= len(data) {
					break
				}
				val := big.NewInt(0)
				for {
					if pos >= len(data) {
						break
					}
					b := data[pos]
					pos++
					val.Lsh(val, 7)
					val.Or(val, big.NewInt(int64(b&0x7f)))
					if b&0x80 == 0 {
						break
					}
				}
				out = append(out, bigIntToValue(val))
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
				if !star && k+1 >= n {
					break
				}
				if star && pos >= len(data) {
					break
				}
			}
		case 'U':
			n := count
			if star {
				n = 1 << 30
			}
			for k := 0; k < n; k++ {
				if pos >= len(data) {
					break
				}
				r, size, err := decodeUTF8ForUnpack(data[pos:])
				if err != nil {
					return nil, pos, err
				}
				out = append(out, IntValue(int64(r)))
				pos += size
				if firstOnly && len(out) > 0 {
					return out, pos, nil
				}
			}
		default:
			return nil, pos, fmt.Errorf("unknown unpack directive %c", directive)
		}
		_ = emit
	}
	return out, pos, nil
}

func unpackUint(b []byte, size int, order binary.ByteOrder) uint64 {
	var buf [8]byte
	if order == binary.LittleEndian {
		copy(buf[:], b[:size])
		return binary.LittleEndian.Uint64(buf[:])
	}
	copy(buf[8-size:], b[:size])
	return binary.BigEndian.Uint64(buf[:])
}

func (s *State) unpackIntValue(u uint64, size int, signed bool) Value {
	if signed {
		switch size {
		case 1:
			return IntValue(int64(int8(uint8(u))))
		case 2:
			return IntValue(int64(int16(uint16(u))))
		case 4:
			return IntValue(int64(int32(uint32(u))))
		case 8:
			v := int64(u)
			if v < 0 {
				// check if it fits int64 - it does
			}
			return IntValue(v)
		}
	}
	if size == 8 && u > uint64(math.MaxInt64) {
		bi := new(big.Int).SetUint64(u)
		return BigIntValue(bi)
	}
	return IntValue(int64(u))
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

func decodeBase64(data []byte) ([]byte, int) {
	if len(data) == 0 {
		return []byte{}, 0
	}
	// base64 decode table: -1 invalid, -2 ignore, -3 padding
	var tab [256]int16
	for i := range tab {
		tab[i] = -1
	}
	for c := byte('A'); c <= 'Z'; c++ {
		tab[c] = int16(c - 'A')
	}
	for c := byte('a'); c <= 'z'; c++ {
		tab[c] = int16(c - 'a' + 26)
	}
	for c := byte('0'); c <= '9'; c++ {
		tab[c] = int16(c - '0' + 52)
	}
	tab['+'] = 62
	tab['/'] = 63
	tab['='] = -3
	tab[' '] = -2
	tab['\n'] = -2
	tab['\r'] = -2
	tab['\t'] = -2

	var out []byte
	i := 0
	for i < len(data) {
		var ch [4]int16
		padding := 0
		got := 0
		for got < 4 {
			if i >= len(data) {
				// incomplete group
				return out, i
			}
			c := data[i]
			i++
			v := tab[c]
			if v == -2 {
				continue
			}
			if v == -1 {
				// invalid char - stop, rewind one? mruby ignores invalid in some cases; but better stop
				i--
				// push result and return
				goto done
			}
			if v == -3 {
				ch[got] = 0
				padding++
			} else {
				ch[got] = v
			}
			got++
		}
		l := (uint32(ch[0]) << 18) | (uint32(ch[1]) << 12) | (uint32(ch[2]) << 6) | uint32(ch[3])
		if padding == 0 {
			out = append(out, byte((l>>16)&0xff), byte((l>>8)&0xff), byte(l&0xff))
		} else if padding == 1 {
			out = append(out, byte((l>>16)&0xff), byte((l>>8)&0xff))
			break
		} else {
			out = append(out, byte((l>>16)&0xff))
			break
		}
	}
done:
	return out, i
}

func decodeQuotedPrintable(data []byte) []byte {
	var out []byte
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == '=' {
			if i+2 < len(data) {
				h1, ok1 := hexVal2(data[i+1])
				h2, ok2 := hexVal2(data[i+2])
				if ok1 && ok2 {
					out = append(out, (h1<<4)|h2)
					i += 2
					continue
				}
			}
			// soft line break
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
				continue
			}
			if i+2 < len(data) && data[i+1] == '\r' && data[i+2] == '\n' {
				i += 2
				continue
			}
		} else {
			out = append(out, b)
		}
	}
	return out
}

func hexVal2(c byte) (byte, bool) {
	if c >= '0' && c <= '9' {
		return c - '0', true
	}
	if c >= 'a' && c <= 'f' {
		return c - 'a' + 10, true
	}
	if c >= 'A' && c <= 'F' {
		return c - 'A' + 10, true
	}
	return 0, false
}

func decodeUU(data []byte) []byte {
	lines := splitLines(data)
	var out []byte
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		if line[0] == '`' || line[0] == ' ' { // end marker
			if len(line) == 1 {
				break
			}
		}
		n := int(line[0]) - 32
		if n <= 0 {
			break
		}
		if n > 63 {
			n = 63
		}
		p := 1
		produced := 0
		for produced < n && p+3 < len(line) {
			c0 := decUU(line[p])
			c1 := decUU(line[p+1])
			c2 := decUU(line[p+2])
			c3 := decUU(line[p+3])
			p += 4
			if produced < n {
				out = append(out, byte((c0<<2)|(c1>>4)))
				produced++
			}
			if produced < n {
				out = append(out, byte(((c1&0xF)<<4)|(c2>>2)))
				produced++
			}
			if produced < n {
				out = append(out, byte(((c2&3)<<6)|c3))
				produced++
			}
		}
	}
	return out
}

func decUU(c byte) byte {
	v := int(c) - 32
	if v < 0 {
		return 0
	}
	if v > 63 {
		v = 0
	}
	return byte(v)
}

func splitLines(data []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i, b := range data {
		if b == '\n' {
			line := data[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			lines = append(lines, line)
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}

func bigIntToValue(bi *big.Int) Value {
	if bi.IsInt64() {
		n := bi.Int64()
		if n >= math.MinInt64 && n <= math.MaxInt64 {
			return IntValue(n)
		}
	}
	return BigIntValue(new(big.Int).Set(bi))
}

var unpackUTF8Bounds = [64][2]byte{
	{0xC0, 0xBF}, {0xC0, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0xA0, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x90, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF},
	{0x88, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x80, 0xBF}, {0x84, 0xBF}, {0x80, 0xBF}, {0x80, 0x7F}, {0x80, 0x7F},
}

func decodeUTF8ForUnpack(data []byte) (rune, int, error) {
	if len(data) == 0 {
		return 0, 0, fmt.Errorf("malformed UTF-8 character (expected 1 bytes, given 0 bytes)")
	}
	lead := [32]int{
		1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
		0, 0, 0, 0, 0, 0, 0, 0, 2, 2, 2, 2, 3, 3, 4, 0,
	}
	c := data[0]
	n := lead[c>>3]
	if n <= 1 {
		if n == 1 {
			return rune(c), 1, nil
		}
		if c < 0xF8 || c >= 0xFE {
			return 0, 0, fmt.Errorf("malformed UTF-8 character")
		}
		// 5/6 byte sequence
		return decodeUTF8LongForUnpack(data)
	}
	if len(data) < n {
		return 0, 0, fmt.Errorf("malformed UTF-8 character (expected %d bytes, given %d bytes)", n, len(data))
	}
	bounds := unpackUTF8Bounds[c-0xC0]
	if data[1] < bounds[0] || data[1] > bounds[1] {
		for i := 1; i < n; i++ {
			if int8(data[i]) >= -0x40 {
				return 0, 0, fmt.Errorf("malformed UTF-8 character")
			}
		}
		if data[1] < bounds[0] {
			return 0, 0, fmt.Errorf("redundant UTF-8 sequence")
		}
		return 0, 0, fmt.Errorf("malformed UTF-8 character")
	}
	val := uint32(c&(0x7F>>uint(n)))<<6 | uint32(data[1]&0x3F)
	if n > 2 {
		if int8(data[2]) >= -0x40 {
			return 0, 0, fmt.Errorf("malformed UTF-8 character")
		}
		val = (val << 6) | uint32(data[2]&0x3F)
		if n > 3 {
			if int8(data[3]) >= -0x40 {
				return 0, 0, fmt.Errorf("malformed UTF-8 character")
			}
			val = (val << 6) | uint32(data[3]&0x3F)
		}
	}
	return rune(val), n, nil
}

func decodeUTF8LongForUnpack(data []byte) (rune, int, error) {
	c := data[0]
	n := 5
	if c >= 0xFC {
		n = 6
	}
	if len(data) < n {
		return 0, 0, fmt.Errorf("malformed UTF-8 character (expected %d bytes, given %d bytes)", n, len(data))
	}
	val := uint32(c & (0x7F >> uint(n)))
	for i := 1; i < n; i++ {
		if int8(data[i]) >= -0x40 {
			return 0, 0, fmt.Errorf("malformed UTF-8 character")
		}
		val = (val << 6) | uint32(data[i]&0x3F)
	}
	bounds := unpackUTF8Bounds[c-0xC0]
	if data[1] < bounds[0] {
		return 0, 0, fmt.Errorf("redundant UTF-8 sequence")
	}
	if data[1] > bounds[1] {
		return 0, 0, fmt.Errorf("malformed UTF-8 character")
	}
	return rune(val), n, nil
}
