package main

import (
	"fmt"
	"strings"
)

// options is the result of splitting one subcommand's arguments into gompher
// flags, flags forwarded to the go toolchain, positional targets, and the
// program arguments that follow "--".
type options struct {
	output      string
	verbose     bool
	keepTemp    bool
	help        bool
	strict      bool
	jsonOut     bool
	goFlags     []string
	positionals []string
	passThrough []string
}

// parseArgs classifies args for sub. Because gompher accepts the Go toolchain
// flags in any position, flags are separated from targets and re-emitted with
// the go flags first. Value-taking flags (our -o and the go toolchain's
// -ldflags, -tags, ...) consume the following token, so `-o -h` treats -h as a
// path rather than as the help flag.
func parseArgs(sub string, args []string, isTest bool) (*options, error) {
	opt := &options{}
	interceptOutput := sub == "build" || sub == "transpile"

	for i := 0; i < len(args); i++ {
		a := args[i]

		// `go run` parses flags only before its first target; everything after
		// it is passed to the program. Matching that makes
		// `gompher run main.go -x` behave exactly like go run.
		if sub == "run" && len(opt.positionals) > 0 && strings.HasPrefix(a, "-") && a != "-" && a != "--" {
			opt.passThrough = append(opt.passThrough, args[i:]...)
			return opt, nil
		}

		switch {
		case a == "--":
			if sub == "run" && len(opt.positionals) == 0 {
				// `go run -- target`: the "--" is a flag terminator, not the
				// program-arguments separator.
				continue
			}
			opt.passThrough = append(opt.passThrough, args[i+1:]...)
			return opt, nil

		case a == "-h" || a == "--help" || a == "-help":
			opt.help = true
			continue

		case a == "--gompher-verbose":
			opt.verbose = true
			continue

		case a == "-v" || a == "--verbose":
			// go test owns -v; only the explicit spelling enables gompher logs.
			if isTest && a == "-v" {
				opt.goFlags = append(opt.goFlags, a)
				continue
			}
			opt.verbose = true
			continue

		case a == "-k" || a == "--keep-temp":
			opt.keepTemp = true
			continue

		case a == "--strict":
			if sub != "check" {
				opt.goFlags = append(opt.goFlags, a)
				continue
			}
			opt.strict = true
			continue

		case a == "--json":
			if sub != "check" {
				opt.goFlags = append(opt.goFlags, a)
				continue
			}
			opt.jsonOut = true
			continue

		case a == "-o" || a == "--output" || a == "-output":
			if !interceptOutput {
				opt.goFlags = append(opt.goFlags, a)
				if i+1 < len(args) {
					i++
					opt.goFlags = append(opt.goFlags, args[i])
				}
				continue
			}
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s needs a value", a)
			}
			i++
			opt.output = args[i]
			continue

		case strings.HasPrefix(a, "-o="):
			if !interceptOutput {
				opt.goFlags = append(opt.goFlags, a)
				continue
			}
			opt.output = strings.TrimPrefix(a, "-o=")
			continue

		case strings.HasPrefix(a, "--output="):
			if !interceptOutput {
				opt.goFlags = append(opt.goFlags, a)
				continue
			}
			opt.output = strings.TrimPrefix(a, "--output=")
			continue

		case strings.HasPrefix(a, "-") && a != "-" && a != "--":
			opt.goFlags = append(opt.goFlags, a)
			name, hasValue := splitFlag(a)
			if !hasValue && goFlagTakesValue(name) && i+1 < len(args) {
				i++
				opt.goFlags = append(opt.goFlags, args[i])
			}
			continue
		}

		opt.positionals = append(opt.positionals, a)
	}

	return opt, nil
}

// splitFlag reports the flag name without leading dashes and whether an inline
// value was already supplied with '='.
func splitFlag(arg string) (name string, hasValue bool) {
	name = strings.TrimLeft(arg, "-")
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		return name[:idx], true
	}
	return name, false
}

// goValueFlags is the union of go build/run/test flags that take a separate
// value token. It only exists so a value is never mistaken for a target.
var goValueFlags = map[string]bool{
	// build / run
	"p": true, "tags": true, "ldflags": true, "gcflags": true, "asmflags": true,
	"gccgoflags": true, "buildmode": true, "compiler": true, "pkgdir": true,
	"toolexec": true, "modfile": true, "mod": true, "exec": true,
	"coverpkg": true, "covermode": true, "buildvcs": true, "C": true,
	"installsuffix": true, "pgo": true,
	// test
	"run": true, "bench": true, "benchtime": true, "count": true, "cpu": true,
	"timeout": true, "coverprofile": true, "blockprofile": true,
	"blockprofilerate": true, "cpuprofile": true, "memprofile": true,
	"memprofilerate": true, "mutexprofile": true, "mutexprofilefraction": true,
	"outputdir": true, "shuffle": true, "fuzz": true, "fuzztime": true,
	"fuzzminimizetime": true, "parallel": true, "skip": true, "artifacts": true,
}

// goFlagTakesValue reports whether the named go toolchain flag takes a value.
func goFlagTakesValue(name string) bool {
	return goValueFlags[name]
}
