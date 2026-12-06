package transformer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

// normalizedLoop is a loop directive decomposed into the pieces the
// chunk-callback code generator needs. It is computed from the pristine AST
// (before any rewrite) and every name it allocates is hygienic.
type normalizedLoop struct {
	count     ast.Expr // references the hoisted count local
	hoists    []ast.Stmt
	bind      []ast.Stmt // per-iteration bindings (induction variable, range key/value)
	body      *ast.BlockStmt
	iterName  string
	startName string
	endName   string
	countName string
}

// loopForm is the canonical `for v := lb; v relop b; step` decomposition.
type loopForm struct {
	loopVar    string
	varExpr    ast.Expr
	lb         ast.Expr
	bound      ast.Expr
	step       ast.Expr // positive magnitude (nil means one)
	descending bool
	relop      token.Token
}

func (f loopForm) inclusive() bool {
	return f.relop == token.LEQ || f.relop == token.GEQ
}

// normalizeLoop builds the normalized form of a for/range statement for p.
func (c *fileContext) normalizeLoop(p *directivePlan, stmt ast.Stmt) (*normalizedLoop, error) {
	switch s := stmt.(type) {
	case *ast.ForStmt:
		return c.normalizeForStmt(p, s)
	case *ast.RangeStmt:
		return c.normalizeRangeStmt(p, s)
	default:
		return nil, fmt.Errorf("line %d: directive requires a for or range loop, got %T", p.line, stmt)
	}
}

func (c *fileContext) normalizeForStmt(p *directivePlan, s *ast.ForStmt) (*normalizedLoop, error) {
	form, err := analyzeLoopForm(s)
	if err != nil {
		return nil, fmt.Errorf("line %d: %w", p.line, err)
	}

	loopType, ok := c.pkgInfo.exprType(form.varExpr)
	if !ok {
		return nil, fmt.Errorf("line %d: cannot resolve the type of loop variable %q", p.line, form.loopVar)
	}
	typeName, err := c.pkgInfo.integerTypeName(loopType, c.qual)
	if err != nil {
		return nil, fmt.Errorf("line %d: %w", p.line, err)
	}
	typeExpr := ident(typeName)

	n := &normalizedLoop{
		iterName:  fmt.Sprintf("__gmp_iter_%d", p.id),
		startName: fmt.Sprintf("__gmp_start_%d", p.id),
		endName:   fmt.Sprintf("__gmp_end_%d", p.id),
		countName: fmt.Sprintf("__gmp_count_%d", p.id),
		body:      s.Body,
	}
	lbName := fmt.Sprintf("__gmp_lb_%d", p.id)
	boundName := fmt.Sprintf("__gmp_bound_%d", p.id)
	stepName := fmt.Sprintf("__gmp_step_%d", p.id)

	// Hoist every bound/step exactly once, converted to the loop variable's
	// type so all of the trip-count and recovery arithmetic stays in one type.
	n.hoists = append(n.hoists,
		define([]ast.Expr{ident(lbName)}, conversion(cloneExpr(typeExpr), form.lb)),
		define([]ast.Expr{ident(boundName)}, conversion(cloneExpr(typeExpr), form.bound)),
	)
	if form.step == nil {
		n.hoists = append(n.hoists, define([]ast.Expr{ident(stepName)}, conversion(cloneExpr(typeExpr), intLit(1))))
	} else {
		n.hoists = append(n.hoists, define([]ast.Expr{ident(stepName)}, conversion(cloneExpr(typeExpr), form.step)))
	}

	n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, conversion(ident("int"), tripCountExpr(form, lbName, boundName, stepName, typeExpr))))

	// An empty loop must not wrap for unsigned loop variables: when the bound
	// is already past the lower bound, force the count to zero explicitly.
	var emptyCond ast.Expr
	if form.descending {
		emptyCond = binary(ident(boundName), token.GTR, ident(lbName))
	} else {
		emptyCond = binary(ident(boundName), token.LSS, ident(lbName))
	}
	n.hoists = append(n.hoists, &ast.IfStmt{
		Cond: emptyCond,
		Body: &ast.BlockStmt{List: []ast.Stmt{
			assignOne(token.ASSIGN, ident(n.countName), intLit(0)),
		}},
	})

	// Recover the user's induction variable from the zero-based iterator.
	var recovered ast.Expr
	term := binary(conversion(cloneExpr(typeExpr), ident(n.iterName)), token.MUL, ident(stepName))
	if form.descending {
		recovered = binary(ident(lbName), token.SUB, term)
	} else {
		recovered = binary(ident(lbName), token.ADD, term)
	}
	n.bind = append(n.bind, define([]ast.Expr{ident(form.loopVar)}, recovered))
	n.bind = append(n.bind, buildBlankUse(form.loopVar))
	n.count = ident(n.countName)
	return n, nil
}

// tripCountExpr builds
//
//	ascending:  (bound-lb + step [- 1]) / step
//	descending: (lb-bound + step [- 1]) / step
//
// The inclusive forms add one extra iteration (+ step instead of step-1).
func tripCountExpr(f loopForm, lbName, boundName, stepName string, typeExpr ast.Expr) ast.Expr {
	var base ast.Expr
	if f.descending {
		base = binary(ident(lbName), token.SUB, ident(boundName))
	} else {
		base = binary(ident(boundName), token.SUB, ident(lbName))
	}

	// The numerator is base + step - 1 for an exclusive bound, base + step for
	// an inclusive one. Both are then divided by the positive step.
	var numer ast.Expr
	if f.inclusive() {
		numer = binary(base, token.ADD, ident(stepName))
	} else {
		numer = binary(base, token.ADD, binary(ident(stepName), token.SUB, conversion(cloneExpr(typeExpr), intLit(1))))
	}
	return paren(binary(paren(numer), token.QUO, ident(stepName)))
}

func analyzeLoopForm(s *ast.ForStmt) (loopForm, error) {
	var f loopForm

	if s.Init == nil {
		return f, fmt.Errorf("non-canonical loop: missing init statement (want `v := lb`)")
	}
	init, ok := s.Init.(*ast.AssignStmt)
	if !ok || len(init.Lhs) != 1 || len(init.Rhs) != 1 {
		return f, fmt.Errorf("non-canonical loop: init must be `v := lb`")
	}
	if init.Tok != token.DEFINE {
		return f, fmt.Errorf("//gompher loop directives require `:=` loop initialization (write `for i := ...`)")
	}
	loopIdent, ok := init.Lhs[0].(*ast.Ident)
	if !ok {
		return f, fmt.Errorf("non-canonical loop: init left side must be an identifier")
	}
	f.loopVar = loopIdent.Name
	f.varExpr = loopIdent
	f.lb = init.Rhs[0]

	if s.Cond == nil {
		return f, fmt.Errorf("non-canonical loop: missing condition (want `%s relop bound`)", f.loopVar)
	}
	cond, ok := s.Cond.(*ast.BinaryExpr)
	if !ok {
		return f, fmt.Errorf("non-canonical loop: condition must compare %q against a bound", f.loopVar)
	}
	left, ok := cond.X.(*ast.Ident)
	if !ok || left.Name != f.loopVar {
		return f, fmt.Errorf("non-canonical loop: condition must test %q on the left (`%s relop bound`)", f.loopVar, f.loopVar)
	}
	switch cond.Op {
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		f.relop = cond.Op
	default:
		return f, fmt.Errorf("non-canonical loop: condition operator %q is not supported (use <, <=, >, >=)", cond.Op)
	}
	f.bound = cond.Y

	switch post := s.Post.(type) {
	case *ast.IncDecStmt:
		id, ok := post.X.(*ast.Ident)
		if !ok || id.Name != f.loopVar {
			return f, fmt.Errorf("non-canonical loop: step must advance %q", f.loopVar)
		}
		f.descending = post.Tok == token.DEC
		f.step = nil
	case *ast.AssignStmt:
		if len(post.Lhs) != 1 || len(post.Rhs) != 1 {
			return f, fmt.Errorf("non-canonical loop: step must be `%s += c` or `%s -= c`", f.loopVar, f.loopVar)
		}
		id, ok := post.Lhs[0].(*ast.Ident)
		if !ok || id.Name != f.loopVar {
			return f, fmt.Errorf("non-canonical loop: step must advance %q", f.loopVar)
		}
		switch post.Tok {
		case token.ADD_ASSIGN:
			f.descending = false
		case token.SUB_ASSIGN:
			f.descending = true
		default:
			return f, fmt.Errorf("non-canonical loop: step must be `%s += c` or `%s -= c`", f.loopVar, f.loopVar)
		}
		f.step = post.Rhs[0]
		if v, ok := constInt(f.step); ok && v <= 0 {
			return f, fmt.Errorf("non-canonical loop: step must be a positive constant, got %d", v)
		}
	default:
		return f, fmt.Errorf("non-canonical loop: step must be `%s++`, `%s--`, `%s += c` or `%s -= c`", f.loopVar, f.loopVar, f.loopVar, f.loopVar)
	}

	condDescending := f.relop == token.GTR || f.relop == token.GEQ
	if f.descending != condDescending {
		return f, fmt.Errorf("non-canonical loop: condition %q and step direction disagree", f.relop)
	}
	return f, nil
}

func constInt(e ast.Expr) (int64, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.INT {
			return 0, false
		}
		n, err := strconv.ParseInt(v.Value, 0, 64)
		return n, err == nil
	case *ast.ParenExpr:
		return constInt(v.X)
	case *ast.UnaryExpr:
		switch v.Op {
		case token.SUB:
			if n, ok := constInt(v.X); ok {
				return -n, true
			}
		case token.ADD:
			return constInt(v.X)
		}
	}
	return 0, false
}

func (c *fileContext) normalizeRangeStmt(p *directivePlan, s *ast.RangeStmt) (*normalizedLoop, error) {
	if s.Tok == token.ASSIGN {
		return nil, fmt.Errorf("line %d: //gompher range directives require `:=` (write `for i := range ...`)", p.line)
	}
	seqType, ok := c.pkgInfo.exprType(s.X)
	if !ok {
		return nil, fmt.Errorf("line %d: cannot resolve the type of the ranged expression", p.line)
	}

	n := &normalizedLoop{
		iterName:  fmt.Sprintf("__gmp_iter_%d", p.id),
		startName: fmt.Sprintf("__gmp_start_%d", p.id),
		endName:   fmt.Sprintf("__gmp_end_%d", p.id),
		countName: fmt.Sprintf("__gmp_count_%d", p.id),
		body:      s.Body,
	}
	seqName := fmt.Sprintf("__gmp_seq_%d", p.id)
	n.hoists = append(n.hoists, define([]ast.Expr{ident(seqName)}, s.X))
	n.count = ident(n.countName)

	u := seqType.Underlying()
	switch t := u.(type) {
	case *types.Basic:
		switch {
		case t.Info()&types.IsInteger != 0:
			n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, conversion(ident("int"), ident(seqName))))
			if key := rangeKeyName(s); key != "" {
				elemType := seqType
				if kt, ok := c.pkgInfo.exprType(s.Key); ok {
					elemType = kt
				}
				typeName, err := rangeIntegerTypeName(c, elemType)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", p.line, err)
				}
				n.bind = append(n.bind, define([]ast.Expr{ident(key)}, conversion(ident(typeName), ident(n.iterName))))
				n.bind = append(n.bind, buildBlankUse(key))
			}
			return n, nil

		case t.Info()&types.IsString != 0:
			n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, call(ident("len"), ident(seqName))))
			if key := rangeKeyName(s); key != "" {
				n.bind = append(n.bind, define([]ast.Expr{ident(key)}, ident(n.iterName)))
				n.bind = append(n.bind, buildBlankUse(key))
			}
			if value := rangeValueName(s); value != "" {
				n.bind = append(n.bind, define([]ast.Expr{ident(value)}, conversion(ident("rune"), index(ident(seqName), ident(n.iterName)))))
				n.bind = append(n.bind, buildBlankUse(value))
			}
			return n, nil
		}
		return nil, fmt.Errorf("line %d: range over %s is not supported by this directive", p.line, types.TypeString(seqType, c.qual))

	case *types.Slice:
		n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, call(ident("len"), ident(seqName))))
		n.bind = append(n.bind, rangeIndexBindings(s, n.iterName, seqName)...)
		return n, nil

	case *types.Array:
		n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, call(ident("len"), ident(seqName))))
		n.bind = append(n.bind, rangeIndexBindings(s, n.iterName, seqName)...)
		return n, nil

	case *types.Pointer:
		if _, ok := t.Elem().Underlying().(*types.Array); ok {
			n.hoists = append(n.hoists, define([]ast.Expr{ident(n.countName)}, call(ident("len"), ident(seqName))))
			n.bind = append(n.bind, rangeIndexBindings(s, n.iterName, seqName)...)
			return n, nil
		}
		return nil, fmt.Errorf("line %d: range over pointer to non-array is not supported", p.line)

	case *types.Map:
		return nil, fmt.Errorf("line %d: range over a map cannot be parallelized (iteration order is undefined)", p.line)
	case *types.Chan:
		return nil, fmt.Errorf("line %d: range over a channel cannot be parallelized", p.line)
	}

	return nil, fmt.Errorf("line %d: range over %s is not supported by this directive", p.line, types.TypeString(seqType, c.qual))
}

func rangeIntegerTypeName(c *fileContext, t types.Type) (string, error) {
	if basic, ok := t.Underlying().(*types.Basic); ok && basic.Info()&types.IsUntyped != 0 {
		return "int", nil
	}
	return c.pkgInfo.integerTypeName(t, c.qual)
}

func rangeKeyName(s *ast.RangeStmt) string {
	if s.Key == nil {
		return ""
	}
	if id, ok := s.Key.(*ast.Ident); ok {
		if id.Name == "_" {
			return ""
		}
		return id.Name
	}
	return ""
}

func rangeValueName(s *ast.RangeStmt) string {
	if s.Value == nil {
		return ""
	}
	if id, ok := s.Value.(*ast.Ident); ok {
		if id.Name == "_" {
			return ""
		}
		return id.Name
	}
	return ""
}

func rangeIndexBindings(s *ast.RangeStmt, iterName, seqName string) []ast.Stmt {
	var out []ast.Stmt
	if key := rangeKeyName(s); key != "" {
		out = append(out, define([]ast.Expr{ident(key)}, ident(iterName)))
		out = append(out, buildBlankUse(key))
	}
	if value := rangeValueName(s); value != "" {
		out = append(out, define([]ast.Expr{ident(value)}, index(ident(seqName), ident(iterName))))
		out = append(out, buildBlankUse(value))
	}
	return out
}
