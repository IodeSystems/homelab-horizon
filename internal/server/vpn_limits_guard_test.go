package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A destination limit enforced on one path alone is a comment (CLAUDE.md #14),
// and an input assembled field by field goes silently short when the struct
// gains a field (#15). So this scans every non-test Go file for the TYPES that
// carry the rules' inputs — not for the field names — and fails on:
//
//   - an iptables.Inputs or wireguard.ForwardChainOpts literal that does not
//     set Limits: that path would install or expect rules without the limits,
//     and a limited client would reach what its profile allows until the
//     next rebuild from a path that does;
//   - the same literal without GatewayLANIP (found 2026-12-31 missing from
//     the startup path: a jailed peer could not reach the portal on the
//     gateway's LAN address until the first rebuild);
//   - a SetMFAJail call whose argument is not mfaJailFor(...): that path would
//     render haproxy.cfg without the L7 limits.
//
// Positive control: the scan must find the literals and calls it guards, or it
// proves nothing (an empty scan is a claim about the tool — #15).
func TestEveryRulePathCarriesTheLimits(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	literals, calls := 0, 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case "node_modules", ".git", "ui", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CompositeLit:
				name := typeName(x.Type)
				guarded := name == "iptables.Inputs" || name == "wireguard.ForwardChainOpts" ||
					(name == "Inputs" && f.Name.Name == "iptables")
				if !guarded {
					return true
				}
				literals++
				set := map[string]bool{}
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if id, ok := kv.Key.(*ast.Ident); ok {
							set[id.Name] = true
						}
					}
				}
				if !set["Limits"] {
					t.Errorf("%s: %s literal without Limits — this path renders rules with no destination limits", fset.Position(x.Pos()), name)
				}
				// GatewayLANIP: a path without it strands a jailed peer whose
				// kiosk name resolves to the gateway's LAN address.
				if !set["GatewayLANIP"] {
					t.Errorf("%s: %s literal without GatewayLANIP — a jailed peer cannot reach the portal on the LAN address from this path", fset.Position(x.Pos()), name)
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "SetMFAJail" || len(x.Args) != 1 {
					return true
				}
				calls++
				if c, ok := x.Args[0].(*ast.CallExpr); ok {
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "mfaJailFor" {
						return true
					}
				}
				t.Errorf("%s: SetMFAJail without mfaJailFor — this path renders haproxy.cfg with no L7 limits", fset.Position(x.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if literals < 5 || calls < 5 {
		t.Fatalf("control: found %d rule-input literals and %d SetMFAJail calls; expected at least 5 of each — the scan is not seeing the code", literals, calls)
	}
}

func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		if p, ok := x.X.(*ast.Ident); ok {
			return p.Name + "." + x.Sel.Name
		}
	}
	return ""
}
