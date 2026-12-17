package mrbvm_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/onohiroki/go-mrbvm/mrbvm"
	"github.com/onohiroki/go-mrbvm/sandbox"
)

func TestMRuby411Features(t *testing.T) {
	source := `
p [RUBY_VERSION, MRUBY_VERSION, MRUBY_RELEASE_NO, RUBY_ENGINE_VERSION]
p [String.allocate == "", "" + String.allocate, String.allocate + ""]
p [171.chr.getbyte(0), 171.chr("UTF-8") == "«"]
s = "\xAA"
p [s.bit_get(1), s.bit_set(0).equal?(s), s.bit_get(0), s.bit_count, s.bitwise_not.unpack1("C")]
p [Complex(1, 2) / 2 == Complex(Rational(1, 2), 1),
   Complex(1, 2) ** -2 == Complex(Rational(-3, 25), Rational(-4, 25)),
   Complex(Rational(1, 2), 0).to_s]
t = Time.at(1000000000, 123456)
p [t.nsec, t.usec, Time.gm(2012, 12, 23).asctime]
p [Signal.signame(0), Signal.signame(9), Signal.list["TERM"]]
p [Process.pid > 0, Process::Tms.members]
st = Process::Status.allocate
st.__send__(:initialize, 1234, 0)
p [st.pid, st.to_i, st.exited?, st.exitstatus, st.success?, st.frozen?, st.to_s]
p [ENV.class, ENV.to_s]
`
	data := compileSource(t, "mruby411.rb", source)
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out})
	defer state.Close()
	if _, err := state.Run(context.Background(), data); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	want := `["4.1", "4.1.1", 40101, "4.1.1"]
[true, "", ""]
[171, true]
[1, true, 1, 5, 84]
[true, true, "1/2+0i"]
[123456000, 123456, "Sun Dec 23 00:00:00 2012"]
["EXIT", "KILL", 15]
[true, [:utime, :stime, :cutime, :cstime]]
[1234, 0, true, 0, true, true, "pid 1234 exit 0"]
[Object, "ENV"]
`
	if got := out.String(); got != want {
		t.Fatalf("output mismatch:\n got %q\nwant %q", got, want)
	}
}

func TestMRuby411EvalNumberedParameter(t *testing.T) {
	source := `
hoge = Object.new
def hoge.fuga(a, &b)
  b.call(a)
end
p hoge.fuga(3) { _1 + eval("_1") }
`
	data := compileSource(t, "eval_numbered_411.rb", source)
	var out bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &out, Compiler: compileEvalForTest, Policy: sandbox.AllowAll()})
	defer state.Close()
	if _, err := state.Run(context.Background(), data); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if got := out.String(); got != "6\n" {
		t.Fatalf("unexpected output %q", got)
	}
}

func TestENVCapabilityDenied(t *testing.T) {
	data := compileSource(t, "env_denied.rb", `ENV["PATH"]`)
	state := mrbvm.New(mrbvm.Options{Policy: sandbox.New()})
	defer state.Close()
	if _, err := state.Run(context.Background(), data); err == nil {
		t.Fatal("ENV access should be denied without the OS capability")
	}
}
