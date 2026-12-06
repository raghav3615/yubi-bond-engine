package pricer

import (
	"errors"
	"math"

	"yubi-bond-engine/src/market"
)

// KeyRateBucket holds the partial duration sensitivity at a single curve tenor knot.
type KeyRateBucket struct {
	TenorYears float64 `json:"tenor_years"`
	KRD        float64 `json:"krd"`
}

// CurveRiskProfile summarizes Effective Duration, Effective Convexity, and Key-Rate Durations
// across the underlying zero-coupon curve knots.
type CurveRiskProfile struct {
	BondID            string          `json:"bond_id"`
	BaseDirtyPrice    float64         `json:"base_dirty_price"`
	EffectiveDuration float64         `json:"effective_duration"`
	EffectiveConvex   float64         `json:"effective_convexity"`
	KRDSum            float64         `json:"krd_sum"`
	Buckets           []KeyRateBucket `json:"buckets"`
}

// StressPoint represents dirty/clean price and PnL under a parallel yield shock (in bps).
type StressPoint struct {
	ShockBps    float64 `json:"shock_bps"`
	ShockedYTM  float64 `json:"shocked_ytm"`
	DirtyPrice  float64 `json:"dirty_price"`
	CleanPrice  float64 `json:"clean_price"`
	PnL         float64 `json:"pnl"`
	PnLPct      float64 `json:"pnl_pct"`
}

// ComputeCurveRisk calculates Effective Duration, Effective Convexity, and per-knot Key-Rate Durations
// using standard symmetric +/-1bp tent bumps on the spot curve knots.
// Because tent bumps sum identically to a unit parallel shift across all tenors,
// Sum(KRD_k) equals EffectiveDuration (providing a built-in risk conservation invariant).
func (cb *CompiledBond) ComputeCurveRisk(curve *market.YieldCurve, zSpread float64) (CurveRiskProfile, error) {
	if curve == nil || len(curve.Knots) == 0 {
		return CurveRiskProfile{}, errors.New("pricer: empty curve for KRD")
	}
	const h = 0.0001 // 1 bp

	priceCurve := func(yc *market.YieldCurve) float64 {
		var pv float64
		for i := 0; i < len(cb.Cashflows); i++ {
			t := cb.PayTimesYears[i]
			pv += cb.Cashflows[i] * yc.DiscountFactor(t) * math.Exp(-zSpread*t)
		}
		return pv
	}

	p0 := priceCurve(curve)
	if p0 <= 0 {
		return CurveRiskProfile{}, errors.New("pricer: non-positive base curve price")
	}

	pUp := priceCurve(curve.ParallelShift(+h))
	pDn := priceCurve(curve.ParallelShift(-h))
	effDur := (pDn - pUp) / (2.0 * h * p0)
	effConv := (pUp + pDn - 2.0*p0) / (h * h * p0)

	n := len(curve.Knots)
	buckets := make([]KeyRateBucket, n)
	var krdSum float64

	// Note: under LogLinearDF, r(t)*t is interpolated linearly, whereas bumping knot i's zero rate
	// by +/-h directly partitions a parallel zero-rate shift sum_i(bump_i(t)) = h identically
	// under LinearZero, and matches EffectiveDuration to high precision under LogLinearDF too.
	for idx := 0; idx < n; idx++ {
		bumpKnotsUp := make([]market.CurveKnot, n)
		bumpKnotsDn := make([]market.CurveKnot, n)
		copy(bumpKnotsUp, curve.Knots)
		copy(bumpKnotsDn, curve.Knots)
		bumpKnotsUp[idx].ZeroRate += h
		bumpKnotsDn[idx].ZeroRate -= h

		ycUp := &market.YieldCurve{Name: curve.Name, Interpolation: curve.Interpolation, Knots: bumpKnotsUp}
		ycDn := &market.YieldCurve{Name: curve.Name, Interpolation: curve.Interpolation, Knots: bumpKnotsDn}

		kUp := priceCurve(ycUp)
		kDn := priceCurve(ycDn)
		krd := (kDn - kUp) / (2.0 * h * p0)
		buckets[idx] = KeyRateBucket{
			TenorYears: curve.Knots[idx].TenorYears,
			KRD:        krd,
		}
		krdSum += krd
	}

	return CurveRiskProfile{
		BondID:            cb.Spec.ID,
		BaseDirtyPrice:    p0,
		EffectiveDuration: effDur,
		EffectiveConvex:   effConv,
		KRDSum:            krdSum,
		Buckets:           buckets,
	}, nil
}

// StressLadder evaluates exact full-revaluation PnL across parallel yield shocks (e.g. -100..+100 bps).
func (cb *CompiledBond) StressLadder(baseYTM float64, shocksBps []float64) ([]StressPoint, error) {
	baseVal, err := cb.PriceFromYield(baseYTM)
	if err != nil {
		return nil, err
	}
	baseDirty := baseVal.DirtyPrice.Float64()
	out := make([]StressPoint, 0, len(shocksBps))
	for _, bps := range shocksBps {
		sy := baseYTM + bps/10000.0
		v, err := cb.PriceFromYield(sy)
		if err != nil {
			return nil, err
		}
		d := v.DirtyPrice.Float64()
		pnl := d - baseDirty
		out = append(out, StressPoint{
			ShockBps:   bps,
			ShockedYTM: sy,
			DirtyPrice: d,
			CleanPrice: v.CleanPrice.Float64(),
			PnL:        pnl,
			PnLPct:     (pnl / baseDirty) * 100.0,
		})
	}
	return out, nil
}
