package mrbvm_test

import (
	"bytes"
	"context"
	"fmt"

	"github.com/onohiroki/go-mrbc/mrbc"
	"github.com/onohiroki/go-mrbvm/mrbvm"
)

func ExampleState_DefineFunction() {
	ctx := context.Background()
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out})
	defer state.Close()

	state.DefineFunction("host_add", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		a, _ := mrbvm.AsInt(args[0])
		b, _ := mrbvm.AsInt(args[1])
		return mrbvm.IntValue(a + b), nil
	})

	irep, err := mrbc.Compile(ctx, []byte("puts host_add(2, 3)\n"), mrbc.Options{FilePath: "example.rb"})
	if err != nil {
		panic(err)
	}
	if _, err := state.Execute(ctx, irep); err != nil {
		panic(err)
	}
	fmt.Print(out.String())
	// Output:
	// 5
}

func ExampleState_Raise() {
	ctx := context.Background()
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out})
	defer state.Close()

	state.DefineFunction("host_check", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		if len(args) != 1 {
			return mrbvm.Nil, s.Raise(s.ArgumentErrorClass, "one argument required")
		}
		return args[0], nil
	})

	source := `
begin
  host_check
rescue ArgumentError => e
  puts e.message
end
`
	irep, err := mrbc.Compile(ctx, []byte(source), mrbc.Options{FilePath: "example.rb"})
	if err != nil {
		panic(err)
	}
	if _, err := state.Execute(ctx, irep); err != nil {
		panic(err)
	}
	fmt.Print(out.String())
	// Output:
	// one argument required
}

func ExampleArrayValues() {
	array := mrbvm.ArrayValue([]mrbvm.Value{
		mrbvm.IntValue(1),
		mrbvm.IntValue(2),
		mrbvm.IntValue(3),
	})
	values, ok := mrbvm.ArrayValues(array)
	if !ok {
		panic("not an Array")
	}
	total := int64(0)
	for _, value := range values {
		n, ok := mrbvm.AsInt(value)
		if !ok {
			panic("not an Integer")
		}
		total += n
	}
	fmt.Println(total)
	// Output:
	// 6
}
