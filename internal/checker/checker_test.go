package checker

import (
	"testing"

	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

func checkSource(t *testing.T, src string) []Error {
	t.Helper()
	tokens, lexErrs := lexer.New("test.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("unexpected lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("test.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("unexpected parse errors: %v", parseErrs)
	}
	_, errs := New().CheckFile(file)
	return errs
}

func TestCheckDesignExample(t *testing.T) {
	src := `
use std.io;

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
    return 0;
}
`
	errs := checkSource(t, src)
	if len(errs) != 0 {
		t.Fatalf("expected no type errors, got: %v", errs)
	}
}

func TestCheckVisibilityViolation(t *testing.T) {
	src := `
class Secret(priv int code) {}

int main() {
    var s = new Secret(42);
    var x = s.code;
    return x;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected visibility error for accessing priv field")
	}
}

func TestCheckErrorPropagationMismatch(t *testing.T) {
	src := `
@error enum ErrA { FailA }
@error enum ErrB { FailB }

int!ErrA DoA() {
    fail ErrA.FailA;
}

int!ErrB DoB() {
    var x = DoA()?;
    return x;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected error type mismatch on '?'")
	}
}

func TestCheckOrErrMustTerminateForValue(t *testing.T) {
	src := `
@error enum Err { Bad }

int!Err Make() {
    fail Err.Bad;
}

int main() {
    var x = Make() or err {
        println(err);
    };
    return x;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected error when non-void 'or err' handler does not return or fail")
	}
}

func TestCheckOrErrStatementMayFallThrough(t *testing.T) {
	src := `
@error enum Err { Bad }

void!Err Do() {
    fail Err.Bad;
}

int main() {
    Do() or err {
        println(err);
    };
    return 0;
}
`
	errs := checkSource(t, src)
	if len(errs) != 0 {
		t.Fatalf("expected no errors for statement-level 'or err', got: %v", errs)
	}
}

func TestCheckMatchExhaustiveness(t *testing.T) {
	src := `
@error enum Err { A, B, C }

int main() {
    var e = Err.A;
    var s = match e {
        Err.A => "a",
        Err.B => "b",
    };
    println(s);
    return 0;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected non-exhaustive match error for missing Err.C")
	}
}

func TestCheckMatchWildcardSatisfiesExhaustiveness(t *testing.T) {
	src := `
@error enum Err { A, B, C }

int main() {
    var e = Err.A;
    var s = match e {
        Err.A => "a",
        _ => "other",
    };
    println(s);
    return 0;
}
`
	errs := checkSource(t, src)
	if len(errs) != 0 {
		t.Fatalf("expected no errors with wildcard arm, got: %v", errs)
	}
}

func TestCheckPropertyPrivSetViolation(t *testing.T) {
	src := `
class Counter {
    pub int Count { get; priv set; } = 0;
}

int main() {
    var c = new Counter();
    c.Count = 5;
    return c.Count;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected error when writing to property with 'priv set' from outside class")
	}
}

func TestCheckAbstractMethodMustBeImplemented(t *testing.T) {
	src := `
abstract class Shape {
    pub abstract int Area();
}

class Broken : Shape {}

int main() {
    return 0;
}
`
	errs := checkSource(t, src)
	if len(errs) == 0 {
		t.Fatal("expected error when non-abstract subclass does not implement abstract method")
	}
}
