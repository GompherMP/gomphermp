package transformer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// typedVar is a clause variable together with its resolved declared type.
type typedVar struct {
	name     string
	typeExpr ast.Expr
	typ      types.Type
}

// reductionVar is one reduction variable. Its accumulator shadows the user's
// variable inside the per-thread (or per-chunk) scope, while ptrName keeps the
// address of the real variable and initName the pre-region value used by
// max/min.
type reductionVar struct {
	typedVar
	op       string
	ptrName  string
	initName string
}

// dataClauses is the resolved data-sharing view of one directive.
type dataClauses struct {
	private      []typedVar
	firstprivate []typedVar
	lastprivate  []typedVar
	reductions   []reductionVar

	id int
}

// directiveClauses returns the clause list of a directive (empty for the ones
// that accept none).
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

// gatherDataClauses resolves every data-sharing clause of p once.
func (c *fileContext) gatherDataClauses(p *directivePlan) (*dataClauses, error) {
	d := &dataClauses{id: p.id}
	for _, clause := range directiveClauses(p.dir) {
		switch cl := clause.(type) {
		case parser.PrivateClause:
			vars, err := c.resolveVars(cl.Vars, p)
			if err != nil {
				return nil, fmt.Errorf("private: %w", err)
			}
			d.private = append(d.private, vars...)
		case parser.FirstPrivateClause:
			vars, err := c.resolveVars(cl.Vars, p)
			if err != nil {
				return nil, fmt.Errorf("firstprivate: %w", err)
			}
			d.firstprivate = append(d.firstprivate, vars...)
		case parser.LastPrivateClause:
			vars, err := c.resolveVars(cl.Vars, p)
			if err != nil {
				return nil, fmt.Errorf("lastprivate: %w", err)
			}
			d.lastprivate = append(d.lastprivate, vars...)
		case parser.ReductionClause:
			if err := validateReductionOperatorType(cl.Operator, cl.Vars, c, p); err != nil {
				return nil, err
			}
			for _, name := range cl.Vars {
				v, err := c.resolveVar(name, p)
				if err != nil {
					return nil, fmt.Errorf("reduction: %w", err)
				}
				rv := reductionVar{
					typedVar: v,
					op:       cl.Operator,
					ptrName:  fmt.Sprintf("__gmp_red_%d_%s", p.id, name),
				}
				if cl.Operator == "max" || cl.Operator == "min" {
					rv.initName = fmt.Sprintf("__gmp_init_%d_%s", p.id, name)
				}
				d.reductions = append(d.reductions, rv)
			}
		}
	}
	if len(d.reductions) > 0 {
		c.registerMutex(p.id)
	}
	return d, nil
}

func (c *fileContext) resolveVars(names []string, p *directivePlan) ([]typedVar, error) {
	out := make([]typedVar, 0, len(names))
	for _, name := range names {
		v, err := c.resolveVar(name, p)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (c *fileContext) resolveVar(name string, p *directivePlan) (typedVar, error) {
	typeExpr, typ, err := c.pkgInfo.typeExprOfVarInScope(c.innermostScope(p.pos), name, p.pos, c.qual)
	if err != nil {
		return typedVar{}, err
	}
	return typedVar{name: name, typeExpr: typeExpr, typ: typ}, nil
}

// validateReductionOperatorType rejects an operator that cannot apply to the
// variable's type, with a message instead of invalid generated code.
func validateReductionOperatorType(op string, vars []string, c *fileContext, p *directivePlan) error {
	for _, name := range vars {
		v, err := c.resolveVar(name, p)
		if err != nil {
			return fmt.Errorf("reduction: %w", err)
		}
		basic, ok := v.typ.Underlying().(*types.Basic)
		if !ok {
			return fmt.Errorf("reduction(%s:%s): unsupported non-basic type", op, name)
		}
		info := basic.Info()
		switch op {
		case "&&", "||":
			if info&types.IsBoolean == 0 {
				return fmt.Errorf("reduction(%s:%s): operator requires a boolean variable", op, name)
			}
		case "&", "|", "^":
			if info&types.IsInteger == 0 {
				return fmt.Errorf("reduction(%s:%s): operator requires an integer variable", op, name)
			}
		case "max", "min":
			if info&(types.IsInteger|types.IsFloat) == 0 {
				return fmt.Errorf("reduction(%s:%s): operator requires an ordered numeric variable", op, name)
			}
		default: // + - *
			if info&(types.IsInteger|types.IsFloat|types.IsComplex) == 0 {
				return fmt.Errorf("reduction(%s:%s): operator requires a numeric variable", op, name)
			}
		}
	}
	return nil
}

// captures returns the statements evaluated once before the construct starts,
// while the outer variables still hold their original values.
func (d *dataClauses) captures() []ast.Stmt {
	var out []ast.Stmt
	for _, v := range d.firstprivate {
		capture := fmt.Sprintf("__gmp_fp_%d_%s", d.id, v.name)
		out = append(out, define([]ast.Expr{ident(capture)}, ident(v.name)))
	}
	for _, r := range d.reductions {
		out = append(out, define([]ast.Expr{ident(r.ptrName)}, addrOf(ident(r.name))))
		if r.initName != "" {
			out = append(out, define([]ast.Expr{ident(r.initName)}, ident(r.name)))
		}
	}
	for _, v := range d.lastprivate {
		ptr := fmt.Sprintf("__gmp_lp_%d_%s", d.id, v.name)
		out = append(out, define([]ast.Expr{ident(ptr)}, addrOf(ident(v.name))))
	}
	return out
}

// regionDecls returns the declarations that belong inside a per-thread (or per
// section, or per-task) closure: private zero values, firstprivate shadows,
// lastprivate private copies and reduction accumulators.
func (d *dataClauses) regionDecls(includeReductions bool) []ast.Stmt {
	var out []ast.Stmt
	for _, v := range d.private {
		out = append(out, buildVarDecl(v.name, cloneExpr(v.typeExpr)))
		out = append(out, buildBlankUse(v.name))
	}
	for _, v := range d.firstprivate {
		capture := fmt.Sprintf("__gmp_fp_%d_%s", d.id, v.name)
		out = append(out, define([]ast.Expr{ident(v.name)}, ident(capture)))
		out = append(out, buildBlankUse(v.name))
	}
	for _, v := range d.lastprivate {
		out = append(out, buildVarDecl(v.name, cloneExpr(v.typeExpr)))
	}
	if includeReductions {
		out = append(out, d.reductionAccumulators()...)
	}
	return out
}

// chunkDecls is regionDecls for one loop chunk / task chunk: private and
// firstprivate are (re)initialised per chunk, lastprivate gets a private copy,
// and reduction accumulators are included only when they must live per chunk.
func (d *dataClauses) chunkDecls(includeReductions bool) []ast.Stmt {
	return d.regionDecls(includeReductions)
}

func (d *dataClauses) reductionAccumulators() []ast.Stmt {
	out := make([]ast.Stmt, 0, len(d.reductions))
	for _, r := range d.reductions {
		out = append(out, buildVarDeclInit(r.name, cloneExpr(r.typeExpr), r.identity()))
	}
	return out
}

// identity returns the neutral element for the reduction operator. For
// max/min it is the value captured before the region.
func (r reductionVar) identity() ast.Expr {
	switch r.op {
	case "+", "-", "|", "^":
		return intLit(0)
	case "*":
		return intLit(1)
	case "&":
		// All bits set, expressed as ^T(0).
		return unary(token.XOR, conversion(cloneExpr(r.typeExpr), intLit(0)))
	case "&&":
		return boolLit(true)
	case "||":
		return boolLit(false)
	default: // max, min
		return ident(r.initName)
	}
}

// combines returns one mutex-protected critical section folding every
// per-thread accumulator of this directive back into the shared variable.
func (d *dataClauses) combines(mutexName string) []ast.Stmt {
	if len(d.reductions) == 0 {
		return nil
	}
	body := make([]ast.Stmt, 0, len(d.reductions)+2)
	body = append(body, exprStmt(methodCall(ident(mutexName), "Lock")))
	for _, r := range d.reductions {
		body = append(body, r.combineStmt())
	}
	body = append(body, exprStmt(methodCall(ident(mutexName), "Unlock")))
	return body
}

// combineStmt folds the accelerator into *ptr. The subtraction case is the
// subtle one: the per-thread accumulator already holds -sum, so the combine is
// +=, never -=.
func (r reductionVar) combineStmt() ast.Stmt {
	ptr := star(ident(r.ptrName))
	local := ident(r.name)
	switch r.op {
	case "+", "-":
		return assignOne(token.ADD_ASSIGN, ptr, local)
	case "*":
		return assignOne(token.MUL_ASSIGN, ptr, local)
	case "&":
		return assignOne(token.AND_ASSIGN, ptr, local)
	case "|":
		return assignOne(token.OR_ASSIGN, ptr, local)
	case "^":
		return assignOne(token.XOR_ASSIGN, ptr, local)
	case "&&":
		return assignOne(token.ASSIGN, ptr, binary(ptr, token.LAND, local))
	case "||":
		return assignOne(token.ASSIGN, ptr, binary(ptr, token.LOR, local))
	case "max":
		return &ast.IfStmt{
			Cond: binary(local, token.GTR, ptr),
			Body: &ast.BlockStmt{List: []ast.Stmt{assignOne(token.ASSIGN, ptr, local)}},
		}
	default: // min
		return &ast.IfStmt{
			Cond: binary(local, token.LSS, ptr),
			Body: &ast.BlockStmt{List: []ast.Stmt{assignOne(token.ASSIGN, ptr, local)}},
		}
	}
}

// lastprivateWriteback returns `if guard { *ptr = x }` for each lastprivate
// variable. The caller supplies the guard (end == count for loops, nothing for
// the lexically last section).
func (d *dataClauses) lastprivateWriteback(guard ast.Expr) []ast.Stmt {
	var out []ast.Stmt
	for _, v := range d.lastprivate {
		ptr := fmt.Sprintf("__gmp_lp_%d_%s", d.id, v.name)
		assignStmt := assignOne(token.ASSIGN, star(ident(ptr)), ident(v.name))
		if guard == nil {
			out = append(out, assignStmt)
		} else {
			out = append(out, &ast.IfStmt{
				Cond: cloneExpr(guard),
				Body: &ast.BlockStmt{List: []ast.Stmt{assignStmt}},
			})
		}
	}
	return out
}

// lastprivateBlankUses returns `_ = x` for lastprivate variables in sections
// that do not perform the write-back, so an otherwise unused private copy still
// compiles.
func (d *dataClauses) lastprivateBlankUses() []ast.Stmt {
	var out []ast.Stmt
	for _, v := range d.lastprivate {
		out = append(out, buildBlankUse(v.name))
	}
	return out
}

// Clause lookup helpers.

func hasNowait(clauses []parser.Clause) bool {
	for _, c := range clauses {
		if _, ok := c.(parser.NowaitClause); ok {
			return true
		}
	}
	return false
}

func hasNogroup(clauses []parser.Clause) bool {
	for _, c := range clauses {
		if _, ok := c.(parser.NogroupClause); ok {
			return true
		}
	}
	return false
}

func findSchedule(clauses []parser.Clause) (parser.ScheduleClause, bool) {
	for _, c := range clauses {
		if s, ok := c.(parser.ScheduleClause); ok {
			return s, true
		}
	}
	return parser.ScheduleClause{}, false
}

func findIf(clauses []parser.Clause) (parser.IfClause, bool) {
	for _, c := range clauses {
		if v, ok := c.(parser.IfClause); ok {
			return v, true
		}
	}
	return parser.IfClause{}, false
}

func findNumThreads(clauses []parser.Clause) (parser.NumThreadsClause, bool) {
	for _, c := range clauses {
		if v, ok := c.(parser.NumThreadsClause); ok {
			return v, true
		}
	}
	return parser.NumThreadsClause{}, false
}

func findGrainsize(clauses []parser.Clause) (parser.GrainsizeClause, bool) {
	for _, c := range clauses {
		if v, ok := c.(parser.GrainsizeClause); ok {
			return v, true
		}
	}
	return parser.GrainsizeClause{}, false
}

func dependClauses(clauses []parser.Clause) []parser.DependClause {
	var out []parser.DependClause
	for _, c := range clauses {
		if v, ok := c.(parser.DependClause); ok {
			out = append(out, v)
		}
	}
	return out
}
