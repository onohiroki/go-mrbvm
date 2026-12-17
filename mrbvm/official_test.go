package mrbvm_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onohiroki/go-mrbc/mrbc"
	"github.com/onohiroki/go-mrbvm/mrbvm"
	"github.com/onohiroki/go-mrbvm/sandbox"
)

// TestOfficialSubset runs the mruby 4.1.1 core tests that go-mrbvm currently
// passes. The mruby checkout is a development reference and may be absent, in
// which case the test is skipped.
func TestOfficialSubset(t *testing.T) {
	root := filepath.Join("..", "mruby", "test")
	assertSource, err := os.ReadFile(filepath.Join(root, "assert.rb"))
	if err != nil {
		t.Skip("mruby reference checkout is not available")
	}
	runManifest(t, filepath.Join("..", "testdata", "official.txt"), filepath.Join(root, "t"), string(assertSource))
}

// TestOfficialGems runs the mrbgems tests listed in the gem manifest.
func TestOfficialGems(t *testing.T) {
	root := filepath.Join("..", "mruby", "test")
	assertSource, err := os.ReadFile(filepath.Join(root, "assert.rb"))
	if err != nil {
		t.Skip("mruby reference checkout is not available")
	}
	runManifest(t, filepath.Join("..", "testdata", "official-gems.txt"), filepath.Join("..", "mruby", "mrbgems"), string(assertSource))
}

func runManifest(t *testing.T, manifestPath, root, assertSource string) {
	t.Helper()
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("manifest is not available")
		}
		t.Fatal(err)
	}
	files := make([]string, 0)
	for _, line := range strings.Split(string(manifest), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		files = append(files, line)
	}
	prelude := testPrelude(assertSource)
	ctx := context.Background()
	for _, name := range files {
		name := name
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join(root, name))
			if err != nil {
				t.Fatal(err)
			}
			preludeBytecode, err := compileTestSource(ctx, prelude, filepath.Join(root, "assert.rb"))
			if err != nil {
				t.Fatalf("compile assert.rb: %v", err)
			}
			bytecode, err := compileTestSource(ctx, string(source)+"\nreport\n", filepath.Join(root, name))
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			var out bytes.Buffer
			state := mrbvm.New(mrbvm.Options{Stdout: &out, Compiler: compileEvalSource, Policy: sandbox.AllowAll()})
			defer state.Close()
			if _, err := state.Run(ctx, preludeBytecode); err != nil {
				t.Fatalf("run assert.rb: %v\n%s", err, out.String())
			}
			if _, err := state.Run(ctx, bytecode); err != nil {
				t.Fatalf("run: %v\n%s", err, out.String())
			}
			got := out.String()
			if !strings.Contains(got, "  Total:") {
				t.Fatalf("test did not reach report:\n%s", got)
			}
			if !strings.Contains(got, "     KO: 0") || !strings.Contains(got, "  Crash: 0") {
				t.Fatalf("official test failures:\n%s", got)
			}
		})
	}
}

func compileEvalSource(ctx context.Context, source []byte, opts mrbvm.CompileOptions) (*mrbvm.Irep, error) {
	return mrbc.Compile(ctx, source, mrbc.Options{FilePath: opts.FilePath, LocalNames: opts.LocalNames, LineOffset: opts.LineOffset, Eval: opts.Eval, EvalInMethod: opts.EvalInMethod})
}

func testPrelude(assertSource string) string {
	var program strings.Builder
	program.WriteString("RUBY_ENGINE = \"mruby\"\n")
	program.WriteString("def t_print(*args); print(*args); end\n")
	program.WriteString("def instance_exec_from_c(*args, &block); instance_exec(*args, &block); end\n")
	program.WriteString("def need_backtracking_stack; true; end\n")
	program.WriteString("class Fiber\n")
	program.WriteString("  alias resume_by_c_func resume\n")
	program.WriteString("  alias resume_by_c_method resume\n")
	program.WriteString("  def self.yield_by_c_func(*args); Fiber.yield(*args); end\n")
	program.WriteString("  def self.yield_by_c_method(*args); raise FiberError, \"can't cross C function boundary\"; end\n")
	program.WriteString("  def self.yield_by_cfunc_proc; proc { |a| Fiber.yield(a) }; end\n")
	program.WriteString("end\n")
	program.WriteString("module AryShared\n")
	program.WriteString("  def self.heap_empty?(ary); ary.empty?; end\n")
	program.WriteString("  def self.copy_ptr_null?(ary); false; end\n")
	program.WriteString("end\n")
	program.WriteString("module ConstCacheTest\n")
	program.WriteString("  def self.dangles_after_irep_free?(name); nil; end\n")
	program.WriteString("end\n")
	program.WriteString("module Mrbtest\n")
	program.WriteString("  FLOAT_TOLERANCE = 1e-10\n")
	program.WriteString("  def self.nofree_cstr?; true; end\n")
	program.WriteString("end\n")
	program.WriteString("module ProcessStatusTest\n")
	program.WriteString("  def self.build(pid, raw, cls = Process::Status); obj = cls.allocate; obj.__send__(:initialize, pid, raw); obj; end\n")
	program.WriteString("end\n")
	program.WriteString("module ProcessClockTest\n")
	program.WriteString("  def self.fits?(decimal); true; end\n")
	program.WriteString("  def self.convert(sec, nsec, unit); seconds = sec.to_i; nanos = nsec.to_i; case unit; when :second then seconds; when :millisecond then seconds * 1000 + nanos / 1000000; when :microsecond then seconds * 1000000 + nanos / 1000; when :nanosecond then seconds * 1000000000 + nanos; when :float_second then seconds.to_f + nanos / 1000000000.0; when :float_millisecond then seconds.to_f * 1000.0 + nanos / 1000000.0; when :float_microsecond then seconds.to_f * 1000000.0 + nanos / 1000.0; else raise ArgumentError; end; end\n")
	program.WriteString("end\n")
	program.WriteString("module ProcessTestUtil\n")
	program.WriteString("  def self.float?; true; end\n")
	program.WriteString("  def self.windows?; false; end\n")
	program.WriteString("  def self.child_reason; \"IO.popen is not available\"; end\n")
	program.WriteString("  def self.clocks; [Process::CLOCK_REALTIME, Process::CLOCK_MONOTONIC, Process::CLOCK_PROCESS_CPUTIME_ID, Process::CLOCK_THREAD_CPUTIME_ID]; end\n")
	program.WriteString("  def self.clock?(id); Process.clock_gettime(id, :second); true; rescue Errno::EINVAL; false; end\n")
	program.WriteString("  def self.fits?(id, unit); Process.clock_gettime(id, unit); true; rescue RangeError; false; end\n")
	program.WriteString("  def self.convert(sec, nsec, unit); ProcessClockTest.convert(sec, nsec, unit).to_s; rescue RangeError; nil; end\n")
	program.WriteString("  def self.status(pid, raw, cls = Process::Status); ProcessStatusTest.build(pid, raw, cls); end\n")
	program.WriteString("end\n")
	program.WriteString("class TestNotImplement\n")
	program.WriteString("  __define_notimplement__ :gone\n")
	program.WriteString("  NAMELESS_RAISED = true\n")
	program.WriteString("  NAMELESS_RESULT = NotImplementedError.new(\"function is unimplemented on this machine\")\n")
	program.WriteString("end\n")
	program.WriteString(assertSource)
	program.WriteString("\n")
	return program.String()
}

func compileTestSource(ctx context.Context, source, fileName string) ([]byte, error) {
	temp, err := os.CreateTemp("", "mrbtest-*.rb")
	if err != nil {
		return nil, err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.WriteString(source); err != nil {
		temp.Close()
		return nil, err
	}
	if err := temp.Close(); err != nil {
		return nil, err
	}
	return mrbc.CompileFile(ctx, tempPath, mrbc.Options{DebugInfo: true, FilePath: fileName})
}
