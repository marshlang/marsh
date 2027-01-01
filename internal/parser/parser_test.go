package parser

import (
	"testing"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/lexer"
)

func TestParseDesignExample(t *testing.T) {
	src := `
use System.Console;

@error
enum CheckoutError {
    EmptyCart,
    NotEnoughStock,
}

interface IReservable {
    int!CheckoutError Reserve(int requested);
}

class Inventory(pub int Available) : IReservable {
    pub int!CheckoutError Reserve(int requested) {
        if requested == 0 {
            fail CheckoutError.EmptyCart;
        }
        if requested > Available {
            fail CheckoutError.NotEnoughStock;
        }
        Available -= requested;
        return Available;
    }
}

class CheckoutService(priv IReservable inventory) {
    pub int!CheckoutError Run(int requested) {
        var remaining = inventory.Reserve(requested)?;
        println($"Order reserved. Left: {remaining}");
        return remaining;
    }
}

int main() {
    var service = new CheckoutService(new Inventory(8));
    var left = service.Run(3) or err {
        if err == CheckoutError.EmptyCart {
            eprintln("Add at least one item.");
        } else {
            eprintln("Not enough stock.");
        }
        return 1;
    };

    var safeLeft = service.Run(99) or 0;
    var nums = [1, 2, 3];
    var scores = {"ala": 10, "jan": 7};
    return 0;
}
`
	tokens, lexErrs := lexer.New("checkout.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("unexpected lex errors: %v", lexErrs)
	}
	file, parseErrs := New("checkout.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("unexpected parse errors: %v", parseErrs)
	}

	if len(file.Imports) != 1 {
		t.Fatalf("got %d imports, want 1", len(file.Imports))
	}
	if len(file.Decls) != 5 {
		t.Fatalf("got %d decls, want 5", len(file.Decls))
	}

	enumDecl, ok := file.Decls[0].(*ast.EnumDecl)
	if !ok || !enumDecl.IsError || enumDecl.Name != "CheckoutError" {
		t.Fatalf("unexpected first decl: %+v", file.Decls[0])
	}

	ifaceDecl, ok := file.Decls[1].(*ast.InterfaceDecl)
	if !ok || ifaceDecl.Name != "IReservable" || len(ifaceDecl.Methods) != 1 {
		t.Fatalf("unexpected second decl: %+v", file.Decls[1])
	}
	if ifaceDecl.Methods[0].ReturnType.ErrType == nil || ifaceDecl.Methods[0].ReturnType.ErrType.Name != "CheckoutError" {
		t.Fatalf("expected error union return type, got %+v", ifaceDecl.Methods[0].ReturnType)
	}

	invDecl, ok := file.Decls[2].(*ast.ClassDecl)
	if !ok || invDecl.Name != "Inventory" || len(invDecl.PrimaryParams) != 1 {
		t.Fatalf("unexpected third decl: %+v", file.Decls[2])
	}

	mainDecl, ok := file.Decls[4].(*ast.FuncDecl)
	if !ok || mainDecl.Name != "main" {
		t.Fatalf("unexpected fifth decl: %+v", file.Decls[4])
	}
}
