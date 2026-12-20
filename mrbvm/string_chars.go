package mrbvm

import (
	"strings"
	"unicode/utf8"
)

// charSpan is one character position in a string. A valid UTF-8 sequence is
// one span; each byte of an invalid sequence is a span of its own, so the
// original bytes are preserved and every byte still has a position.
type charSpan struct {
	start int
	end   int
}

func stringCharSpans(text string) []charSpan {
	if text == "" {
		return nil
	}
	spans := make([]charSpan, 0, len(text))
	for i := 0; i < len(text); {
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 || i+size > len(text) {
			size = 1
		}
		spans = append(spans, charSpan{start: i, end: i + size})
		i += size
	}
	return spans
}

func stringCharCount(text string) int {
	count := 0
	for i := 0; i < len(text); {
		if text[i] < utf8.RuneSelf {
			i++
			count++
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 || i+size > len(text) {
			size = 1
		}
		i += size
		count++
	}
	return count
}

func stringCharByteOffset(text string, index int) (int, bool) {
	if index < 0 {
		return 0, false
	}
	if index == 0 {
		return 0, true
	}
	if index <= len(text) {
		allASCII := true
		for i := 0; i < index; i++ {
			if text[i] >= utf8.RuneSelf {
				allASCII = false
				break
			}
		}
		if allASCII {
			return index, true
		}
	}
	i := 0
	n := 0
	for i < len(text) {
		if text[i] < utf8.RuneSelf {
			i++
			n++
			if n == index {
				return i, true
			}
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 || i+size > len(text) {
			size = 1
		}
		i += size
		n++
		if n == index {
			return i, true
		}
	}
	if n == index {
		return i, true
	}
	return 0, false
}

func stringCharAt(text string, index int) (charSpan, bool) {
	if index < 0 {
		index += stringCharCount(text)
	}
	start, ok := stringCharByteOffset(text, index)
	if !ok {
		return charSpan{}, false
	}
	_, size := utf8.DecodeRuneInString(text[start:])
	if size <= 0 || start+size > len(text) {
		size = 1
	}
	return charSpan{start: start, end: start + size}, true
}

func stringCharSlice(text string, start, length int) (string, bool) {
	if length < 0 {
		return "", false
	}
	if start < 0 {
		start += stringCharCount(text)
	}
	startByte, ok := stringCharByteOffset(text, start)
	if !ok {
		return "", false
	}
	endByte, ok := stringCharByteOffset(text, start+length)
	if !ok {
		endByte = len(text)
	}
	return text[startByte:endByte], true
}

func stringCharIndexToByte(text string, index int) (int, bool) {
	return stringCharByteOffset(text, index)
}

func stringByteIndexToChar(text string, offset int) int {
	count := 0
	for i := 0; i < len(text) && i < offset; {
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 || i+size > len(text) {
			size = 1
		}
		i += size
		count++
	}
	return count
}

func stringIsCharBoundary(text string, offset int) bool {
	if offset == 0 || offset == len(text) {
		return true
	}
	if offset < 0 || offset > len(text) {
		return false
	}
	for i := 0; i < len(text); {
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 || i+size > len(text) {
			size = 1
		}
		if i == offset {
			return true
		}
		if i+size > offset {
			return false
		}
		i += size
	}
	return false
}

func stringCharIndex(text, needle string, from int) (int, bool) {
	if needle == "" {
		return from, true
	}
	if from < 0 || from > len(text) {
		return 0, false
	}
	index := indexFrom(text, needle, from)
	if index < 0 {
		return 0, false
	}
	if !stringIsCharBoundary(text, index) || !stringIsCharBoundary(text, index+len(needle)) {
		return 0, false
	}
	return stringByteIndexToChar(text, index), true
}

func stringCharRindex(text, needle string, from int) (int, bool) {
	if needle == "" {
		return from, true
	}
	if from < 0 || from > len(text) {
		return 0, false
	}
	end := from + len(needle)
	if end > len(text) {
		end = len(text)
	}
	index := lastIndexFrom(text, needle, end)
	if index < 0 {
		return 0, false
	}
	if !stringIsCharBoundary(text, index) || !stringIsCharBoundary(text, index+len(needle)) {
		return 0, false
	}
	return stringByteIndexToChar(text, index), true
}

func indexFrom(text, needle string, from int) int {
	if from > len(text) {
		return -1
	}
	index := strings.Index(text[from:], needle)
	if index < 0 {
		return -1
	}
	return from + index
}

func lastIndexFrom(text, needle string, end int) int {
	if end > len(text) {
		end = len(text)
	}
	return strings.LastIndex(text[:end], needle)
}
