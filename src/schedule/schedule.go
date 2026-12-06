package schedule

import (
	"fmt"
	"sort"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/daycount"
	"yubi-bond-engine/src/decimal"
)

// StubRule governs how irregular initial or final periods are formed when
// FirstCouponDate / PenultimateCouponDate are not explicitly specified.
type StubRule string

const (
	StubShortFront StubRule = "SHORT_FRONT"
	StubLongFront  StubRule = "LONG_FRONT"
	StubShortBack  StubRule = "SHORT_BACK"
	StubLongBack   StubRule = "LONG_BACK"
)

// RateStep defines a step-up / step-down coupon rate effective from EffectiveDate.
type RateStep struct {
	EffectiveDate calendar.Date
	CouponRate    decimal.Fixed // Annual decimal rate, e.g., 0.085 for 8.5%
}

// AmortizationStep defines a scheduled sinking-fund principal repayment on Date.
type AmortizationStep struct {
	Date   calendar.Date
	Amount decimal.Fixed // Absolute principal amount repaid on this date
}

// BondSpec defines the full term-sheet conventions of a fixed-income security.
type BondSpec struct {
	ID                    string
	FaceValue             decimal.Fixed
	CouponRate            decimal.Fixed // Annual coupon rate (e.g. 0.075 = 7.5%)
	Frequency             int           // 0=ZeroCoupon, 1=Annual, 2=SemiAnnual, 4=Quarterly, 12=Monthly
	IssueDate             calendar.Date
	DatedDate             calendar.Date // Optional; defaults to IssueDate
	MaturityDate          calendar.Date
	FirstCouponDate       calendar.Date // Optional explicit first coupon date (front stub)
	PenultimateCouponDate calendar.Date // Optional explicit penultimate coupon date (back stub)
	DayCount              daycount.Convention
	AccrualConv           calendar.BusinessDayConvention
	PayConv               calendar.BusinessDayConvention
	Calendar              *calendar.Calendar
	EndOfMonth            bool
	Stub                  StubRule
	StepUps               []RateStep
	Amortizations         []AmortizationStep
}

// CashflowPeriod represents one deterministic accrual & payment period.
type CashflowPeriod struct {
	Index           int
	AccrualStart    calendar.Date
	AccrualEnd      calendar.Date
	RefStart        calendar.Date // Quasi-coupon reference start (for ACT/ACT ICMA)
	RefEnd          calendar.Date // Quasi-coupon reference end (for ACT/ACT ICMA)
	PaymentDate     calendar.Date
	YearFraction    decimal.Fixed
	CouponRate      decimal.Fixed
	Notional        decimal.Fixed // Outstanding principal during this accrual period
	CouponAmount    decimal.Fixed
	PrincipalAmount decimal.Fixed
	TotalCashflow   decimal.Fixed
	IsStub          bool
}

// Validate checks structural validity of the bond term sheet.
func (s *BondSpec) Validate() error {
	if s.FaceValue.Cmp(decimal.Zero) <= 0 {
		return fmt.Errorf("schedule: face value must be positive")
	}
	if s.CouponRate.IsNeg() {
		return fmt.Errorf("schedule: coupon rate cannot be negative")
	}
	dated := s.EffectiveDatedDate()
	if s.MaturityDate <= dated {
		return fmt.Errorf("schedule: maturity %s must be after dated date %s", s.MaturityDate, dated)
	}
	switch s.Frequency {
	case 0, 1, 2, 4, 12:
	default:
		return fmt.Errorf("schedule: unsupported coupon frequency %d", s.Frequency)
	}
	if s.FirstCouponDate != 0 && (s.FirstCouponDate <= dated || s.FirstCouponDate > s.MaturityDate) {
		return fmt.Errorf("schedule: first coupon date %s out of range (%s, %s]", s.FirstCouponDate, dated, s.MaturityDate)
	}
	if s.PenultimateCouponDate != 0 && (s.PenultimateCouponDate <= dated || s.PenultimateCouponDate >= s.MaturityDate) {
		return fmt.Errorf("schedule: penultimate coupon date %s out of range (%s, %s)", s.PenultimateCouponDate, dated, s.MaturityDate)
	}
	if s.FirstCouponDate != 0 && s.PenultimateCouponDate != 0 && s.FirstCouponDate > s.PenultimateCouponDate {
		return fmt.Errorf("schedule: first coupon %s after penultimate %s", s.FirstCouponDate, s.PenultimateCouponDate)
	}
	for i, st := range s.StepUps {
		if st.CouponRate.IsNeg() {
			return fmt.Errorf("schedule: step-up %d coupon rate cannot be negative", i)
		}
	}
	totalAmort := decimal.Zero
	for i, am := range s.Amortizations {
		if am.Amount.IsNeg() {
			return fmt.Errorf("schedule: amortization %d amount cannot be negative", i)
		}
		if am.Date <= dated || am.Date > s.MaturityDate {
			return fmt.Errorf("schedule: amortization %d date %s out of range (%s, %s]", i, am.Date, dated, s.MaturityDate)
		}
		totalAmort = totalAmort.Add(am.Amount)
	}
	if totalAmort.Cmp(s.FaceValue) > 0 {
		return fmt.Errorf("schedule: total scheduled amortizations (%s) exceed face value (%s)", totalAmort, s.FaceValue)
	}
	return nil
}

// EffectiveDatedDate returns DatedDate if set, else IssueDate.
func (s *BondSpec) EffectiveDatedDate() calendar.Date {
	if s.DatedDate != 0 {
		return s.DatedDate
	}
	return s.IssueDate
}

type rawBoundary struct {
	unadjStart calendar.Date
	unadjEnd   calendar.Date
	refStart   calendar.Date
	refEnd     calendar.Date
	isStub     bool
}

func buildRawSchedule(s *BondSpec) ([]rawBoundary, error) {
	dated := s.EffectiveDatedDate()
	if s.Frequency == 0 {
		return []rawBoundary{{
			unadjStart: dated,
			unadjEnd:   s.MaturityDate,
			refStart:   dated,
			refEnd:     s.MaturityDate,
			isStub:     false,
		}}, nil
	}

	months := 12 / s.Frequency
	eom := s.EndOfMonth

	// Case 1: Explicit FirstCouponDate and/or PenultimateCouponDate
	if s.FirstCouponDate != 0 || s.PenultimateCouponDate != 0 {
		var boundaries []rawBoundary
		anchorStart := dated
		if s.FirstCouponDate != 0 {
			refStart := s.FirstCouponDate.AddMonths(-months, eom)
			boundaries = append(boundaries, rawBoundary{
				unadjStart: dated,
				unadjEnd:   s.FirstCouponDate,
				refStart:   refStart,
				refEnd:     s.FirstCouponDate,
				isStub:     refStart != dated,
			})
			anchorStart = s.FirstCouponDate
		}

		anchorEnd := s.MaturityDate
		if s.PenultimateCouponDate != 0 {
			anchorEnd = s.PenultimateCouponDate
		}

		// Step forward from anchorStart to anchorEnd
		cur := anchorStart
		for cur < anchorEnd {
			next := cur.AddMonths(months, eom)
			if next > anchorEnd {
				boundaries = append(boundaries, rawBoundary{
					unadjStart: cur,
					unadjEnd:   anchorEnd,
					refStart:   cur,
					refEnd:     next,
					isStub:     true,
				})
				break
			}
			boundaries = append(boundaries, rawBoundary{
				unadjStart: cur,
				unadjEnd:   next,
				refStart:   cur,
				refEnd:     next,
				isStub:     false,
			})
			cur = next
		}

		if s.PenultimateCouponDate != 0 {
			refEnd := s.PenultimateCouponDate.AddMonths(months, eom)
			boundaries = append(boundaries, rawBoundary{
				unadjStart: s.PenultimateCouponDate,
				unadjEnd:   s.MaturityDate,
				refStart:   s.PenultimateCouponDate,
				refEnd:     refEnd,
				isStub:     refEnd != s.MaturityDate,
			})
		}
		return boundaries, nil
	}

	stub := s.Stub
	if stub == "" {
		stub = StubShortFront
	}

	// Forward generation for ShortBack / LongBack
	if stub == StubShortBack || stub == StubLongBack {
		var dates []calendar.Date
		dates = append(dates, dated)
		for i := 1; ; i++ {
			next := dated.AddMonths(i*months, eom)
			if next >= s.MaturityDate {
				if next == s.MaturityDate {
					dates = append(dates, s.MaturityDate)
				} else if stub == StubLongBack && len(dates) >= 2 {
					dates[len(dates)-1] = s.MaturityDate
				} else {
					dates = append(dates, s.MaturityDate)
				}
				break
			}
			dates = append(dates, next)
		}
		out := make([]rawBoundary, 0, len(dates)-1)
		for i := 0; i < len(dates)-1; i++ {
			uStart, uEnd := dates[i], dates[i+1]
			expectedEnd := uStart.AddMonths(months, eom)
			isStub := (i == len(dates)-2) && (uEnd != expectedEnd)
			refEnd := uEnd
			if isStub {
				refEnd = expectedEnd
			}
			out = append(out, rawBoundary{
				unadjStart: uStart,
				unadjEnd:   uEnd,
				refStart:   uStart,
				refEnd:     refEnd,
				isStub:     isStub,
			})
		}
		return out, nil
	}

	// Backward generation (default industry standard for bonds: ShortFront / LongFront)
	var rev []calendar.Date
	rev = append(rev, s.MaturityDate)
	for i := 1; ; i++ {
		prev := s.MaturityDate.AddMonths(-i*months, eom)
		if prev <= dated {
			if prev == dated {
				rev = append(rev, dated)
			} else if stub == StubLongFront && len(rev) >= 2 {
				rev[len(rev)-1] = dated
			} else {
				rev = append(rev, dated)
			}
			break
		}
		rev = append(rev, prev)
	}

	// Reverse into chronological order
	n := len(rev)
	dates := make([]calendar.Date, n)
	for i := 0; i < n; i++ {
		dates[i] = rev[n-1-i]
	}

	out := make([]rawBoundary, 0, n-1)
	for i := 0; i < n-1; i++ {
		uStart, uEnd := dates[i], dates[i+1]
		expectedStart := uEnd.AddMonths(-months, eom)
		isStub := (i == 0) && (uStart != expectedStart)
		refStart := uStart
		if isStub {
			refStart = expectedStart
		}
		out = append(out, rawBoundary{
			unadjStart: uStart,
			unadjEnd:   uEnd,
			refStart:   refStart,
			refEnd:     uEnd,
			isStub:     isStub,
		})
	}
	return out, nil
}

// Generate builds the deterministic cashflow schedule for spec.
func Generate(s *BondSpec) ([]CashflowPeriod, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	raw, err := buildRawSchedule(s)
	if err != nil {
		return nil, err
	}

	cal := s.Calendar
	if cal == nil {
		cal = calendar.Preset("WEEKEND_ONLY")
	}
	accConv := s.AccrualConv
	if accConv == "" {
		accConv = calendar.Unadjusted
	}
	payConv := s.PayConv
	if payConv == "" {
		payConv = calendar.Following
	}

	// Sort optional step-ups and amortizations cleanly without mutating spec slices.
	steps := make([]RateStep, len(s.StepUps))
	copy(steps, s.StepUps)
	sort.Slice(steps, func(i, j int) bool { return steps[i].EffectiveDate < steps[j].EffectiveDate })

	amorts := make([]AmortizationStep, len(s.Amortizations))
	copy(amorts, s.Amortizations)
	sort.Slice(amorts, func(i, j int) bool { return amorts[i].Date < amorts[j].Date })

	outstanding := s.FaceValue
	amortIdx := 0
	periods := make([]CashflowPeriod, len(raw))

	for i, rb := range raw {
		aStart := cal.Adjust(rb.unadjStart, accConv)
		aEnd := cal.Adjust(rb.unadjEnd, accConv)
		if i == 0 && accConv == calendar.Unadjusted {
			aStart = rb.unadjStart
		}
		payDate := cal.Adjust(rb.unadjEnd, payConv)
		isMat := i == len(raw)-1

		// Determine active coupon rate on accrual start date
		rate := s.CouponRate
		for _, st := range steps {
			if st.EffectiveDate <= aStart {
				rate = st.CouponRate
			}
		}

		ctx := daycount.Context{
			RefStart:   rb.refStart,
			RefEnd:     rb.refEnd,
			Frequency:  s.Frequency,
			IsMaturity: isMat,
		}
		alpha, err := daycount.YearFractionFixed(s.DayCount, aStart, aEnd, ctx)
		if err != nil {
			return nil, err
		}

		couponAmt := decimal.Zero
		if s.Frequency > 0 && !rate.IsZero() {
			couponAmt = outstanding.Mul(rate).Mul(alpha).Round(8)
		}

		// Collect scheduled principal amortization falling in (aStart, rb.unadjEnd]
		principalAmt := decimal.Zero
		for amortIdx < len(amorts) && amorts[amortIdx].Date <= rb.unadjEnd {
			amt := amorts[amortIdx].Amount
			if amt.Cmp(outstanding) > 0 {
				amt = outstanding
			}
			if !amt.IsNeg() {
				principalAmt = principalAmt.Add(amt)
				outstanding = outstanding.Sub(amt)
			}
			amortIdx++
		}
		if isMat {
			principalAmt = principalAmt.Add(outstanding)
			outstanding = decimal.Zero
		}

		periods[i] = CashflowPeriod{
			Index:           i,
			AccrualStart:    aStart,
			AccrualEnd:      aEnd,
			RefStart:        rb.refStart,
			RefEnd:          rb.refEnd,
			PaymentDate:     payDate,
			YearFraction:    alpha,
			CouponRate:      rate,
			Notional:        outstanding.Add(principalAmt),
			CouponAmount:    couponAmt,
			PrincipalAmount: principalAmt,
			TotalCashflow:   couponAmt.Add(principalAmt),
			IsStub:          rb.isStub,
		}
	}

	return periods, nil
}
