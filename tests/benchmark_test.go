package tests

import (
	"testing"

	"yubi-bond-engine/src/batch"
	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
)

func makeBenchCompiledBond() *pricer.CompiledBond {
	spec := &schedule.BondSpec{
		ID:           "BENCH-10Y",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.0718"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2023, 8, 14),
		MaturityDate: calendar.MustDate(2033, 8, 14),
		DayCount:     daycount.ACTACTICMA,
		PayConv:      calendar.ModifiedFollowing,
		Calendar:     calendar.Preset("IN_MUMBAI"),
	}
	sched, _ := schedule.Generate(spec)
	cb, _ := pricer.Compile(spec, sched, calendar.MustDate(2026, 6, 15))
	return cb
}

func BenchmarkScheduleGenerate10Y(b *testing.B) {
	spec := &schedule.BondSpec{
		ID:           "BENCH-SCHED",
		FaceValue:    decimal.FromInt64(1000),
		CouponRate:   decimal.MustFromString("0.0718"),
		Frequency:    2,
		IssueDate:    calendar.MustDate(2023, 8, 14),
		MaturityDate: calendar.MustDate(2033, 8, 14),
		DayCount:     daycount.ACTACTICMA,
		PayConv:      calendar.ModifiedFollowing,
		Calendar:     calendar.Preset("IN_MUMBAI"),
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := schedule.Generate(spec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPriceFromYield(b *testing.B) {
	cb := makeBenchCompiledBond()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := cb.PriceFromYield(0.0705); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolveYTMFromClean(b *testing.B) {
	cb := makeBenchCompiledBond()
	target := decimal.MustFromString("1007.0780")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := cb.SolveYTMFromClean(target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBatch10kParallel(b *testing.B) {
	cb := makeBenchCompiledBond()
	jobs := make([]batch.ValuationJob, 10000)
	for i := range jobs {
		jobs[i] = batch.ValuationJob{Compiled: cb, Yield: 0.065 + float64(i%20)*0.001}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, rep := batch.Execute(jobs, 0)
		if rep.Failures != 0 {
			b.Fatalf("failures: %d", rep.Failures)
		}
	}
}
