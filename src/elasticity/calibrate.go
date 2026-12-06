package elasticity

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// BidObservation represents an empirical cumulative order-book demand point (Clean %, Notional).
type BidObservation struct {
	CleanPricePct    float64 `json:"clean_price_pct"`
	CumulativeDemand float64 `json:"cumulative_demand"`
}

// CalibrationMetrics provides statistical goodness-of-fit and out-of-sample validation
// for a calibrated investor demand curve.
type CalibrationMetrics struct {
	Model         DemandModelType `json:"model"`
	SampleCount   int             `json:"sample_count"`
	RSquared      float64         `json:"r_squared"`
	AdjRSquared   float64         `json:"adj_r_squared"`
	RMSE          float64         `json:"rmse"`
	MAPE          float64         `json:"mape_pct"`
	LOOCVRMSE     float64         `json:"loocv_rmse"`
	SlopeEstimate float64         `json:"slope_estimate"` // BaseElasticity (Isoelastic) or Steepness (Logistic)
	SlopeStdErr   float64         `json:"slope_std_err"`
	SlopeCI95Low  float64         `json:"slope_ci95_low"`
	SlopeCI95High float64         `json:"slope_ci95_high"`
}

// Student's t critical value at two-sided 95% confidence for small sample degrees of freedom df = n - 2.
func tCrit95(df int) float64 {
	table := map[int]float64{
		1: 12.706, 2: 4.303, 3: 3.182, 4: 2.776, 5: 2.571,
		6: 2.447, 7: 2.365, 8: 2.306, 9: 2.262, 10: 2.228,
		15: 2.131, 20: 2.086, 30: 2.042,
	}
	if v, ok := table[df]; ok {
		return v
	}
	if df <= 1 {
		return 12.706
	}
	if df < 15 {
		return 2.228
	}
	if df < 30 {
		return 2.086
	}
	return 1.960
}

func ordinaryLeastSquares(xs, ys []float64) (intercept, slope, slopeSE float64, err error) {
	n := len(xs)
	if n < 3 || len(ys) != n {
		return 0, 0, 0, errors.New("elasticity: OLS requires at least 3 paired observations")
	}
	var sumX, sumY float64
	for i := 0; i < n; i++ {
		sumX += xs[i]
		sumY += ys[i]
	}
	meanX := sumX / float64(n)
	meanY := sumY / float64(n)

	var sxx, sxy float64
	for i := 0; i < n; i++ {
		dx := xs[i] - meanX
		sxx += dx * dx
		sxy += dx * (ys[i] - meanY)
	}
	if sxx <= 1e-18 {
		return 0, 0, 0, errors.New("elasticity: degenerate zero-variance predictor")
	}
	slope = sxy / sxx
	intercept = meanY - slope*meanX

	var sse float64
	for i := 0; i < n; i++ {
		res := ys[i] - (intercept + slope*xs[i])
		sse += res * res
	}
	s2 := sse / float64(n-2)
	slopeSE = math.Sqrt(s2 / sxx)
	return intercept, slope, slopeSE, nil
}

func evalDemandMetrics(dp *DemandParams, obs []BidObservation, slopeEst, slopeSE float64, loocvRMSE float64) (CalibrationMetrics, error) {
	n := len(obs)
	var sumY, sse, absPct float64
	for _, o := range obs {
		sumY += o.CumulativeDemand
	}
	meanY := sumY / float64(n)
	var sst float64
	for _, o := range obs {
		pred, _, err := dp.DemandAt(o.CleanPricePct)
		if err != nil {
			return CalibrationMetrics{}, err
		}
		errY := o.CumulativeDemand - pred
		sse += errY * errY
		dy := o.CumulativeDemand - meanY
		sst += dy * dy
		if o.CumulativeDemand > 0 {
			absPct += math.Abs(errY) / o.CumulativeDemand
		}
	}
	r2 := 1.0
	if sst > 0 {
		r2 = 1.0 - sse/sst
	}
	adjR2 := r2
	if n > 2 {
		adjR2 = 1.0 - (1.0-r2)*float64(n-1)/float64(n-2)
	}
	tVal := tCrit95(n - 2)
	return CalibrationMetrics{
		Model:         dp.Model,
		SampleCount:   n,
		RSquared:      r2,
		AdjRSquared:   adjR2,
		RMSE:          math.Sqrt(sse / float64(n)),
		MAPE:          (absPct / float64(n)) * 100.0,
		LOOCVRMSE:     loocvRMSE,
		SlopeEstimate: slopeEst,
		SlopeStdErr:   slopeSE,
		SlopeCI95Low:  slopeEst - tVal*slopeSE,
		SlopeCI95High: slopeEst + tVal*slopeSE,
	}, nil
}

// CalibrateIsoelastic fits Q(P) = Q_ref * (P / P_ref)^beta via log-log OLS and validates via LOOCV.
func CalibrateIsoelastic(targetIssue float64, obs []BidObservation) (DemandParams, CalibrationMetrics, error) {
	if len(obs) < 3 {
		return DemandParams{}, CalibrationMetrics{}, errors.New("elasticity: calibration requires >= 3 observations")
	}
	cp := make([]BidObservation, len(obs))
	copy(cp, obs)
	sort.Slice(cp, func(i, j int) bool { return cp[i].CleanPricePct < cp[j].CleanPricePct })

	refPrice := cp[len(cp)/2].CleanPricePct
	xs := make([]float64, len(cp))
	ys := make([]float64, len(cp))
	for i, o := range cp {
		if o.CleanPricePct <= 0 || o.CumulativeDemand <= 0 {
			return DemandParams{}, CalibrationMetrics{}, errors.New("elasticity: observations must be strictly positive")
		}
		xs[i] = math.Log(o.CleanPricePct / refPrice)
		ys[i] = math.Log(o.CumulativeDemand)
	}

	a, beta, betaSE, err := ordinaryLeastSquares(xs, ys)
	if err != nil {
		return DemandParams{}, CalibrationMetrics{}, err
	}
	if beta >= 0 {
		return DemandParams{}, CalibrationMetrics{}, fmt.Errorf("elasticity: calibrated slope %v violates law of demand", beta)
	}

	dp := DemandParams{
		Model:          ModelIsoelastic,
		TargetIssue:    targetIssue,
		RefPricePct:    refPrice,
		RefQuantity:    math.Exp(a),
		BaseElasticity: beta,
	}

	// Exact Leave-One-Out Cross-Validation in demand units
	var looSSE float64
	subX := make([]float64, 0, len(cp)-1)
	subY := make([]float64, 0, len(cp)-1)
	for skip := 0; skip < len(cp); skip++ {
		subX = subX[:0]
		subY = subY[:0]
		for j := 0; j < len(cp); j++ {
			if j == skip {
				continue
			}
			subX = append(subX, xs[j])
			subY = append(subY, ys[j])
		}
		sa, sBeta, _, sErr := ordinaryLeastSquares(subX, subY)
		if sErr != nil {
			continue
		}
		pred := math.Exp(sa) * math.Pow(cp[skip].CleanPricePct/refPrice, sBeta)
		d := cp[skip].CumulativeDemand - pred
		looSSE += d * d
	}
	looRMSE := math.Sqrt(looSSE / float64(len(cp)))

	metrics, err := evalDemandMetrics(&dp, cp, beta, betaSE, looRMSE)
	if err != nil {
		return DemandParams{}, CalibrationMetrics{}, err
	}
	return dp, metrics, nil
}

func fitLogisticFixedCap(targetIssue, qMax float64, obs []BidObservation) (DemandParams, float64, float64, error) {
	xs := make([]float64, len(obs))
	ys := make([]float64, len(obs))
	for i, o := range obs {
		ratio := qMax/o.CumulativeDemand - 1.0
		if ratio <= 0 {
			return DemandParams{}, 0, math.Inf(1), errors.New("elasticity: qMax below observed demand")
		}
		xs[i] = o.CleanPricePct
		ys[i] = math.Log(ratio)
	}
	intercept, k, kSE, err := ordinaryLeastSquares(xs, ys)
	if err != nil {
		return DemandParams{}, 0, math.Inf(1), err
	}
	if k <= 0 {
		return DemandParams{}, 0, math.Inf(1), errors.New("elasticity: non-positive logistic steepness")
	}
	mid := -intercept / k
	dp := DemandParams{
		Model:       ModelLogistic,
		TargetIssue: targetIssue,
		MaxCapacity: qMax,
		MidPricePct: mid,
		Steepness:   k,
	}
	var sse float64
	for _, o := range obs {
		pred, _, err := dp.DemandAt(o.CleanPricePct)
		if err != nil {
			return DemandParams{}, 0, math.Inf(1), err
		}
		d := o.CumulativeDemand - pred
		sse += d * d
	}
	return dp, kSE, sse, nil
}

// CalibrateLogistic fits Q(P) = Q_max / (1 + exp(k*(P - P_mid))) by minimizing demand-space SSE
// across candidate saturation capacities Q_max, with LOOCV statistical validation.
func CalibrateLogistic(targetIssue float64, obs []BidObservation) (DemandParams, CalibrationMetrics, error) {
	if len(obs) < 4 {
		return DemandParams{}, CalibrationMetrics{}, errors.New("elasticity: logistic calibration requires >= 4 observations")
	}
	maxObs := 0.0
	for _, o := range obs {
		if o.CleanPricePct <= 0 || o.CumulativeDemand <= 0 {
			return DemandParams{}, CalibrationMetrics{}, errors.New("elasticity: observations must be strictly positive")
		}
		if o.CumulativeDemand > maxObs {
			maxObs = o.CumulativeDemand
		}
	}

	bestSSE := math.Inf(1)
	var bestDP DemandParams
	var bestSE float64
	found := false

	// Grid search over Q_max saturation multiplier (1.03x .. 3.0x peak observed demand)
	for m := 1.03; m <= 3.001; m += 0.02 {
		qMax := maxObs * m
		if qMax <= targetIssue {
			continue
		}
		dp, se, sse, err := fitLogisticFixedCap(targetIssue, qMax, obs)
		if err == nil && sse < bestSSE {
			bestSSE = sse
			bestDP = dp
			bestSE = se
			found = true
		}
	}
	if !found {
		return DemandParams{}, CalibrationMetrics{}, errors.New("elasticity: failed to fit valid logistic curve")
	}

	// Refine Q_max locally around best candidate
	center := bestDP.MaxCapacity
	for delta := -0.04 * center; delta <= 0.04*center; delta += 0.002 * center {
		qMax := center + delta
		if qMax <= maxObs || qMax <= targetIssue {
			continue
		}
		dp, se, sse, err := fitLogisticFixedCap(targetIssue, qMax, obs)
		if err == nil && sse < bestSSE {
			bestSSE = sse
			bestDP = dp
			bestSE = se
		}
	}

	// LOOCV validation using held-out observations
	var looSSE float64
	sub := make([]BidObservation, 0, len(obs)-1)
	for skip := 0; skip < len(obs); skip++ {
		sub = sub[:0]
		subMax := 0.0
		for j := 0; j < len(obs); j++ {
			if j == skip {
				continue
			}
			sub = append(sub, obs[j])
			if obs[j].CumulativeDemand > subMax {
				subMax = obs[j].CumulativeDemand
			}
		}
		var subBestDP DemandParams
		subBestSSE := math.Inf(1)
		subFound := false
		for m := 1.05; m <= 2.801; m += 0.05 {
			qMax := math.Max(subMax*m, targetIssue*1.02)
			dp, _, sse, err := fitLogisticFixedCap(targetIssue, qMax, sub)
			if err == nil && sse < subBestSSE {
				subBestSSE = sse
				subBestDP = dp
				subFound = true
			}
		}
		if subFound {
			pred, _, err := subBestDP.DemandAt(obs[skip].CleanPricePct)
			if err == nil {
				d := obs[skip].CumulativeDemand - pred
				looSSE += d * d
			}
		}
	}
	looRMSE := math.Sqrt(looSSE / float64(len(obs)))

	metrics, err := evalDemandMetrics(&bestDP, obs, bestDP.Steepness, bestSE, looRMSE)
	if err != nil {
		return DemandParams{}, CalibrationMetrics{}, err
	}
	return bestDP, metrics, nil
}

// CalibrateBest fits candidate demand specifications and selects the lowest LOOCV RMSE model.
func CalibrateBest(targetIssue float64, obs []BidObservation) (DemandParams, CalibrationMetrics, error) {
	isoDP, isoM, isoErr := CalibrateIsoelastic(targetIssue, obs)
	if len(obs) < 4 {
		return isoDP, isoM, isoErr
	}
	logDP, logM, logErr := CalibrateLogistic(targetIssue, obs)
	if logErr == nil && (isoErr != nil || logM.LOOCVRMSE <= isoM.LOOCVRMSE) {
		return logDP, logM, nil
	}
	if isoErr == nil {
		return isoDP, isoM, nil
	}
	return DemandParams{}, CalibrationMetrics{}, logErr
}
