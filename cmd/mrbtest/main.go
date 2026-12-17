// Command mrbtest runs mruby's official test files with assert.rb on go-mrbvm.
//
// Each file is concatenated with mruby/test/assert.rb and compiled with
// go-mrbc. The command prints the assertion log and a summary, then exits
// non-zero if any test crashed or reported a failure.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onohiroki/go-mrbc/mrbc"
	"github.com/onohiroki/go-mrbvm/mrbvm"
	"github.com/onohiroki/go-mrbvm/sandbox"
)

func main() {
	verbose := flag.Bool("v", false, "show every assertion label")
	stress := flag.Bool("stress", false, "run stress tests")
	assertPath := flag.String("assert", filepath.Join("mruby", "test", "assert.rb"), "path to assert.rb")
	manifest := flag.String("manifest", "", "file listing test names under mruby/test/t")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: mrbtest [-v] [-stress] [-manifest file] test.rb...")
		flag.PrintDefaults()
	}
	flag.Parse()
	files := append([]string(nil), flag.Args()...)
	if *manifest != "" {
		listed, err := readManifest(*manifest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mrbtest: %v\n", err)
			os.Exit(2)
		}
		for _, name := range listed {
			if strings.Contains(name, "/") {
				files = append(files, filepath.Join("mruby", "mrbgems", name))
			} else {
				files = append(files, filepath.Join("mruby", "test", "t", name))
			}
		}
	}
	if len(files) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	assertSource, err := os.ReadFile(*assertPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mrbtest: read %s: %v\n", *assertPath, err)
		os.Exit(2)
	}

	ctx := context.Background()
	failures := 0
	for _, path := range files {
		if err := runFile(ctx, path, string(assertSource), *verbose, *stress); err != nil {
			failures++
			fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", path, err)
		}
	}
	if failures > 0 {
		fmt.Fprintf(os.Stderr, "%d file(s) failed\n", failures)
		os.Exit(1)
	}
}

func readManifest(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		files = append(files, line)
	}
	return files, nil
}

func compileSource(ctx context.Context, source, fileName string) ([]byte, error) {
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

func compileEvalSource(ctx context.Context, source []byte, opts mrbvm.CompileOptions) (*mrbvm.Irep, error) {
	return mrbc.Compile(ctx, source, mrbc.Options{FilePath: opts.FilePath, LocalNames: opts.LocalNames, LineOffset: opts.LineOffset, Eval: opts.Eval, EvalInMethod: opts.EvalInMethod})
}

func runFile(ctx context.Context, path, assertSource string, verbose, stress bool) error {
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var prelude strings.Builder
	prelude.WriteString("RUBY_ENGINE = \"mruby\"\n")
	prelude.WriteString("def t_print(*args); print(*args); end\n")
	prelude.WriteString("def instance_exec_from_c(*args, &block); instance_exec(*args, &block); end\n")
	prelude.WriteString("def need_backtracking_stack; true; end\n")
	prelude.WriteString("class Fiber\n")
	prelude.WriteString("  alias resume_by_c_func resume\n")
	prelude.WriteString("  alias resume_by_c_method resume\n")
	prelude.WriteString("  def self.yield_by_c_func(*args); Fiber.yield(*args); end\n")
	prelude.WriteString("  def self.yield_by_c_method(*args); raise FiberError, \"can't cross C function boundary\"; end\n")
	prelude.WriteString("  def self.yield_by_cfunc_proc; proc { |a| Fiber.yield(a) }; end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("module AryShared\n")
	prelude.WriteString("  def self.heap_empty?(ary); ary.empty?; end\n")
	prelude.WriteString("  def self.copy_ptr_null?(ary); false; end\n")
	prelude.WriteString("end\n")
	// The official runner links the mruby-test C gem, which provides these
	// test-support constants. Per-file runs need the same names to exist.
	prelude.WriteString("module ConstCacheTest\n")
	prelude.WriteString("  def self.dangles_after_irep_free?(name); nil; end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("module Mrbtest\n")
	prelude.WriteString("  FLOAT_TOLERANCE = 1e-10\n")
	prelude.WriteString("  def self.nofree_cstr?; true; end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("module ProcessStatusTest\n")
	prelude.WriteString("  def self.build(pid, raw, cls = Process::Status); obj = cls.allocate; obj.__send__(:initialize, pid, raw); obj; end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("module ProcessClockTest\n")
	prelude.WriteString("  def self.fits?(decimal); true; end\n")
	prelude.WriteString("  def self.convert(sec, nsec, unit); seconds = sec.to_i; nanos = nsec.to_i; case unit; when :second then seconds; when :millisecond then seconds * 1000 + nanos / 1000000; when :microsecond then seconds * 1000000 + nanos / 1000; when :nanosecond then seconds * 1000000000 + nanos; when :float_second then seconds.to_f + nanos / 1000000000.0; when :float_millisecond then seconds.to_f * 1000.0 + nanos / 1000000.0; when :float_microsecond then seconds.to_f * 1000000.0 + nanos / 1000.0; else raise ArgumentError; end; end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("module ProcessTestUtil\n")
	prelude.WriteString("  def self.float?; true; end\n")
	prelude.WriteString("  def self.windows?; false; end\n")
	prelude.WriteString("  def self.child_reason; \"IO.popen is not available\"; end\n")
	prelude.WriteString("  def self.clocks; [Process::CLOCK_REALTIME, Process::CLOCK_MONOTONIC, Process::CLOCK_PROCESS_CPUTIME_ID, Process::CLOCK_THREAD_CPUTIME_ID]; end\n")
	prelude.WriteString("  def self.clock?(id); Process.clock_gettime(id, :second); true; rescue Errno::EINVAL; false; end\n")
	prelude.WriteString("  def self.fits?(id, unit); Process.clock_gettime(id, unit); true; rescue RangeError; false; end\n")
	prelude.WriteString("  def self.convert(sec, nsec, unit); ProcessClockTest.convert(sec, nsec, unit).to_s; rescue RangeError; nil; end\n")
	prelude.WriteString("  def self.status(pid, raw, cls = Process::Status); ProcessStatusTest.build(pid, raw, cls); end\n")
	prelude.WriteString("end\n")
	prelude.WriteString("class TestNotImplement\n")
	prelude.WriteString("  __define_notimplement__ :gone\n")
	prelude.WriteString("  NAMELESS_RAISED = true\n")
	prelude.WriteString("  NAMELESS_RESULT = NotImplementedError.new(\"function is unimplemented on this machine\")\n")
	prelude.WriteString("end\n")
	prelude.WriteString(assertSource)
	prelude.WriteString("\n")

	var program strings.Builder
	if verbose {
		program.WriteString("$mrbtest_verbose = true\n")
	}
	if stress {
		program.WriteString("$mrbtest_stress = true\n")
	}
	program.Write(source)
	program.WriteString("\nreport\n")

	preludeBytecode, err := compileSource(ctx, prelude.String(), path)
	if err != nil {
		return fmt.Errorf("compile assert.rb: %w", err)
	}
	bytecode, err := compileSource(ctx, program.String(), path)
	if err != nil {
		return fmt.Errorf("compile: %w", err)
	}

	var output bytes.Buffer
	state := mrbvm.New(mrbvm.Options{Stdout: &output, Stderr: &output, Compiler: compileEvalSource, Policy: sandbox.AllowAll()})
	defer state.Close()
	if _, err := state.Run(ctx, preludeBytecode); err != nil {
		return err
	}
	if _, err := state.Run(ctx, bytecode); err != nil {
		fmt.Print(output.String())
		return err
	}
	fmt.Print(output.String())
	text := output.String()
	if !strings.Contains(text, "  Total:") {
		return fmt.Errorf("test did not reach report")
	}
	if !strings.Contains(text, "     KO: 0") || !strings.Contains(text, "  Crash: 0") {
		return fmt.Errorf("assertion failures")
	}
	return nil
}
