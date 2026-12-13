package agent

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxExpression = 200
	// maxBits keeps a power like 9 ** 9 ** 9 from filling the memory.
	maxBits = 10_000
)

// calculate works out plain arithmetic, exactly. It never runs code: anything
// but numbers, + - * / % ** and parentheses is refused.
func calculate(expression string) (string, error) {
	if len(expression) > maxExpression {
		return "", errors.New("the expression is too long")
	}
	p := &parser{rest: expression}
	value := p.sum()
	if p.err == nil && p.peek() != "" {
		p.fail("can't read %q: only numbers, + - * / %% ** and parentheses are allowed", p.rest)
	}
	if p.err != nil {
		return "", p.err
	}
	if value.IsInt() {
		return value.Num().String(), nil
	}
	f, _ := value.Float64()
	return strconv.FormatFloat(f, 'g', 12, 64), nil
}

// A parser has one method for each level of precedence. After the first error,
// what the methods return no longer matters.
type parser struct {
	rest string
	err  error
}

var number = regexp.MustCompile(`^(\d+(\.\d+)?|\.\d+)`)

func (p *parser) fail(format string, args ...any) *big.Rat {
	if p.err == nil {
		p.err = fmt.Errorf(format, args...)
	}
	return new(big.Rat)
}

// peek returns the operator or bracket that comes next, another character if
// there is none, or "" at the end.
func (p *parser) peek() string {
	p.rest = strings.TrimLeft(p.rest, " \t")
	if strings.HasPrefix(p.rest, "**") {
		return "**"
	}
	return p.rest[:min(1, len(p.rest))]
}

// next reports whether token comes next, and if so moves past it.
func (p *parser) next(token string) bool {
	if p.err != nil || p.peek() != token {
		return false
	}
	p.rest = p.rest[len(token):]
	return true
}

func (p *parser) sum() *big.Rat {
	value := p.product()
	for {
		switch {
		case p.next("+"):
			value = new(big.Rat).Add(value, p.product())
		case p.next("-"):
			value = new(big.Rat).Sub(value, p.product())
		default:
			return value
		}
	}
}

func (p *parser) product() *big.Rat {
	value := p.signed()
	for {
		switch {
		case p.next("*"):
			value = new(big.Rat).Mul(value, p.signed())
		case p.next("/"):
			by := p.signed()
			if by.Sign() == 0 {
				return p.fail("can't divide by zero")
			}
			value = new(big.Rat).Quo(value, by)
		case p.next("%"):
			by := p.signed()
			if !value.IsInt() || !by.IsInt() || by.Sign() <= 0 {
				return p.fail("%% needs a whole number on the left, and one above zero on the right")
			}
			value = new(big.Rat).SetInt(new(big.Int).Mod(value.Num(), by.Num()))
		default:
			return value
		}
	}
}

func (p *parser) signed() *big.Rat {
	switch {
	case p.next("-"):
		return new(big.Rat).Neg(p.signed())
	case p.next("+"):
		return p.signed()
	}
	return p.power()
}

func (p *parser) power() *big.Rat {
	base := p.value()
	if !p.next("**") {
		return base
	}
	exponent := p.signed()
	if p.err != nil {
		return base
	}
	if !exponent.IsInt() || !exponent.Num().IsInt64() {
		return p.fail("** needs a whole number on the right")
	}
	n := exponent.Num().Int64()
	if n < 0 {
		if base.Sign() == 0 {
			return p.fail("can't divide by zero")
		}
		base, n = new(big.Rat).Inv(base), -n
	}
	if n > 100 || n*int64(base.Num().BitLen()+base.Denom().BitLen()) > maxBits {
		return p.fail("the number is too large")
	}
	by := big.NewInt(n)
	return new(big.Rat).SetFrac(new(big.Int).Exp(base.Num(), by, nil), new(big.Int).Exp(base.Denom(), by, nil))
}

func (p *parser) value() *big.Rat {
	if p.next("(") {
		value := p.sum()
		if !p.next(")") {
			return p.fail("a closing bracket is missing")
		}
		return value
	}
	p.peek() // skips spaces
	digits := number.FindString(p.rest)
	value, ok := new(big.Rat).SetString(digits)
	if !ok {
		return p.fail("expected a number at %q", p.rest)
	}
	p.rest = p.rest[len(digits):]
	return value
}
