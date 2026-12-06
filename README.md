# High-Precision Bond Pricing Engine (Yubi Engineering Challenge — Problem 1)

A pure-Go fixed-income valuation, yield-curve bootstrapping, and issuance demand-elasticity engine with zero external dependencies.

`yubi-bond-engine` models bond term sheets from first principles—combining 128-bit fixed-point cashflow accounting, standard market day-count and stub conventions, safeguarded root-finding, and parallel batch valuation—packaged for deterministic evaluation via CLI or Docker.

---

## Key Capabilities

* **Exact Cashflow & Date Conventions:** Fast `int32` civil-date arithmetic (`1900–2150` L1-resident holiday bitset), EOM preservation, business-day rolling (`Following`, `ModifiedFollowing`, `Preceding`, `ModifiedPreceding`), and 7 day-count conventions (`ACT/360`, `ACT/365F`, `ACT/ACT_ISDA`, `ACT/ACT_ICMA` Rule 251, `30/360_US`, `30E/360`, `30E/360_ISDA`).
* **Complex Term-Sheet Schedules:** Regular coupons, zero-coupon bonds, short/long front and back stubs, explicit first/penultimate coupon dates, step-up coupon schedules, and sinking-fund principal amortizations in 128-bit fixed-point (`10^-12` scale).
* **Curve Bootstrapping, Pricing & Risk:** Sequential par-bond zero-curve stripping (`LOG_LINEAR_DF`, `LINEAR_ZERO`), payment-date curve discounting, safeguarded Newton-Raphson + bisection YTM and Z-spread solvers, analytical Duration/Convexity/DV01, Key-Rate Durations (KRD), and parallel shock stress ladders.
* **Demand Calibration & Elasticity:** Fits `LOGISTIC` and `ISOELASTIC` investor demand curves to empirical bid ticks via OLS and Leave-One-Out Cross-Validation ($R^2$, RMSE, MAPE, 95% CI), solving clearing price, fill ratio, and proceeds-maximizing issuance levels.
* **Zero-Allocation Parallel Batch Engine:** Precompiled contiguous cashflow buffers (`0 B/op`, `0 allocs/op` on yield pricing and YTM solving) executed across a static strided worker pool with multi-trial speedup reporting.

---

## Quick Start

### Run with Docker (Recommended)
Builds the static Linux binary, runs the full test suite inside the builder stage, and executes the sample evaluation end-to-end:

```bash
docker build -t yubi-bond-engine . && docker run --rm yubi-bond-engine
```

### Run Locally with Go
Requires Go `1.25+` (no third-party packages required):

```bash
go run ./src/cmd/bondengine
```

Or via `make`:

```bash
make run
```

---

## CLI Options & Interactive Workbench

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--input <path>` | `data/sample_portfolio.json` | Path to portfolio, curve/par quotes, and elasticity JSON |
| `--bench <n>` | `100000` | Number of valuations in the parallel stress run |
| `--workers <n>` | `runtime.NumCPU()` | Worker goroutines for batch execution |
| `--json` | `false` | Emit structured JSON output instead of formatted tables |
| `--serve <addr>` | `""` | Start local HTTP/HTML workbench (e.g. `--serve :8080`) |

When running `--serve :8080`, open `http://localhost:8080` or query `POST /api/price`, `POST /api/elasticity`, and `GET /api/health`.

---

## Architecture

```
  Term Sheets & Par Quotes (JSON / HTTP)
        │
        ▼
  calendar + daycount ──► Holiday bitsets, business-day roll rules, 7 day-count conventions
        │
        ▼
  schedule            ──► Coupon, stub, step-up & amortization cashflows (128-bit Fixed)
        │
        ├──► market   ──► Sequential par-curve bootstrapper & zero-curve interpolation
        │
        ├──► pricer   ──► CompiledBond arrays, Kahan summation, hybrid YTM/Z-spread, KRD & stress
        │
        ├──► elasticity ─► OLS/LOOCV demand calibration, clearing price & proceeds ladder
        │
        └──► batch    ──► Lock-free strided worker pool & multi-trial speedup telemetry
```

### Package Layout

```
.
├── Dockerfile                 # Multi-stage static Linux build (runs tests during build)
├── Makefile                   # Targets: run, test, race, bench, build, docker
├── go.mod                     # Go 1.25 module (stdlib only)
├── SUBMISSION.md              # Technical engineering report (<= 800 words)
├── data/
│   └── sample_portfolio.json  # Evaluation portfolio, par quotes, and bid observations
├── src/
│   ├── decimal/               # 128-bit signed fixed-point arithmetic (10^-12 precision)
│   ├── calendar/              # Fast JDN dates, EOM stepping, and holiday bitsets
│   ├── daycount/              # Fixed-income day-count conventions
│   ├── schedule/              # Cashflow schedule builder
│   ├── market/                # Yield curves and par-instrument bootstrapping
│   ├── pricer/                # Valuation, YTM/Z-spread solvers, KRD, and stress matrix
│   ├── elasticity/            # Demand curve calibration, clearing solver, and elasticity
│   ├── batch/                 # Parallel valuation engine and speedup benchmark harness
│   ├── ui/                    # Embedded HTTP/HTML workbench
│   └── cmd/bondengine/        # CLI entrypoint
└── tests/
    ├── unit_test.go           # Unit tests, big.Rat parity, bootstrap & calibration checks
    ├── edge_case_test.go      # 1-day maturity, 50Y bonds, -3.5%/+80% yields, stubs, amortizations
    ├── invariant_test.go      # 1,500 randomized term-sheet invariants, KRD sum, -race determinism
    ├── fuzz_test.go           # Native Go fuzz targets for decimal parsing & price-yield bijection
    └── benchmark_test.go      # Go microbenchmarks
```

---

## Testing & Verification

```bash
# Run unit, edge-case, and randomized invariant suites
go test -v ./tests/...

# Verify zero data races and multi-worker determinism
go test -race ./tests/...

# Run native property fuzzing
go test -fuzz=FuzzPriceYieldBijection -fuzztime=5s ./tests

# Run microbenchmarks with allocation tracking
go test -bench=. -benchmem ./tests/...
```
