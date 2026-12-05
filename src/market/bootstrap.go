package market

import (
	"fmt"
	"math"
	"sort"
)

// ParInstrumentQuote represents a money-market deposit or par-coupon benchmark bond quote
// used to bootstrap a continuous spot zero-coupon YieldCurve.
type ParInstrumentQuote struct {
	TenorYears float64 `json:"tenor_years"`
	ParRate    float64 `json:"par_rate"`  // Annualized decimal coupon/deposit rate
	Frequency  int     `json:"frequency"` // 0 for zero-coupon / money-market deposit; 1, 2, 4, 12 for par bonds
}

// BootstrapParCurve sequentially strips a zero-coupon YieldCurve (LOG_LINEAR_DF) from
// money-market deposits and par-coupon bonds so every input instrument reprices to par (1.0).
func BootstrapParCurve(name string, quotes []ParInstrumentQuote) (*YieldCurve, error) {
	if len(quotes) == 0 {
		return nil, fmt.Errorf("market: bootstrap requires at least one par quote")
	}
	sorted := make([]ParInstrumentQuote, len(quotes))
	copy(sorted, quotes)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].TenorYears < sorted[j].TenorYears })

	knots := make([]CurveKnot, 0, len(sorted))
	for i, q := range sorted {
		if q.TenorYears <= 0 {
			return nil, fmt.Errorf("market: non-positive tenor %v", q.TenorYears)
		}
		if i > 0 && q.TenorYears == sorted[i-1].TenorYears {
			return nil, fmt.Errorf("market: duplicate tenor %v", q.TenorYears)
		}

		// Money-market / zero-coupon tenor: DF(T) = 1 / (1 + r*T)
		if q.Frequency <= 0 {
			df := 1.0 / (1.0 + q.ParRate*q.TenorYears)
			if df <= 0 {
				return nil, fmt.Errorf("market: invalid discount factor at tenor %v", q.TenorYears)
			}
			knots = append(knots, CurveKnot{
				TenorYears: q.TenorYears,
				ZeroRate:   -math.Log(df) / q.TenorYears,
			})
			continue
		}

		// Solve unknown zero rate at TenorYears so par bond with coupon q.ParRate prices to 1.0.
		dt := 1.0 / float64(q.Frequency)
		cpn := q.ParRate * dt
		numFlows := int(math.Round(q.TenorYears * float64(q.Frequency)))
		if numFlows < 1 {
			numFlows = 1
		}

		evalParPrice := func(candZero float64) float64 {
			trialKnots := append(append([]CurveKnot(nil), knots...), CurveKnot{
				TenorYears: q.TenorYears,
				ZeroRate:   candZero,
			})
			yc := &YieldCurve{Name: name, Interpolation: InterpLogLinearDF, Knots: trialKnots}
			var pv float64
			for k := 1; k <= numFlows; k++ {
				t := float64(k) * dt
				if k == numFlows {
					t = q.TenorYears
					pv += (1.0 + cpn) * yc.DiscountFactor(t)
				} else {
					pv += cpn * yc.DiscountFactor(t)
				}
			}
			return pv
		}

		lo, hi := -0.10, 0.60
		for evalParPrice(lo) < 1.0 && lo > -0.50 {
			lo -= 0.10
		}
		for evalParPrice(hi) > 1.0 && hi < 2.00 {
			hi += 0.25
		}
		for it := 0; it < 80; it++ {
			mid := 0.5 * (lo + hi)
			p := evalParPrice(mid)
			if math.Abs(p-1.0) <= 1e-13 || (hi-lo) <= 1e-14 {
				lo = mid
				hi = mid
				break
			}
			if p > 1.0 {
				lo = mid
			} else {
				hi = mid
			}
		}
		knots = append(knots, CurveKnot{
			TenorYears: q.TenorYears,
			ZeroRate:   0.5 * (lo + hi),
		})
	}

	return NewYieldCurve(name, InterpLogLinearDF, knots)
}

// PriceParInstrument prices a benchmark ParInstrumentQuote on yc (used for bootstrap verification).
func (yc *YieldCurve) PriceParInstrument(q ParInstrumentQuote) float64 {
	if q.Frequency <= 0 {
		return (1.0 + q.ParRate*q.TenorYears) * yc.DiscountFactor(q.TenorYears)
	}
	dt := 1.0 / float64(q.Frequency)
	cpn := q.ParRate * dt
	numFlows := int(math.Round(q.TenorYears * float64(q.Frequency)))
	if numFlows < 1 {
		numFlows = 1
	}
	var pv float64
	for k := 1; k <= numFlows; k++ {
		if k == numFlows {
			pv += (1.0 + cpn) * yc.DiscountFactor(q.TenorYears)
		} else {
			pv += cpn * yc.DiscountFactor(float64(k)*dt)
		}
	}
	return pv
}
