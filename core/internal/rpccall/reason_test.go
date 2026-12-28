package rpccall

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/usertext"
)

// A failure in the core crosses to a window as data. Text alone loses the
// reason that a person can read, and the window can then say only that
// something failed. FaultOf and NewFault keep it.
//
// A Fault without an error value must therefore spell out its own diagnostic:
// a message that comes from a variable or from Error is an error in disguise.
func TestNoFaultDropsItsReason(t *testing.T) {
	files := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
			return err
		}
		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		// These two build a fault from an error or from literal text.
		builder := func(name string) bool { return name == "NewFault" || name == "Fault" }
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.FuncDecl:
				return !builder(n.Name.Name)
			case *ast.CallExpr:
				switch name := calledName(n.Fun); {
				case name == "rpccall.Fault" && len(n.Args) == 3 && carriesError(n.Args[2]):
				case name == "errors.New" && len(n.Args) == 1 && carriesError(n.Args[0]):
				default:
					return true
				}
			case *ast.CompositeLit:
				if name := calledName(n.Type); name != "coreprotocol.Fault" && name != "Fault" {
					return true
				}
				reason, dropped := false, false
				for _, element := range n.Elts {
					if field, ok := element.(*ast.KeyValueExpr); ok {
						key, _ := field.Key.(*ast.Ident)
						reason = reason || key != nil && key.Name == "Reason"
						dropped = dropped || key != nil && key.Name == "Message" && carriesError(field.Value)
					}
				}
				if reason || !dropped {
					return true
				}
			default:
				return true
			}
			t.Errorf("%s drops the reason of an error. Use rpccall.FaultOf or coreprotocol.NewFault, or return the error itself.", files.Position(node.Pos()))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func calledName(expression ast.Expr) string {
	switch e := expression.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		if owner, ok := e.X.(*ast.Ident); ok {
			return owner.Name + "." + e.Sel.Name
		}
	}
	return ""
}

// carriesError reports a message that is a variable, or that Error made.
func carriesError(message ast.Expr) bool {
	switch message.(type) {
	case *ast.Ident, *ast.SelectorExpr:
		return true
	}
	found := false
	ast.Inspect(message, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok {
			selector, ok := call.Fun.(*ast.SelectorExpr)
			found = found || ok && selector.Sel.Name == "Error" && len(call.Args) == 0
		}
		return !found
	})
	return found
}

// The reason has to survive the bytes between the core and its window, both as
// the failure of a call and as the failure inside a result.
func TestReasonCrossesTheWire(t *testing.T) {
	const reason, secret = "Port 7340 is in use by another program.", "listen tcp 10.0.0.7:7340: token=hunter2"
	cause := usertext.Explain(reason, errors.New(secret))

	raw, err := coreprotocol.Marshal(FaultOf(coreprotocol.Request{ID: "1"}, "settings_failed", cause).Error)
	if err != nil {
		t.Fatal(err)
	}
	var fault coreprotocol.Fault
	if err := coreprotocol.Decode(raw, &fault); err != nil {
		t.Fatal(err)
	}
	raw, err = coreprotocol.Marshal(&coreprotocol.BoolResult{Error: coreprotocol.NewFault("", cause)})
	if err != nil {
		t.Fatal(err)
	}
	var result coreprotocol.BoolResult
	if err := coreprotocol.Decode(raw, &result); err != nil {
		t.Fatal(err)
	}
	for _, received := range []error{&fault, result.Error} {
		if got := usertext.Failure("Could not save the settings", received); got != "Could not save the settings. "+reason {
			t.Errorf("the person reads %q", got)
		}
		if !strings.Contains(received.Error(), secret) {
			t.Errorf("the log lost the cause: %q", received)
		}
	}
	// Text that Crude did not write for a person stays in the log.
	if got := coreprotocol.NewFault("settings_failed", errors.New(secret)).UserText(); got != "" {
		t.Errorf("raw text reached the person: %q", got)
	}
	if got := coreprotocol.NewFault("settings_failed", context.DeadlineExceeded).UserText(); got != "The request timed out." {
		t.Errorf("a timeout reads %q", got)
	}
}
