package testifyerrors

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/stackrox/rox/tools/roxvet/common"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"
)

const doc = `check for hand-rolled error assertions in tests that testify provides directly`

const (
	containsMsg = "use assert.ErrorContains(t, err, ...) (or require.ErrorContains / s.ErrorContains) instead of Contains(err.Error(), ...); it fails cleanly when err is nil"
	noErrorMsg  = "use require.NoError(t, err) (or assert.NoError for t.Error) instead of if err != nil { t.Fatal(err) }"
)

// Analyzer is the analyzer.
var Analyzer = &analysis.Analyzer{
	Name:     "testifyerrors",
	Doc:      doc,
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

var errorType = types.Universe.Lookup("error").Type()

func run(pass *analysis.Pass) (interface{}, error) {
	inspectResult := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	isTestFile := func(f *ast.File) bool {
		return strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
	}
	nodeFilter := []ast.Node{
		(*ast.CallExpr)(nil),
		(*ast.CommClause)(nil),
		(*ast.File)(nil),
		(*ast.FuncLit)(nil),
		(*ast.IfStmt)(nil),
	}

	// End of the outermost select branch or function literal being visited. If statements before it are not reported:
	// require must not be called off the test goroutine, and a literal may run on any goroutine unless it is a subtest.
	var skipIfsUntil token.Pos
	subtests := make(map[*ast.FuncLit]bool)
	common.FilteredPreorder(inspectResult, common.And(isTestFile, common.Not(ast.IsGenerated)), nodeFilter, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.File:
			// Files are not necessarily visited in position order.
			skipIfsUntil = token.NoPos
		case *ast.CommClause:
			skipIfsUntil = max(skipIfsUntil, n.End())
		case *ast.FuncLit:
			if !subtests[n] {
				skipIfsUntil = max(skipIfsUntil, n.End())
			}
		case *ast.CallExpr:
			// Calls are visited before their arguments.
			if lit := subtestBody(pass.TypesInfo, n); lit != nil {
				subtests[lit] = true
			}
			if isContainsOnErrorString(pass.TypesInfo, n) {
				pass.Reportf(n.Pos(), containsMsg)
			}
		case *ast.IfStmt:
			if n.Pos() >= skipIfsUntil && isFailOnError(pass.TypesInfo, n) {
				pass.Reportf(n.Pos(), noErrorMsg)
			}
		}
	})
	return nil, nil
}

// subtestBody returns the function literal passed to t.Run or suite.Run, or nil if call is not such a call.
func subtestBody(info *types.Info, call *ast.CallExpr) *ast.FuncLit {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || len(call.Args) != 2 {
		return nil
	}
	switch fn.FullName() {
	case "(*testing.T).Run", "(*github.com/stretchr/testify/suite.Suite).Run":
		lit, _ := call.Args[1].(*ast.FuncLit)
		return lit
	}
	return nil
}

func isContainsOnErrorString(info *types.Info, call *ast.CallExpr) bool {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.Name() != "Contains" || fn.Pkg() == nil {
		return false
	}
	if path := fn.Pkg().Path(); path != "github.com/stretchr/testify/assert" && path != "github.com/stretchr/testify/require" {
		return false
	}
	// Package-level functions take t first, methods on Assertions (which suites embed) do not.
	argIdx := 1
	if fn.Signature().Recv() != nil {
		argIdx = 0
	}
	if len(call.Args) <= argIdx {
		return false
	}
	errCall, ok := call.Args[argIdx].(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := errCall.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Error" && isError(info, sel.X)
}

// isFailOnError matches if err != nil { t.Fatal(...) }, optionally followed by a return.
func isFailOnError(info *types.Info, ifStmt *ast.IfStmt) bool {
	if ifStmt.Init != nil || ifStmt.Else != nil {
		return false
	}
	cond, ok := ifStmt.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.NEQ || !info.Types[cond.Y].IsNil() {
		return false
	}
	if _, ok := cond.X.(*ast.Ident); !ok || !isError(info, cond.X) {
		return false
	}

	stmts := ifStmt.Body.List
	if len(stmts) == 2 {
		if _, ok := stmts[1].(*ast.ReturnStmt); !ok {
			return false
		}
	} else if len(stmts) != 1 {
		return false
	}
	expr, ok := stmts[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch sel.Sel.Name {
	case "Fatal", "Fatalf", "Error", "Errorf":
	default:
		return false
	}
	switch types.TypeString(info.TypeOf(sel.X), nil) {
	case "*testing.T", "testing.TB":
		return true
	}
	return false
}

func isError(info *types.Info, expr ast.Expr) bool {
	return types.Identical(info.TypeOf(expr), errorType)
}
