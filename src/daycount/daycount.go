package daycount

import (
	"fmt"
	"strings"

	"yubi-bond-engine/src/calendar"
	"yubi-bond-engine/src/decimal"
)

// Convention identifies a fixed-income day-count convention.
type Convention string

const (
	ACT360     Convention = "ACT/360"
	ACT365F    Convention = "ACT/365F"
	ACTACTISDA Convention = "ACT/ACT_ISDA"
	ACTACTICMA Convention = "ACT/ACT_ICMA"
	Thirty360  Convention = "30/360_US"
	ThirtyE360 Convention = "30E/360"
	ThirtyEISDA Convention = "30E/360_ISDA"
)

// ParseConvention normalizes common day-count string aliases.
func ParseConvention(s string) (Convention, error) {
	norm := strings.ToUpper(strings.TrimSpace(s))
	switch norm {
	case "ACT/360", "ACTUAL/360", "A/360":
		return ACT360, nil
	case "ACT/365", "ACT/365F", "ACTUAL/365", "ACTUAL/365F", "A/365F":
		return ACT365F, nil
	case "ACT/ACT", "ACT/ACT_ISDA", "ACTUAL/ACTUAL", "ACTUAL/ACTUAL_ISDA":
		return ACTACTISDA, nil
	case "ACT/ACT_ICMA", "ACTUAL/ACTUAL_ICMA", "ISMA":
		return ACTACTICMA, nil
	case "30/360", "30/360_US", "30U/360", "BOND_BASIS":
		return Thirty360, nil
	case "30E/360", "EUROBOND":
		return ThirtyE360, nil
	case "30E/360_ISDA":
		return ThirtyEISDA, nil
	default:
		return "", fmt.Errorf("daycount: unsupported convention %q", s)
	}
}

// Context supplies optional reference period metadata needed by ACT/ACT ICMA and 30E/360 ISDA.
type Context struct {
	RefStart   calendar.Date
	RefEnd     calendar.Date
	Frequency  int
	IsMaturity bool
}

func isLastDayOfFeb(y, m, d int) bool {
	return m == 2 && d == calendar.DaysInMonth(y, m)
}

func thirty360Numerator(conv Convention, d1, d2 calendar.Date, isMaturity bool) int64 {
	y1, m1, day1 := d1.YMD()
	y2, m2, day2 := d2.YMD()

	switch conv {
	case Thirty360:
		feb1 := isLastDayOfFeb(y1, m1, day1)
		feb2 := isLastDayOfFeb(y2, m2, day2)
		if feb1 && feb2 {
			day2 = 30
		}
		if feb1 {
			day1 = 30
		}
		if day2 == 31 && (day1 == 30 || day1 == 31) {
			day2 = 30
		}
		if day1 == 31 {
			day1 = 30
		}
	case ThirtyE360:
		if day1 == 31 {
			day1 = 30
		}
		if day2 == 31 {
			day2 = 30
		}
	case ThirtyEISDA:
		if day1 == 31 || isLastDayOfFeb(y1, m1, day1) {
			day1 = 30
		}
		if day2 == 31 || (!isMaturity && isLastDayOfFeb(y2, m2, day2)) {
			day2 = 30
		}
	}
	return int64(360*(y2-y1) + 30*(m2-m1) + (day2 - day1))
}

func actActISDA(d1, d2 calendar.Date) float64 {
	y1, _, _ := d1.YMD()
	y2, _, _ := d2.YMD()
	if y1 == y2 {
		denom := 365.0
		if calendar.IsLeapYear(y1) {
			denom = 366.0
		}
		return float64(d2-d1) / denom
	}

	var total float64
	for y := y1; y <= y2; y++ {
		segStart := calendar.MustDate(y, 1, 1)
		if d1 > segStart {
			segStart = d1
		}
		segEnd := calendar.MustDate(y+1, 1, 1)
		if d2 < segEnd {
			segEnd = d2
		}
		if segEnd > segStart {
			denom := 365.0
			if calendar.IsLeapYear(y) {
				denom = 366.0
			}
			total += float64(segEnd-segStart) / denom
		}
	}
	return total
}

func actActISDAFixed(d1, d2 calendar.Date) decimal.Fixed {
	y1, _, _ := d1.YMD()
	y2, _, _ := d2.YMD()
	if y1 == y2 {
		denom := int64(365)
		if calendar.IsLeapYear(y1) {
			denom = 366
		}
		f, _ := decimal.FromInt64(int64(d2 - d1)).Div(decimal.FromInt64(denom))
		return f
	}
	total := decimal.Zero
	for y := y1; y <= y2; y++ {
		segStart := calendar.MustDate(y, 1, 1)
		if d1 > segStart {
			segStart = d1
		}
		segEnd := calendar.MustDate(y+1, 1, 1)
		if d2 < segEnd {
			segEnd = d2
		}
		if segEnd > segStart {
			denom := int64(365)
			if calendar.IsLeapYear(y) {
				denom = 366
			}
			part, _ := decimal.FromInt64(int64(segEnd - segStart)).Div(decimal.FromInt64(denom))
			total = total.Add(part)
		}
	}
	return total
}

type icmaSegment struct {
	numer int64
	denom int64
}

func icmaSegments(d1, d2, refStart, refEnd calendar.Date, freq int) ([]icmaSegment, error) {
	if freq <= 0 {
		freq = 1
	}
	if refEnd <= refStart {
		refStart, refEnd = d1, d2
	}
	refDays := int64(refEnd - refStart)
	if refDays <= 0 {
		return nil, fmt.Errorf("daycount: invalid ICMA reference period %s..%s", refStart, refEnd)
	}
	if d1 >= refStart && d2 <= refEnd {
		return []icmaSegment{{numer: int64(d2 - d1), denom: int64(freq) * refDays}}, nil
	}
	monthsPerPeriod := 12 / freq
	if monthsPerPeriod <= 0 {
		return []icmaSegment{{numer: int64(d2 - d1), denom: int64(freq) * refDays}}, nil
	}

	var segs []icmaSegment
	if d1 < refStart {
		curEnd := refStart
		eom := refEnd.IsEndOfMonth()
		for curEnd > d1 {
			curStart := curEnd.AddMonths(-monthsPerPeriod, eom)
			segStart := curStart
			if d1 > segStart {
				segStart = d1
			}
			segEnd := curEnd
			if d2 < segEnd {
				segEnd = d2
			}
			if segEnd > segStart {
				segs = append(segs, icmaSegment{numer: int64(segEnd - segStart), denom: int64(freq) * int64(curEnd-curStart)})
			}
			curEnd = curStart
		}
	}
	midStart := refStart
	if d1 > midStart {
		midStart = d1
	}
	midEnd := refEnd
	if d2 < midEnd {
		midEnd = d2
	}
	if midEnd > midStart {
		segs = append(segs, icmaSegment{numer: int64(midEnd - midStart), denom: int64(freq) * refDays})
	}
	if d2 > refEnd {
		curStart := refEnd
		eom := refStart.IsEndOfMonth()
		for curStart < d2 {
			curEnd := curStart.AddMonths(monthsPerPeriod, eom)
			segStart := curStart
			if d1 > segStart {
				segStart = d1
			}
			segEnd := curEnd
			if d2 < segEnd {
				segEnd = d2
			}
			if segEnd > segStart {
				segs = append(segs, icmaSegment{numer: int64(segEnd - segStart), denom: int64(freq) * int64(curEnd-curStart)})
			}
			curStart = curEnd
		}
	}
	return segs, nil
}

// YearFraction computes the year fraction alpha(d1, d2) as a zero-allocation float64.
// Returns 0 if d2 <= d1.
func YearFraction(conv Convention, d1, d2 calendar.Date, ctx Context) (float64, error) {
	if d2 <= d1 {
		if d2 == d1 {
			return 0, nil
		}
		return 0, fmt.Errorf("daycount: end date %s precedes start date %s", d2, d1)
	}
	switch conv {
	case ACT360:
		return float64(d2-d1) / 360.0, nil
	case ACT365F:
		return float64(d2-d1) / 365.0, nil
	case Thirty360, ThirtyE360, ThirtyEISDA:
		return float64(thirty360Numerator(conv, d1, d2, ctx.IsMaturity)) / 360.0, nil
	case ACTACTISDA:
		return actActISDA(d1, d2), nil
	case ACTACTICMA:
		segs, err := icmaSegments(d1, d2, ctx.RefStart, ctx.RefEnd, ctx.Frequency)
		if err != nil {
			return 0, err
		}
		var total float64
		for _, s := range segs {
			total += float64(s.numer) / float64(s.denom)
		}
		return total, nil
	default:
		return 0, fmt.Errorf("daycount: unknown convention %q", conv)
	}
}

// YearFractionFixed computes the exact fixed-point (10^-12) year fraction alpha(d1, d2).
func YearFractionFixed(conv Convention, d1, d2 calendar.Date, ctx Context) (decimal.Fixed, error) {
	if d2 <= d1 {
		if d2 == d1 {
			return decimal.Zero, nil
		}
		return decimal.Zero, fmt.Errorf("daycount: end date %s precedes start date %s", d2, d1)
	}
	switch conv {
	case ACT360:
		return decimal.FromInt64(int64(d2 - d1)).Div(decimal.FromInt64(360))
	case ACT365F:
		return decimal.FromInt64(int64(d2 - d1)).Div(decimal.FromInt64(365))
	case Thirty360, ThirtyE360, ThirtyEISDA:
		num := thirty360Numerator(conv, d1, d2, ctx.IsMaturity)
		return decimal.FromInt64(num).Div(decimal.FromInt64(360))
	case ACTACTISDA:
		return actActISDAFixed(d1, d2), nil
	case ACTACTICMA:
		segs, err := icmaSegments(d1, d2, ctx.RefStart, ctx.RefEnd, ctx.Frequency)
		if err != nil {
			return decimal.Zero, err
		}
		total := decimal.Zero
		for _, s := range segs {
			part, err := decimal.FromInt64(s.numer).Div(decimal.FromInt64(s.denom))
			if err != nil {
				return decimal.Zero, err
			}
			total = total.Add(part)
		}
		return total, nil
	default:
		return decimal.Zero, fmt.Errorf("daycount: unknown convention %q", conv)
	}
}
