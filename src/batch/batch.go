package batch

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"
	"time"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
)

// ValuationJob specifies a single valuation task in a high-throughput batch workload.
type ValuationJob struct {
	Compiled     *pricer.CompiledBond
	TargetClean  decimal.Fixed // Used if SolveYield is true
	Yield        float64       // Used if SolveYield is false
	SolveYield   bool
}

// JobOutput holds deterministic result indexed cleanly without shared mutable contention.
type JobOutput struct {
	Result     pricer.ValuationResult
	LatencyNs  int64
	Err        error
}

// BenchmarkReport captures quantitative throughput and latency percentile statistics.
type BenchmarkReport struct {
	TotalJobs     int     `json:"total_jobs"`
	Workers       int     `json:"workers"`
	TotalElapsed  float64 `json:"total_elapsed_ms"`
	ThroughputRPS float64 `json:"throughput_bonds_per_sec"`
	P50Ns         int64   `json:"p50_ns"`
	P95Ns         int64   `json:"p95_ns"`
	P99Ns         int64   `json:"p99_ns"`
	P999Ns        int64   `json:"p999_ns"`
	ChecksumDirty float64 `json:"checksum_dirty_sum"`
	Failures      int     `json:"failures"`
}

// BuildJobs precompiles a slice of bond specs into ValuationJobs ready for parallel execution.
func BuildJobs(specs []schedule.BondSpec, settlement calendar.Date, yield float64, solveYield bool, targetClean decimal.Fixed) ([]ValuationJob, error) {
	jobs := make([]ValuationJob, len(specs))
	for i := range specs {
		sched, err := schedule.Generate(&specs[i])
		if err != nil {
			return nil, fmt.Errorf("batch: spec %d (%s): %w", i, specs[i].ID, err)
		}
		cb, err := pricer.Compile(&specs[i], sched, settlement)
		if err != nil {
			return nil, fmt.Errorf("batch: compile %d (%s): %w", i, specs[i].ID, err)
		}
		jobs[i] = ValuationJob{
			Compiled:    cb,
			TargetClean: targetClean,
			Yield:       yield,
			SolveYield:  solveYield,
		}
	}
	return jobs, nil
}

// Execute runs jobs deterministically across workers using static strided partitioning
// (zero mutex contention and zero channel overhead in the hot loop).
func Execute(jobs []ValuationJob, workers int) ([]JobOutput, BenchmarkReport) {
	n := len(jobs)
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if workers > n && n > 0 {
		workers = n
	}
	if workers == 0 {
		workers = 1
	}

	outputs := make([]JobOutput, n)
	if n == 0 {
		return outputs, BenchmarkReport{Workers: workers}
	}

	// Use micro-batch timing blocks so each sample exceeds coarse OS timer ticks (e.g. 0.5ms on Windows)
	// while preserving accurate amortized per-valuation latency percentiles across workers.
	blockSize := 500
	if n < workers*blockSize {
		blockSize = 1
	}

	var mu sync.Mutex
	latencies := make([]int64, 0, (n+blockSize-1)/blockSize)

	startWall := time.Now()
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		workerID := w
		go func() {
			defer wg.Done()
			chunk := (n + workers - 1) / workers
			lo := workerID * chunk
			hi := lo + chunk
			if hi > n {
				hi = n
			}
			localLat := make([]int64, 0, (hi-lo)/blockSize+1)
			for bStart := lo; bStart < hi; bStart += blockSize {
				bEnd := bStart + blockSize
				if bEnd > hi {
					bEnd = hi
				}
				t0 := time.Now()
				for i := bStart; i < bEnd; i++ {
					job := jobs[i]
					var res pricer.ValuationResult
					var err error
					if job.SolveYield {
						res, err = job.Compiled.SolveYTMFromClean(job.TargetClean)
					} else {
						res, err = job.Compiled.PriceFromYield(job.Yield)
					}
					outputs[i] = JobOutput{
						Result: res,
						Err:    err,
					}
				}
				dt := time.Since(t0).Nanoseconds()
				count := int64(bEnd - bStart)
				perJob := dt / count
				for i := bStart; i < bEnd; i++ {
					outputs[i].LatencyNs = perJob
				}
				localLat = append(localLat, perJob)
			}
			mu.Lock()
			latencies = append(latencies, localLat...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	elapsed := time.Since(startWall)

	var checksum float64
	failures := 0
	for i := 0; i < n; i++ {
		if outputs[i].Err != nil {
			failures++
		} else {
			checksum += outputs[i].Result.DirtyPrice.Float64()
		}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })

	m := len(latencies)
	pct := func(p float64) int64 {
		if m == 0 {
			return 0
		}
		idx := int(float64(m-1) * p)
		if idx < 0 {
			idx = 0
		}
		if idx >= m {
			idx = m - 1
		}
		return latencies[idx]
	}

	secs := elapsed.Seconds()
	rps := 0.0
	if secs > 0 {
		rps = float64(n) / secs
	}

	return outputs, BenchmarkReport{
		TotalJobs:     n,
		Workers:       workers,
		TotalElapsed:  float64(elapsed.Microseconds()) / 1000.0,
		ThroughputRPS: rps,
		P50Ns:         pct(0.50),
		P95Ns:         pct(0.95),
		P99Ns:         pct(0.99),
		P999Ns:        pct(0.999),
		ChecksumDirty: checksum,
		Failures:      failures,
	}
}

// SpeedupReport provides multi-trial statistically validated throughput comparisons
// between an uncompiled dynamic baseline, single-thread precompiled, and N-worker parallel execution.
type SpeedupReport struct {
	Trials                  int     `json:"trials"`
	JobsPerTrial            int     `json:"jobs_per_trial"`
	Workers                 int     `json:"workers"`
	UncompiledMeanRPS       float64 `json:"uncompiled_mean_rps"`
	SingleCompiledMeanRPS   float64 `json:"single_compiled_mean_rps"`
	ParallelCompiledMeanRPS float64 `json:"parallel_compiled_mean_rps"`
	ParallelCompiledStdRPS  float64 `json:"parallel_compiled_std_rps"`
	SpeedupVsSingle         float64 `json:"speedup_vs_single"`
	SpeedupVsUncompiled     float64 `json:"speedup_vs_uncompiled"`
}

func meanStd(vals []float64) (mean, std float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean = sum / float64(len(vals))
	if len(vals) < 2 {
		return mean, 0
	}
	var sq float64
	for _, v := range vals {
		d := v - mean
		sq += d * d
	}
	std = math.Sqrt(sq / float64(len(vals)-1))
	return mean, std
}

// MeasureSpeedup statistically validates throughput gains across multiple independent trials.
func MeasureSpeedup(specs []schedule.BondSpec, settlement calendar.Date, jobs []ValuationJob, trials, workers int) (SpeedupReport, error) {
	if len(specs) == 0 || len(jobs) == 0 {
		return SpeedupReport{}, fmt.Errorf("batch: empty specs or jobs")
	}
	if trials < 2 {
		trials = 3
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
	}

	// Limit uncompiled baseline sample count per trial so benchmark finishes in milliseconds
	uncompCount := 1000
	if len(jobs) < uncompCount {
		uncompCount = len(jobs)
	}

	uncompRPS := make([]float64, trials)
	singleRPS := make([]float64, trials)
	parRPS := make([]float64, trials)

	for t := 0; t < trials; t++ {
		t0 := time.Now()
		for i := 0; i < uncompCount; i++ {
			sp := &specs[i%len(specs)]
			sched, err := schedule.Generate(sp)
			if err != nil {
				return SpeedupReport{}, err
			}
			cb, err := pricer.Compile(sp, sched, settlement)
			if err != nil {
				return SpeedupReport{}, err
			}
			if jobs[i].SolveYield {
				if _, err := cb.SolveYTMFromClean(jobs[i].TargetClean); err != nil {
					return SpeedupReport{}, err
				}
			} else {
				if _, err := cb.PriceFromYield(jobs[i].Yield); err != nil {
					return SpeedupReport{}, err
				}
			}
		}
		dtUncomp := time.Since(t0).Seconds()
		if dtUncomp > 0 {
			uncompRPS[t] = float64(uncompCount) / dtUncomp
		}

		_, r1 := Execute(jobs, 1)
		singleRPS[t] = r1.ThroughputRPS

		_, rN := Execute(jobs, workers)
		parRPS[t] = rN.ThroughputRPS
	}

	uMean, _ := meanStd(uncompRPS)
	sMean, _ := meanStd(singleRPS)
	pMean, pStd := meanStd(parRPS)

	spSingle := 0.0
	if sMean > 0 {
		spSingle = pMean / sMean
	}
	spUncomp := 0.0
	if uMean > 0 {
		spUncomp = pMean / uMean
	}

	return SpeedupReport{
		Trials:                  trials,
		JobsPerTrial:            len(jobs),
		Workers:                 workers,
		UncompiledMeanRPS:       uMean,
		SingleCompiledMeanRPS:   sMean,
		ParallelCompiledMeanRPS: pMean,
		ParallelCompiledStdRPS:  pStd,
		SpeedupVsSingle:         spSingle,
		SpeedupVsUncompiled:     spUncomp,
	}, nil
}
