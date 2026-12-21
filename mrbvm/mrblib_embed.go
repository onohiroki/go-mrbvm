package mrbvm

import "sync"

import _ "embed"

// mrblibBytecode is a precompiled subset of mruby 4.1.1's mrblib:
// 10error.rb, compar.rb, enum.rb, array.rb, hash.rb, string.rb, and
// range.rb. Regenerate it with go-mrbc when the source subset changes.
// The sources are MIT-licensed; see NOTICE.
//
//go:embed mrblib.mrb
var mrblibBytecode []byte

//go:embed enum_chain.mrb
var enumChainBytecode []byte

//go:embed enum_lazy.mrb
var enumLazyBytecode []byte

//go:embed numeric_ext.mrb
var numericExtBytecode []byte

var (
	extensionIrepOnce sync.Once
	extensionIrepList []*Irep
	extensionIrepErr  error
	mrblibIrepOnce    sync.Once
	mrblibIrepValue   *Irep
	mrblibIrepErr     error
)

// extensionIreps decodes the embedded extension bytecode once per process.
// The decoded ireps are read-only and can be executed by any state.
func extensionIreps() ([]*Irep, error) {
	extensionIrepOnce.Do(func() {
		for _, data := range [][]byte{enumChainBytecode, enumLazyBytecode, numericExtBytecode} {
			irep, err := DecodeBytecode(data)
			if err != nil {
				extensionIrepErr = err
				return
			}
			extensionIrepList = append(extensionIrepList, irep)
		}
	})
	return extensionIrepList, extensionIrepErr
}

func mrblibIrep() (*Irep, error) {
	mrblibIrepOnce.Do(func() {
		mrblibIrepValue, mrblibIrepErr = DecodeBytecode(mrblibBytecode)
	})
	return mrblibIrepValue, mrblibIrepErr
}
