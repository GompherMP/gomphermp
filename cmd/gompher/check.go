package main

import (
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"

	"github.com/gomphermp/gomphermp/internal/analyzer"
	"github.com/gomphermp/gomphermp/internal/parser"
)

// checkHelpText is the subcommand help for check.
const checkHelpText = `Usage: gompher check [flags] [packages/files]

Statically analyzes //gompher directives without building anything. It reports:

  GOMPHER001  directive validation errors (errors; exit status 1)
  GOMPHER101  unsynchronized writes to shared variables from concurrent regions
  GOMPHER102  suspicious or redundant constructs

Targets may be .go files, package directories, or recursive patterns such as
./... . With no target, "." is used.

Flags:
      --strict   exit with status 1 if any warning is found (default: warnings
                 alone do not fail the command)
      --json     emit diagnostics as a JSON array on stdout instead of text
  -h, --help     show this help

Plain-text diagnostics are written to stderr; the JSON form is written to
stdout for editors and CI. The process exits 1 when an error is reported (or
any warning under --strict), and 0 otherwise.
`

// jsonDiagnostic is the machine-readable shape emitted by `check --json`.
type jsonDiagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
}

// runCheck implements the check subcommand.
func runCheck(args []string, stdout, stderr io.Writer) int {
	opt, err := parseArgs("check", args, false)
	if err != nil {
		fmt.Fprintf(stderr, "gompher check: %v\n", err)
		return 1
	}
	if opt.help {
		fmt.Fprint(stdout, checkHelpText)
		return 0
	}
	if len(opt.goFlags) > 0 {
		fmt.Fprintf(stderr, "gompher check: unknown flag %s\n", opt.goFlags[0])
		return 1
	}
	if len(opt.passThrough) > 0 {
		fmt.Fprintf(stderr, "gompher check: unexpected arguments after --: %v\n", opt.passThrough)
		return 1
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "gompher check: cannot determine working directory: %v\n", err)
		return 1
	}

	positionals := opt.positionals
	if len(positionals) == 0 {
		positionals = []string{"."}
	}

	disc, err := discover(positionals, cwd)
	if err != nil {
		fmt.Fprintf(stderr, "gompher check: %v\n", err)
		return 1
	}
	if len(disc.packages) == 0 {
		fmt.Fprintf(stderr, "gompher check: no local Go packages found in %v\n", positionals)
		return 1
	}

	diags, err := analyzePackages(disc.packages)
	if err != nil {
		fmt.Fprintf(stderr, "gompher check: %v\n", err)
		return 1
	}

	if opt.jsonOut {
		if err := writeDiagnosticsJSON(stdout, diags); err != nil {
			fmt.Fprintf(stderr, "gompher check: %v\n", err)
			return 1
		}
	} else {
		for _, d := range diags {
			fmt.Fprintln(stderr, d.String())
		}
	}

	hasError := false
	hasWarning := false
	for _, d := range diags {
		switch d.Severity {
		case analyzer.SeverityError:
			hasError = true
		case analyzer.SeverityWarning:
			hasWarning = true
		}
	}
	if hasError {
		return 1
	}
	if opt.strict && hasWarning {
		return 1
	}
	return 0
}

// analyzePackages parses and analyzes every package directory with one shared
// token.FileSet per package, mirroring how the transformer sees a package.
func analyzePackages(packages []string) ([]analyzer.Diagnostic, error) {
	var all []analyzer.Diagnostic
	for _, dir := range packages {
		files, err := packageFiles(dir, true)
		if err != nil {
			return nil, fmt.Errorf("read package %s: %v", dir, err)
		}
		if len(files) == 0 {
			continue
		}

		fset := token.NewFileSet()
		results := make([]*parser.ParseResult, 0, len(files))
		for _, path := range files {
			result, err := parser.ParseFile(fset, path, nil)
			if err != nil {
				return nil, err
			}
			results = append(results, result)
		}
		all = append(all, analyzer.AnalyzePackage(results)...)
	}
	return all, nil
}

// writeDiagnosticsJSON emits the diagnostics as a JSON array. A nil slice is
// still encoded as [] so consumers always receive an array.
func writeDiagnosticsJSON(w io.Writer, diags []analyzer.Diagnostic) error {
	out := make([]jsonDiagnostic, 0, len(diags))
	for _, d := range diags {
		out = append(out, jsonDiagnostic{
			File:     d.Pos.Filename,
			Line:     d.Pos.Line,
			Column:   d.Pos.Column,
			Severity: string(d.Severity),
			Code:     d.Code,
			Message:  d.Message,
			Hint:     d.Hint,
		})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("encode diagnostics: %v", err)
	}
	data = append(data, '\n')
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("write diagnostics: %v", err)
	}
	return nil
}
