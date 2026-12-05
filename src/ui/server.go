package ui

import (
	"encoding/json"
	"fmt"
	"net/http"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
	"yubi-bond-engine/src/elasticity"
	"yubi-bond-engine/src/pricer"
	"yubi-bond-engine/src/schedule"
)

type priceRequest struct {
	ID         string  `json:"id"`
	FaceValue  string  `json:"face_value"`
	CouponRate string  `json:"coupon_rate"`
	Frequency  int     `json:"frequency"`
	IssueDate  string  `json:"issue_date"`
	Maturity   string  `json:"maturity_date"`
	Settlement string  `json:"settlement_date"`
	DayCount   string  `json:"day_count"`
	Yield      float64 `json:"yield"`
	EndOfMonth bool    `json:"end_of_month"`
}

type elasticityRequest struct {
	Price      priceRequest            `json:"bond"`
	Demand     elasticity.DemandParams `json:"demand"`
	MinClean   float64                 `json:"min_clean_pct"`
	MaxClean   float64                 `json:"max_clean_pct"`
	Steps      int                     `json:"steps"`
}

// NewHandler creates the HTTP mux for the interactive Bond Pricing & Elasticity Workbench.
func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(indexHTML))
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "engine": "yubi-bond-engine"})
	})
	mux.HandleFunc("/api/price", handlePrice)
	mux.HandleFunc("/api/elasticity", handleElasticity)
	return mux
}

func compileFromRequest(req priceRequest) (*pricer.CompiledBond, []schedule.CashflowPeriod, error) {
	face, err := decimal.FromString(req.FaceValue)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid face_value: %w", err)
	}
	cpn, err := decimal.FromString(req.CouponRate)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid coupon_rate: %w", err)
	}
	iss, err := calendar.ParseDate(req.IssueDate)
	if err != nil {
		return nil, nil, err
	}
	mat, err := calendar.ParseDate(req.Maturity)
	if err != nil {
		return nil, nil, err
	}
	settle, err := calendar.ParseDate(req.Settlement)
	if err != nil {
		return nil, nil, err
	}
	dc, err := daycount.ParseConvention(req.DayCount)
	if err != nil {
		return nil, nil, err
	}
	spec := &schedule.BondSpec{
		ID:           req.ID,
		FaceValue:    face,
		CouponRate:   cpn,
		Frequency:    req.Frequency,
		IssueDate:    iss,
		MaturityDate: mat,
		DayCount:     dc,
		AccrualConv:  calendar.Unadjusted,
		PayConv:      calendar.ModifiedFollowing,
		Calendar:     calendar.Preset("IN_MUMBAI"),
		EndOfMonth:   req.EndOfMonth,
		Stub:         schedule.StubShortFront,
	}
	sched, err := schedule.Generate(spec)
	if err != nil {
		return nil, nil, err
	}
	cb, err := pricer.Compile(spec, sched, settle)
	if err != nil {
		return nil, nil, err
	}
	return cb, sched, nil
}

func handlePrice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req priceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cb, sched, err := compileFromRequest(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	val, err := cb.PriceFromYield(req.Yield)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valuation": val,
		"schedule":  sched,
	})
}

func handleElasticity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req elasticityRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cb, _, err := compileFromRequest(req.Price)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	summary, err := elasticity.AnalyzeClearing(cb, &req.Demand, req.MinClean, req.MaxClean, req.Steps)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

const indexHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>Yubi High-Precision Bond Pricing Engine</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background:#0b1020; color:#e5e7eb; margin:0; padding:24px; }
    .wrap { max-width:1080px; margin:0 auto; }
    h1 { font-size:1.5rem; margin-bottom:4px; color:#f9fafb; }
    .sub { color:#9ca3af; font-size:0.9rem; margin-bottom:20px; }
    .grid { display:grid; grid-template-columns: 1fr 1fr; gap:16px; }
    .card { background:#131b31; border:1px solid #243052; border-radius:10px; padding:16px; }
    label { display:block; font-size:0.78rem; color:#9ca3af; margin-top:8px; }
    input, select { width:100%; padding:8px; margin-top:3px; background:#0b1020; color:#f3f4f6; border:1px solid #334155; border-radius:6px; box-sizing:border-box; }
    button { margin-top:14px; padding:10px 16px; background:#2563eb; color:white; border:none; border-radius:6px; cursor:pointer; font-weight:600; }
    button:hover { background:#1d4ed8; }
    pre { background:#0b1020; padding:12px; border-radius:8px; overflow:auto; max-height:420px; font-size:0.82rem; border:1px solid #1e293b; }
  </style>
</head>
<body>
<div class="wrap">
  <h1>High-Precision Bond Pricing &amp; Demand Elasticity Workbench</h1>
  <div class="sub">Deterministic 128-bit Fixed-Point Cashflows + Safeguarded Hybrid YTM Solver</div>
  <div class="grid">
    <div class="card">
      <h3>Term Sheet &amp; Market Yield</h3>
      <label>Bond ID</label><input id="id" value="IN-GSEC-7.18-2033" />
      <label>Face Value</label><input id="face" value="1000" />
      <label>Annual Coupon Rate (decimal)</label><input id="cpn" value="0.0718" />
      <label>Frequency (0, 1, 2, 4, 12)</label><input id="freq" value="2" />
      <label>Issue Date</label><input id="issue" value="2023-08-14" />
      <label>Maturity Date</label><input id="mat" value="2033-08-14" />
      <label>Settlement Date</label><input id="settle" value="2026-06-15" />
      <label>Day Count</label>
      <select id="dc">
        <option>ACT/ACT_ICMA</option><option>30/360_US</option><option>30E/360</option>
        <option>ACT/365F</option><option>ACT/360</option><option>ACT/ACT_ISDA</option>
      </select>
      <label>Yield (decimal)</label><input id="ytm" value="0.0705" />
      <button onclick="runPrice()">Price Bond</button>
    </div>
    <div class="card">
      <h3>Valuation Output</h3>
      <pre id="out">Click "Price Bond" to compute deterministic valuation, accrued interest, and Greeks.</pre>
    </div>
  </div>
</div>
<script>
async function runPrice() {
  const body = {
    id: document.getElementById('id').value,
    face_value: document.getElementById('face').value,
    coupon_rate: document.getElementById('cpn').value,
    frequency: parseInt(document.getElementById('freq').value, 10),
    issue_date: document.getElementById('issue').value,
    maturity_date: document.getElementById('mat').value,
    settlement_date: document.getElementById('settle').value,
    day_count: document.getElementById('dc').value,
    yield: parseFloat(document.getElementById('ytm').value),
    end_of_month: false
  };
  const r = await fetch('/api/price', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  const j = await r.json();
  document.getElementById('out').textContent = JSON.stringify(j, null, 2);
}
</script>
</body>
</html>`
