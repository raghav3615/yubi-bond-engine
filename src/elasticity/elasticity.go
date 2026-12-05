package elasticity

import (
	"errors"
	"fmt"
	"math"

	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/pricer"
)

// DemandModelType identifies the functional form of investor demand Q(P).
type DemandModelType string

const (
	// ModelIsoelastic: Q(P) = RefQuantity * (P / RefPrice)^Beta, where Beta < 0.
	ModelIsoelastic DemandModelType = "ISOELASTIC"
	// ModelLogistic: Q(P) = MaxCapacity / (1 + exp(Steepness * (P - MidPrice))), Steepness > 0.
	ModelLogistic DemandModelType = "LOGISTIC"
)

// DemandParams parameterizes market demand for a bond issuance or secondary block.
// Prices are expressed in Clean % of Par (e.g. 100.0 = par) so parameters remain scale-invariant.
type DemandParams struct {
	Model          DemandModelType `json:"model"`
	TargetIssue    float64         `json:"target_issue_notional"`
	MaxCapacity    float64         `json:"max_capacity_notional"` // Used by LOGISTIC
	MidPricePct    float64         `json:"mid_price_pct"`         // Inflection clean % of par (LOGISTIC)
	Steepness      float64         `json:"steepness"`             // >0 slope in LOGISTIC (per % price point)
	RefPricePct    float64         `json:"ref_price_pct"`         // Anchor clean % of par (ISOELASTIC)
	RefQuantity    float64         `json:"ref_quantity_notional"` // Anchor demand at RefPricePct (ISOELASTIC)
	BaseElasticity float64         `json:"base_elasticity"`       // <0 constant price elasticity (ISOELASTIC)
}

// DemandPoint summarizes investor demand, elasticity, and issuer economics at a given Clean % of Par.
type DemandPoint struct {
	CleanPricePct        float64 `json:"clean_price_pct"`
	DirtyPricePct        float64 `json:"dirty_price_pct"`
	ImpliedYTM           float64 `json:"implied_ytm"`
	DemandNotional       float64 `json:"demand_notional"`
	FillRatio            float64 `json:"fill_ratio"`
	PointPriceElasticity float64 `json:"point_price_elasticity"`
	PointYieldElasticity float64 `json:"point_yield_elasticity"`
	ModifiedDuration     float64 `json:"modified_duration"`
	ExpectedProceeds     float64 `json:"expected_proceeds"`
}

// ClearingSummary contains clearing-price analytics and optimal proceeds across a price ladder.
type ClearingSummary struct {
	ClearingCleanPct  float64       `json:"clearing_clean_pct"`
	ClearingYTM       float64       `json:"clearing_ytm"`
	ClearingElastic   float64       `json:"clearing_elasticity"`
	MaxProceedsClean  float64       `json:"max_proceeds_clean_pct"`
	MaxProceedsAmount float64       `json:"max_proceeds_amount"`
	Ladder            []DemandPoint `json:"ladder"`
}

// Validate verifies structural invariants of the demand curve parameters.
func (dp *DemandParams) Validate() error {
	if dp.TargetIssue <= 0 {
		return errors.New("elasticity: target_issue_notional must be positive")
	}
	switch dp.Model {
	case ModelIsoelastic:
		if dp.RefPricePct <= 0 || dp.RefQuantity <= 0 {
			return errors.New("elasticity: ref_price_pct and ref_quantity_notional must be positive")
		}
		if dp.BaseElasticity >= 0 {
			return errors.New("elasticity: base_elasticity must be strictly negative (law of demand)")
		}
	case ModelLogistic:
		if dp.MaxCapacity <= dp.TargetIssue {
			return fmt.Errorf("elasticity: max_capacity (%v) must exceed target_issue (%v)", dp.MaxCapacity, dp.TargetIssue)
		}
		if dp.MidPricePct <= 0 || dp.Steepness <= 0 {
			return errors.New("elasticity: mid_price_pct and steepness must be positive")
		}
	default:
		return fmt.Errorf("elasticity: unsupported model %q", dp.Model)
	}
	return nil
}

// DemandAt evaluates Q(P) and analytical price elasticity eps_P = (P/Q)*(dQ/dP) at cleanPct.
func (dp *DemandParams) DemandAt(cleanPct float64) (qty, priceElasticity float64, err error) {
	if err := dp.Validate(); err != nil {
		return 0, 0, err
	}
	if cleanPct <= 0 {
		return 0, 0, errors.New("elasticity: clean price % must be positive")
	}
	switch dp.Model {
	case ModelIsoelastic:
		qty = dp.RefQuantity * math.Pow(cleanPct/dp.RefPricePct, dp.BaseElasticity)
		return qty, dp.BaseElasticity, nil
	case ModelLogistic:
		arg := dp.Steepness * (cleanPct - dp.MidPricePct)
		var q float64
		if arg > 500 {
			q = 0
		} else if arg < -500 {
			q = dp.MaxCapacity
		} else {
			q = dp.MaxCapacity / (1.0 + math.Exp(arg))
		}
		// eps_P = -k * P * (1 - Q / Q_max)
		eps := -dp.Steepness * cleanPct * (1.0 - q/dp.MaxCapacity)
		return q, eps, nil
	}
	return 0, 0, errors.New("elasticity: unreachable")
}

// EvaluatePoint computes full bond-linked demand elasticity metrics at cleanPct of par.
func EvaluatePoint(cb *pricer.CompiledBond, dp *DemandParams, cleanPct float64) (DemandPoint, error) {
	qty, epsP, err := dp.DemandAt(cleanPct)
	if err != nil {
		return DemandPoint{}, err
	}
	targetClean, err := decimal.FromFloat64(cb.FaceFloat * (cleanPct / 100.0))
	if err != nil {
		return DemandPoint{}, err
	}
	val, err := cb.SolveYTMFromClean(targetClean)
	if err != nil {
		return DemandPoint{}, err
	}

	fill := qty / dp.TargetIssue
	if fill > 1.0 {
		fill = 1.0
	}
	allocated := math.Min(qty, dp.TargetIssue)
	proceeds := allocated * (val.DirtyPctOfPar / 100.0)

	// Yield elasticity eps_y = (y/Q)*(dQ/dy) = -eps_P * y * ModDur * (Dirty / Clean)
	epsY := 0.0
	if val.CleanPctOfPar > 0 {
		epsY = -epsP * val.YTM * val.ModifiedDuration * (val.DirtyPctOfPar / val.CleanPctOfPar)
	}

	return DemandPoint{
		CleanPricePct:        cleanPct,
		DirtyPricePct:        val.DirtyPctOfPar,
		ImpliedYTM:           val.YTM,
		DemandNotional:       qty,
		FillRatio:            fill,
		PointPriceElasticity: epsP,
		PointYieldElasticity: epsY,
		ModifiedDuration:     val.ModifiedDuration,
		ExpectedProceeds:     proceeds,
	}, nil
}

// SolveClearingPrice analytically computes the exact clean % price where Q(P*) == TargetIssue,
// then evaluates a price ladder to surface proceeds maximization vs full-fill trade-offs.
func AnalyzeClearing(cb *pricer.CompiledBond, dp *DemandParams, minCleanPct, maxCleanPct float64, steps int) (ClearingSummary, error) {
	if err := dp.Validate(); err != nil {
		return ClearingSummary{}, err
	}
	if steps < 2 {
		steps = 11
	}

	var clearPct float64
	switch dp.Model {
	case ModelIsoelastic:
		clearPct = dp.RefPricePct * math.Pow(dp.TargetIssue/dp.RefQuantity, 1.0/dp.BaseElasticity)
	case ModelLogistic:
		ratio := (dp.MaxCapacity / dp.TargetIssue) - 1.0
		clearPct = dp.MidPricePct + math.Log(ratio)/dp.Steepness
	}

	clearPt, err := EvaluatePoint(cb, dp, clearPct)
	if err != nil {
		return ClearingSummary{}, err
	}

	ladder := make([]DemandPoint, 0, steps)
	bestProceeds := clearPt.ExpectedProceeds
	bestClean := clearPt.CleanPricePct
	stepSize := (maxCleanPct - minCleanPct) / float64(steps-1)
	for i := 0; i < steps; i++ {
		p := minCleanPct + float64(i)*stepSize
		pt, err := EvaluatePoint(cb, dp, p)
		if err != nil {
			return ClearingSummary{}, err
		}
		if pt.ExpectedProceeds > bestProceeds {
			bestProceeds = pt.ExpectedProceeds
			bestClean = p
		}
		ladder = append(ladder, pt)
	}

	return ClearingSummary{
		ClearingCleanPct:  clearPt.CleanPricePct,
		ClearingYTM:       clearPt.ImpliedYTM,
		ClearingElastic:   clearPt.PointPriceElasticity,
		MaxProceedsClean:  bestClean,
		MaxProceedsAmount: bestProceeds,
		Ladder:            ladder,
	}, nil
}
