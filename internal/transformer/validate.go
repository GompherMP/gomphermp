package transformer

import (
	"fmt"
	"go/ast"
	"go/token"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// Validate enforces the semantic rules that do not require type information:
//
//   - data-sharing clauses may not repeat or contradict each other;
//   - worksharing constructs and barriers live in a parallel region and are not
//     nested in constructs that would make the generated closure deadlock;
//   - control flow cannot escape the closure each directive is lowered into.
//
// Transform and TransformPackage call Validate automatically before rewriting.
func Validate(result *parser.ParseResult) error {
	if result == nil || result.File == nil {
		return nil
	}

	parents := buildParentMap(result.File)
	targets := make(map[ast.Node]parser.Directive)
	for _, annotated := range result.Nodes {
		d := annotated.Directive
		if target := directiveTarget(d); target != nil {
			targets[target] = d
		}
		if err := validateClauseConflicts(d); err != nil {
			return err
		}
	}

	for _, annotated := range result.Nodes {
		if err := validateNesting(annotated.Directive, parents, targets); err != nil {
			return err
		}
	}

	skip := make(map[ast.Node]bool, len(targets))
	for target := range targets {
		skip[target] = true
	}

	for _, annotated := range result.Nodes {
		if err := validateDirectiveControlFlow(annotated.Directive, skip); err != nil {
			return err
		}
	}
	return nil
}

// validateClauseConflicts rejects duplicate variables and contradictory
// data-sharing clauses on one directive.
func validateClauseConflicts(d parser.Directive) error {
	line := directiveLine(d)
	seen := make(map[string]parser.ClauseKind)

	for _, clause := range directiveClauses(d) {
		var vars []string
		var kind parser.ClauseKind
		switch c := clause.(type) {
		case parser.PrivateClause:
			vars, kind = c.Vars, parser.ClausePrivate
		case parser.FirstPrivateClause:
			vars, kind = c.Vars, parser.ClauseFirstPrivate
		case parser.LastPrivateClause:
			vars, kind = c.Vars, parser.ClauseLastPrivate
		case parser.SharedClause:
			vars, kind = c.Vars, parser.ClauseShared
		case parser.ReductionClause:
			vars, kind = c.Vars, parser.ClauseReduction
		default:
			continue
		}
		for _, name := range vars {
			if previous, ok := seen[name]; ok {
				if previous == kind {
					return fmt.Errorf("line %d: duplicate variable %q in the %s clause", line, name, kind)
				}
				return fmt.Errorf("line %d: variable %q appears in conflicting %s and %s clauses", line, name, previous, kind)
			}
			seen[name] = kind
		}
	}
	return nil
}

// validateNesting checks that worksharing constructs and barriers are inside a
// parallel region, walking the real AST parent chain (never brace positions).
func validateNesting(d parser.Directive, parents map[ast.Node]ast.Node, targets map[ast.Node]parser.Directive) error {
	kind := directiveKindOf(d)
	if !needsParallelRegion(kind) {
		return nil
	}
	line := directiveLine(d)

	var node ast.Node
	if target := directiveTarget(d); target != nil {
		node = parents[target]
	} else {
		// A point directive lives directly in its container; start there so a
		// barrier in a parallel body is recognised immediately.
		node = directivePointContainer(d)
	}

	sawFuncLit := false
	for node != nil {
		if enclosing, ok := targets[node]; ok {
			enclosingKind := directiveKindOf(enclosing)
			if enclosingKind == parser.DirParallel {
				if sawFuncLit {
					return fmt.Errorf("line %d: %q must not be nested inside a function literal within a parallel region", line, kind)
				}
				return nil
			}
			if illegalEnclosing(enclosingKind) {
				return fmt.Errorf("line %d: %q must not be nested inside %q", line, kind, enclosingKind)
			}
		}
		if _, ok := node.(*ast.FuncLit); ok {
			sawFuncLit = true
		}
		node = parents[node]
	}
	return fmt.Errorf("line %d: %q must appear inside a //gompher parallel region", line, kind)
}

func needsParallelRegion(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirFor, parser.DirSections, parser.DirSingle, parser.DirMaster, parser.DirBarrier:
		return true
	}
	return false
}

func illegalEnclosing(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirFor, parser.DirParallelFor, parser.DirSections, parser.DirParallelSections,
		parser.DirSection, parser.DirSingle, parser.DirMaster, parser.DirCritical,
		parser.DirTask, parser.DirTaskgroup, parser.DirTaskloop:
		return true
	}
	return false
}

// validateDirectiveControlFlow validates the body of every closure-wrapped
// directive. Nested directive targets are skipped: they are validated against
// their own body, which is the closure they will actually become.
func validateDirectiveControlFlow(d parser.Directive, skip map[ast.Node]bool) error {
	kind := directiveKindOf(d)
	line := directiveLine(d)
	switch kind {
	case parser.DirFor, parser.DirParallelFor, parser.DirTaskloop:
		if body := loopBodyOf(d); body != nil {
			return validateControlFlow(body, line, true, skip)
		}
	case parser.DirSections, parser.DirParallelSections:
		if body := blockBodyOf(d); body != nil {
			return validateControlFlow(body, line, false, skip)
		}
	case parser.DirParallel, parser.DirSingle, parser.DirMaster, parser.DirCritical,
		parser.DirTask, parser.DirTaskgroup, parser.DirSection:
		if body := blockBodyOf(d); body != nil {
			return validateControlFlow(body, line, false, skip)
		}
	}
	return nil
}

func blockBodyOf(d parser.Directive) *ast.BlockStmt {
	switch v := d.(type) {
	case parser.ParallelDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.SectionsDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.ParallelSectionsDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.SectionDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.SingleDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.MasterDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.CriticalDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.TaskDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	case parser.TaskgroupDirective:
		body, _ := v.Node.(*ast.BlockStmt)
		return body
	}
	return nil
}

func loopBodyOf(d parser.Directive) *ast.BlockStmt {
	switch v := d.(type) {
	case parser.ForDirective:
		return statementBody(v.Target)
	case parser.ParallelForDirective:
		return statementBody(v.Target)
	case parser.TaskloopDirective:
		return statementBody(v.Target)
	}
	return nil
}

func statementBody(stmt ast.Stmt) *ast.BlockStmt {
	switch s := stmt.(type) {
	case *ast.ForStmt:
		return s.Body
	case *ast.RangeStmt:
		return s.Body
	}
	return nil
}

// validateControlFlow walks one closure body, skipping nested function
// literals (a return/defer there is legal) and nested directive targets.
func validateControlFlow(body *ast.BlockStmt, line int, allowContinue bool, skip map[ast.Node]bool) error {
	labels := collectLabels(body, skip)

	var firstErr error
	var stack []ast.Node
	loopDepth := 0
	breakableDepth := 0

	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			popped := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if popped != ast.Node(body) {
				switch popped.(type) {
				case *ast.ForStmt, *ast.RangeStmt:
					loopDepth--
					breakableDepth--
				case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
					breakableDepth--
				}
			}
			return true
		}
		if firstErr != nil {
			return false
		}
		if n != ast.Node(body) {
			if skip[n] {
				return false
			}
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			switch n.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				loopDepth++
				breakableDepth++
			case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
				breakableDepth++
			}
		}

		switch node := n.(type) {
		case *ast.ReturnStmt:
			firstErr = fmt.Errorf("line %d: return is not allowed directly inside a //gompher directive body", line)
			return false
		case *ast.DeferStmt:
			firstErr = fmt.Errorf("line %d: defer is not allowed directly inside a //gompher directive body", line)
			return false
		case *ast.BranchStmt:
			switch node.Tok {
			case token.GOTO:
				if node.Label == nil || !labels[node.Label.Name] {
					firstErr = fmt.Errorf("line %d: goto may not jump across a //gompher directive boundary", line)
					return false
				}
			case token.BREAK:
				if node.Label != nil {
					if !labels[node.Label.Name] {
						firstErr = fmt.Errorf("line %d: break %s may not jump across a //gompher directive boundary", line, node.Label.Name)
						return false
					}
				} else if breakableDepth == 0 {
					firstErr = fmt.Errorf("line %d: break would escape the //gompher directive body", line)
					return false
				}
			case token.CONTINUE:
				if node.Label != nil {
					if !labels[node.Label.Name] {
						firstErr = fmt.Errorf("line %d: continue %s may not jump across a //gompher directive boundary", line, node.Label.Name)
						return false
					}
				} else if loopDepth == 0 && !allowContinue {
					firstErr = fmt.Errorf("line %d: continue would escape the //gompher directive body", line)
					return false
				}
			}
		}

		stack = append(stack, n)
		return true
	})
	return firstErr
}

func collectLabels(body *ast.BlockStmt, skip map[ast.Node]bool) map[string]bool {
	labels := make(map[string]bool)
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		if n != ast.Node(body) {
			if skip[n] {
				return false
			}
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
		}
		if labeled, ok := n.(*ast.LabeledStmt); ok {
			labels[labeled.Label.Name] = true
		}
		return true
	})
	return labels
}
