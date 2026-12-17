package mrbvm_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/onohiroki/go-mrbvm/mrbvm"
)

func runRandomSource(t *testing.T, source string, deterministic bool) string {
	t.Helper()
	data := compileSource(t, "random_case.rb", source)
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out, Deterministic: deterministic})
	if _, err := state.Run(context.Background(), data); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestRandomMatchesMRuby(t *testing.T) {
	source := `
p [Random.new(123).rand, Random.new(123).rand(10), Random.new(123).rand(1..6)]
r = Random.new(10)
p [r.bytes(8).bytesize, r.bytes(8) != r.bytes(8)]
`
	want := "[0.9495233586058021, 2, 4]\n[8, true]\n"
	if got := runRandomSource(t, source, false); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestSrandIsReproducible(t *testing.T) {
	source := `
srand(123)
a = [rand, rand(100), rand(1..6)]
srand(123)
b = [rand, rand(100), rand(1..6)]
srand(124)
c = [rand, rand(100), rand(1..6)]
p [a == b, a == c]
`
	if got, want := runRandomSource(t, source, false), "[true, false]\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestRandomBytesHonorsStringLimit(t *testing.T) {
	_, err := runWithOptions(t, `Random.bytes(10)`, mrbvm.Options{MaxStringSize: 5})
	if err == nil || !strings.Contains(err.Error(), "string size limit") {
		t.Fatalf("err = %v, want string size limit", err)
	}
}

func TestDeterministicRandomSequence(t *testing.T) {
	source := `p [rand, rand(100), rand(1..6), Random.new(42).rand(1000)]`
	first := runRandomSource(t, source, true)
	second := runRandomSource(t, source, true)
	if first != second {
		t.Fatalf("deterministic outputs differ:\nfirst  %q\nsecond %q", first, second)
	}
}
