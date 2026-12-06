package decimal

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strings"
)

// Scale is 10^12, providing picounit (12 decimal places) precision in Fixed.
const Scale uint64 = 1_000_000_000_000

const scaleDecimals = 12

var (
	// Zero represents 0.0.
	Zero = Fixed{}
	// One represents 1.0.
	One = Fixed{lo: Scale}
)

// Fixed is a zero-allocation, deterministic 128-bit signed fixed-point number
// scaled by 10^12 using sign-magnitude representation.
type Fixed struct {
	neg bool
	hi  uint64
	lo  uint64
}

// FromInt64 constructs a Fixed from an integer value.
func FromInt64(v int64) Fixed {
	if v == 0 {
		return Zero
	}
	neg := v < 0
	var mag uint64
	if neg {
		// Safe two's-complement negation even for math.MinInt64
		mag = uint64(-(v + 1)) + 1
	} else {
		mag = uint64(v)
	}
	hi, lo := bits.Mul64(mag, Scale)
	return Fixed{neg: neg, hi: hi, lo: lo}
}

// FromBasisPoints constructs a Fixed from basis points (1 bp = 0.0001).
func FromBasisPoints(bps int64) Fixed {
	if bps == 0 {
		return Zero
	}
	neg := bps < 0
	var mag uint64
	if neg {
		mag = uint64(-(bps + 1)) + 1
	} else {
		mag = uint64(bps)
	}
	// 1 bp = 10^-4 = 10^8 picounits
	hi, lo := bits.Mul64(mag, 100_000_000)
	return Fixed{neg: neg, hi: hi, lo: lo}
}

// FromFloat64 converts a finite float64 to Fixed with round-half-to-even.
func FromFloat64(v float64) (Fixed, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return Zero, errors.New("decimal: non-finite float64")
	}
	if v == 0 {
		return Zero, nil
	}
	neg := v < 0
	av := math.Abs(v)
	if av < 1e7 {
		scaled := av * float64(Scale)
		rounded := math.RoundToEven(scaled)
		if rounded <= float64(math.MaxUint64) {
			u := uint64(rounded)
			if u == 0 {
				return Zero, nil
			}
			return Fixed{neg: neg, lo: u}, nil
		}
	}
	s := fmt.Sprintf("%.15g", v)
	return FromString(s)
}

// MustFromFloat64 converts a float64 to Fixed and panics if non-finite.
func MustFromFloat64(v float64) Fixed {
	f, err := FromFloat64(v)
	if err != nil {
		panic(err)
	}
	return f
}

// FromString parses an exact decimal or scientific-notation string into Fixed.
func FromString(s string) (Fixed, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Zero, errors.New("decimal: empty string")
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return Zero, errors.New("decimal: invalid sign-only string")
	}

	exp := 0
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		expStr := s[idx+1:]
		s = s[:idx]
		if expStr == "" {
			return Zero, errors.New("decimal: empty exponent")
		}
		eNeg := false
		if expStr[0] == '-' {
			eNeg = true
			expStr = expStr[1:]
		} else if expStr[0] == '+' {
			expStr = expStr[1:]
		}
		if expStr == "" {
			return Zero, errors.New("decimal: invalid exponent")
		}
		for i := 0; i < len(expStr); i++ {
			c := expStr[i]
			if c < '0' || c > '9' {
				return Zero, errors.New("decimal: invalid exponent digit")
			}
			exp = exp*10 + int(c-'0')
			if exp > 1000 {
				return Zero, errors.New("decimal: exponent out of range")
			}
		}
		if eNeg {
			exp = -exp
		}
	}

	intPart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		intPart = s[:dot]
		fracPart = s[dot+1:]
		if strings.IndexByte(fracPart, '.') >= 0 {
			return Zero, errors.New("decimal: multiple decimal points")
		}
	}
	if intPart == "" && fracPart == "" {
		return Zero, errors.New("decimal: no digits")
	}

	digits := make([]byte, 0, len(intPart)+len(fracPart))
	for i := 0; i < len(intPart); i++ {
		if intPart[i] < '0' || intPart[i] > '9' {
			return Zero, errors.New("decimal: invalid integer digit")
		}
		digits = append(digits, intPart[i])
	}
	for i := 0; i < len(fracPart); i++ {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return Zero, errors.New("decimal: invalid fractional digit")
		}
		digits = append(digits, fracPart[i])
	}

	// Effective decimal point position from left of digits slice, then shift by scaleDecimals + exp.
	decPos := len(intPart) + exp + scaleDecimals
	var hi, lo uint64

	if decPos < 0 {
		return Zero, nil
	}
	if decPos == 0 {
		// Round 0.5*10^-12 boundary: strict > 5e-13 rounds to 1 picounit (exact 5e-13 rounds to even = 0)
		if len(digits) > 0 && digits[0] > '5' {
			return Fixed{neg: neg, lo: 1}, nil
		}
		if len(digits) > 0 && digits[0] == '5' {
			for i := 1; i < len(digits); i++ {
				if digits[i] != '0' {
					return Fixed{neg: neg, lo: 1}, nil
				}
			}
		}
		return Zero, nil
	}

	limit := decPos
	if limit > len(digits) {
		limit = len(digits)
	}
	for i := 0; i < limit; i++ {
		d := uint64(digits[i] - '0')
		var err error
		hi, lo, err = mulAdd10(hi, lo, d)
		if err != nil {
			return Zero, err
		}
	}
	for i := limit; i < decPos; i++ {
		var err error
		hi, lo, err = mulAdd10(hi, lo, 0)
		if err != nil {
			return Zero, err
		}
	}

	// Round-half-to-even if there are trailing digits past decPos.
	if decPos < len(digits) {
		first := digits[decPos]
		roundUp := false
		if first > '5' {
			roundUp = true
		} else if first == '5' {
			hasNonZeroTail := false
			for i := decPos + 1; i < len(digits); i++ {
				if digits[i] != '0' {
					hasNonZeroTail = true
					break
				}
			}
			if hasNonZeroTail || (lo&1) == 1 {
				roundUp = true
			}
		}
		if roundUp {
			var carry uint64
			lo, carry = bits.Add64(lo, 1, 0)
			hi, carry = bits.Add64(hi, 0, carry)
			if carry != 0 {
				return Zero, errors.New("decimal: overflow during rounding")
			}
		}
	}

	if hi == 0 && lo == 0 {
		return Zero, nil
	}
	return Fixed{neg: neg, hi: hi, lo: lo}, nil
}

// MustFromString parses a decimal string and panics on error.
func MustFromString(s string) Fixed {
	f, err := FromString(s)
	if err != nil {
		panic(err)
	}
	return f
}

func mulAdd10(hi, lo, d uint64) (uint64, uint64, error) {
	pHi, pLo := bits.Mul64(lo, 10)
	hHi, hLo := bits.Mul64(hi, 10)
	if hHi != 0 {
		return 0, 0, errors.New("decimal: 128-bit overflow")
	}
	nLo, c := bits.Add64(pLo, d, 0)
	nHi, c2 := bits.Add64(hLo, pHi, c)
	if c2 != 0 {
		return 0, 0, errors.New("decimal: 128-bit overflow")
	}
	return nHi, nLo, nil
}

// IsZero reports whether f == 0.
func (f Fixed) IsZero() bool { return f.hi == 0 && f.lo == 0 }

// IsNeg reports whether f < 0.
func (f Fixed) IsNeg() bool { return f.neg && !f.IsZero() }

// Abs returns |f|.
func (f Fixed) Abs() Fixed {
	f.neg = false
	return f
}

// Neg returns -f.
func (f Fixed) Neg() Fixed {
	if f.IsZero() {
		return Zero
	}
	f.neg = !f.neg
	return f
}

// Cmp compares f and g, returning -1, 0, or +1.
func (f Fixed) Cmp(g Fixed) int {
	if f.IsZero() && g.IsZero() {
		return 0
	}
	if f.neg != g.neg {
		if f.neg {
			return -1
		}
		return 1
	}
	mag := cmpU128(f.hi, f.lo, g.hi, g.lo)
	if f.neg {
		return -mag
	}
	return mag
}

func cmpU128(aHi, aLo, bHi, bLo uint64) int {
	if aHi < bHi {
		return -1
	}
	if aHi > bHi {
		return 1
	}
	if aLo < bLo {
		return -1
	}
	if aLo > bLo {
		return 1
	}
	return 0
}

func addU128(aHi, aLo, bHi, bLo uint64) (uint64, uint64) {
	lo, c := bits.Add64(aLo, bLo, 0)
	hi, _ := bits.Add64(aHi, bHi, c)
	return hi, lo
}

func subU128(aHi, aLo, bHi, bLo uint64) (uint64, uint64) {
	lo, b := bits.Sub64(aLo, bLo, 0)
	hi, _ := bits.Sub64(aHi, bHi, b)
	return hi, lo
}

// Add returns f + g.
func (f Fixed) Add(g Fixed) Fixed {
	if f.IsZero() {
		return g
	}
	if g.IsZero() {
		return f
	}
	if f.neg == g.neg {
		hi, lo := addU128(f.hi, f.lo, g.hi, g.lo)
		return Fixed{neg: f.neg, hi: hi, lo: lo}
	}
	c := cmpU128(f.hi, f.lo, g.hi, g.lo)
	if c == 0 {
		return Zero
	}
	if c > 0 {
		hi, lo := subU128(f.hi, f.lo, g.hi, g.lo)
		return Fixed{neg: f.neg, hi: hi, lo: lo}
	}
	hi, lo := subU128(g.hi, g.lo, f.hi, f.lo)
	return Fixed{neg: g.neg, hi: hi, lo: lo}
}

// Sub returns f - g.
func (f Fixed) Sub(g Fixed) Fixed {
	return f.Add(g.Neg())
}

// Mul returns (f * g) rounded half-to-even at 10^-12 precision with zero heap allocations.
func (f Fixed) Mul(g Fixed) Fixed {
	if f.IsZero() || g.IsZero() {
		return Zero
	}
	neg := f.neg != g.neg

	// 128x128 -> 256-bit unsigned product p[3..0]
	p1, p0 := bits.Mul64(f.lo, g.lo)
	aHi, aLo := bits.Mul64(f.lo, g.hi)
	bHi, bLo := bits.Mul64(f.hi, g.lo)
	p3, p2 := bits.Mul64(f.hi, g.hi)

	var c1, c2, c3 uint64
	p1, c1 = bits.Add64(p1, aLo, 0)
	p2, c2 = bits.Add64(p2, aHi, c1)
	p3, _ = bits.Add64(p3, 0, c2)

	p1, c1 = bits.Add64(p1, bLo, 0)
	p2, c2 = bits.Add64(p2, bHi, c1)
	p3, _ = bits.Add64(p3, 0, c2)

	// Divide 256-bit number by Scale (< 2^40) using exact 64-bit limb division.
	var q [4]uint64
	var rem uint64
	p := [4]uint64{p0, p1, p2, p3}
	for i := 3; i >= 0; i-- {
		q[i], rem = bits.Div64(rem, p[i], Scale)
	}

	// Round half to even.
	half := Scale >> 1
	if rem > half || (rem == half && (q[0]&1) == 1) {
		q[0], c1 = bits.Add64(q[0], 1, 0)
		q[1], c2 = bits.Add64(q[1], 0, c1)
		_ = c2
	}
	_ = c3

	if q[1] == 0 && q[0] == 0 {
		return Zero
	}
	return Fixed{neg: neg, hi: q[1], lo: q[0]}
}

// Div returns (f / g) rounded half-to-even at 10^-12 precision.
func (f Fixed) Div(g Fixed) (Fixed, error) {
	if g.IsZero() {
		return Zero, errors.New("decimal: division by zero")
	}
	if f.IsZero() {
		return Zero, nil
	}
	neg := f.neg != g.neg

	// Compute num = |f| * Scale (up to 192 bits: num[2..0]).
	h0, num0 := bits.Mul64(f.lo, Scale)
	h1, m1 := bits.Mul64(f.hi, Scale)
	num1, c := bits.Add64(m1, h0, 0)
	num2 := h1 + c

	if g.hi == 0 {
		var q [3]uint64
		var rem uint64
		q[2], rem = bits.Div64(0, num2, g.lo)
		q[1], rem = bits.Div64(rem, num1, g.lo)
		q[0], rem = bits.Div64(rem, num0, g.lo)

		// Compare 2*rem with g.lo safely without overflow.
		half := g.lo >> 1
		odd := g.lo & 1
		roundUp := rem > half || (odd == 0 && rem == half && (q[0]&1) == 1)
		if roundUp {
			var c1 uint64
			q[0], c1 = bits.Add64(q[0], 1, 0)
			q[1], _ = bits.Add64(q[1], 0, c1)
		}
		if q[1] == 0 && q[0] == 0 {
			return Zero, nil
		}
		return Fixed{neg: neg, hi: q[1], lo: q[0]}, nil
	}

	// Exact 192-by-128 binary long division (zero allocations).
	var qHi, qLo uint64
	var remHi, remLo, remTop uint64
	num := [3]uint64{num0, num1, num2}
	for bit := 191; bit >= 0; bit-- {
		// Shift rem left by 1 and bring in bit from num
		remTop = (remTop << 1) | (remHi >> 63)
		remHi = (remHi << 1) | (remLo >> 63)
		inBit := (num[bit/64] >> uint(bit%64)) & 1
		remLo = (remLo << 1) | inBit

		// Shift q left by 1
		qHi = (qHi << 1) | (qLo >> 63)
		qLo <<= 1

		// If rem >= g, subtract g from rem and set LSB of q
		if remTop > 0 || cmpU128(remHi, remLo, g.hi, g.lo) >= 0 {
			var b1, b2 uint64
			remLo, b1 = bits.Sub64(remLo, g.lo, 0)
			remHi, b2 = bits.Sub64(remHi, g.hi, b1)
			remTop -= b2
			qLo |= 1
		}
	}

	// Round half to even: compare 2*rem with g.
	twoTop := (remTop << 1) | (remHi >> 63)
	twoHi := (remHi << 1) | (remLo >> 63)
	twoLo := remLo << 1
	cmp := 1
	if twoTop == 0 {
		cmp = cmpU128(twoHi, twoLo, g.hi, g.lo)
	}
	if cmp > 0 || (cmp == 0 && (qLo&1) == 1) {
		var c1 uint64
		qLo, c1 = bits.Add64(qLo, 1, 0)
		qHi += c1
	}

	if qHi == 0 && qLo == 0 {
		return Zero, nil
	}
	return Fixed{neg: neg, hi: qHi, lo: qLo}, nil
}

// Round rounds f to the specified number of decimal places (0..12) using round-half-to-even.
func (f Fixed) Round(places int) Fixed {
	if places >= scaleDecimals || f.IsZero() {
		return f
	}
	if places < 0 {
		places = 0
	}
	step := uint64(1)
	for i := 0; i < scaleDecimals-places; i++ {
		step *= 10
	}
	q1, rem := bits.Div64(0, f.hi, step)
	q0, rem := bits.Div64(rem, f.lo, step)
	half := step >> 1
	if rem > half || (rem == half && (q0&1) == 1) {
		var c uint64
		q0, c = bits.Add64(q0, 1, 0)
		q1 += c
	}
	// Multiply back by step.
	p1, lo := bits.Mul64(q0, step)
	_, hi := bits.Mul64(q1, step)
	hi += p1
	if hi == 0 && lo == 0 {
		return Zero
	}
	return Fixed{neg: f.neg, hi: hi, lo: lo}
}

// Float64 converts f to the nearest IEEE-754 float64.
func (f Fixed) Float64() float64 {
	if f.IsZero() {
		return 0
	}
	mag := float64(f.hi)*18446744073709551616.0 + float64(f.lo)
	val := mag / float64(Scale)
	if f.neg {
		return -val
	}
	return val
}

// ToRat converts f to an exact *big.Rat (used in invariant verification).
func (f Fixed) ToRat() *big.Rat {
	if f.IsZero() {
		return new(big.Rat)
	}
	var mag big.Int
	mag.SetUint64(f.hi)
	mag.Lsh(&mag, 64)
	var loInt big.Int
	loInt.SetUint64(f.lo)
	mag.Or(&mag, &loInt)
	if f.neg {
		mag.Neg(&mag)
	}
	denom := new(big.Int).SetUint64(Scale)
	return new(big.Rat).SetFrac(&mag, denom)
}

// String formats f with trimmed trailing zeros after the decimal point (or full integer).
func (f Fixed) String() string {
	if f.IsZero() {
		return "0"
	}
	hi, lo := f.hi, f.lo
	var digits [40]byte
	pos := len(digits)
	for hi > 0 || lo > 0 {
		var rem uint64
		hi, rem = bits.Div64(0, hi, 10)
		lo, rem = bits.Div64(rem, lo, 10)
		pos--
		digits[pos] = byte('0' + rem)
	}
	raw := string(digits[pos:])
	for len(raw) <= scaleDecimals {
		raw = "0" + raw
	}
	split := len(raw) - scaleDecimals
	intPart := raw[:split]
	fracPart := strings.TrimRight(raw[split:], "0")

	var sb strings.Builder
	if f.neg {
		sb.WriteByte('-')
	}
	sb.WriteString(intPart)
	if fracPart != "" {
		sb.WriteByte('.')
		sb.WriteString(fracPart)
	}
	return sb.String()
}

// StringFixed formats f with exactly n decimal places (0..12).
func (f Fixed) StringFixed(n int) string {
	if n < 0 {
		n = 0
	}
	if n > scaleDecimals {
		n = scaleDecimals
	}
	r := f.Round(n)
	s := r.Abs().String()
	dot := strings.IndexByte(s, '.')
	var intPart, fracPart string
	if dot < 0 {
		intPart = s
		fracPart = ""
	} else {
		intPart = s[:dot]
		fracPart = s[dot+1:]
	}
	if n > 0 {
		if len(fracPart) < n {
			fracPart += strings.Repeat("0", n-len(fracPart))
		} else {
			fracPart = fracPart[:n]
		}
		s = intPart + "." + fracPart
	} else {
		s = intPart
	}
	if r.IsNeg() {
		return "-" + s
	}
	return s
}
