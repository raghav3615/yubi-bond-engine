package tests

import (
	"math"
	"math/rand"
	"testing"

	"yubi-bond-engine/src/batch"
	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/elasticity"
	"yubi-bond-engine/src/market"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
)

// TestSystemInvariantsRandomized validates core mathematical invariants across 1,500
// unseen randomized term sheets (varying day counts, stubs, frequencies, maturities, yields).
func TestSystemInvariantsRandomized(t *testing.T) {
	rng := rand.New(rand.NewSource(20261205))
	dcs := []daycount.Convention{
		daycount.ACT360, daycount.ACT365F, daycount.ACTACTISDA,
		daycount.ACTACTICMA, daycount.Thirty360, daycount.ThirtyE360, daycount.ThirtyEISDA,
	}
	freqs := []int{0, 1, 2, 4, 12}
	stubs := []schedule.StubRule{
		schedule.StubShortFront, schedule.StubLongFront, schedule.StubShortBack, schedule.StubLongBack,
	}
	cal := calendar.Preset("IN_MUMBAI")

	const trials = 1500
	for i := 0; i < trials; i++ {
		issue := calendar.MustDate(2022, 1, 1).AddDays(rng.Intn(700))
		tenorDays := 90 + rng.Intn(365*15)
		maturity := issue.AddDays(tenorDays)
		settleOffset := rng.Intn(tenorDays - 5)
		settlement := issue.AddDays(settleOffset)

		freq := freqs[rng.Intn(len(freqs))]
		cpnRate := decimal.MustFromFloat64(0.01 + rng.Float64()*0.15).Round(6)
		if freq == 0 {
			cpnRate = decimal.Zero
		}

		spec := &schedule.BondSpec{
			ID:           "RND",
			FaceValue:    decimal.FromInt64(1000),
			CouponRate:   cpnRate,
			Frequency:    freq,
			IssueDate:    issue,
			MaturityDate: maturity,
			DayCount:     dcs[rng.Intn(len(dcs))],
			AccrualConv:  calendar.Unadjusted,
			PayConv:      calendar.ModifiedFollowing,
			Calendar:     cal,
			EndOfMonth:   rng.Intn(2) == 1,
			Stub:         stubs[rng.Intn(len(stubs))],
		}

		sched, err := schedule.Generate(spec)
		if err != nil {
			t.Fatalf("trial %d schedule failed: %v", i, err)
		}
		cb, err := pricer.Compile(spec, sched, settlement)
		if err != nil {
			t.Fatalf("trial %d compile failed: %v", i, err)
		}

		y1 := -0.02 + rng.Float64()*0.25
		y2 := y1 + 0.005 + rng.Float64()*0.03
		yMid := 0.5 * (y1 + y2)

		v1, err := cb.PriceFromYield(y1)
		if err != nil {
			t.Fatalf("trial %d PriceFromYield(y1) failed: %v", i, err)
		}
		v2, err := cb.PriceFromYield(y2)
		if err != nil {
			t.Fatalf("trial %d PriceFromYield(y2) failed: %v", i, err)
		}
		vMid, err := cb.PriceFromYield(yMid)
		if err != nil {
			t.Fatalf("trial %d PriceFromYield(yMid) failed: %v", i, err)
		}

		// Invariant 1: Exact fixed-point Clean + Accrued == Dirty
		if v1.CleanPrice.Add(v1.AccruedInterest).Cmp(v1.DirtyPrice) != 0 {
			t.Fatalf("trial %d Clean+Accrued != Dirty (%s + %s != %s)", i, v1.CleanPrice, v1.AccruedInterest, v1.DirtyPrice)
		}

		// Invariant 2: Round-trip Price(YTM(P)) == P and YTM parity
		rt, err := cb.SolveYTMFromClean(v1.CleanPrice)
		if err != nil {
			t.Fatalf("trial %d SolveYTM failed: %v", i, err)
		}
		if math.Abs(rt.YTM-y1) > 1e-7 {
			t.Fatalf("trial %d YTM round-trip drift: want %v, got %v", i, y1, rt.YTM)
		}

		// Invariant 3: Strict Price-Yield Monotonicity (y1 < y2 => Dirty(y1) > Dirty(y2))
		if v1.DirtyPrice.Cmp(v2.DirtyPrice) <= 0 {
			t.Fatalf("trial %d monotonicity violated: P(%v)=%s <= P(%v)=%s", i, y1, v1.DirtyPrice, y2, v2.DirtyPrice)
		}

		// Invariant 4: Positive Convexity (Jensen's inequality on option-free bond)
		if vMid.DirtyPrice.Float64() >= 0.5*(v1.DirtyPrice.Float64()+v2.DirtyPrice.Float64()) {
			t.Fatalf("trial %d convexity inequality violated", i)
		}
		if v1.Convexity <= 0 || v1.ModifiedDuration <= 0 {
			t.Fatalf("trial %d non-positive risk metrics: ModDur=%v Conv=%v", i, v1.ModifiedDuration, v1.Convexity)
		}

		// Invariant 5: Analytical DV01 vs Central Finite-Difference Parity
		h := 1e-5 // 0.1 bp
		pMinus, _ := cb.PriceFromYield(y1 - h)
		pPlus, _ := cb.PriceFromYield(y1 + h)
		fdDV01 := ((pMinus.DirtyPrice.Float64() - pPlus.DirtyPrice.Float64()) / (2 * h)) * 0.0001
		if math.Abs(v1.DV01-fdDV01) > 1e-4*math.Max(1.0, math.Abs(fdDV01)) {
			t.Fatalf("trial %d DV01 mismatch: analytical=%v, fd=%v", i, v1.DV01, fdDV01)
		}
	}
}

func TestDayCountPartitionAdditivityInvariant(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	additive := []daycount.Convention{daycount.ACT360, daycount.ACT365F, daycount.ACTACTISDA}
	for _, conv := range additive {
		for i := 0; i < 300; i++ {
			a := calendar.MustDate(2020, 1, 1).AddDays(rng.Intn(2000))
			b := a.AddDays(1 + rng.Intn(500))
			c := b.AddDays(1 + rng.Intn(500))
			ab, _ := daycount.YearFractionFixed(conv, a, b, daycount.Context{})
			bc, _ := daycount.YearFractionFixed(conv, b, c, daycount.Context{})
			ac, _ := daycount.YearFractionFixed(conv, a, c, daycount.Context{})
			diff := ab.Add(bc).Sub(ac).Abs()
			if diff.Cmp(decimal.MustFromString("0.0000000001")) > 0 {
				t.Fatalf("%s partition additivity failed: %s + %s != %s", conv, ab, bc, ac)
			}
		}
	}
}

func TestElasticityInvariants(t *testing.T) {
	spec := &schedule.BondSpec{
		ID:           "ELAST-INV",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.08"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2024, 1, 15),
		MaturityDate: calendar.MustDate(2029, 1, 15),
		DayCount:     daycount.ACTACTICMA,
	}
	sched, _ := schedule.Generate(spec)
	cb, _ := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))

	models := []elasticity.DemandParams{
		{Model: elasticity.ModelLogistic, TargetIssue: 250e6, MaxCapacity: 500e6, MidPricePct: 99.8, Steepness: 0.9},
		{Model: elasticity.ModelIsoelastic, TargetIssue: 250e6, RefPricePct: 100.0, RefQuantity: 220e6, BaseElasticity: -8.5},
	}

	for _, dp := range models {
		sum, err := elasticity.AnalyzeClearing(cb, &dp, 96.0, 104.0, 17)
		if err != nil {
			t.Fatalf("AnalyzeClearing failed: %v", err)
		}
		qClear, _, err := dp.DemandAt(sum.ClearingCleanPct)
		if err != nil || math.Abs(qClear-dp.TargetIssue) > 1e-3 {
			t.Fatalf("clearing invariant failed: Q(%v)=%v != %v", sum.ClearingCleanPct, qClear, dp.TargetIssue)
		}
		for i := 1; i < len(sum.Ladder); i++ {
			prev := sum.Ladder[i-1]
			cur := sum.Ladder[i]
			if cur.DemandNotional >= prev.DemandNotional {
				t.Fatalf("law of demand violated at %v -> %v", prev.CleanPricePct, cur.CleanPricePct)
			}
			if cur.PointPriceElasticity >= 0 {
				t.Fatalf("price elasticity must be negative, got %v", cur.PointPriceElasticity)
			}
			if cur.FillRatio < 0 || cur.FillRatio > 1.0 {
				t.Fatalf("fill ratio out of [0,1]: %v", cur.FillRatio)
			}
		}
	}
}

func TestConcurrencyDeterminismAndRaceSafety(t *testing.T) {
	spec := schedule.BondSpec{
		ID:           "RACE-BOND",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.075"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2023, 5, 1),
		MaturityDate: calendar.MustDate(2033, 5, 1),
		DayCount:     daycount.ACTACTICMA,
	}
	sched, _ := schedule.Generate(&spec)
	cb, _ := pricer.Compile(&spec, sched, calendar.MustDate(2026, 6, 15))

	const n = 2000
	jobs := make([]batch.ValuationJob, n)
	for i := 0; i < n; i++ {
		if i%3 == 0 {
			jobs[i] = batch.ValuationJob{
				Compiled:    cb,
				TargetClean: decimal.MustFromFloat64(980.0 + float64(i%40)),
				SolveYield:  true,
			}
		} else {
			jobs[i] = batch.ValuationJob{
				Compiled: cb,
				Yield:    0.05 + float64(i%50)*0.001,
			}
		}
	}

	out1, rep1 := batch.Execute(jobs, 1)
	out4, rep4 := batch.Execute(jobs, 4)
	out16, rep16 := batch.Execute(jobs, 16)

	if rep1.Failures != 0 || rep4.Failures != 0 || rep16.Failures != 0 {
		t.Fatalf("unexpected failures: %d/%d/%d", rep1.Failures, rep4.Failures, rep16.Failures)
	}
	if rep1.ChecksumDirty != rep4.ChecksumDirty || rep1.ChecksumDirty != rep16.ChecksumDirty {
		t.Fatalf("concurrency determinism violated: %v vs %v vs %v", rep1.ChecksumDirty, rep4.ChecksumDirty, rep16.ChecksumDirty)
	}
	for i := 0; i < n; i++ {
		if out1[i].Result.DirtyPrice.Cmp(out4[i].Result.DirtyPrice) != 0 ||
			out1[i].Result.DirtyPrice.Cmp(out16[i].Result.DirtyPrice) != 0 {
			t.Fatalf("job %d output mismatch across 1/4/16 workers", i)
		}
	}
}

func TestKeyRateDurationSumConservationInvariant(t *testing.T) {
	quotes := []market.ParInstrumentQuote{
		{TenorYears: 0.5, ParRate: 0.065, Frequency: 0},
		{TenorYears: 1.0, ParRate: 0.067, Frequency: 2},
		{TenorYears: 2.0, ParRate: 0.069, Frequency: 2},
		{TenorYears: 5.0, ParRate: 0.072, Frequency: 2},
		{TenorYears: 10.0, ParRate: 0.074, Frequency: 2},
	}
	yc, err := market.BootstrapParCurve("KRD_TEST", quotes)
	if err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}
	spec := &schedule.BondSpec{
		ID:           "KRD-BOND",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.073"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2024, 6, 15),
		MaturityDate: calendar.MustDate(2033, 6, 15),
		DayCount:     daycount.ACTACTICMA,
	}
	sched, _ := schedule.Generate(spec)
	cb, _ := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))

	prof, err := cb.ComputeCurveRisk(yc, 0.005)
	if err != nil {
		t.Fatalf("ComputeCurveRisk failed: %v", err)
	}
	if math.Abs(prof.KRDSum-prof.EffectiveDuration) > 1e-4 {
		t.Fatalf("KRD sum conservation violated: sum=%v != effDur=%v", prof.KRDSum, prof.EffectiveDuration)
	}
	if prof.EffectiveConvex <= 0 {
		t.Fatalf("expected positive effective convexity, got %v", prof.EffectiveConvex)
	}
}
