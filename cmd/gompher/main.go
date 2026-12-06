package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/gomphermp/gomphermp/internal/printer"
)

const version = "0.2.0"

// helpText is the top-level --help output.
const helpText = `GompherMP - OpenMP-like structured parallelism for Go

GompherMP is a source-to-source transpiler. It reads Go files annotated with
//gompher directives, rewrites them to call the gomphermp runtime, and hands the
result to the standard Go toolchain through a go -overlay file. The user's
source tree is never modified.

Usage:
  gompher build     [gompher flags] [go build flags] [packages/files]
  gompher run       [gompher flags] [go run flags] [packages/files] [-- args...]
  gompher test      [gompher flags] [go test flags] [packages]
  gompher check     [flags] [packages/files]
  gompher transpile [gompher flags] <file-or-dir>
  gompher --version | -v
  gompher --help | -h

Targets may be .go files, package directories, or recursive patterns such as
./... . With no target, "." is used.

Gompher flags (accepted by every subcommand unless noted):
  -o, --output <path>   build: output binary path (default ./<name> for one file)
                        transpile: output file, or output directory
  -v, --verbose         print pipeline information to stderr
                        (for "test", use --gompher-verbose; -v is forwarded
                        to go test)
      --gompher-verbose print pipeline information (all subcommands, including test)
  -k, --keep-temp       keep the temporary overlay directory and print its path
  -h, --help            show this help

check flags:
      --strict          exit 1 if any warning is found (errors always exit 1)
      --json            emit diagnostics as a JSON array on stdout

check statically analyzes directives without building. It reports validation
errors (GOMPHER001), unsynchronized shared writes (GOMPHER101) and suspicious
constructs (GOMPHER102), and never modifies the source tree.

All other flags are forwarded verbatim to the corresponding go command, in any
order relative to the positional targets. Examples:
  gompher build -race ./examples/parallel_for
  gompher build benchmarks/matmul/main.go -o /tmp/bench_matmul
  gompher test -race ./...
  gompher run examples/parallel_hello -- arg1 arg2
  gompher transpile examples/parallel_for/main.go
  gompher transpile ./examples -o /tmp/transpiled

The gompher tool never creates files inside the target source tree: generated
Go files and overlay.json live in a temporary directory that is removed when
the command finishes (unless -k is given).
`

// buildHelpText is the subcommand help for build.
const buildHelpText = `Usage: gompher build [gompher flags] [go build flags] [packages/files]

Transpiles every //gompher directive reachable from the targets, writes the
generated files into a temporary overlay directory, and runs:

  go build -overlay <tmp>/overlay.json [flags] [targets]

Gompher flags:
  -o, --output <path>   output binary path (default ./<name> for one .go file)
  -v, --verbose         print pipeline information to stderr
  -k, --keep-temp       keep the temporary overlay directory
  -h, --help            show this help

All other flags (-race, -tags, -ldflags, -gcflags, ...) are forwarded to
go build. Targets may be .go files, directories, or ./... patterns.
`

// runHelpText is the subcommand help for run.
const runHelpText = `Usage: gompher run [gompher flags] [go run flags] [packages/files] [-- args...]

Transpiles the targets through a temporary -overlay directory, then runs:

  go run -overlay <tmp>/overlay.json [flags] [targets] [-- args...]

Everything after "--" is passed to the program as its arguments.

Gompher flags:
  -v, --verbose         print pipeline information to stderr
  -k, --keep-temp       keep the temporary overlay directory
  -h, --help            show this help

All other flags (-race, -tags, -exec, ...) are forwarded to go run.
`

// testHelpText is the subcommand help for test.
const testHelpText = `Usage: gompher test [gompher flags] [go test flags] [packages]

Transpiles the targets (including *_test.go files) through a temporary
-overlay directory, then runs:

  go test -overlay <tmp>/overlay.json [flags] [targets]

Gompher flags:
      --gompher-verbose print pipeline information to stderr
  -k, --keep-temp       keep the temporary overlay directory
  -h, --help            show this help

Because go test has its own -v flag, gompher's verbose output uses
--gompher-verbose for this subcommand; -v is forwarded to go test unchanged.
All other flags (-race, -run, -bench, -count, -timeout, ...) are forwarded.
`

// transpileHelpText is the subcommand help for transpile.
const transpileHelpText = `Usage: gompher transpile [gompher flags] <file-or-dir>

Prints the transpiled Go source of one file to stdout. With -o, writes the
transpiled output to a file (for a single file) or into a directory (for a
file or a directory tree), mirroring the relative paths below the target.

Gompher flags:
  -o, --output <path>   output file or directory
  -v, --verbose         print pipeline information to stderr
  -k, --keep-temp       accepted for symmetry (no temp directory is used)
  -h, --help            show this help
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is the testable entry point. It returns the process exit code and writes
// user-facing output to the supplied writers.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, helpText)
		return 1
	}

	switch args[0] {
	case "-h", "--help", "-help", "help":
		fmt.Fprint(stdout, helpText)
		return 0
	case "-v", "--version", "-version", "version":
		fmt.Fprintln(stdout, "gompher version", version)
		return 0
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "build":
		return runGoCommand(sub, rest, stdin, stdout, stderr, false)
	case "run":
		return runGoCommand(sub, rest, stdin, stdout, stderr, false)
	case "test":
		return runGoCommand(sub, rest, stdin, stdout, stderr, true)
	case "check":
		return runCheck(rest, stdout, stderr)
	case "transpile":
		return runTranspile(rest, stdout, stderr)
	}

	fmt.Fprintf(stderr, "gompher: unknown subcommand %q\n\n", sub)
	fmt.Fprint(stderr, helpText)
	return 1
}

// runGoCommand implements build, run and test: discover targets, transpile the
// packages that need it, write the overlay, and exec the go toolchain.
func runGoCommand(sub string, args []string, stdin io.Reader, stdout, stderr io.Writer, isTest bool) int {
	opt, err := parseArgs(sub, args, isTest)
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: %v\n", sub, err)
		return 1
	}
	if opt.help {
		switch sub {
		case "build":
			fmt.Fprint(stdout, buildHelpText)
		case "run":
			fmt.Fprint(stdout, runHelpText)
		case "test":
			fmt.Fprint(stdout, testHelpText)
		}
		return 0
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: cannot determine working directory: %v\n", sub, err)
		return 1
	}

	positionals := opt.positionals
	if len(positionals) == 0 {
		positionals = []string{"."}
	}

	if sub == "run" && len(opt.passThrough) == 0 {
		// `go run` treats the leading run of existing paths as build targets and
		// everything after it as program arguments. When the first argument is
		// not on disk it is an import path and the only target.
		positionals, opt.passThrough = splitRunTargets(positionals, cwd)
		if len(positionals) == 0 {
			positionals = []string{"."}
		}
	}

	if len(opt.passThrough) > 0 && sub != "run" {
		positionals = append(positionals, opt.passThrough...)
	}

	disc, err := discover(positionals, cwd)
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: %v\n", sub, err)
		return 1
	}

	log := &logger{w: stderr, on: opt.verbose, prefix: "gompher " + sub}

	tmpDir, err := os.MkdirTemp("", "gompher-overlay-*")
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: cannot create temp dir: %v\n", sub, err)
		return 1
	}
	if opt.keepTemp {
		fmt.Fprintf(stderr, "gompher %s: keeping temp dir %s\n", sub, tmpDir)
	} else {
		defer os.RemoveAll(tmpDir)
	}

	log.printf("working directory: %s\n", cwd)
	log.printf("targets: %v\n", positionals)
	if len(disc.packages) > 0 {
		log.printf("discovered %d package dir(s)\n", len(disc.packages))
	}

	entries, directives, err := buildOverlay(disc.packages, tmpDir, isTest, log)
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: %v\n", sub, err)
		return 1
	}
	log.printf("transpiled %d file(s), %d directive(s)\n", len(entries), directives)
	if len(entries) == 0 {
		log.printf("no //gompher directives found; overlay is empty\n")
	}

	overlayPath, err := writeOverlay(tmpDir, entries)
	if err != nil {
		fmt.Fprintf(stderr, "gompher %s: %v\n", sub, err)
		return 1
	}
	log.printf("overlay: %s\n", overlayPath)

	cmdDir, forwarded := resolveCommand(sub, cwd, disc, hasChangeDir(opt.goFlags))

	// -C must be the first flag after the subcommand, so emit it before
	// -overlay and the remaining forwarded flags.
	changeDir, restFlags := splitChangeDir(opt.goFlags)

	goArgs := []string{sub}
	goArgs = append(goArgs, changeDir...)
	goArgs = append(goArgs, "-overlay", overlayPath)
	goArgs = append(goArgs, restFlags...)

	if sub == "build" {
		if out, ok := buildOutputPath(opt.output, cwd, disc.singleGoFile, hasChangeDir(opt.goFlags)); ok {
			goArgs = append(goArgs, "-o", out)
			log.printf("output binary: %s\n", out)
		}
	}

	goArgs = append(goArgs, forwarded...)
	if sub == "run" {
		// go run stops parsing flags at its first target, so program arguments
		// can follow directly, exactly as they do for the go command.
		goArgs = append(goArgs, opt.passThrough...)
	}

	log.printf("running: go %s\n", strings.Join(goArgs, " "))

	// Compiler diagnostics name the generated overlay files. Rewrite those
	// paths back to the user's real sources so errors always point at the file
	// they wrote.
	remap := newRemapWriter(stderr, entries, cmdDir)

	cmd := exec.Command("go", goArgs...)
	cmd.Dir = cmdDir
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = remap
	cmd.Env = os.Environ()

	err = cmd.Run()
	if ferr := remap.Flush(); ferr != nil {
		fmt.Fprintf(stderr, "gompher %s: %v\n", sub, ferr)
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "gompher %s: cannot run go: %v\n", sub, err)
		return 1
	}
	return 0
}

// splitRunTargets mirrors `go run` target discovery for the run subcommand.
// Starting with .go files, it consumes the whole run of them; otherwise it
// consumes exactly one package argument. Everything after that belongs to the
// program.
func splitRunTargets(args []string, cwd string) (targets, programArgs []string) {
	if len(args) == 0 {
		return nil, nil
	}
	if !strings.HasSuffix(args[0], ".go") {
		return args[:1], args[1:]
	}

	i := 0
	for i < len(args) && strings.HasSuffix(args[i], ".go") && targetExists(args[i], cwd) {
		i++
	}
	if i == 0 {
		i = 1
	}
	return args[:i], args[i:]
}

// targetExists reports whether arg names an existing path or a recursive
// pattern rooted at an existing directory.
func targetExists(arg, cwd string) bool {
	if arg == "" || arg == "-" || arg == "--" {
		return false
	}
	p := arg
	if strings.HasSuffix(p, "...") {
		p = strings.TrimSuffix(p, "...")
		p = strings.TrimRight(p, `/\`)
		if p == "" {
			p = "."
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	_, err := os.Stat(p)
	return err == nil
}

// buildOutputPath resolves the -o value for build. The path is always anchored
// at the caller's working directory, never at the module directory the go
// command is executed from. When the caller forwards -C, the go command
// resolves relative outputs against that directory instead, so the value is
// passed through untouched.
func buildOutputPath(output, cwd, singleGoFile string, changeDir bool) (string, bool) {
	if output != "" {
		if filepath.IsAbs(output) || changeDir {
			return output, true
		}
		return filepath.Join(cwd, output), true
	}
	if singleGoFile == "" {
		// Let go build choose the output name for a package target.
		return "", false
	}
	base := strings.TrimSuffix(filepath.Base(singleGoFile), ".go")
	if base == "" || base == "." {
		base = "gompher-out"
	}
	if runtime.GOOS == "windows" {
		base += ".exe"
	}
	return filepath.Join(cwd, base), true
}

// splitChangeDir separates a leading -C (with its value) from the other go
// flags. The go command requires -C to be its first flag.
func splitChangeDir(goFlags []string) (changeDir, rest []string) {
	for i := 0; i < len(goFlags); i++ {
		f := goFlags[i]
		switch {
		case f == "-C":
			changeDir = append(changeDir, f)
			if i+1 < len(goFlags) {
				changeDir = append(changeDir, goFlags[i+1])
				i++
			}
		case strings.HasPrefix(f, "-C="):
			changeDir = append(changeDir, f)
		default:
			rest = append(rest, f)
		}
	}
	return changeDir, rest
}

// hasChangeDir reports whether the forwarded go flags contain -C, which makes
// the go command resolve every relative path against another directory. In that
// case gompher forwards absolute targets and leaves the working directory alone.
func hasChangeDir(goFlags []string) bool {
	for _, f := range goFlags {
		if f == "-C" || strings.HasPrefix(f, "-C=") {
			return true
		}
	}
	return false
}

// resolveCommand picks the directory the go command runs in and rewrites the
// positional targets relative to it. If the targets live in another module, go
// must run from that module's root; otherwise the caller's cwd is preserved.
func resolveCommand(sub string, cwd string, disc *discovery, absolute bool) (string, []string) {
	cmdDir := cwd

	if anchor := disc.anchor(); anchor != "" && !absolute {
		targetRoot := findModuleRoot(anchor)
		cwdRoot := findModuleRoot(cwd)
		if targetRoot != "" && targetRoot != cwdRoot {
			cmdDir = targetRoot
		}
	}

	forwarded := make([]string, 0, len(disc.positions))
	seen := make(map[string]bool)
	for _, p := range disc.positions {
		local := p.local
		if local == "" {
			local = p.arg
		}

		// A named .go file in a multi-file package is compiled as its whole
		// package: `go build file.go` alone would drop the sibling files.
		if p.local != "" && !p.pattern && strings.HasSuffix(local, ".go") && packageFileCount(filepath.Dir(local), sub == "test") > 1 {
			local = filepath.Dir(local)
		}

		var arg string
		switch {
		case p.local == "":
			arg = local
		case absolute:
			arg = local
		default:
			arg = forwardArg(cmdDir, local)
		}

		if p.pattern {
			if arg == "." {
				arg = "./..."
			} else {
				arg = strings.TrimSuffix(arg, "/") + "/..."
			}
		}

		// Several named files in one package collapse to the same directory
		// target; forward it once.
		if seen[arg] {
			continue
		}
		seen[arg] = true
		forwarded = append(forwarded, arg)
	}
	return cmdDir, forwarded
}

// forwardArg renders local as a path for a go command running in dir, keeping
// it relative whenever possible. Relative directory paths need an explicit
// "./" or "../" prefix so the go command reads them as paths rather than as
// import paths.
func forwardArg(dir, local string) string {
	rel, err := filepath.Rel(dir, local)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if rel == "." {
			return "."
		}
		if !strings.HasPrefix(rel, ".") {
			rel = "." + string(filepath.Separator) + rel
		}
		return rel
	}
	return local
}

// packageFileCount counts the .go files directly inside dir.
func packageFileCount(dir string, includeTests bool) int {
	files, err := packageFiles(dir, includeTests)
	if err != nil {
		return 0
	}
	return len(files)
}

// runTranspile implements the transpile subcommand without invoking go.
func runTranspile(args []string, stdout, stderr io.Writer) int {
	opt, err := parseArgs("transpile", args, false)
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
		return 1
	}
	if opt.help {
		fmt.Fprint(stdout, transpileHelpText)
		return 0
	}
	if len(opt.goFlags) > 0 {
		fmt.Fprintf(stderr, "gompher transpile: unknown flag %s\n", opt.goFlags[0])
		return 1
	}
	if len(opt.passThrough) > 0 {
		fmt.Fprintf(stderr, "gompher transpile: unexpected arguments after --: %v\n", opt.passThrough)
		return 1
	}
	if len(opt.positionals) != 1 {
		fmt.Fprintln(stderr, "gompher transpile: exactly one file or directory is required")
		fmt.Fprint(stderr, transpileHelpText)
		return 1
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: cannot determine working directory: %v\n", err)
		return 1
	}

	target := opt.positionals[0]
	abs := target
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, abs)
	}
	st, err := os.Stat(abs)
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: cannot access %s: %v\n", target, err)
		return 1
	}

	log := &logger{w: stderr, on: opt.verbose, prefix: "gompher transpile"}

	if !st.IsDir() {
		if !strings.HasSuffix(abs, ".go") {
			fmt.Fprintf(stderr, "gompher transpile: %s is not a .go file\n", target)
			return 1
		}
		return transpileOne(abs, opt.output, cwd, stdout, stderr, log)
	}

	if opt.output == "" {
		fmt.Fprintln(stderr, "gompher transpile: -o <dir> is required when transpiling a directory")
		return 1
	}

	outDir := opt.output
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(cwd, outDir)
	}

	dirs, err := walkPackages(abs)
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
		return 1
	}

	written := 0
	for _, dir := range dirs {
		files, err := packageFiles(dir, true)
		if err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		generated, _, err := transpileFiles(files)
		if err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		if len(generated) == 0 {
			log.printf("skip %s (no //gompher directives)\n", dir)
			continue
		}
		for _, g := range generated {
			rel, err := filepath.Rel(abs, g.original)
			if err != nil || strings.HasPrefix(rel, "..") {
				rel = filepath.Base(g.original)
			}
			if err := writeTranspiled(g.result, filepath.Join(outDir, rel)); err != nil {
				fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
				return 1
			}
			log.printf("wrote %s\n", filepath.Join(outDir, rel))
			written++
		}
	}

	if written == 0 {
		log.printf("no //gompher directives found under %s\n", target)
	}
	return 0
}

// transpileOne transpiles a single file. Without -o it prints the generated
// source to stdout; with -o it writes that file (or a file inside that
// directory when the path names one).
func transpileOne(absFile, output, cwd string, stdout, stderr io.Writer, log *logger) int {
	includeTests := strings.HasSuffix(absFile, "_test.go")
	files, err := packageFiles(filepath.Dir(absFile), includeTests)
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
		return 1
	}
	generated, _, err := transpileFiles(files)
	if err != nil {
		fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
		return 1
	}

	var target *generatedFile
	for _, g := range generated {
		if g.original == absFile {
			target = g
			break
		}
	}

	if output == "" {
		if target == nil {
			log.printf("%s has no //gompher directives; printing the file unchanged\n", absFile)
			src, err := os.ReadFile(absFile)
			if err != nil {
				fmt.Fprintf(stderr, "gompher transpile: cannot read %s: %v\n", absFile, err)
				return 1
			}
			if _, err := stdout.Write(src); err != nil {
				fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
				return 1
			}
			return 0
		}
		src, err := printer.Format(target.result)
		if err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		if _, err := stdout.Write(src); err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		return 0
	}

	outPath := output
	if !filepath.IsAbs(outPath) {
		outPath = filepath.Join(cwd, outPath)
	}
	if info, err := os.Stat(outPath); err == nil && info.IsDir() {
		outPath = filepath.Join(outPath, filepath.Base(absFile))
	} else if strings.HasSuffix(output, "/") || strings.HasSuffix(output, string(filepath.Separator)) {
		outPath = filepath.Join(outPath, filepath.Base(absFile))
	}

	if target == nil {
		log.printf("%s has no //gompher directives; copying the file unchanged\n", absFile)
		src, err := os.ReadFile(absFile)
		if err != nil {
			fmt.Fprintf(stderr, "gompher transpile: cannot read %s: %v\n", absFile, err)
			return 1
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		if err := os.WriteFile(outPath, src, 0o644); err != nil {
			fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
			return 1
		}
		log.printf("wrote %s\n", outPath)
		return 0
	}

	if err := writeTranspiled(target.result, outPath); err != nil {
		fmt.Fprintf(stderr, "gompher transpile: %v\n", err)
		return 1
	}
	log.printf("wrote %s\n", outPath)
	return 0
}
