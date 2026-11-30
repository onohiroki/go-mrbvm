package mrbvm_test

import (
	"strings"
	"testing"

	"github.com/onohiroki/go-mrbvm/mrbvm"
)

func TestObjectSpaceCountObjects(t *testing.T) {
	source := `
h = {}
GC.start
h_after = {}
h_before = ObjectSpace.count_objects
objs = []
1000.times { objs << {} }
ObjectSpace.count_objects(h)
raise "hash delta during" unless h[:T_HASH] == h_before[:T_HASH] + 1000
objs = nil
GC.start
ObjectSpace.count_objects(h_after)
raise "hash delta after" unless h_after[:T_HASH] == h_before[:T_HASH]
raise "total invariant" unless h_after[:TOTAL] * 2 == h_after.values.reduce(:+)
p :ok
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != ":ok\n" {
		t.Fatalf("output = %q, want :ok", out)
	}
}

func TestObjectSpaceCountObjectsReusesHash(t *testing.T) {
	source := `
h = {:T_FOO => 1000}
r = ObjectSpace.count_objects(h)
raise "not same hash" unless r.equal?(h)
raise "stale key" if h.key?(:T_FOO)
raise "missing total" unless h.key?(:TOTAL)
begin
  ObjectSpace.count_objects(1)
rescue TypeError
  p :type_error
end
p :ok
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != ":type_error\n:ok\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestObjectSpaceEachObject(t *testing.T) {
	source := `
all = []
count = ObjectSpace.each_object { |obj| all << obj }
raise "count mismatch" unless count == all.length
arrays = []
array_count = ObjectSpace.each_object(Array) { |obj| arrays << obj }
raise "array count mismatch" unless array_count == arrays.length
raise "no arrays" unless arrays.length > 0
raise "arrays should be fewer" unless arrays.length < all.length
begin
  ObjectSpace.each_object
rescue ArgumentError
  p :no_block
end
p :ok
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != ":no_block\n:ok\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestObjectSpaceEachObjectFrameIsolation(t *testing.T) {
	source := `
class Witness
  def initialize
    @seen = []
  end
  def to_s
    ObjectSpace.each_object(String) { |value| @seen << value }
    "W"
  end
  def seen?(value)
    @seen.any? { |item| item.equal?(value) }
  end
end
w = Witness.new
result = [1, w].join("-")
p [result, w.seen?(result)]
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != "[\"1-W\", false]\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestGCStatLive(t *testing.T) {
	source := `
GC.start
before = GC.stat[:live]
objs = []
100.times { objs << Object.new }
after = GC.stat[:live]
raise "live did not grow" unless after > before
raise "live not positive" unless after > 0
p :ok
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != ":ok\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestObjectSpaceCountObjectsTotalMatchesLive(t *testing.T) {
	source := `
h = ObjectSpace.count_objects
raise "bad total" unless h[:TOTAL] * 2 == h.values.reduce(:+)
raise "missing free" unless h.key?(:FREE)
raise "missing fiber" unless h.key?(:T_FIBER)
p h[:TOTAL] > 0
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if out != "true\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestObjectSpaceMemsizeOf(t *testing.T) {
	source := `
p [
  ObjectSpace.memsize_of(1),
  ObjectSpace.memsize_of(:a),
  ObjectSpace.memsize_of(true),
  ObjectSpace.memsize_of("a") > 0,
  ObjectSpace.memsize_of([]) > 0,
  ObjectSpace.memsize_of(Array.new(16)) > ObjectSpace.memsize_of([]),
  ObjectSpace.memsize_of(Class.new) > 0,
  ObjectSpace.memsize_of(Proc.new { 1 }) > 0,
  ObjectSpace.memsize_of(Fiber.allocate) < ObjectSpace.memsize_of(Fiber.new {})
]
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	want := "[0, 0, 0, true, true, true, true, true, true]\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestObjectSpaceMemsizeOfAll(t *testing.T) {
	source := `
klass = Class.new do
  def initialize
    @a = "a"
    @b = "b"
  end
end
values = Array.new(10) { klass.new }
one = ObjectSpace.memsize_of(values.first)
all = ObjectSpace.memsize_of_all(klass)
p [one > 0, all == one * 10, ObjectSpace.memsize_of_all >= one]
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if want := "[true, true, true]\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestObjectSpaceMemsizeOfAllDeduplicatesBuffers(t *testing.T) {
	source := `
s = "x" * 1000
before = ObjectSpace.memsize_of_all(String)
t = s.dup
after = ObjectSpace.memsize_of_all(String)
growth = after - before
p [growth > 0, growth < ObjectSpace.memsize_of(s)]
`
	out, err := runWithOptions(t, source, mrbvm.Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if want := "[true, true]\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestObjectSpaceCountObjectsError(t *testing.T) {
	_, err := runWithOptions(t, `ObjectSpace.count_objects("x")`, mrbvm.Options{})
	if err == nil || !strings.Contains(err.Error(), "expected Hash") {
		t.Fatalf("err = %v, want TypeError", err)
	}
}
