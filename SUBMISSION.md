**Submission Header:** Problem 1 – High-Precision Bond Pricing Engine <br>
**Candidate Name:** Raghav Dadhich <br>
**Institution & Roll Identifier:** VIT Bhopal University | 23BAI10845 <br>
**GitHub Repository Link:** https://github.com/raghav3615/yubi-bond-engine <br>
**Target Commit Hash:** 1dacf863c368e6513a832587e0c1517a34444aca

## 1. Problem Definition
Fixed-income infrastructure must convert heterogeneous bond term sheets, holiday calendars, and par market quotes into deterministic prices, yields, curve-risk sensitivities, and issuance clearing analytics at high throughput. Naive floating-point engines suffer cashflow rounding drift, diverge on extreme yields, and break on irregular stubs or end-of-month (EOM) schedules.

## 2. Solution Approach with Usecase
1. **Calendar & Day-Count Resolution:** Map dates to `int32` days with bitset holiday calendars (`IN_MUMBAI`, `US_NY`, `TARGET2`), roll conventions, and EOM preservation.
2. **Schedule & Fixed-Point Cashflows:** Generate regular, zero-coupon, stub, step-up, and amortizing cashflows in 128-bit fixed-point (`10^-12` precision).
3. **Bootstrapping, Valuation & Risk:** Strip zero curves from par quotes (`BootstrapParCurve`), discount cashflows on actual `PaymentDate`, solve YTM/Z-spread, and compute Duration, Convexity, DV01, Key-Rate Durations (KRD), and shock stress PnL.
4. **Demand Calibration & Elasticity:** Fit `LOGISTIC` and `ISOELASTIC` curves to empirical order-book bids via OLS/LOOCV, solving clearing price, fill ratio, price/yield elasticity, and proceeds-maximizing pricing.

**Decision Trade-off:** Built in **zero-dependency Go (`go 1.25`)** instead of C++/Python for identical Windows/Linux container builds, native `-race` and `go test -fuzz` support, and `0 allocs/op` pricing loops.

## 3. User Interface Design
Headless deterministic CLI (`--json` supported) for automated grading plus an optional zero-dependency HTTP/HTML workbench (`--serve :8080`) exposing `/api/price` and `/api/elasticity`.

## 4. System Architecture & Technical Approach
* **Fixed-Point (`src/decimal`):** Sign-magnitude 128-bit decimal (`Scale = 10^12`) using `math/bits` 64-bit limbs and banker's rounding (zero allocations).
* **Calendar & Day-Count (`src/calendar`, `src/daycount`):** Hinnant `int32` civil dates, ~11.5 KB L1-resident holiday bitset (`O(1)` lookup), and 7 conventions including `ACT/ACT_ICMA` Rule 251 quasi-period splitting.
* **Market & Pricer (`src/market`, `src/pricer`):** Discounts scheduled cashflows via $P_{\text{dirty}}(y)=\sum CF_i(1+y/m)^{-t_i}$ and $P_{\text{clean}}=P_{\text{dirty}}-\text{Accrued}$. Uses `LOG_LINEAR_DF`/`LINEAR_ZERO` curves, par-bond bootstrapping, contiguous `CompiledBond` arrays with **Kahan summation**, safeguarded Newton-Raphson + bisection (`y > -m`), and KRD risk.
* **Calibration & Elasticity (`src/elasticity`):** Log-log OLS and saturation-grid logit OLS with LOOCV model selection; yield elasticity $\epsilon_y = -\epsilon_P \cdot y \cdot D_{\text{mod}} \cdot \frac{P_{\text{dirty}}}{P_{\text{clean}}}$.
* **Batch Engine (`src/batch`):** Static strided partitioning across `runtime.NumCPU()` workers—zero mutexes or channels in hot loops.

## 5. Invariants, Concurrency & Edge Conditions
**Guaranteed Invariants:**
1. Exact accounting parity: `CleanPrice + AccruedInterest == DirtyPrice`.
2. Price-yield and Z-spread bijection (`1e-7`–`1e-9` round-trip; 294,101 fuzzed executions).
3. Strict monotonicity ($\partial P/\partial y < 0$) and positive convexity.
4. Analytical DV01 matches finite differences (`1e-4` tol); $\sum \text{KRD}_k = \text{EffectiveDuration}$ (`1e-4` tol); bootstrapped par quotes reprice to `1.0` (`1e-10` tol).
5. Amortizing principal conservation ($\sum \text{Principal}_i = \text{FaceValue}$).
6. Bit-identical results across 1/4/16 workers (`go test -race` clean).

**Edge Cases Tested:** 1-day maturity, 50-year bonds, `-3.5%` to `+80%` yields, Feb-29 EOM transitions, ICMA long stubs, step-up amortizations, and 1,500 randomized term sheets.

## 6. Empirical Benchmarks & Performance Metrics
*Environment & Baseline Assumptions:* Windows 11 (`amd64`, i5-12500H, 16 CPUs, Go `go1.25.6`) & Linux Docker (`go1.25.14 linux/amd64`). Workload cycles across the 5 portfolio term sheets (`75%` direct pricing with `±25 bps` shifts, `25%` YTM root-finding); `Uncompiled 1T` baseline runs full `schedule.Generate + Compile + Price` per bond; demand fit uses `n=9` bid ticks (`97.5%–101.5%`, `500M` target).
* **Microbenchmarks (`go test -bench=. -benchmem`):** `PriceFromYield` **227.7 ns/op (0 B/op, 0 allocs/op)**; `SolveYTMFromClean` **2,167 ns/op (0 B/op, 0 allocs/op)**; `Batch10kParallel` **1.329 ms/10k**.
* **Multi-Trial Speedup (`k=5` trials, 100k mixed jobs):** Uncompiled 1T `204,438/s` → Compiled 1T `2,420,592/s` → Compiled 16T **`13,915,463 ± 2,270,572/s`** (**5.75×** vs Compiled-1T, **68.1×** vs Uncompiled); 100k stress pass `8.69M/s` (`11.51 ms`, `p50=1,029 ns`, `p99=4,890 ns`).
* **Elasticity Fit Validation (`n=9` bids):** Logistic $R^2 = 0.999999$, `MAPE = 0.042%`, `LOOCV RMSE = 2.36M`, slope $0.8473$ (95% CI `[0.8465, 0.8480]`).

## 7. Trade-Off Analysis & Scalability Limits
* **Trade-off:** Precompiling cashflows into `float64` slices trades ~2 KB/bond for `0 allocs/op` evaluation, keeping 128-bit `Fixed` for cashflows and clean/dirty parity.
* **10× Scale Bottlenecks & Remediation:** At `10M+` distinct bonds, L3 cache misses on per-bond slices and schedule GC pressure dominate. Remediation: Structure-of-Arrays (SoA) arena slabs with SIMD (`AVX2`/`NEON`) kernels and pooled schedule arenas.

## 8. AI Assistance Audit Log 
* **AI Utilities:** Antigravity (Gemini 4 Hydrogen).
* **Diagnosed Flaws & Fixes:** Initial `PriceFromYield` rounded `dirtyDec` to 8 decimals while `SolveYTMFromDirty` used an absolute floor `1e-11 * max(1, target)`, quantizing a 30Y zero-coupon bond at `80%` yield (`P ≈ 6.5e-6`) into a `2.05e-5` YTM error caught by edge tests; retaining full `10^-12` precision and relative tolerance fixed it. Auditing zero-coupon `ACT/ACT_ICMA` and long front stubs also uncovered an anchoring defect, fixed via Rule 251 segmentation and `ACT/ACT_ISDA` fallback.
