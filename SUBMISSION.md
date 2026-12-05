**Submission Header:** Problem 1 – High-Precision Bond Pricing Engine
**Candidate Name:** Raghav Dadhich
**Institution & Roll Identifier:** VIT | 23BAI10845
**GitHub Repository Link:** https://github.com/raghav3615/yubi-bond-engine
**Target Commit Hash:** main (code verified at parent commit f7b5bbaff1947491d0d92e629e8eba2300d651b4)

## 1. Problem Definition
Fixed-income infrastructure must convert heterogeneous bond term sheets, holiday calendars, and par market quotes into deterministic prices, yields, curve-risk sensitivities, and issuance clearing analytics at high throughput. Naive floating-point engines suffer cashflow rounding drift, diverge on extreme yields, and fail on irregular stubs or end-of-month (EOM) schedules.

## 2. Solution Approach with Usecase
1. **Calendar & Day-Count Resolution:** Map term-sheet dates to `int32` days with bitset holiday calendars (`IN_MUMBAI`, `US_NY`, `TARGET2`), roll conventions (`Following`, `ModifiedFollowing`, `Preceding`, `ModifiedPreceding`), and EOM preservation.
2. **Schedule & Fixed-Point Cashflows:** Generate regular, zero-coupon, stub (`SHORT/LONG_FRONT/BACK`), step-up, and amortizing cashflows in 128-bit fixed-point (`10^-12` precision).
3. **Bootstrapping, Valuation & Risk:** Strip zero curves from par quotes (`BootstrapParCurve`), price clean/dirty/accrued values, solve YTM/Z-spread, and compute Duration, Convexity, DV01, Key-Rate Durations (KRD), and parallel shock stress PnL.
4. **Demand Elasticity:** Calibrate `LOGISTIC` and `ISOELASTIC` curves over clean price to compute clearing price, fill ratio, price/yield elasticity, and proceeds-maximizing issuance pricing.

**Decision Trade-off:** Implemented in **zero-dependency Go (`go 1.25`)** rather than C++/Python for identical Windows/Linux builds, native `-race` verification, and `0 allocs/op` hot paths without CMake/ABI risk.

## 3. User Interface Design
Provides a deterministic headless CLI report (`--json` supported) for automated grading plus an optional zero-dependency HTTP/HTML workbench (`--serve :8080`) exposing `/api/price` and `/api/elasticity`.

## 4. System Architecture & Technical Approach
* **Fixed-Point (`src/decimal`):** Sign-magnitude 128-bit decimal (`Scale = 10^12`) using `math/bits` 64-bit limbs and banker's rounding (zero allocations).
* **Calendar (`src/calendar`):** Howard Hinnant `int32` civil-day math plus an ~11.5 KB L1-resident holiday bitset (`1900–2150`), yielding `O(1)` lookup.
* **Day-Count (`src/daycount`):** `ACT/360`, `ACT/365F`, `ACT/ACT_ISDA`, `ACT/ACT_ICMA` (Rule 251 quasi-periods), `30/360_US`, `30E/360`, and `30E/360_ISDA`.
* **Market & Pricer (`src/market`, `src/pricer`):** `LOG_LINEAR_DF`/`LINEAR_ZERO` curves, par-bond bootstrapping, `CompiledBond` contiguous `float64` arrays with **Kahan summation**, safeguarded Newton-Raphson + bisection solver (`y > -m`), and per-knot KRD sensitivity.
* **Elasticity (`src/elasticity`):** Links duration to demand via $\epsilon_y = -\epsilon_P \cdot y \cdot D_{\text{mod}} \cdot \frac{P_{\text{dirty}}}{P_{\text{clean}}}$, solving clearing price analytically.
* **Batch Engine (`src/batch`):** Static strided partitioning across `runtime.NumCPU()` workers—zero mutexes or channels in hot loops.

## 5. Invariants, Concurrency & Edge Conditions
**Guaranteed Invariants:**
1. Exact accounting parity: `CleanPrice + AccruedInterest == DirtyPrice`.
2. Price-yield and Z-spread bijection (`1e-7` to `1e-9` round-trip).
3. Strict monotonicity ($\partial P/\partial y < 0$) and positive convexity on option-free bonds.
4. Analytical DV01 matches central finite differences (`1e-4` rel tol); $\sum \text{KRD}_k = \text{EffectiveDuration}$ (`1e-4` tol); bootstrapped par quotes reprice to `1.0` (`1e-10` tol).
5. Amortizing principal conservation ($\sum \text{Principal}_i = \text{FaceValue}$).
6. Bit-identical results across 1/4/16 workers (`go test -race` clean).

**Edge Cases Tested:** 1-day maturity, 50-year bonds, `-3.5%` to `+80%` yields, Feb-29 EOM transitions, ICMA long stubs, step-up amortizations, and 1,500 randomized term sheets.

## 6. Empirical Benchmarks & Performance Metrics
*Environment:* Windows 11 (`amd64`, 12th Gen i5-12500H, 16 CPUs, Go `go1.25.6`) & Linux Docker (`go1.25.14 linux/amd64`).
* **Microbenchmarks (`go test -bench=. -benchmem`):** `PriceFromYield` **227.7 ns/op (0 B/op, 0 allocs/op)**; `SolveYTMFromClean` **2,167 ns/op (0 B/op, 0 allocs/op)**; `ScheduleGenerate10Y` **4,627 ns/op (7 allocs/op)**; `Batch10kParallel` **1.329 ms/10k**.
* **100k Mixed Stress Run (16 workers):** `8.42M` bonds/sec (`11.88 ms`) native / `5.46M` bonds/sec (`18.33 ms`) Docker, `0` failures; Docker micro-batch latency: `p50 = 1,261 ns`, `p95 = 3,064 ns`, `p99 = 4,230 ns`, `p99.9 = 5,087 ns`.

## 7. Trade-Off Analysis & Scalability Limits
* **Trade-off:** Precompiling cashflows into `float64` slices trades ~2 KB per bond for `0 allocs/op` evaluation, keeping 128-bit `Fixed` for cashflows and clean/dirty parity.
* **10× Scale Bottlenecks & Remediation:** At `10M+` distinct bonds, L3 cache misses on per-bond slices and schedule GC pressure dominate. Remediation: Structure-of-Arrays (SoA) arena slabs with SIMD (`AVX2`/`NEON`) kernels and pooled schedule arenas.

## 8. AI Assistance Audit Log (Mandatory)
* **AI Utilities:** Antigravity (Gemini 4 Hydrogen).
* **Diagnosed Flaws & Fixes:** Initial `PriceFromYield` used `Round(8)` on `dirtyDec` while `SolveYTMFromDirty` used an absolute tolerance floor of `1e-11 * max(1, target)`. On a 30Y zero-coupon bond at `80%` yield (`P ≈ 6.5e-6`), `Round(8)` quantized the price, causing a `2.05e-5` YTM error caught by `TestAdversarialTermSheetEdgeCases`. Keeping full `10^-12` precision and relative tolerance eliminated it. Auditing zero-coupon `ACT/ACT_ICMA` and long front stubs also uncovered a quasi-period anchoring bug, fixed via Rule 251 backward/forward splitting and `ACT/ACT_ISDA` zero-coupon fallback.
