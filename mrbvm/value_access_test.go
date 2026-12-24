package mrbvm_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/onohiroki/go-mrbc/mrbc"
	"github.com/onohiroki/go-mrbvm/mrbvm"
)

func TestArrayAndHashValueAccess(t *testing.T) {
	ctx := context.Background()
	state := mrbvm.New(mrbvm.Options{Stdout: &bytes.Buffer{}})
	defer state.Close()

	var tree mrbvm.Value
	state.DefineFunction("put_tree", func(ctx context.Context, s *mrbvm.State, self mrbvm.Value, args []mrbvm.Value, block mrbvm.Value) (mrbvm.Value, error) {
		var err error
		tree, err = s.NewHash(ctx, []mrbvm.HashEntry{
			{Key: mrbvm.StringValue("a"), Value: mrbvm.ArrayValue([]mrbvm.Value{mrbvm.IntValue(1), mrbvm.IntValue(2)})},
			{Key: mrbvm.StringValue("b"), Value: mrbvm.StringValue("x")},
		})
		return mrbvm.Nil, err
	})
	irep, err := mrbc.Compile(ctx, []byte("put_tree\n"), mrbc.Options{FilePath: "tree.rb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.Execute(ctx, irep); err != nil {
		t.Fatal(err)
	}

	entries, ok := mrbvm.HashEntries(tree)
	if !ok || len(entries) != 2 {
		t.Fatalf("HashEntries = %#v, %v", entries, ok)
	}
	if entries[0].Key.String() != "a" || entries[1].Key.String() != "b" {
		t.Fatalf("entry order = %#v", entries)
	}
	items, ok := mrbvm.ArrayValues(entries[0].Value)
	if !ok || len(items) != 2 || items[0].Int() != 1 || items[1].Int() != 2 {
		t.Fatalf("ArrayValues = %#v, %v", items, ok)
	}
	if _, ok := mrbvm.ArrayValues(mrbvm.StringValue("x")); ok {
		t.Fatal("String reported as Array")
	}

	irep2, err := mrbc.Compile(ctx, []byte("def rb_hash; {z: 3, a: [4, 5]}; end\n"), mrbc.Options{FilePath: "rb_hash.rb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.Execute(ctx, irep2); err != nil {
		t.Fatal(err)
	}
	result, err := state.Send(ctx, state.TopSelf, "rb_hash")
	if err != nil {
		t.Fatal(err)
	}
	entries, ok = mrbvm.HashEntries(result)
	if !ok || len(entries) != 2 || entries[0].Key.String() != "z" {
		t.Fatalf("Ruby hash entries = %#v, %v", entries, ok)
	}
	seen := 0
	if !mrbvm.EachHashEntry(result, func(key, value mrbvm.Value) bool {
		if seen == 0 && key.String() != "z" {
			t.Fatalf("first walked key = %q, want z", key.String())
		}
		seen++
		return true
	}) || seen != 2 {
		t.Fatalf("EachHashEntry seen = %d", seen)
	}
	items, ok = mrbvm.ArrayValues(entries[1].Value)
	if !ok || len(items) != 2 || items[1].Int() != 5 {
		t.Fatalf("Ruby array values = %#v, %v", items, ok)
	}
	dup, err := state.NewHash(ctx, []mrbvm.HashEntry{
		{Key: mrbvm.StringValue("a"), Value: mrbvm.IntValue(1)},
		{Key: mrbvm.StringValue("b"), Value: mrbvm.IntValue(2)},
		{Key: mrbvm.StringValue("a"), Value: mrbvm.IntValue(3)},
		{Key: mrbvm.IntValue(1), Value: mrbvm.StringValue("int")},
		{Key: mrbvm.FloatValue(1.0), Value: mrbvm.StringValue("float")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := state.Send(ctx, dup, "length"); err != nil {
		t.Fatal(err)
	} else if n, ok := mrbvm.AsInt(got); !ok || n != 4 {
		t.Fatalf("hash length = %d, want 4", n)
	}
	if got, err := state.Send(ctx, dup, "[]", mrbvm.StringValue("a")); err != nil {
		t.Fatal(err)
	} else if n, ok := mrbvm.AsInt(got); !ok || n != 3 {
		t.Fatalf("hash[a] = %d, want 3", n)
	}
	if got, err := state.Send(ctx, dup, "keys"); err != nil {
		t.Fatal(err)
	} else if items, ok := mrbvm.ArrayValues(got); !ok || len(items) != 4 || items[0].String() != "a" || items[1].String() != "b" {
		t.Fatalf("hash keys = %v", items)
	}

}
