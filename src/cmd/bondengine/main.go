package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"runtime"
	"strings"

	"yubi-bond-engine/src/batch"
	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/elasticity"
	"yubi-bond-engine/src/market"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
	"yubi-bond-engine/src/ui"
)

type jsonRateStep struct {
	EffectiveDate string `json:"effective_date"`
	CouponRate    string `json:"coupon_rate"`
}

type jsonAmortStep struct {
	Date   string `json:"date"`
	Amount string `json:"amount"`
}

type jsonBondInput struct {
	ID                    string          `json:"id"`
	FaceValue             string          `json:"face_value"`
	CouponRate            string          `json:"coupon_rate"`
	Frequency             int             `json:"frequency"`
	IssueDate             string          `json:"issue_date"`
	DatedDate             string          `json:"dated_date"`
	FirstCouponDate       string          `json:"first_coupon_date"`
	PenultimateCouponDate string          `json:"penultimate_coupon_date"`
	MaturityDate          string          `json:"maturity_date"`
	DayCount              string          `json:"day_count"`
	AccrualConv           string          `json:"accrual_conv"`
	PayConv               string          `json:"pay_conv"`
	Calendar              string          `json:"calendar"`
	EndOfMonth            bool            `json:"end_of_month"`
	Stub                  string          `json:"stub"`
	StepUps               []jsonRateStep  `json:"step_ups"`
	Amortizations         []jsonAmortStep `json:"amortizations"`
	MarketYield           float64         `json:"market_yield"`
	ZSpreadBps            float64         `json:"z_spread_bps"`
}

type jsonElasticityInput struct {
	BondID          string                      `json:"bond_id"`
	Model           string                      `json:"model"`
	TargetIssue     float64                     `json:"target_issue_notional"`
	MaxCapacity     float64                     `json:"max_capacity_notional"`
	MidPricePct     float64                     `json:"mid_price_pct"`
	Steepness       float64                     `json:"steepness"`
	RefPricePct     float64                     `json:"ref_price_pct"`
	RefQuantity     float64                     `json:"ref_quantity_notional"`
	BaseElastic     float64                     `json:"base_elasticity"`
	BidObservations []elasticity.BidObservation `json:"bid_observations"`
	MinCleanPct     float64                     `json:"min_clean_pct"`
	MaxCleanPct     float64                     `json:"max_clean_pct"`
	Steps           int                         `json:"steps"`
}

type portfolioInput struct {
	ValuationDate      string                      `json:"valuation_date"`
	ParQuotes          []market.ParInstrumentQuote `json:"par_quotes"`
	BenchmarkCurve     market.YieldCurve           `json:"benchmark_curve"`
	Bonds              []jsonBondInput             `json:"bonds"`
	ElasticityScenario *jsonElasticityInput        `json:"elasticity_scenario"`
}

type fullOutput struct {
	ValuationDate       string                         `json:"valuation_date"`
	BootstrappedCurve   *market.YieldCurve             `json:"bootstrapped_curve,omitempty"`
	Valuations          []pricer.ValuationResult       `json:"valuations"`
	CurveValuations     []pricer.ValuationResult       `json:"curve_valuations"`
	KeyRateProfile      *pricer.CurveRiskProfile       `json:"key_rate_profile,omitempty"`
	StressLadder        []pricer.StressPoint           `json:"stress_ladder,omitempty"`
	ElasticitySummary   *elasticity.ClearingSummary    `json:"elasticity_summary,omitempty"`
	ElasticityFitStats  *elasticity.CalibrationMetrics `json:"elasticity_fit_stats,omitempty"`
	StressBenchmark     batch.BenchmarkReport          `json:"stress_benchmark"`
	SpeedupComparison   *batch.SpeedupReport           `json:"speedup_comparison,omitempty"`
	InvariantsPassed    bool                           `json:"invariants_passed"`
}

func toBondSpec(jb jsonBondInput) (schedule.BondSpec, error) {
	face, err := decimal.FromString(jb.FaceValue)
	if err != nil {
		return schedule.BondSpec{}, fmt.Errorf("%s face_value: %w", jb.ID, err)
	}
	cpn, err := decimal.FromString(jb.CouponRate)
	if err != nil {
		return schedule.BondSpec{}, fmt.Errorf("%s coupon_rate: %w", jb.ID, err)
	}
	iss, err := calendar.ParseDate(jb.IssueDate)
	if err != nil {
		return schedule.BondSpec{}, fmt.Errorf("%s issue_date: %w", jb.ID, err)
	}
	mat, err := calendar.ParseDate(jb.MaturityDate)
	if err != nil {
		return schedule.BondSpec{}, fmt.Errorf("%s maturity_date: %w", jb.ID, err)
	}
	var dated, firstCpn, penultCpn calendar.Date
	if jb.DatedDate != "" {
		if dated, err = calendar.ParseDate(jb.DatedDate); err != nil {
			return schedule.BondSpec{}, err
		}
	}
	if jb.FirstCouponDate != "" {
		if firstCpn, err = calendar.ParseDate(jb.FirstCouponDate); err != nil {
			return schedule.BondSpec{}, err
		}
	}
	if jb.PenultimateCouponDate != "" {
		if penultCpn, err = calendar.ParseDate(jb.PenultimateCouponDate); err != nil {
			return schedule.BondSpec{}, err
		}
	}
	dc, err := daycount.ParseConvention(jb.DayCount)
	if err != nil {
		return schedule.BondSpec{}, err
	}
	steps := make([]schedule.RateStep, 0, len(jb.StepUps))
	for _, st := range jb.StepUps {
		d, err := calendar.ParseDate(st.EffectiveDate)
		if err != nil {
			return schedule.BondSpec{}, err
		}
		r, err := decimal.FromString(st.CouponRate)
		if err != nil {
			return schedule.BondSpec{}, err
		}
		steps = append(steps, schedule.RateStep{EffectiveDate: d, CouponRate: r})
	}
	amorts := make([]schedule.AmortizationStep, 0, len(jb.Amortizations))
	for _, am := range jb.Amortizations {
		d, err := calendar.ParseDate(am.Date)
		if err != nil {
			return schedule.BondSpec{}, err
		}
		a, err := decimal.FromString(am.Amount)
		if err != nil {
			return schedule.BondSpec{}, err
		}
		amorts = append(amorts, schedule.AmortizationStep{Date: d, Amount: a})
	}

	return schedule.BondSpec{
		ID:                    jb.ID,
		FaceValue:             face,
		CouponRate:            cpn,
		Frequency:             jb.Frequency,
		IssueDate:             iss,
		DatedDate:             dated,
		MaturityDate:          mat,
		FirstCouponDate:       firstCpn,
		PenultimateCouponDate: penultCpn,
		DayCount:              dc,
		AccrualConv:           calendar.BusinessDayConvention(jb.AccrualConv),
		PayConv:               calendar.BusinessDayConvention(jb.PayConv),
		Calendar:              calendar.Preset(jb.Calendar),
		EndOfMonth:            jb.EndOfMonth,
		Stub:                  schedule.StubRule(jb.Stub),
		StepUps:               steps,
		Amortizations:         amorts,
	}, nil
}

func main() {
	inputPath := flag.String("input", "data/sample_portfolio.json", "Path to evaluation portfolio JSON")
	benchCount := flag.Int("bench", 100000, "Number of valuations in stress benchmark")
	workers := flag.Int("workers", runtime.NumCPU(), "Worker threads for parallel batch pricer")
	jsonOut := flag.Bool("json", false, "Emit machine-readable JSON output")
	serveAddr := flag.String("serve", "", "Optional HTTP workbench listen address (e.g. :8080)")
	flag.Parse()

	if *serveAddr != "" {
		fmt.Printf("Serving Yubi Bond Pricing Workbench on http://localhost%s\n", *serveAddr)
		if err := http.ListenAndServe(*serveAddr, ui.NewHandler()); err != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	raw, err := os.ReadFile(*inputPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to read input %q: %v\n", *inputPath, err)
		os.Exit(1)
	}
	var port portfolioInput
	if err := json.Unmarshal(raw, &port); err != nil {
		fmt.Fprintf(os.Stderr, "failed to parse portfolio JSON: %v\n", err)
		os.Exit(1)
	}
	settle, err := calendar.ParseDate(port.ValuationDate)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid valuation_date: %v\n", err)
		os.Exit(1)
	}
	var curve *market.YieldCurve
	var bootstrapped *market.YieldCurve
	if len(port.ParQuotes) > 0 {
		bootstrapped, err = market.BootstrapParCurve("IN_GSEC_BOOTSTRAPPED", port.ParQuotes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "par curve bootstrap error: %v\n", err)
			os.Exit(1)
		}
		curve = bootstrapped
	} else {
		curve, err = market.NewYieldCurve(port.BenchmarkCurve.Name, port.BenchmarkCurve.Interpolation, port.BenchmarkCurve.Knots)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid benchmark curve: %v\n", err)
			os.Exit(1)
		}
	}

	specs := make([]schedule.BondSpec, 0, len(port.Bonds))
	compiledMap := make(map[string]*pricer.CompiledBond, len(port.Bonds))
	vals := make([]pricer.ValuationResult, 0, len(port.Bonds))
	curveVals := make([]pricer.ValuationResult, 0, len(port.Bonds))
	invariantsOK := true

	for _, jb := range port.Bonds {
		spec, err := toBondSpec(jb)
		if err != nil {
			fmt.Fprintf(os.Stderr, "spec error: %v\n", err)
			os.Exit(1)
		}
		sched, err := schedule.Generate(&spec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "schedule error (%s): %v\n", spec.ID, err)
			os.Exit(1)
		}
		cb, err := pricer.Compile(&spec, sched, settle)
		if err != nil {
			fmt.Fprintf(os.Stderr, "compile error (%s): %v\n", spec.ID, err)
			os.Exit(1)
		}
		res, err := cb.PriceFromYield(jb.MarketYield)
		if err != nil {
			fmt.Fprintf(os.Stderr, "price error (%s): %v\n", spec.ID, err)
			os.Exit(1)
		}

		// Runtime invariant verification: Clean + Accrued == Dirty AND YTM round-trip parity
		if res.CleanPrice.Add(res.AccruedInterest).Cmp(res.DirtyPrice) != 0 {
			invariantsOK = false
		}
		rt, err := cb.SolveYTMFromClean(res.CleanPrice)
		if err != nil || math.Abs(rt.YTM-jb.MarketYield) > 1e-8 {
			invariantsOK = false
		}
		res.SolverIterations = rt.SolverIterations

		cRes, err := cb.PriceFromCurve(curve, jb.ZSpreadBps/10000.0)
		if err != nil {
			fmt.Fprintf(os.Stderr, "curve price error (%s): %v\n", spec.ID, err)
			os.Exit(1)
		}

		specs = append(specs, spec)
		compiledMap[spec.ID] = cb
		vals = append(vals, res)
		curveVals = append(curveVals, cRes)
	}

	var elastSummary *elasticity.ClearingSummary
	var elastFit *elasticity.CalibrationMetrics
	if port.ElasticityScenario != nil {
		es := port.ElasticityScenario
		cb, ok := compiledMap[es.BondID]
		if !ok {
			fmt.Fprintf(os.Stderr, "elasticity bond_id %q not found in portfolio\n", es.BondID)
			os.Exit(1)
		}
		var dp *elasticity.DemandParams
		if len(es.BidObservations) > 0 {
			var calDP elasticity.DemandParams
			var calStats elasticity.CalibrationMetrics
			var calErr error
			switch strings.ToUpper(es.Model) {
			case "ISOELASTIC":
				calDP, calStats, calErr = elasticity.CalibrateIsoelastic(es.TargetIssue, es.BidObservations)
			case "LOGISTIC":
				calDP, calStats, calErr = elasticity.CalibrateLogistic(es.TargetIssue, es.BidObservations)
			default:
				calDP, calStats, calErr = elasticity.CalibrateBest(es.TargetIssue, es.BidObservations)
			}
			if calErr != nil {
				fmt.Fprintf(os.Stderr, "elasticity calibration error: %v\n", calErr)
				os.Exit(1)
			}
			dp = &calDP
			elastFit = &calStats
		} else {
			dp = &elasticity.DemandParams{
				Model:          elasticity.DemandModelType(es.Model),
				TargetIssue:    es.TargetIssue,
				MaxCapacity:    es.MaxCapacity,
				MidPricePct:    es.MidPricePct,
				Steepness:      es.Steepness,
				RefPricePct:    es.RefPricePct,
				RefQuantity:    es.RefQuantity,
				BaseElasticity: es.BaseElastic,
			}
		}
		sum, err := elasticity.AnalyzeClearing(cb, dp, es.MinCleanPct, es.MaxCleanPct, es.Steps)
		if err != nil {
			fmt.Fprintf(os.Stderr, "elasticity error: %v\n", err)
			os.Exit(1)
		}
		elastSummary = &sum
	}

	// Build 100k-valuation parallel stress workload cycling across all compiled term sheets
	jobs := make([]batch.ValuationJob, *benchCount)
	for i := 0; i < *benchCount; i++ {
		idx := i % len(specs)
		jb := port.Bonds[idx]
		cb := compiledMap[jb.ID]
		// Alternate between direct yield pricing and YTM root-finding under dynamic shifts
		if i%4 == 0 {
			jobs[i] = batch.ValuationJob{
				Compiled:    cb,
				TargetClean: vals[idx].CleanPrice,
				SolveYield:  true,
			}
		} else {
			jobs[i] = batch.ValuationJob{
				Compiled: cb,
				Yield:    jb.MarketYield + float64((i%11)-5)*0.0005,
			}
		}
	}
	_, report := batch.Execute(jobs, *workers)
	if report.Failures > 0 {
		invariantsOK = false
	}
	speedupRep, spErr := batch.MeasureSpeedup(specs, settle, jobs, 5, *workers)
	if spErr != nil {
		fmt.Fprintf(os.Stderr, "speedup benchmark error: %v\n", spErr)
		os.Exit(1)
	}

	var krdProfile *pricer.CurveRiskProfile
	var stressLadder []pricer.StressPoint
	if len(port.Bonds) > 0 {
		firstID := port.Bonds[0].ID
		cb0 := compiledMap[firstID]
		prof, err := cb0.ComputeCurveRisk(curve, port.Bonds[0].ZSpreadBps/10000.0)
		if err != nil || math.Abs(prof.KRDSum-prof.EffectiveDuration) > 1e-3 {
			invariantsOK = false
		}
		krdProfile = &prof
		sl, err := cb0.StressLadder(port.Bonds[0].MarketYield, []float64{-100, -50, 0, 50, 100})
		if err != nil {
			invariantsOK = false
		}
		stressLadder = sl
	}
	if bootstrapped != nil {
		for _, pq := range port.ParQuotes {
			if math.Abs(bootstrapped.PriceParInstrument(pq)-1.0) > 1e-9 {
				invariantsOK = false
			}
		}
	}

	out := fullOutput{
		ValuationDate:      port.ValuationDate,
		BootstrappedCurve:  bootstrapped,
		Valuations:         vals,
		CurveValuations:    curveVals,
		KeyRateProfile:     krdProfile,
		StressLadder:       stressLadder,
		ElasticitySummary:  elastSummary,
		ElasticityFitStats: elastFit,
		StressBenchmark:    report,
		SpeedupComparison:  &speedupRep,
		InvariantsPassed:   invariantsOK,
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		if !invariantsOK {
			os.Exit(2)
		}
		return
	}

	printHumanReport(out)
	if !invariantsOK {
		os.Exit(2)
	}
}

func printHumanReport(out fullOutput) {
	line := strings.Repeat("=", 106)
	fmt.Println(line)
	fmt.Printf("YUBI HIGH-PRECISION BOND PRICING ENGINE  |  Valuation Date: %s  |  Go %s (%s/%s)\n",
		out.ValuationDate, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	fmt.Println(line)

	fmt.Println("\n[1] DETERMINISTIC YIELD-BASED VALUATION & ANALYTICAL RISK METRICS")
	fmt.Printf("%-24s %11s %11s %10s %8s %7s %7s %8s %9s %5s\n",
		"BOND ID", "CLEAN", "DIRTY", "ACCRUED", "YTM%", "MAC_D", "MOD_D", "CONV", "DV01", "ITERS")
	fmt.Println(strings.Repeat("-", 106))
	for _, v := range out.Valuations {
		fmt.Printf("%-24s %11s %11s %10s %7.4f%% %7.4f %7.4f %8.2f %9.4f %5d\n",
			v.BondID,
			v.CleanPrice.StringFixed(4),
			v.DirtyPrice.StringFixed(4),
			v.AccruedInterest.StringFixed(4),
			v.YTM*100.0,
			v.MacaulayDuration,
			v.ModifiedDuration,
			v.Convexity,
			v.DV01,
			v.SolverIterations,
		)
	}

	fmt.Println("\n[2] SPOT CURVE + Z-SPREAD VALUATION")
	fmt.Printf("%-24s %11s %11s %9s %9s %7s\n",
		"BOND ID", "CURVE_CLEAN", "CURVE_DIRTY", "Z_SPRD_BP", "IMPL_YTM%", "MOD_D")
	fmt.Println(strings.Repeat("-", 80))
	for _, v := range out.CurveValuations {
		fmt.Printf("%-24s %11s %11s %9.2f %8.4f%% %7.4f\n",
			v.BondID,
			v.CleanPrice.StringFixed(4),
			v.DirtyPrice.StringFixed(4),
			v.ZSpreadBps,
			v.YTM*100.0,
			v.ModifiedDuration,
		)
	}

	if out.KeyRateProfile != nil {
		kp := out.KeyRateProfile
		fmt.Printf("\n[2b] KEY-RATE DURATIONS & SCENARIO STRESS (%s)\n", kp.BondID)
		fmt.Printf("Effective Duration: %.4f  |  KRD Sum: %.4f  |  Effective Convexity: %.2f\n",
			kp.EffectiveDuration, kp.KRDSum, kp.EffectiveConvex)
		fmt.Print("KRD Buckets -> ")
		for i, b := range kp.Buckets {
			if i > 0 {
				fmt.Print(" | ")
			}
			fmt.Printf("%.2fY: %.4f", b.TenorYears, b.KRD)
		}
		fmt.Println()
		if len(out.StressLadder) > 0 {
			fmt.Printf("%-10s %10s %12s %12s %12s\n", "SHOCK_BP", "YTM%", "DIRTY", "PNL", "PNL%")
			fmt.Println(strings.Repeat("-", 62))
			for _, sp := range out.StressLadder {
				fmt.Printf("%+9.0f %9.4f%% %12.4f %+12.4f %+11.3f%%\n",
					sp.ShockBps, sp.ShockedYTM*100.0, sp.DirtyPrice, sp.PnL, sp.PnLPct)
			}
		}
	}

	if out.ElasticitySummary != nil {
		es := out.ElasticitySummary
		fmt.Println("\n[3] PRICE ELASTICITY OF DEMAND & ISSUANCE CLEARING ANALYSIS")
		if out.ElasticityFitStats != nil {
			fs := out.ElasticityFitStats
			fmt.Printf("Calibrated Model: %s (n=%d) | R^2: %.6f | Adj-R^2: %.6f | RMSE: %.0f | MAPE: %.3f%% | LOOCV RMSE: %.0f\n",
				fs.Model, fs.SampleCount, fs.RSquared, fs.AdjRSquared, fs.RMSE, fs.MAPE, fs.LOOCVRMSE)
			fmt.Printf("Slope Estimate: %.4f (SE: %.4f, 95%% CI: [%.4f, %.4f])\n",
				fs.SlopeEstimate, fs.SlopeStdErr, fs.SlopeCI95Low, fs.SlopeCI95High)
		}
		fmt.Printf("Clearing Clean %% of Par: %.4f%%  |  Clearing YTM: %.4f%%  |  Price Elasticity: %.4f\n",
			es.ClearingCleanPct, es.ClearingYTM*100.0, es.ClearingElastic)
		fmt.Printf("Optimal Proceeds Clean %%: %.4f%%  |  Max Proceeds: %.2f\n",
			es.MaxProceedsClean, es.MaxProceedsAmount)
		fmt.Printf("%-10s %9s %14s %8s %9s %9s %16s\n",
			"CLEAN%", "YTM%", "DEMAND", "FILL%", "EPS_P", "EPS_Y", "PROCEEDS")
		fmt.Println(strings.Repeat("-", 82))
		for _, pt := range es.Ladder {
			fmt.Printf("%9.3f%% %8.4f%% %14.0f %7.2f%% %9.3f %9.3f %16.2f\n",
				pt.CleanPricePct, pt.ImpliedYTM*100.0, pt.DemandNotional,
				pt.FillRatio*100.0, pt.PointPriceElasticity, pt.PointYieldElasticity, pt.ExpectedProceeds)
		}
	}

	rep := out.StressBenchmark
	fmt.Println("\n[4] HIGH-THROUGHPUT PARALLEL STRESS BENCHMARK (MIXED PRICING + YTM ROOT-FINDING)")
	fmt.Printf("Jobs: %d | Workers: %d | Elapsed: %.2f ms | Throughput: %.0f bonds/sec | Failures: %d\n",
		rep.TotalJobs, rep.Workers, rep.TotalElapsed, rep.ThroughputRPS, rep.Failures)
	fmt.Printf("Latency Percentiles -> p50: %d ns | p95: %d ns | p99: %d ns | p99.9: %d ns\n",
		rep.P50Ns, rep.P95Ns, rep.P99Ns, rep.P999Ns)
	if out.SpeedupComparison != nil {
		sc := out.SpeedupComparison
		fmt.Printf("Multi-Trial Speedup (k=%d trials) -> Uncompiled 1T: %.0f/s | Compiled 1T: %.0f/s | Compiled %dT: %.0f ± %.0f/s\n",
			sc.Trials, sc.UncompiledMeanRPS, sc.SingleCompiledMeanRPS, sc.Workers, sc.ParallelCompiledMeanRPS, sc.ParallelCompiledStdRPS)
		fmt.Printf("Throughput Speedup -> %.2fx vs Compiled-1T  |  %.1fx vs Uncompiled Baseline\n",
			sc.SpeedupVsSingle, sc.SpeedupVsUncompiled)
	}
	fmt.Printf("Runtime Invariant Verification (Fixed-Point Parity + Round-Trip YTM): %v\n", out.InvariantsPassed)
	fmt.Println(line)
}
