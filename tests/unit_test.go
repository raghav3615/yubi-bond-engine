package tests

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/elasticity"
	"yubi-bond-engine/src/market"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
	"yubi-bond-engine/src/ui"
)

func TestDecimalFixedArithmeticAndRatParity(t *testing.T) {
	a := decimal.MustFromString("12345678.901234567890")
	b := decimal.MustFromString("0.0718")
	prod := a.Mul(b)

	ratA := a.ToRat()
	ratB := b.ToRat()
	ratProd := new(big.Rat).Mul(ratA, ratB)
	diff := new(big.Rat).Sub(prod.ToRat(), ratProd)
	diffFloat, _ := diff.Float64()
	if math.Abs(diffFloat) > 1e-12 {
		t.Fatalf("Mul mismatch vs big.Rat: got %s, diff %v", prod.String(), diffFloat)
	}

	// Large 192/128-bit division path (> 1.84e7 divisor)
	notional := decimal.MustFromString("500000000")
	part := decimal.MustFromString("375000000")
	ratio, err := part.Div(notional)
	if err != nil {
		t.Fatalf("Div failed: %v", err)
	}
	if ratio.Cmp(decimal.MustFromString("0.75")) != 0 {
		t.Fatalf("expected 0.75, got %s", ratio.String())
	}

	// Banker's rounding (round half to even)
	if g := decimal.MustFromString("1.005").Round(2).StringFixed(2); g != "1.00" {
		t.Fatalf("expected 1.00 half-to-even, got %s", g)
	}
	if g := decimal.MustFromString("1.015").Round(2).StringFixed(2); g != "1.02" {
		t.Fatalf("expected 1.02 half-to-even, got %s", g)
	}
}

func TestCalendarDateAndRolling(t *testing.T) {
	// Leap years & Hinnant civil round-trip
	if !calendar.IsLeapYear(2000) || calendar.IsLeapYear(1900) || !calendar.IsLeapYear(2024) || calendar.IsLeapYear(2100) {
		t.Fatal("leap year rule mismatch")
	}
	d := calendar.MustDate(2024, 2, 29)
	if d.String() != "2024-02-29" {
		t.Fatalf("unexpected date string %s", d.String())
	}
	aug := d.AddMonths(6, true)
	if aug.String() != "2024-08-31" {
		t.Fatalf("expected 2024-08-31 with EOM preservation, got %s", aug.String())
	}
	febNext := aug.AddMonths(6, true)
	if febNext.String() != "2025-02-28" {
		t.Fatalf("expected 2025-02-28 with EOM preservation, got %s", febNext.String())
	}

	// Modified Following across month boundary: 2026-05-31 is Sunday -> Following is June 1, ModFollowing rolls back to May 29 (Friday)
	cal := calendar.Preset("WEEKEND_ONLY")
	sun := calendar.MustDate(2026, 5, 31)
	if got := cal.Adjust(sun, calendar.Following); got.String() != "2026-06-01" {
		t.Fatalf("Following expected 2026-06-01, got %s", got)
	}
	if got := cal.Adjust(sun, calendar.ModifiedFollowing); got.String() != "2026-05-29" {
		t.Fatalf("ModifiedFollowing expected 2026-05-29, got %s", got)
	}
}

func TestDayCountConventions(t *testing.T) {
	d1 := calendar.MustDate(2024, 1, 15)
	d2 := calendar.MustDate(2024, 7, 15)

	// 30/360 US from Jan 15 to Jul 15 = exact 0.5
	f30, err := daycount.YearFraction(daycount.Thirty360, d1, d2, daycount.Context{})
	if err != nil || math.Abs(f30-0.5) > 1e-12 {
		t.Fatalf("30/360 expected 0.5, got %v (err=%v)", f30, err)
	}

	// ACT/360: 182 days in 2024 leap year
	f360, _ := daycount.YearFraction(daycount.ACT360, d1, d2, daycount.Context{})
	if math.Abs(f360-182.0/360.0) > 1e-12 {
		t.Fatalf("ACT/360 expected 182/360, got %v", f360)
	}

	// ACT/ACT ICMA semi-annual regular period = exact 0.5
	ficma, _ := daycount.YearFraction(daycount.ACTACTICMA, d1, d2, daycount.Context{
		RefStart: d1, RefEnd: d2, Frequency: 2,
	})
	if math.Abs(ficma-0.5) > 1e-12 {
		t.Fatalf("ACT/ACT ICMA regular period expected 0.5, got %v", ficma)
	}

	// ACT/ACT ISDA across leap boundary 2023-07-01 .. 2024-07-01: 184/365 + 182/366
	y1 := calendar.MustDate(2023, 7, 1)
	y2 := calendar.MustDate(2024, 7, 1)
	fisda, _ := daycount.YearFraction(daycount.ACTACTISDA, y1, y2, daycount.Context{})
	expISDA := 184.0/365.0 + 182.0/366.0
	if math.Abs(fisda-expISDA) > 1e-12 {
		t.Fatalf("ACT/ACT ISDA expected %v, got %v", expISDA, fisda)
	}
}

func TestParBondParityAndZSpreadRoundTrip(t *testing.T) {
	spec := &schedule.BondSpec{
		ID:           "PAR-TEST",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.08"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2025, 1, 15),
		MaturityDate: calendar.MustDate(2030, 1, 15),
		DayCount:     daycount.ACTACTICMA,
		AccrualConv:  calendar.Unadjusted,
		PayConv:      calendar.Unadjusted,
		Calendar:     calendar.Preset("WEEKEND_ONLY"),
	}
	sched, err := schedule.Generate(spec)
	if err != nil {
		t.Fatalf("schedule error: %v", err)
	}
	// On a coupon date, settlement = 2026-01-15: coupon == YTM => Clean == Dirty == 1000, Accrued == 0
	settle := calendar.MustDate(2026, 1, 15)
	cb, err := pricer.Compile(spec, sched, settle)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	val, err := cb.PriceFromYield(0.08)
	if err != nil {
		t.Fatalf("price error: %v", err)
	}
	if !val.AccruedInterest.IsZero() {
		t.Fatalf("expected 0 accrued on coupon date, got %s", val.AccruedInterest)
	}
	if math.Abs(val.CleanPrice.Float64()-1000.0) > 1e-8 {
		t.Fatalf("par bond clean price expected 1000.0, got %s", val.CleanPrice)
	}

	// Curve + Z-spread round-trip
	curve, err := market.NewYieldCurve("TEST", market.InterpLogLinearDF, []market.CurveKnot{
		{TenorYears: 0.5, ZeroRate: 0.06},
		{TenorYears: 2.0, ZeroRate: 0.065},
		{TenorYears: 5.0, ZeroRate: 0.07},
	})
	if err != nil {
		t.Fatalf("curve error: %v", err)
	}
	targetZ := 0.0125 // 125 bps
	cVal, err := cb.PriceFromCurve(curve, targetZ)
	if err != nil {
		t.Fatalf("PriceFromCurve error: %v", err)
	}
	solvedZ, err := cb.SolveZSpread(curve, cVal.CleanPrice)
	if err != nil {
		t.Fatalf("SolveZSpread error: %v", err)
	}
	if math.Abs(solvedZ-targetZ) > 1e-9 {
		t.Fatalf("Z-spread round-trip mismatch: expected %v, got %v", targetZ, solvedZ)
	}
}

func TestElasticityClearingAndUIEndpoints(t *testing.T) {
	spec := &schedule.BondSpec{
		ID:           "ELAST-TEST",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.085"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2025, 1, 15),
		MaturityDate: calendar.MustDate(2030, 1, 15),
		DayCount:     daycount.Thirty360,
		AccrualConv:  calendar.Unadjusted,
		PayConv:      calendar.ModifiedFollowing,
		Calendar:     calendar.Preset("IN_MUMBAI"),
	}
	sched, _ := schedule.Generate(spec)
	cb, _ := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))

	dp := &elasticity.DemandParams{
		Model:       elasticity.ModelLogistic,
		TargetIssue: 100_000_000,
		MaxCapacity: 200_000_000,
		MidPricePct: 100.0,
		Steepness:   1.2,
	}
	sum, err := elasticity.AnalyzeClearing(cb, dp, 98.0, 102.0, 9)
	if err != nil {
		t.Fatalf("AnalyzeClearing failed: %v", err)
	}
	// Since TargetIssue = 0.5 * MaxCapacity, exact logistic clearing price is MidPricePct = 100.0
	if math.Abs(sum.ClearingCleanPct-100.0) > 1e-9 {
		t.Fatalf("expected clearing price 100.0, got %v", sum.ClearingCleanPct)
	}

	// Smoke test UI HTTP API
	handler := ui.NewHandler()
	reqBody, _ := json.Marshal(map[string]any{
		"id":              "HTTP-1",
		"face_value":      "1000",
		"coupon_rate":     "0.075",
		"frequency":       2,
		"issue_date":      "2024-01-15",
		"maturity_date":   "2029-01-15",
		"settlement_date": "2026-06-15",
		"day_count":       "30/360_US",
		"yield":           0.075,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/price", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 from /api/price, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestParCurveBootstrapAndICMALongStub(t *testing.T) {
	quotes := []market.ParInstrumentQuote{
		{TenorYears: 0.25, ParRate: 0.064, Frequency: 0},
		{TenorYears: 0.50, ParRate: 0.065, Frequency: 0},
		{TenorYears: 1.0, ParRate: 0.067, Frequency: 2},
		{TenorYears: 2.0, ParRate: 0.069, Frequency: 2},
		{TenorYears: 5.0, ParRate: 0.072, Frequency: 2},
		{TenorYears: 10.0, ParRate: 0.074, Frequency: 2},
	}
	yc, err := market.BootstrapParCurve("BOOT", quotes)
	if err != nil {
		t.Fatalf("BootstrapParCurve failed: %v", err)
	}
	for _, q := range quotes {
		p := yc.PriceParInstrument(q)
		if math.Abs(p-1.0) > 1e-10 {
			t.Fatalf("bootstrapped curve failed par repricing at %.2fY: got %v", q.TenorYears, p)
		}
	}

	// ICMA Rule 251 long front stub: 9 months (2024-01-15 to 2024-10-15) with ref [2024-04-15, 2024-10-15]
	d1 := calendar.MustDate(2024, 1, 15)
	refStart := calendar.MustDate(2024, 4, 15)
	d2 := calendar.MustDate(2024, 10, 15)
	alpha, err := daycount.YearFraction(daycount.ACTACTICMA, d1, d2, daycount.Context{
		RefStart: refStart, RefEnd: d2, Frequency: 2,
	})
	if err != nil {
		t.Fatalf("ICMA long stub failed: %v", err)
	}
	// Regular period [2024-04-15, 2024-10-15] = 0.5; pre-period [2024-01-15, 2024-04-15] / (2 * [2023-10-15, 2024-04-15]) = 91 / (2 * 183)
	exp := 0.5 + 91.0/(2.0*183.0)
	if math.Abs(alpha-exp) > 1e-12 {
		t.Fatalf("ICMA long stub mismatch: want %v, got %v", exp, alpha)
	}
}

func TestDemandCalibrationAndStatisticalValidation(t *testing.T) {
	// Generate synthetic noisy logistic order-book observations from known truth
	trueDP := elasticity.DemandParams{
		Model:       elasticity.ModelLogistic,
		TargetIssue: 500e6,
		MaxCapacity: 900e6,
		MidPricePct: 99.60,
		Steepness:   0.85,
	}
	prices := []float64{97.5, 98.0, 98.5, 99.0, 99.5, 100.0, 100.5, 101.0, 101.5}
	obs := make([]elasticity.BidObservation, len(prices))
	for i, p := range prices {
		q, _, _ := trueDP.DemandAt(p)
		obs[i] = elasticity.BidObservation{CleanPricePct: p, CumulativeDemand: q}
	}

	dp, metrics, err := elasticity.CalibrateBest(500e6, obs)
	if err != nil {
		t.Fatalf("CalibrateBest failed: %v", err)
	}
	if dp.Model != elasticity.ModelLogistic {
		t.Fatalf("expected LOGISTIC selected via LOOCV, got %s", dp.Model)
	}
	if metrics.RSquared < 0.999 || metrics.MAPE > 0.5 {
		t.Fatalf("poor calibration fit: R2=%v MAPE=%v", metrics.RSquared, metrics.MAPE)
	}
	if metrics.SlopeCI95Low > metrics.SlopeEstimate || metrics.SlopeCI95High < metrics.SlopeEstimate {
		t.Fatalf("invalid 95%% CI around slope %v: [%v, %v]", metrics.SlopeEstimate, metrics.SlopeCI95Low, metrics.SlopeCI95High)
	}

	// Also verify Isoelastic calibration on pure power-law bids
	isoObs := make([]elasticity.BidObservation, len(prices))
	for i, p := range prices {
		isoObs[i] = elasticity.BidObservation{
			CleanPricePct:    p,
			CumulativeDemand: 400e6 * math.Pow(p/100.0, -9.0),
		}
	}
	isoDP, isoMetrics, err := elasticity.CalibrateIsoelastic(350e6, isoObs)
	if err != nil {
		t.Fatalf("CalibrateIsoelastic failed: %v", err)
	}
	if math.Abs(isoDP.BaseElasticity-(-9.0)) > 1e-6 || isoMetrics.RSquared < 0.999999 {
		t.Fatalf("isoelastic fit mismatch: beta=%v R2=%v", isoDP.BaseElasticity, isoMetrics.RSquared)
	}
}
