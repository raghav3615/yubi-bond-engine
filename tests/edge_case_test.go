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

func TestAdversarialTermSheetEdgeCases(t *testing.T) {
	t.Run("OneDayToMaturity", func(t *testing.T) {
		spec := &schedule.BondSpec{
			ID:           "ONE-DAY",
			FaceValue:    decimal.FromInt64(1000),
			CouponRate:   decimal.MustFromString("0.06"),
			Frequency:    2,
			IssueDate:    calendar.MustDate(2025, 6, 16),
			MaturityDate: calendar.MustDate(2026, 6, 16),
			DayCount:     daycount.ACT365F,
			AccrualConv:  calendar.Unadjusted,
			PayConv:      calendar.Unadjusted,
			Calendar:     calendar.Preset("WEEKEND_ONLY"),
		}
		sched, err := schedule.Generate(spec)
		if err != nil {
			t.Fatalf("schedule error: %v", err)
		}
		cb, err := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))
		if err != nil {
			t.Fatalf("compile error: %v", err)
		}
		v, err := cb.PriceFromYield(0.08)
		if err != nil {
			t.Fatalf("price error: %v", err)
		}
		rt, err := cb.SolveYTMFromClean(v.CleanPrice)
		if err != nil {
			t.Fatalf("ytm solve failed at 1-day-to-maturity: %v", err)
		}
		if math.Abs(rt.YTM-0.08) > 1e-8 {
			t.Fatalf("1-day YTM parity failed: expected 0.08, got %v", rt.YTM)
		}
	})

	t.Run("FiftyYearUltraLongBond", func(t *testing.T) {
		spec := &schedule.BondSpec{
			ID:           "ULTRA-50Y",
			FaceValue:    decimal.FromInt64(10000),
			CouponRate:   decimal.MustFromString("0.0725"),
			Frequency:    2,
			IssueDate:    calendar.MustDate(2025, 3, 31),
			MaturityDate: calendar.MustDate(2075, 3, 31),
			DayCount:     daycount.Thirty360,
			EndOfMonth:   true,
			AccrualConv:  calendar.Unadjusted,
			PayConv:      calendar.ModifiedFollowing,
			Calendar:     calendar.Preset("US_NY"),
		}
		sched, err := schedule.Generate(spec)
		if err != nil {
			t.Fatalf("schedule error: %v", err)
		}
		if len(sched) != 100 {
			t.Fatalf("expected 100 semi-annual coupons, got %d", len(sched))
		}
		cb, err := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))
		if err != nil {
			t.Fatalf("compile error: %v", err)
		}
		v, err := cb.PriceFromYield(0.068)
		if err != nil {
			t.Fatalf("price error: %v", err)
		}
		rt, err := cb.SolveYTMFromClean(v.CleanPrice)
		if err != nil || math.Abs(rt.YTM-0.068) > 1e-9 {
			t.Fatalf("50Y YTM round-trip failed: got %v (err=%v)", rt.YTM, err)
		}
	})

	t.Run("ExtremeNegativeAndHighYields", func(t *testing.T) {
		spec := &schedule.BondSpec{
			ID:           "ZERO-30Y",
			FaceValue:    decimal.FromInt64(1000),
			CouponRate:   decimal.Zero,
			Frequency:    0,
			IssueDate:    calendar.MustDate(2024, 2, 29),
			MaturityDate: calendar.MustDate(2054, 2, 28),
			DayCount:     daycount.ACT365F,
			EndOfMonth:   true,
			Calendar:     calendar.Preset("WEEKEND_ONLY"),
		}
		sched, _ := schedule.Generate(spec)
		cb, _ := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))

		for _, y := range []float64{-0.035, -0.0001, 0.0, 0.25, 0.80} {
			v, err := cb.PriceFromYield(y)
			if err != nil {
				t.Fatalf("PriceFromYield(%v) failed: %v", y, err)
			}
			rt, err := cb.SolveYTMFromClean(v.CleanPrice)
			if err != nil {
				t.Fatalf("SolveYTM(%v) failed: %v", y, err)
			}
			if math.Abs(rt.YTM-y) > 1e-7 {
				t.Fatalf("extreme yield %v round-trip mismatch: got %v", y, rt.YTM)
			}
		}
	})

	t.Run("StepUpAmortizingPrincipalConservation", func(t *testing.T) {
		face := decimal.FromInt64(10000)
		spec := &schedule.BondSpec{
			ID:           "AMORT-CONSERVE",
			FaceValue:    face,
			CouponRate:   decimal.MustFromString("0.07"),
			Frequency:    4,
			IssueDate:    calendar.MustDate(2025, 1, 15),
			MaturityDate: calendar.MustDate(2028, 1, 15),
			DayCount:     daycount.ACT365F,
			StepUps: []schedule.RateStep{
				{EffectiveDate: calendar.MustDate(2026, 7, 15), CouponRate: decimal.MustFromString("0.09")},
			},
			Amortizations: []schedule.AmortizationStep{
				{Date: calendar.MustDate(2026, 1, 15), Amount: decimal.FromInt64(2000)},
				{Date: calendar.MustDate(2027, 1, 15), Amount: decimal.FromInt64(3000)},
			},
		}
		sched, err := schedule.Generate(spec)
		if err != nil {
			t.Fatalf("schedule failed: %v", err)
		}
		totalPrincipal := decimal.Zero
		for _, p := range sched {
			totalPrincipal = totalPrincipal.Add(p.PrincipalAmount)
		}
		if totalPrincipal.Cmp(face) != 0 {
			t.Fatalf("principal conservation breached: paid %s != face %s", totalPrincipal, face)
		}
	})

	t.Run("LongFrontAndShortBackStubSchedules", func(t *testing.T) {
		for _, stub := range []schedule.StubRule{schedule.StubShortFront, schedule.StubLongFront, schedule.StubShortBack, schedule.StubLongBack} {
			spec := &schedule.BondSpec{
				ID:           string(stub),
				FaceValue:    decimal.FromInt64(1000),
				CouponRate:   decimal.MustFromString("0.08"),
				Frequency:    2,
				IssueDate:    calendar.MustDate(2025, 2, 10),
				MaturityDate: calendar.MustDate(2027, 6, 30),
				DayCount:     daycount.ACTACTICMA,
				EndOfMonth:   true,
				Stub:         stub,
			}
			sched, err := schedule.Generate(spec)
			if err != nil {
				t.Fatalf("stub %s failed: %v", stub, err)
			}
			if len(sched) < 4 {
				t.Fatalf("stub %s generated too few periods: %d", stub, len(sched))
			}
			if sched[0].AccrualStart != spec.IssueDate {
				t.Fatalf("stub %s first period start mismatch", stub)
			}
			if sched[len(sched)-1].AccrualEnd != spec.MaturityDate {
				t.Fatalf("stub %s final period end mismatch", stub)
			}
		}
	})

	t.Run("InvalidInputsRejectedCleanly", func(t *testing.T) {
		if _, err := calendar.NewDate(2025, 2, 29); err == nil {
			t.Fatal("expected error for non-leap 2025-02-29")
		}
		if _, err := decimal.One.Div(decimal.Zero); err == nil {
			t.Fatal("expected division-by-zero error")
		}
		badSpec := &schedule.BondSpec{
			ID:           "BAD",
			FaceValue:    decimal.Zero,
			CouponRate:   decimal.MustFromString("0.05"),
			Frequency:    2,
			IssueDate:    calendar.MustDate(2025, 1, 1),
			MaturityDate: calendar.MustDate(2026, 1, 1),
			DayCount:     daycount.ACT365F,
		}
		if _, err := schedule.Generate(badSpec); err == nil {
			t.Fatal("expected error for zero face value")
		}
	})
}
