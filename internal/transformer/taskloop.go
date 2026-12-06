package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformTaskloop rewrites //gompher taskloop. The iteration space is
// partitioned by the runtime into chunks; the callback declares the data
// environment once per chunk, iterates [start, end), then folds reductions and
// performs lastprivate write-back.
func (c *fileContext) transformTaskloop(p *directivePlan) error {
	d, ok := p.dir.(parser.TaskloopDirective)
	if !ok {
		return fmt.Errorf("line %d: expected taskloop directive", p.line)
	}

	n, err := c.normalizeLoop(p, d.Target)
	if err != nil {
		return err
	}
	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	grainsize := ast.Expr(intLit(0))
	if gs, ok := findGrainsize(d.Clauses); ok && gs.Expr != nil {
		grainsize = conversion(ident("int"), gs.Expr)
	}

	chunkClosure := c.buildLoopChunk(p, n, data, true)
	call := methodCall(c.taskReceiver(p), "Taskloop",
		n.count, grainsize, boolLit(hasNogroup(d.Clauses)), chunkClosure)

	stmts := data.captures()
	stmts = append(stmts, n.hoists...)
	stmts = append(stmts, exprStmt(call))
	return c.replacePlanWithBlock(p, stmts)
}
