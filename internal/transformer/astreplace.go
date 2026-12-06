package transformer

import (
	"go/ast"
	"go/token"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// This file holds the AST navigation helpers: a parent map over the original
// file and the small set of container-aware mutators the transformer uses.
// Directives are resolved against the original tree and then rewritten
// bottom-up, so every mutator matches its target by pointer identity rather
// than by a stale index.

// buildParentMap records the direct parent of every node in file.
func buildParentMap(file *ast.File) map[ast.Node]ast.Node {
	parents := make(map[ast.Node]ast.Node)
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	return parents
}

// stmtListOf returns the mutable statement list a container owns. The three
// statement-list containers of a Go program are blocks and the bodies of
// switch/select clauses.
func stmtListOf(container ast.Node) (*[]ast.Stmt, bool) {
	switch c := container.(type) {
	case *ast.BlockStmt:
		return &c.List, true
	case *ast.CaseClause:
		return &c.Body, true
	case *ast.CommClause:
		return &c.Body, true
	}
	return nil, false
}

// containerFor finds the statement-list container that directly holds target.
// It understands the extra LabeledStmt slot so a labelled loop can still be
// replaced.
func containerFor(parents map[ast.Node]ast.Node, target ast.Node) ast.Node {
	parent := parents[target]
	for parent != nil {
		switch parent.(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.LabeledStmt:
			return parent
		}
		parent = parents[parent]
	}
	return nil
}

// replaceInContainer replaces target with repl inside container, preserving the
// order of the surrounding statements. It matches by pointer identity.
func replaceInContainer(container ast.Node, target ast.Node, repl []ast.Stmt) bool {
	if list, ok := stmtListOf(container); ok {
		for i, stmt := range *list {
			if ast.Node(stmt) != target {
				continue
			}
			tail := append([]ast.Stmt{}, (*list)[i+1:]...)
			*list = append((*list)[:i], append(repl, tail...)...)
			return true
		}
		return false
	}
	if labeled, ok := container.(*ast.LabeledStmt); ok && ast.Node(labeled.Stmt) == target {
		if len(repl) == 1 {
			labeled.Stmt = repl[0]
		} else {
			labeled.Stmt = &ast.BlockStmt{List: repl}
		}
		return true
	}
	return false
}

// insertCallAtContainer splices stmt into container at the position the point
// directive occupied in the original source. Synthetic statements (Pos 0,
// produced by earlier rewrites) are skipped, so repeated insertions cannot
// disturb the ordering.
func insertCallAtContainer(container ast.Node, pos token.Pos, stmt ast.Stmt) bool {
	list, ok := stmtListOf(container)
	if !ok {
		return false
	}
	for i, existing := range *list {
		if existing.Pos() == token.NoPos {
			continue
		}
		if existing.Pos() > pos {
			tail := append([]ast.Stmt{}, (*list)[i:]...)
			*list = append((*list)[:i], append([]ast.Stmt{stmt}, tail...)...)
			return true
		}
	}
	*list = append(*list, stmt)
	return true
}

// directiveTarget returns the AST node a node-directive rewrites, or nil for
// the point directives that only insert a call.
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

// directivePointContainer returns the pre-resolved container of a point
// directive (barrier, taskwait).
func directivePointContainer(d parser.Directive) ast.Node {
	switch v := d.(type) {
	case parser.BarrierDirective:
		return v.Container
	case parser.TaskwaitDirective:
		return v.Container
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
