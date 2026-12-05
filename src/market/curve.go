package market

import (
	"fmt"
	"math"
	"sort"
)

// InterpolationMethod defines yield curve interpolation between tenor knots.
type InterpolationMethod string

const (
	InterpLinearZero  InterpolationMethod = "LINEAR_ZERO"
	InterpLogLinearDF InterpolationMethod = "LOG_LINEAR_DF"
)

// CurveKnot is a single (TenorYears, ContinuousZeroRate) point on a spot curve.
type CurveKnot struct {
	TenorYears float64 `json:"tenor_years"`
	ZeroRate   float64 `json:"zero_rate"`
}

// YieldCurve represents a deterministic spot zero-coupon yield curve.
type YieldCurve struct {
	Name          string              `json:"name"`
	Interpolation InterpolationMethod `json:"interpolation"`
	Knots         []CurveKnot         `json:"knots"`
}

// NewYieldCurve validates and constructs a sorted YieldCurve.
func NewYieldCurve(name string, interp InterpolationMethod, knots []CurveKnot) (*YieldCurve, error) {
	if len(knots) == 0 {
		return nil, fmt.Errorf("market: yield curve %q requires at least one knot", name)
	}
	if interp == "" {
		interp = InterpLogLinearDF
	}
	cp := make([]CurveKnot, len(knots))
	copy(cp, knots)
	sort.Slice(cp, func(i, j int) bool { return cp[i].TenorYears < cp[j].TenorYears })
	for i := 0; i < len(cp); i++ {
		if cp[i].TenorYears < 0 {
			return nil, fmt.Errorf("market: negative tenor %v", cp[i].TenorYears)
		}
		if i > 0 && cp[i].TenorYears == cp[i-1].TenorYears {
			return nil, fmt.Errorf("market: duplicate tenor %v", cp[i].TenorYears)
		}
	}
	return &YieldCurve{
		Name:          name,
		Interpolation: interp,
		Knots:         cp,
	}, nil
}

// ZeroRate returns the continuous zero rate at tenor t >= 0.
func (yc *YieldCurve) ZeroRate(t float64) float64 {
	if t <= 0 {
		return yc.Knots[0].ZeroRate
	}
	n := len(yc.Knots)
	if t <= yc.Knots[0].TenorYears {
		return yc.Knots[0].ZeroRate
	}
	if t >= yc.Knots[n-1].TenorYears {
		return yc.Knots[n-1].ZeroRate
	}
	idx := sort.Search(n, func(i int) bool { return yc.Knots[i].TenorYears >= t })
	k0 := yc.Knots[idx-1]
	k1 := yc.Knots[idx]
	w := (t - k0.TenorYears) / (k1.TenorYears - k0.TenorYears)

	if yc.Interpolation == InterpLogLinearDF {
		// ln(DF(t)) = -r(t)*t interpolated linearly -> r(t)*t = (1-w)*r0*t0 + w*r1*t1
		rt := (1.0-w)*(k0.ZeroRate*k0.TenorYears) + w*(k1.ZeroRate*k1.TenorYears)
		return rt / t
	}
	return k0.ZeroRate + w*(k1.ZeroRate-k0.ZeroRate)
}

// DiscountFactor returns exp(-ZeroRate(t)*t).
func (yc *YieldCurve) DiscountFactor(t float64) float64 {
	if t <= 0 {
		return 1.0
	}
	return math.Exp(-yc.ZeroRate(t) * t)
}

// ParallelShift returns a new YieldCurve shifted by deltaRate (e.g. 0.0001 for +1bp).
func (yc *YieldCurve) ParallelShift(deltaRate float64) *YieldCurve {
	shifted := make([]CurveKnot, len(yc.Knots))
	for i, k := range yc.Knots {
		shifted[i] = CurveKnot{
			TenorYears: k.TenorYears,
			ZeroRate:   k.ZeroRate + deltaRate,
		}
	}
	return &YieldCurve{
		Name:          yc.Name + "_SHIFTED",
		Interpolation: yc.Interpolation,
		Knots:         shifted,
	}
}
