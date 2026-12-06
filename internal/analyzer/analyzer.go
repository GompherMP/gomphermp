// Package analyzer implements the static checks used by `gompher check`.
//
// It has two responsibilities:
//
//   - surface validation problems that the transformer would reject anyway
//     (code GOMPHER001), and
//   - detect unsynchronized writes to shared, outer-scope variables from
//     parallel regions (code GOMPHER101), plus a small set of suspicious
//     constructs (code GOMPHER102).
//
// The concurrency analysis is deliberately conservative: when a write cannot
// be resolved with go/types, or when any of the documented synchronization
// patterns applies, no diagnostic is produced. The package therefore favours
// zero false positives over catching every possible race.
package analyzer

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gomphermp/gomphermp/internal/parser"
	"github.com/gomphermp/gomphermp/internal/transformer"
)

// Severity classifies a Diagnostic.
type Severity string

const (
	// SeverityError marks a problem that makes the program invalid.
	SeverityError Severity = "error"
	// SeverityWarning marks a likely bug that still compiles.
	SeverityWarning Severity = "warning"
)

// Diagnostic codes.
const (
	// CodeValidation is a directive validation error (the same rules the
	// transformer enforces before rewriting).
	CodeValidation = "GOMPHER001"
	// CodeSharedWrite is an unsynchronized write to a shared variable from a
	// concurrent region.
	CodeSharedWrite = "GOMPHER101"
	// CodeSuspicious marks a dubious or redundant construct.
	CodeSuspicious = "GOMPHER102"
)

// Diagnostic is one analysis finding, positioned in source.
type Diagnostic struct {
	Pos      token.Position
	Severity Severity
	Code     string
	Message  string
	Hint     string
}

// String renders the diagnostic in the canonical
// "file.go:12:5: warning [CODE]: message (hint: ...)" form.
func (d Diagnostic) String() string {
	s := fmt.Sprintf("%s: %s [%s]: %s", d.Pos, d.Severity, d.Code, d.Message)
	if d.Hint != "" {
		s += " (hint: " + d.Hint + ")"
	}
	return s
}

// AnalyzeFile validates and analyzes one parsed file.
func AnalyzeFile(result *parser.ParseResult) []Diagnostic {
	if result == nil {
		return nil
	}
	return AnalyzePackage([]*parser.ParseResult{result})
}

// AnalyzePackage type-checks all files of a package together and analyzes
// every file that carries directives. Files from distinct package names are
// grouped and type-checked separately so an external test package never
// pollutes the production package.
func AnalyzePackage(results []*parser.ParseResult) []Diagnostic {
	var diags []Diagnostic

	for _, result := range results {
		if result == nil || result.File == nil {
			continue
		}
		if err := transformer.Validate(result); err != nil {
			diags = append(diags, validationDiagnostic(result, err))
		}
	}

	for _, group := range groupByPackage(results) {
		checked := typecheck(group)
		if checked == nil {
			continue
		}
		for _, result := range group {
			if result == nil || result.File == nil || len(result.Nodes) == 0 {
				continue
			}
			fa := newFileAnalysis(result, checked)
			if fa == nil {
				continue
			}
			diags = append(diags, fa.analyze()...)
		}
	}

	sortDiagnostics(diags)
	return diags
}

// groupByPackage splits results into type-check units keyed by package name and
// source directory, preserving the caller's order so output stays
// deterministic. Keying on the directory too keeps two unrelated `main`
// packages from being type-checked as one when a caller passes a mixed slice.
func groupByPackage(results []*parser.ParseResult) [][]*parser.ParseResult {
	var order []string
	groups := make(map[string][]*parser.ParseResult)

	for _, result := range results {
		if result == nil || result.File == nil {
			continue
		}
		name := result.File.Name.Name
		dir := ""
		if result.FileSet != nil {
			dir = filepath.Dir(result.FileSet.Position(result.File.Pos()).Filename)
		}
		key := dir + "\x00" + name
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], result)
	}

	out := make([][]*parser.ParseResult, 0, len(order))
	for _, key := range order {
		out = append(out, groups[key])
	}
	return out
}

// sortDiagnostics orders findings by file, line, column and code.
func sortDiagnostics(diags []Diagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		a, b := diags[i], diags[j]
		if a.Pos.Filename != b.Pos.Filename {
			return a.Pos.Filename < b.Pos.Filename
		}
		if a.Pos.Line != b.Pos.Line {
			return a.Pos.Line < b.Pos.Line
		}
		if a.Pos.Column != b.Pos.Column {
			return a.Pos.Column < b.Pos.Column
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Message < b.Message
	})
}

// validationDiagnostic converts a transformer validation error into a
// positioned diagnostic. Validation errors carry a "line N: " prefix; the
// remainder is kept as the message and the position is resolved against the
// first directive on that line.
func validationDiagnostic(result *parser.ParseResult, err error) Diagnostic {
	msg := err.Error()
	pos := token.Position{}

	if result != nil && result.File != nil && result.FileSet != nil {
		fset := result.FileSet
		filename := fset.Position(result.File.Pos()).Filename
		line := lineFromError(msg)

		column := 0
		if line > 0 {
			for _, annotated := range result.Nodes {
				if directiveLine(annotated.Directive) == line {
					column = fset.Position(directivePos(annotated.Directive)).Column
					break
				}
			}
			if column == 0 {
				if file := fset.File(result.File.Pos()); file != nil && line <= file.LineCount() {
					column = fset.Position(file.LineStart(line)).Column
				}
			}
			if prefix := fmt.Sprintf("line %d: ", line); strings.HasPrefix(msg, prefix) {
				msg = strings.TrimPrefix(msg, prefix)
			}
			pos = token.Position{Filename: filename, Line: line, Column: column}
		} else {
			pos = fset.Position(result.File.Pos())
			pos.Filename = filename
		}
	}

	return Diagnostic{
		Pos:      pos,
		Severity: SeverityError,
		Code:     CodeValidation,
		Message:  msg,
	}
}

// lineFromError extracts N from a "line N: ..." validation message, or 0.
func lineFromError(msg string) int {
	idx := strings.Index(msg, "line ")
	if idx < 0 {
		return 0
	}
	rest := msg[idx+len("line "):]
	n := 0
	seen := false
	for _, r := range rest {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
		seen = true
	}
	if !seen {
		return 0
	}
	return n
}

// checkedPackage is one go/types snapshot shared by every file of a package.
type checkedPackage struct {
	fset *token.FileSet
	pkg  *types.Package
	info *types.Info
}

// typecheck runs go/types once over every file of one package. Partial errors
// are tolerated: the analysis simply has less type information for the nodes
// the checker could not resolve, and unresolved writes are skipped.
func typecheck(results []*parser.ParseResult) *checkedPackage {
	var (
		fset  *token.FileSet
		files []*ast.File
		name  string
	)
	for _, result := range results {
		if result == nil || result.File == nil {
			continue
		}
		if fset == nil {
			fset = result.FileSet
			name = result.File.Name.Name
		}
		files = append(files, result.File)
	}
	if len(files) == 0 {
		return nil
	}
	if fset == nil {
		fset = token.NewFileSet()
	}
	if name == "" {
		name = "pkg"
	}

	info := &types.Info{
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Scopes:     make(map[ast.Node]*types.Scope),
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Implicits:  make(map[ast.Node]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	conf := types.Config{
		Importer: importer.Default(),
		Error:    func(error) {}, // keep whatever partial info the checker produced
	}
	pkg, _ := conf.Check(name, fset, files, info)
	if pkg == nil {
		return nil
	}
	return &checkedPackage{fset: fset, pkg: pkg, info: info}
}

// directiveKindOf maps a concrete directive to its kind.
func directiveKindOf(d parser.Directive) parser.DirectiveKind {
	switch d.(type) {
	case parser.ParallelDirective:
		return parser.DirParallel
	case parser.ForDirective:
		return parser.DirFor
	case parser.ParallelForDirective:
		return parser.DirParallelFor
	case parser.SectionsDirective:
		return parser.DirSections
	case parser.ParallelSectionsDirective:
		return parser.DirParallelSections
	case parser.SectionDirective:
		return parser.DirSection
	case parser.SingleDirective:
		return parser.DirSingle
	case parser.MasterDirective:
		return parser.DirMaster
	case parser.CriticalDirective:
		return parser.DirCritical
	case parser.BarrierDirective:
		return parser.DirBarrier
	case parser.AtomicDirective:
		return parser.DirAtomic
	case parser.TaskDirective:
		return parser.DirTask
	case parser.TaskwaitDirective:
		return parser.DirTaskwait
	case parser.TaskgroupDirective:
		return parser.DirTaskgroup
	case parser.TaskloopDirective:
		return parser.DirTaskloop
	}
	return ""
}

// directiveTarget returns the AST node a node-directive annotates.
func directiveTarget(d parser.Directive) ast.Node {
	switch v := d.(type) {
	case parser.ParallelDirective:
		return v.Node
	case parser.ForDirective:
		return v.Target
	case parser.ParallelForDirective:
		return v.Target
	case parser.SectionsDirective:
		return v.Node
	case parser.ParallelSectionsDirective:
		return v.Node
	case parser.SectionDirective:
		return v.Node
	case parser.SingleDirective:
		return v.Node
	case parser.MasterDirective:
		return v.Node
	case parser.CriticalDirective:
		return v.Node
	case parser.AtomicDirective:
		return v.Node
	case parser.TaskDirective:
		return v.Node
	case parser.TaskgroupDirective:
		return v.Node
	case parser.TaskloopDirective:
		return v.Target
	}
	return nil
}

// directivePos returns the source position of the directive comment.
func directivePos(d parser.Directive) token.Pos {
	switch v := d.(type) {
	case parser.ParallelDirective:
		return v.Pos
	case parser.ForDirective:
		return v.Pos
	case parser.ParallelForDirective:
		return v.Pos
	case parser.SectionsDirective:
		return v.Pos
	case parser.ParallelSectionsDirective:
		return v.Pos
	case parser.SectionDirective:
		return v.Pos
	case parser.SingleDirective:
		return v.Pos
	case parser.MasterDirective:
		return v.Pos
	case parser.CriticalDirective:
		return v.Pos
	case parser.BarrierDirective:
		return v.Pos
	case parser.AtomicDirective:
		return v.Pos
	case parser.TaskDirective:
		return v.Pos
	case parser.TaskwaitDirective:
		return v.Pos
	case parser.TaskgroupDirective:
		return v.Pos
	case parser.TaskloopDirective:
		return v.Pos
	}
	return token.NoPos
}

// directiveLine returns the source line of the directive comment.
func directiveLine(d parser.Directive) int {
	switch v := d.(type) {
	case parser.ParallelDirective:
		return v.Line
	case parser.ForDirective:
		return v.Line
	case parser.ParallelForDirective:
		return v.Line
	case parser.SectionsDirective:
		return v.Line
	case parser.ParallelSectionsDirective:
		return v.Line
	case parser.SectionDirective:
		return v.Line
	case parser.SingleDirective:
		return v.Line
	case parser.MasterDirective:
		return v.Line
	case parser.CriticalDirective:
		return v.Line
	case parser.BarrierDirective:
		return v.Line
	case parser.AtomicDirective:
		return v.Line
	case parser.TaskDirective:
		return v.Line
	case parser.TaskwaitDirective:
		return v.Line
	case parser.TaskgroupDirective:
		return v.Line
	case parser.TaskloopDirective:
		return v.Line
	}
	return 0
}

// directiveClauses returns the clause list of a directive (empty for ones that
// accept none).
func directiveClauses(d parser.Directive) []parser.Clause {
	switch v := d.(type) {
	case parser.ParallelDirective:
		return v.Clauses
	case parser.ForDirective:
		return v.Clauses
	case parser.ParallelForDirective:
		return v.Clauses
	case parser.SectionsDirective:
		return v.Clauses
	case parser.ParallelSectionsDirective:
		return v.Clauses
	case parser.SingleDirective:
		return v.Clauses
	case parser.TaskDirective:
		return v.Clauses
	case parser.TaskloopDirective:
		return v.Clauses
	}
	return nil
}
