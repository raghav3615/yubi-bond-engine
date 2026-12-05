# High-Precision Bond Pricing Engine (Yubi Engineering Challenge — Problem 1)

Deterministic, zero-dependency Go fixed-income valuation, yield/Z-spread root-finding, and issuance demand-elasticity engine engineered for high throughput, exact accounting parity, and full container reproducibility.

## Architectural Execution Flow

```
  Input Term Sheets & Market Curve (JSON / API)
        │
        ▼
  [calendar + daycount] ──► L1-resident holiday bitset (8–11.5 KB) & Howard Hinnant JDN dates
        │                   ACT/360, ACT/365F, ACT/ACT ISDA, ACT/ACT ICMA, 30/360 US, 30E/360, 30E/360 ISDA
        ▼
  [schedule]            ──► Forward/backward stub generation, EOM rules, step-up coupons, amortizations
        │                   128-bit fixed-point cashflows (scale 10^-12, banker's rounding)
        ▼
  [pricer + market]     ──► CompiledBond zero-alloc arrays, Kahan summation, hybrid Newton-Raphson + Brent solver
        │                   Dirty/Clean/Accrued parity, YTM, Z-spread, Macaulay/Mod Duration, Convexity, DV01
        ├──────────────────► [elasticity] Logistic & Isoelastic demand curves, clearing price, max proceeds
        ▼
  [batch]               ──► Static strided lock-free worker pool (p50/p95/p99/p99.9 latency + checksum parity)
```

## Repository Structure

```
.
├── README.md                  # Execution flow and run commands
├── SUBMISSION.md              # Technical write-up (<= 800 words)
├── Dockerfile                 # Reproducible static Linux container build
├── Makefile                   # Convenience targets (run, test, race, bench, docker)
├── go.mod                     # Pinned Go 1.25 toolchain (zero external dependencies)
├── data/
│   └── sample_portfolio.json  # Multi-convention bond portfolio, zero curve, elasticity scenario
├── src/
│   ├── decimal/               # 128-bit signed fixed-point math (scale 10^12, zero heap allocs)
│   ├── calendar/              # Fast JDN dates, EOM stepping, business-day rolling, holiday bitsets
│   ├── daycount/              # 7 fixed-income day-count conventions + ICMA Rule 251 quasi-periods
│   ├── schedule/              # Cashflow generator (stubs, step-ups, sinking-fund amortizations)
│   ├── market/                # Spot zero-coupon YieldCurve & sequential Par-Curve Bootstrapper
│   ├── pricer/                # Deterministic pricer, safeguarded YTM/Z-spread solver, KRD & stress ladder
│   ├── elasticity/            # Price elasticity of demand, clearing price, & proceeds ladder
│   ├── batch/                 # Parallel strided batch pricer & percentile latency telemetry
│   ├── ui/                    # Embedded HTTP/JSON interactive workbench (--serve)
│   └── cmd/bondengine/        # CLI entrypoint
└── tests/
    ├── unit_test.go           # Unit tests + big.Rat & HTTP API checks
    ├── edge_case_test.go      # 1-day maturity, 50Y bond, -3.5%/+80% yields, stubs, amortizations
    ├── invariant_test.go      # 1,500 randomized term-sheet invariants, FD parity, race/determinism
    └── benchmark_test.go      # Go microbenchmarks
```

## One-Command Execution

Run end-to-end sample valuation, demand elasticity clearing analysis, 100k-job parallel stress benchmark, and runtime invariant verification in under 5 seconds:

```bash
go run ./src/cmd/bondengine
```

Or using Docker:

```bash
docker build -t yubi-bond-engine . && docker run --rm yubi-bond-engine
```

Or using Make:

```bash
make run
```

## Additional Commands

* **Full automated test suite:** `go test -v ./tests/...`
* **Concurrency race detector:** `go test -race ./tests/...`
* **Microbenchmarks (`0 allocs/op` verification):** `go test -bench=. -benchmem ./tests/...`
* **JSON output mode:** `go run ./src/cmd/bondengine --json`
* **Interactive Web Workbench UI:** `go run ./src/cmd/bondengine --serve :8080` (open `http://localhost:8080`)
