package checker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

func stdPrelude(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, name := range []string{"System/Text.mr", "System/Console.mr", "System/IO.mr", "System/Environment.mr", "System/Convert.mr"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "std", name))
		if err != nil {
			t.Fatalf("read std/%s: %v", name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "use System.") {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func checkSource(t *testing.T, src string) []Error {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "use System.") {
			continue
		}
		lines = append(lines, line)
	}
	full := stdPrelude(t) + strings.Join(lines, "\n")
	tokens, lexErrs := lexer.New("test.mr", full).Tokenize()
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
        Console.WriteLine($"Order reserved. Left: {remaining}");
        return remaining;
    }
}

int main() {
    var service = new CheckoutService(new Inventory(8));
    var left = service.Run(3) or err {
        if err == CheckoutError.EmptyCart {
            Console.ErrorLine("Add at least one item.");
        } else {
            Console.ErrorLine("Not enough stock.");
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
        Console.WriteLine(err);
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
        Console.WriteLine(err);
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
    Console.WriteLine(s);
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
    Console.WriteLine(s);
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
