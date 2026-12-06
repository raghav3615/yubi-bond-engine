package pricer

import (
	"errors"
	"fmt"
	"math"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/market"
	"yubi-bond-engine/src/schedule"
)

// ValuationResult holds deterministic pricing, yield, and sensitivity metrics.
type ValuationResult struct {
	BondID           string        `json:"bond_id"`
	SettlementDate   calendar.Date `json:"settlement_date"`
	DirtyPrice       decimal.Fixed `json:"dirty_price"`
	CleanPrice       decimal.Fixed `json:"clean_price"`
	AccruedInterest  decimal.Fixed `json:"accrued_interest"`
	CleanPctOfPar    float64       `json:"clean_pct_of_par"`
	DirtyPctOfPar    float64       `json:"dirty_pct_of_par"`
	YTM              float64       `json:"ytm"`
	ZSpreadBps       float64       `json:"z_spread_bps,omitempty"`
	MacaulayDuration float64       `json:"macaulay_duration"`
	ModifiedDuration float64       `json:"modified_duration"`
	Convexity        float64       `json:"convexity"`
	DV01             float64       `json:"dv01"`
	SolverIterations int           `json:"solver_iterations"`
	RemainingFlows   int           `json:"remaining_flows"`
}

// CompiledBond stores precomputed float64 arrays derived from a CashflowPeriod schedule
// so repeated yield/spread/batch pricing executes with zero heap allocations.
type CompiledBond struct {
	Spec            schedule.BondSpec
	Schedule        []schedule.CashflowPeriod
	Settlement      calendar.Date
	CompoundingFreq int
	Accrued         decimal.Fixed
	AccruedFloat    float64
	FaceFloat       float64
	StartIndex      int
	TimesYears      []float64 // t_j in years from Settlement to AccrualEnd
	PayTimesYears   []float64 // t_j in years from Settlement to PaymentDate (for curve discounting)
	TimesPeriods    []float64 // t_j in compounding periods from Settlement
	Cashflows       []float64 // TotalCashflow_j
}

// Compile precomputes deterministic cashflow times and accrued interest for a settlement date.
func Compile(spec *schedule.BondSpec, sched []schedule.CashflowPeriod, settlement calendar.Date) (*CompiledBond, error) {
	if len(sched) == 0 {
		return nil, errors.New("pricer: empty schedule")
	}
	if settlement >= spec.MaturityDate {
		return nil, fmt.Errorf("pricer: settlement %s is at or after maturity %s", settlement, spec.MaturityDate)
	}
	compFreq := spec.Frequency
	if compFreq <= 0 {
		compFreq = 2 // Street convention: semi-annual compounding for zero-coupon bonds
	}

	dated := spec.EffectiveDatedDate()

	// Locate first period whose AccrualEnd > settlement
	startIdx := len(sched)
	for i := range sched {
		if sched[i].AccrualEnd > settlement {
			startIdx = i
			break
		}
	}
	if startIdx >= len(sched) {
		return nil, fmt.Errorf("pricer: no future cashflows after settlement %s", settlement)
	}

	// Exact fixed-point accrued interest on the active period
	accrued := decimal.Zero
	active := sched[startIdx]
	if settlement > active.AccrualStart && settlement >= dated && spec.Frequency > 0 && !active.CouponRate.IsZero() {
		ctx := daycount.Context{
			RefStart:   active.RefStart,
			RefEnd:     active.RefEnd,
			Frequency:  spec.Frequency,
			IsMaturity: startIdx == len(sched)-1,
		}
		accAlpha, err := daycount.YearFractionFixed(spec.DayCount, active.AccrualStart, settlement, ctx)
		if err != nil {
			return nil, err
		}
		accrued = active.Notional.Mul(active.CouponRate).Mul(accAlpha).Round(8)
	}

	remCount := len(sched) - startIdx
	tYears := make([]float64, remCount)
	payTYears := make([]float64, remCount)
	tPeriods := make([]float64, remCount)
	cfs := make([]float64, remCount)

	// Determine fractional first period cleanly for periodic conventions so par bonds price identically to par.
	isPeriodicDC := spec.DayCount == daycount.ACTACTICMA ||
		spec.DayCount == daycount.Thirty360 ||
		spec.DayCount == daycount.ThirtyE360 ||
		spec.DayCount == daycount.ThirtyEISDA

	var firstPeriodWeight float64
	if spec.Frequency > 0 && isPeriodicDC {
		effStart := settlement
		if effStart < active.AccrualStart {
			effStart = active.AccrualStart
		}
		ctx := daycount.Context{
			RefStart:   active.RefStart,
			RefEnd:     active.RefEnd,
			Frequency:  spec.Frequency,
			IsMaturity: startIdx == len(sched)-1,
		}
		remAlpha, err := daycount.YearFraction(spec.DayCount, effStart, active.AccrualEnd, ctx)
		if err != nil {
			return nil, err
		}
		fullAlpha := active.YearFraction.Float64()
		if fullAlpha > 0 && !active.IsStub {
			firstPeriodWeight = remAlpha / fullAlpha
		} else {
			firstPeriodWeight = remAlpha * float64(compFreq)
		}
		// If settlement precedes DatedDate, add full periods or exact stub distance from settlement to DatedDate
		if settlement < active.AccrualStart {
			preAlpha, err := daycount.YearFraction(spec.DayCount, settlement, active.AccrualStart, ctx)
			if err != nil {
				return nil, err
			}
			firstPeriodWeight += preAlpha * float64(compFreq)
		}
	}

	cumPeriods := firstPeriodWeight
	for k := 0; k < remCount; k++ {
		p := sched[startIdx+k]
		cfs[k] = p.TotalCashflow.Float64()
		if spec.Frequency > 0 && isPeriodicDC {
			if k > 0 {
				if p.IsStub {
					cumPeriods += p.YearFraction.Float64() * float64(compFreq)
				} else {
					cumPeriods += 1.0
				}
			}
			tPeriods[k] = cumPeriods
			tYears[k] = cumPeriods / float64(compFreq)
		} else {
			dc := spec.DayCount
			if spec.Frequency == 0 && dc == daycount.ACTACTICMA {
				dc = daycount.ACTACTISDA // ICMA rule for zero-coupon instruments
			}
			ctx := daycount.Context{
				RefStart:   p.RefStart,
				RefEnd:     p.RefEnd,
				Frequency:  compFreq,
				IsMaturity: startIdx+k == len(sched)-1,
			}
			alpha, err := daycount.YearFraction(dc, settlement, p.AccrualEnd, ctx)
			if err != nil {
				return nil, err
			}
			tYears[k] = alpha
			tPeriods[k] = alpha * float64(compFreq)
		}
		// Compute exact payment-date year fraction for spot curve discounting
		curveDC := spec.DayCount
		if spec.Frequency == 0 && curveDC == daycount.ACTACTICMA {
			curveDC = daycount.ACTACTISDA
		}
		if p.PaymentDate <= settlement {
			payTYears[k] = 0
		} else {
			pAlpha, err := daycount.YearFraction(curveDC, settlement, p.PaymentDate, daycount.Context{
				RefStart:   p.RefStart,
				RefEnd:     p.RefEnd,
				Frequency:  compFreq,
				IsMaturity: startIdx+k == len(sched)-1,
			})
			if err != nil {
				return nil, err
			}
			payTYears[k] = pAlpha
		}
	}

	return &CompiledBond{
		Spec:            *spec,
		Schedule:        sched,
		Settlement:      settlement,
		CompoundingFreq: compFreq,
		Accrued:         accrued,
		AccruedFloat:    accrued.Float64(),
		FaceFloat:       spec.FaceValue.Float64(),
		StartIndex:      startIdx,
		TimesYears:      tYears,
		PayTimesYears:   payTYears,
		TimesPeriods:    tPeriods,
		Cashflows:       cfs,
	}, nil
}

// evalYield computes DirtyPrice, dP/dy, d2P/dy2, and MacaulayDuration numerator using zero heap allocations.
func (cb *CompiledBond) evalYield(ytm float64) (dirty, dPdy, d2Pdy2, macNum float64, ok bool) {
	m := float64(cb.CompoundingFreq)
	base := 1.0 + ytm/m
	if base <= 1e-9 || math.IsNaN(base) || math.IsInf(base, 0) {
		return 0, 0, 0, 0, false
	}

	// Kahan compensated summation for dirty price to eliminate floating-point drift on long bonds.
	var sumP, cP float64
	var sumD1, sumD2, sumMac float64
	invBase := 1.0 / base
	invM := 1.0 / m
	invM2 := invM * invM
	logInvBase := math.Log(invBase)

	for i := 0; i < len(cb.Cashflows); i++ {
		cf := cb.Cashflows[i]
		tp := cb.TimesPeriods[i]
		ty := cb.TimesYears[i]
		df := math.Exp(tp * logInvBase)
		pv := cf * df

		y := pv - cP
		t := sumP + y
		cP = (t - sumP) - y
		sumP = t

		df1 := pv * tp * invBase
		sumD1 -= df1 * invM
		sumD2 += df1 * (tp + 1.0) * invBase * invM2
		sumMac += ty * pv
	}
	return sumP, sumD1, sumD2, sumMac, true
}

// PriceFromYield computes exact deterministic pricing and analytical risk metrics at ytm.
func (cb *CompiledBond) PriceFromYield(ytm float64) (ValuationResult, error) {
	dirtyF, dPdy, d2Pdy2, macNum, ok := cb.evalYield(ytm)
	if !ok {
		return ValuationResult{}, fmt.Errorf("pricer: invalid yield %v for compounding frequency %d", ytm, cb.CompoundingFreq)
	}
	dirtyDec, err := decimal.FromFloat64(dirtyF)
	if err != nil {
		return ValuationResult{}, err
	}
	cleanDec := dirtyDec.Sub(cb.Accrued)

	macDur := 0.0
	modDur := 0.0
	conv := 0.0
	if dirtyF > 0 {
		macDur = macNum / dirtyF
		modDur = -dPdy / dirtyF
		conv = d2Pdy2 / dirtyF
	}
	dv01 := -dPdy * 0.0001

	return ValuationResult{
		BondID:           cb.Spec.ID,
		SettlementDate:   cb.Settlement,
		DirtyPrice:       dirtyDec,
		CleanPrice:       cleanDec,
		AccruedInterest:  cb.Accrued,
		CleanPctOfPar:    (cleanDec.Float64() / cb.FaceFloat) * 100.0,
		DirtyPctOfPar:    (dirtyDec.Float64() / cb.FaceFloat) * 100.0,
		YTM:              ytm,
		MacaulayDuration: macDur,
		ModifiedDuration: modDur,
		Convexity:        conv,
		DV01:             dv01,
		RemainingFlows:   len(cb.Cashflows),
	}, nil
}

// SolveYTMFromClean solves YTM given a target CleanPrice using a safeguarded
// Newton-Raphson + Brent/bisection hybrid solver, guaranteeing convergence on edge cases.
func (cb *CompiledBond) SolveYTMFromClean(targetClean decimal.Fixed) (ValuationResult, error) {
	targetDirty := targetClean.Add(cb.Accrued)
	return cb.SolveYTMFromDirty(targetDirty)
}

// SolveYTMFromDirty solves YTM given a target DirtyPrice.
func (cb *CompiledBond) SolveYTMFromDirty(targetDirty decimal.Fixed) (ValuationResult, error) {
	target := targetDirty.Float64()
	if target <= 0 {
		return ValuationResult{}, fmt.Errorf("pricer: target dirty price must be positive (got %v)", targetDirty)
	}

	m := float64(cb.CompoundingFreq)
	yMin := -0.99 * m // Domain floor: 1 + y/m > 0
	yLow := -0.50 * m
	if yLow <= yMin {
		yLow = yMin * 0.9
	}
	yHigh := 1.0

	pLow, _, _, _, okLow := cb.evalYield(yLow)
	for (!okLow || pLow < target) && yLow > yMin {
		yLow = 0.5 * (yLow + yMin)
		pLow, _, _, _, okLow = cb.evalYield(yLow)
		if yLow-yMin < 1e-9 {
			break
		}
	}
	pHigh, _, _, _, okHigh := cb.evalYield(yHigh)
	for (!okHigh || pHigh > target) && yHigh < 50.0 {
		yHigh *= 2.0
		pHigh, _, _, _, okHigh = cb.evalYield(yHigh)
	}
	if !okLow || !okHigh || pLow < target || pHigh > target {
		return ValuationResult{}, fmt.Errorf("pricer: unable to bracket YTM for dirty price %v", targetDirty)
	}

	// Smart initial guess: coupon rate if positive, else midpoint
	y := cb.Spec.CouponRate.Float64()
	if y <= yLow || y >= yHigh {
		y = 0.5 * (yLow + yHigh)
	}

	const tolPrice = 1e-12
	const tolStep = 1e-13
	const maxIter = 100
	absTol := tolPrice * target
	if absTol < 1e-16 {
		absTol = 1e-16
	}

	prevStep := yHigh - yLow
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		p, dPdy, _, _, ok := cb.evalYield(y)
		if !ok {
			y = 0.5 * (yLow + yHigh)
			p, dPdy, _, _, _ = cb.evalYield(y)
		}
		f := p - target
		if math.Abs(f) <= absTol || (yHigh-yLow) <= tolStep {
			break
		}

		if f > 0 {
			yLow = y
		} else {
			yHigh = y
		}

		// Safeguarded Newton step: only accept if derivative is valid and step stays strictly inside bracket
		useBisect := true
		var nextY float64
		if math.Abs(dPdy) > 1e-18 {
			step := f / dPdy
			cand := y - step
			if cand > yLow && cand < yHigh && math.Abs(step) < 0.9*prevStep {
				nextY = cand
				prevStep = math.Abs(step)
				useBisect = false
			}
		}
		if useBisect {
			nextY = 0.5 * (yLow + yHigh)
			prevStep = yHigh - yLow
		}
		if math.Abs(nextY-y) <= tolStep {
			y = nextY
			break
		}
		y = nextY
	}

	res, err := cb.PriceFromYield(y)
	if err != nil {
		return ValuationResult{}, err
	}
	res.SolverIterations = iters
	return res, nil
}

// PriceFromCurve values the bond against a spot YieldCurve plus a continuous spread (in decimal, e.g. 0.01 = 100bps).
func (cb *CompiledBond) PriceFromCurve(curve *market.YieldCurve, zSpread float64) (ValuationResult, error) {
	if curve == nil {
		return ValuationResult{}, errors.New("pricer: nil yield curve")
	}
	var dirtyF float64
	for i := 0; i < len(cb.Cashflows); i++ {
		t := cb.PayTimesYears[i]
		df := curve.DiscountFactor(t) * math.Exp(-zSpread*t)
		dirtyF += cb.Cashflows[i] * df
	}

	dirtyDec, err := decimal.FromFloat64(dirtyF)
	if err != nil {
		return ValuationResult{}, err
	}
	cleanDec := dirtyDec.Sub(cb.Accrued)

	// Imply YTM & analytical Greeks at this curve-derived price
	res, err := cb.SolveYTMFromDirty(dirtyDec)
	if err != nil {
		return ValuationResult{}, err
	}
	res.DirtyPrice = dirtyDec
	res.CleanPrice = cleanDec
	res.CleanPctOfPar = (cleanDec.Float64() / cb.FaceFloat) * 100.0
	res.DirtyPctOfPar = (dirtyDec.Float64() / cb.FaceFloat) * 100.0
	res.ZSpreadBps = zSpread * 10000.0
	return res, nil
}

// SolveZSpread solves the constant continuous Z-spread (in decimal) over curve matching targetClean.
func (cb *CompiledBond) SolveZSpread(curve *market.YieldCurve, targetClean decimal.Fixed) (float64, error) {
	if curve == nil {
		return 0, errors.New("pricer: nil yield curve")
	}
	target := targetClean.Add(cb.Accrued).Float64()
	if target <= 0 {
		return 0, errors.New("pricer: target price must be positive")
	}

	evalZ := func(z float64) (float64, float64) {
		var p, dp float64
		for i := 0; i < len(cb.Cashflows); i++ {
			t := cb.PayTimesYears[i]
			pv := cb.Cashflows[i] * curve.DiscountFactor(t) * math.Exp(-z*t)
			p += pv
			dp -= t * pv
		}
		return p, dp
	}

	lo, hi := -0.50, 1.00
	pLo, _ := evalZ(lo)
	for pLo < target && lo > -0.99 {
		lo -= 0.25
		pLo, _ = evalZ(lo)
	}
	pHi, _ := evalZ(hi)
	for pHi > target && hi < 5.0 {
		hi *= 2.0
		pHi, _ = evalZ(hi)
	}
	if pLo < target || pHi > target {
		return 0, errors.New("pricer: unable to bracket Z-spread")
	}

	z := 0.01
	if z <= lo || z >= hi {
		z = 0.5 * (lo + hi)
	}
	for it := 0; it < 100; it++ {
		p, dp := evalZ(z)
		f := p - target
		if math.Abs(f) <= 1e-11*math.Max(1.0, target) || (hi-lo) <= 1e-13 {
			return z, nil
		}
		if f > 0 {
			lo = z
		} else {
			hi = z
		}
		cand := z - f/dp
		if math.Abs(dp) > 1e-18 && cand > lo && cand < hi {
			z = cand
		} else {
			z = 0.5 * (lo + hi)
		}
	}
	return z, nil
}
