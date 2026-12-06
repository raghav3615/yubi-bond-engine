package tests

import (
	"math"
	"testing"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
)

func FuzzDecimalFromStringRoundTrip(f *testing.F) {
	f.Add("0")
	f.Add("1000.123456789012")
	f.Add("-0.000000000001")
	f.Add("500000000.25")
	f.Add("1.25e-6")
	f.Fuzz(func(t *testing.T, s string) {
		v, err := decimal.FromString(s)
		if err != nil {
			return
		}
		// Must never panic on String(), Add, Sub, Mul, and additive inverse identity v + (-v) == 0
		_ = v.String()
		if !v.Add(v.Neg()).IsZero() {
			t.Fatalf("additive inverse violated for %q (%s)", s, v.String())
		}
		if v.Mul(decimal.One).Cmp(v) != 0 {
			t.Fatalf("multiplicative identity violated for %s", v.String())
		}
	})
}

func FuzzPriceYieldBijection(f *testing.F) {
	f.Add(float64(0.07), int(2), uint16(1825))
	f.Add(float64(-0.015), int(1), uint16(730))
	f.Add(float64(0.35), int(4), uint16(3650))
	f.Fuzz(func(t *testing.T, ytm float64, freq int, tenor uint16) {
		if math.IsNaN(ytm) || math.IsInf(ytm, 0) || ytm < -0.10 || ytm > 0.60 {
			return
		}
		switch freq {
		case 0, 1, 2, 4, 12:
		default:
			return
		}
		days := int(tenor%7000) + 30
		issue := calendar.MustDate(2024, 1, 15)
		mat := issue.AddDays(days)
		settle := issue.AddDays(days / 3)
		if settle >= mat {
			return
		}
		cpn := decimal.MustFromString("0.075")
		if freq == 0 {
			cpn = decimal.Zero
		}
		spec := &schedule.BondSpec{
			ID:           "FUZZ",
			FaceValue:    decimal.FromInt64(1000),
			CouponRate:   cpn,
			Frequency:    freq,
			IssueDate:    issue,
			MaturityDate: mat,
			DayCount:     daycount.ACT365F,
		}
		sched, err := schedule.Generate(spec)
		if err != nil {
			return
		}
		cb, err := pricer.Compile(spec, sched, settle)
		if err != nil {
			return
		}
		val, err := cb.PriceFromYield(ytm)
		if err != nil {
			return
		}
		rt, err := cb.SolveYTMFromClean(val.CleanPrice)
		if err != nil {
			t.Fatalf("SolveYTMFromClean failed for y=%v clean=%s: %v", ytm, val.CleanPrice, err)
		}
		if math.Abs(rt.YTM-ytm) > 1e-6 {
			t.Fatalf("bijection error for y=%v: got %v", ytm, rt.YTM)
		}
	})
}
