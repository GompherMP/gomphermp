package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformSingle rewrites //gompher single into the enclosing Thread's Single
// method. The runtime runs the body once across the team and closes the
// construct with a barrier unless nowait was requested.
func (c *fileContext) transformSingle(p *directivePlan) error {
	d, ok := p.dir.(parser.SingleDirective)
	if !ok {
		return fmt.Errorf("line %d: expected single directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: single requires a block, got %T", p.line, d.Node)
	}
	if p.enclosingThreadVar == "" {
		return fmt.Errorf("line %d: //gompher single must appear inside a //gompher parallel region", p.line)
	}

	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	stmts := data.regionDecls(true)
	stmts = append(stmts, body.List...)
	closure := buildClosure(&ast.BlockStmt{List: stmts})

	repl := append(data.captures(), methodStmt(ident(p.enclosingThreadVar), "Single", boolLit(hasNowait(d.Clauses)), closure))
	return c.replacePlanWithBlock(p, repl)
}
