package main

import (
	"context"
	"debug/buildinfo"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const archiveName = "app.mrbb"

type buildConfig struct {
	workdir       string
	keepWork      bool
	replace       string
	moduleVersion string
	goos          string
	goarch        string
	tags          string
	ldflags       string
	strip         bool
	noStrip       bool
	noTrimpath    bool
	withCompiler  bool
	verbose       bool
}

func (cfg *buildConfig) register(fs *flag.FlagSet) {
	fs.StringVar(&cfg.workdir, "workdir", "", "build directory (default: a temporary directory)")
	fs.BoolVar(&cfg.keepWork, "keep-work", false, "keep the temporary build directory")
	fs.StringVar(&cfg.replace, "replace", "", "replace go-mrbvm with a local module directory")
	fs.StringVar(&cfg.moduleVersion, "module-version", "", "go-mrbvm version to require (default: this tool's version)")
	fs.StringVar(&cfg.goos, "goos", "", "target operating system (GOOS)")
	fs.StringVar(&cfg.goarch, "goarch", "", "target architecture (GOARCH)")
	fs.StringVar(&cfg.tags, "tags", "", "build tags")
	fs.StringVar(&cfg.ldflags, "ldflags", "", "linker flags")
	fs.BoolVar(&cfg.strip, "strip", true, "omit the symbol table and DWARF data (default)")
	fs.BoolVar(&cfg.noStrip, "no-strip", false, "keep the symbol table and DWARF data")
	fs.BoolVar(&cfg.noTrimpath, "no-trimpath", false, "keep full file paths in the binary")
	fs.BoolVar(&cfg.withCompiler, "with-compiler", false, "link go-mrbc so the app can call eval")
	fs.BoolVar(&cfg.verbose, "verbose", false, "print the generated files and go commands")
}

func runBuild(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var packCfg packConfig
	packCfg.register(flags)
	var cfg buildConfig
	cfg.register(flags)
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if packCfg.output == "" {
		fmt.Fprintln(stderr, "gomrbpack: build requires -o")
		return 2
	}

	archive, entry, count, err := buildArchive(ctx, &packCfg, flags.Args())
	if err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}

	version := cfg.moduleVersion
	if version == "" {
		version = ownModuleVersion()
	}
	if version == "" {
		if cfg.replace == "" {
			fmt.Fprintln(stderr, "gomrbpack: cannot determine the go-mrbvm version; pass --module-version or --replace")
			return 1
		}
		version = "v0.0.0"
	}
	replaceDir := ""
	if cfg.replace != "" {
		replaceDir, err = filepath.Abs(cfg.replace)
		if err != nil {
			fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
			return 1
		}
		if _, err := os.Stat(filepath.Join(replaceDir, "go.mod")); err != nil {
			fmt.Fprintf(stderr, "gomrbpack: --replace %s: %v\n", cfg.replace, err)
			return 1
		}
	}

	output, err := filepath.Abs(packCfg.output)
	if err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}
	// Windows cannot reliably execute an extensionless file through os/exec
	// and PATH lookup, so give the target an .exe suffix.
	if targetOS(&cfg) == "windows" && filepath.Ext(output) == "" {
		output += ".exe"
	}

	dir, remove, err := buildDir(cfg.workdir)
	if err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}
	if remove {
		defer os.RemoveAll(dir)
	}

	if err := os.WriteFile(filepath.Join(dir, archiveName), archive, 0o644); err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}
	mainSource := generatedMain
	if cfg.withCompiler {
		mainSource = generatedMainWithCompiler
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSource), 0o644); err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}
	goMod := goModFile(version, replaceDir)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
		return 1
	}
	if replaceDir != "" {
		// Local builds should reuse the checkout's known sums instead of
		// asking the checksum database about modules that may not be indexed
		// yet (for example a compiler tag pushed moments ago).
		if sum, err := os.ReadFile(filepath.Join(replaceDir, "go.sum")); err == nil {
			if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o644); err != nil {
				fmt.Fprintf(stderr, "gomrbpack: %v\n", err)
				return 1
			}
		} else if !os.IsNotExist(err) {
			fmt.Fprintf(stderr, "gomrbpack: read go.sum from %s: %v\n", replaceDir, err)
			return 1
		}
	}
	if cfg.verbose {
		fmt.Fprintf(stdout, "gomrbpack: workdir %s\n", dir)
		fmt.Fprintf(stdout, "gomrbpack: entry %s (%d files)\n", entry, count)
	}

	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintln(stderr, "gomrbpack: the go command is required for build")
		return 1
	}
	env := buildEnv(&cfg)

	if cfg.verbose {
		fmt.Fprintln(stdout, "gomrbpack: go mod tidy")
	}
	if err := runGo(ctx, goBin, dir, env, stderr, stdout, cfg.verbose, "mod", "tidy"); err != nil {
		fmt.Fprintf(stderr, "gomrbpack: go mod tidy failed: %v\n", err)
		return 1
	}

	buildArgs := []string{"build", "-o", output}
	if !cfg.noTrimpath {
		buildArgs = append(buildArgs, "-trimpath")
	}
	ldflags := cfg.ldflags
	if cfg.strip && !cfg.noStrip {
		if ldflags != "" {
			ldflags += " "
		}
		ldflags += "-s -w"
	}
	if ldflags != "" {
		buildArgs = append(buildArgs, "-ldflags", ldflags)
	}
	if cfg.tags != "" {
		buildArgs = append(buildArgs, "-tags", cfg.tags)
	}
	buildArgs = append(buildArgs, ".")

	if cfg.verbose {
		fmt.Fprintf(stdout, "gomrbpack: go %s\n", strings.Join(buildArgs, " "))
	}
	if err := runGo(ctx, goBin, dir, env, stderr, stdout, cfg.verbose, buildArgs...); err != nil {
		fmt.Fprintf(stderr, "gomrbpack: go build failed: %v\n", err)
		return 1
	}

	if !packCfg.quiet {
		fmt.Fprintf(stdout, "gomrbpack: wrote %s (entry %s, %d files)\n", output, entry, count)
	}
	return 0
}

func buildDir(requested string) (string, bool, error) {
	if requested != "" {
		abs, err := filepath.Abs(requested)
		if err != nil {
			return "", false, err
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return "", false, err
		}
		return abs, false, nil
	}
	dir, err := os.MkdirTemp("", "gomrbpack-build-*")
	if err != nil {
		return "", false, err
	}
	return dir, true, nil
}

func targetOS(cfg *buildConfig) string {
	if cfg.goos != "" {
		return cfg.goos
	}
	return runtime.GOOS
}

func buildEnv(cfg *buildConfig) []string {
	env := os.Environ()
	if cfg.goos != "" {
		env = append(env, "GOOS="+cfg.goos)
	}
	if cfg.goarch != "" {
		env = append(env, "GOARCH="+cfg.goarch)
	}
	return env
}

func runGo(ctx context.Context, goBin, dir string, env []string, stderr, verboseOut io.Writer, verbose bool, args ...string) error {
	cmd := exec.CommandContext(ctx, goBin, args...)
	cmd.Dir = dir
	cmd.Env = env
	if verbose {
		cmd.Stdout = verboseOut
		cmd.Stderr = verboseOut
	} else {
		cmd.Stderr = stderr
	}
	return cmd.Run()
}

func goModFile(version, replaceDir string) string {
	var b strings.Builder
	b.WriteString("module gomrbpack.app\n\n")
	b.WriteString("go " + goLanguageVersion() + "\n\n")
	b.WriteString("require github.com/onohiroki/go-mrbvm " + version + "\n")
	if replaceDir != "" {
		b.WriteString("\nreplace github.com/onohiroki/go-mrbvm => " + filepath.ToSlash(replaceDir) + "\n")
		// Go ignores replace directives in a replaced module's go.mod, so carry
		// over a local go-mrbc replace for coordinated development builds.
		if mrbcDir := localReplacePath(replaceDir, "github.com/onohiroki/go-mrbc"); mrbcDir != "" {
			b.WriteString("\nreplace github.com/onohiroki/go-mrbc => " + filepath.ToSlash(mrbcDir) + "\n")
		}
	}
	return b.String()
}

// localReplacePath returns the absolute local path of a replace directive in
// moduleDir/go.mod when it targets module and uses a directory replacement.
func localReplacePath(moduleDir, module string) string {
	data, err := os.ReadFile(filepath.Join(moduleDir, "go.mod"))
	if err != nil {
		return ""
	}
	inBlock := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if index := strings.Index(line, "//"); index >= 0 {
			line = strings.TrimSpace(line[:index])
		}
		if line == "" {
			continue
		}
		if line == "replace (" || strings.HasPrefix(line, "replace (") {
			inBlock = true
			continue
		}
		if inBlock && line == ")" {
			inBlock = false
			continue
		}
		var entry string
		switch {
		case strings.HasPrefix(line, "replace "):
			entry = strings.TrimSpace(strings.TrimPrefix(line, "replace "))
		case inBlock:
			entry = line
		default:
			continue
		}
		arrow := strings.Index(entry, "=>")
		if arrow < 0 {
			continue
		}
		left := strings.Fields(strings.TrimSpace(entry[:arrow]))
		if len(left) == 0 || left[0] != module {
			continue
		}
		right := strings.TrimSpace(entry[arrow+2:])
		if right == "" || strings.ContainsAny(right, " \t") {
			continue
		}
		path := right
		if !filepath.IsAbs(path) {
			path = filepath.Join(moduleDir, path)
		}
		if abs, err := filepath.Abs(path); err == nil {
			return abs
		}
		return path
	}
	return ""
}

func goLanguageVersion() string {
	version := strings.TrimPrefix(runtime.Version(), "go")
	parts := strings.Split(version, ".")
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return version
}

// ownModuleVersion reports the go-mrbvm version this tool was built from, or
// an empty string for a development build.
func ownModuleVersion() string {
	info, err := buildinfo.ReadFile(os.Args[0])
	if err != nil {
		return ""
	}
	version := info.Main.Version
	if version == "" || version == "(devel)" {
		return ""
	}
	return version
}

const generatedMain = `// Code generated by gomrbpack. DO NOT EDIT.
package main

import (
	"context"
	_ "embed"
	"os"

	"github.com/onohiroki/go-mrbvm/bundle"
)

//go:embed app.mrbb
var archive []byte

func main() {
	os.Exit(bundle.Run(context.Background(), archive, os.Args, os.Stdin, os.Stdout, os.Stderr, bundle.Options{}))
}
`

const generatedMainWithCompiler = `// Code generated by gomrbpack. DO NOT EDIT.
package main

import (
	"context"
	_ "embed"
	"os"

	"github.com/onohiroki/go-mrbc/mrbc"
	"github.com/onohiroki/go-mrbvm/bundle"
	"github.com/onohiroki/go-mrbvm/mrbvm"
	"github.com/onohiroki/go-mrbvm/sandbox"
)

//go:embed app.mrbb
var archive []byte

func compile(ctx context.Context, source []byte, opts mrbvm.CompileOptions) (*mrbvm.Irep, error) {
	return mrbc.Compile(ctx, source, mrbc.Options{
		FilePath:     opts.FilePath,
		LocalNames:   opts.LocalNames,
		LineOffset:   opts.LineOffset,
		Eval:         opts.Eval,
		EvalInMethod: opts.EvalInMethod,
	})
}

func main() {
	policy := sandbox.New().Permit(sandbox.Require, sandbox.Load, sandbox.Eval)
	os.Exit(bundle.Run(context.Background(), archive, os.Args, os.Stdin, os.Stdout, os.Stderr, bundle.Options{
		Compiler: compile,
		Policy:   policy,
	}))
}
`
