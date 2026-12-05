package calendar

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Date represents a calendar date as signed days since 1970-01-01 (Unix epoch day).
// Using a compact 32-bit integer enables O(1) day differences and zero allocations.
type Date int32

const (
	bitsetMinYear = 1900
	bitsetMaxYear = 2150
)

var (
	bitsetStartDate = MustDate(bitsetMinYear, 1, 1)
	bitsetEndDate   = MustDate(bitsetMaxYear, 12, 31)
	bitsetSpanDays  = int(bitsetEndDate - bitsetStartDate + 1)
)

// IsLeapYear reports whether year is a proleptic Gregorian leap year.
func IsLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

// DaysInMonth returns the number of days in the given month (1..12) of year.
func DaysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if IsLeapYear(year) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

// NewDate constructs a validated Date from year, month (1..12), day (1..31).
// Uses Howard Hinnant's exact civil_to_days algorithm.
func NewDate(year, month, day int) (Date, error) {
	if month < 1 || month > 12 {
		return 0, fmt.Errorf("calendar: invalid month %d", month)
	}
	dim := DaysInMonth(year, month)
	if day < 1 || day > dim {
		return 0, fmt.Errorf("calendar: invalid day %d for %04d-%02d", day, year, month)
	}
	y := int64(year)
	m := int64(month)
	d := int64(day)
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	mAdj := m
	if m > 2 {
		mAdj -= 3
	} else {
		mAdj += 9
	}
	doy := (153*mAdj+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	days := era*146097 + doe - 719468
	return Date(days), nil
}

// MustDate constructs a Date or panics on invalid input.
func MustDate(year, month, day int) Date {
	d, err := NewDate(year, month, day)
	if err != nil {
		panic(err)
	}
	return d
}

// ParseDate parses YYYY-MM-DD into a Date.
func ParseDate(s string) (Date, error) {
	parts := strings.Split(strings.TrimSpace(s), "-")
	if len(parts) != 3 {
		return 0, fmt.Errorf("calendar: invalid date %q (expected YYYY-MM-DD)", s)
	}
	y, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	d, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, fmt.Errorf("calendar: invalid date %q", s)
	}
	return NewDate(y, m, d)
}

// YMD decomposes Date into (year, month, day) using Howard Hinnant's civil_from_days.
func (dt Date) YMD() (year, month, day int) {
	z := int64(dt) + 719468
	era := z / 146097
	if z < 0 {
		era = (z - 146096) / 146097
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := doy - (153*mp+2)/5 + 1
	var m int64
	if mp < 10 {
		m = mp + 3
	} else {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return int(y), int(m), int(d)
}

// String formats Date as YYYY-MM-DD.
func (dt Date) String() string {
	y, m, d := dt.YMD()
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

// MarshalJSON serializes Date as "YYYY-MM-DD".
func (dt Date) MarshalJSON() ([]byte, error) {
	return []byte(`"` + dt.String() + `"`), nil
}

// UnmarshalJSON parses "YYYY-MM-DD" into Date.
func (dt *Date) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	parsed, err := ParseDate(s)
	if err != nil {
		return err
	}
	*dt = parsed
	return nil
}

// Weekday returns time.Weekday (Sunday=0 .. Saturday=6). 1970-01-01 was Thursday (4).
func (dt Date) Weekday() time.Weekday {
	w := (int(dt) + 4) % 7
	if w < 0 {
		w += 7
	}
	return time.Weekday(w)
}

// IsEndOfMonth reports whether dt is the last calendar day of its month.
func (dt Date) IsEndOfMonth() bool {
	y, m, d := dt.YMD()
	return d == DaysInMonth(y, m)
}

// EndOfMonth returns the last day of dt's month.
func (dt Date) EndOfMonth() Date {
	y, m, _ := dt.YMD()
	return MustDate(y, m, DaysInMonth(y, m))
}

// AddDays returns dt shifted by n days.
func (dt Date) AddDays(n int) Date {
	return dt + Date(n)
}

// AddMonths shifts dt by n months (positive or negative), preserving end-of-month if requested.
func (dt Date) AddMonths(n int, preserveEOM bool) Date {
	y, m, d := dt.YMD()
	wasEOM := preserveEOM && d == DaysInMonth(y, m)

	totalMonths := y*12 + (m - 1) + n
	newY := totalMonths / 12
	rem := totalMonths % 12
	if rem < 0 {
		rem += 12
		newY--
	}
	newM := rem + 1
	dim := DaysInMonth(newY, newM)
	newD := d
	if wasEOM || newD > dim {
		newD = dim
	}
	return MustDate(newY, newM, newD)
}

// BusinessDayConvention defines how non-business dates roll.
type BusinessDayConvention string

const (
	Unadjusted        BusinessDayConvention = "UNADJUSTED"
	Following         BusinessDayConvention = "FOLLOWING"
	ModifiedFollowing BusinessDayConvention = "MODIFIED_FOLLOWING"
	Preceding         BusinessDayConvention = "PRECEDING"
	ModifiedPreceding BusinessDayConvention = "MODIFIED_PRECEDING"
)

// Calendar provides O(1) L1-cache-resident holiday & weekend lookup via a dense bitset.
type Calendar struct {
	Name        string
	weekendMask uint8 // bit i set if time.Weekday(i) is a weekend
	bitset      []uint64
	extra       []Date // sorted holidays outside [1900, 2150]
}

// NewCalendar builds a Calendar with standard Sat/Sun weekends and the given holiday list.
func NewCalendar(name string, holidays []Date) *Calendar {
	c := &Calendar{
		Name:        name,
		weekendMask: (1 << time.Saturday) | (1 << time.Sunday),
		bitset:      make([]uint64, (bitsetSpanDays+63)/64),
	}
	for _, h := range holidays {
		if h >= bitsetStartDate && h <= bitsetEndDate {
			idx := int(h - bitsetStartDate)
			c.bitset[idx>>6] |= uint64(1) << uint(idx&63)
		} else {
			c.extra = append(c.extra, h)
		}
	}
	if len(c.extra) > 1 {
		sort.Slice(c.extra, func(i, j int) bool { return c.extra[i] < c.extra[j] })
	}
	return c
}

// Preset creates a named standard calendar ("WEEKEND_ONLY", "IN_MUMBAI", "US_NY", "TARGET2").
func Preset(name string) *Calendar {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "", "WEEKEND_ONLY", "NONE":
		return NewCalendar("WEEKEND_ONLY", nil)
	case "IN_MUMBAI", "INDIA", "NSE", "RBI":
		// Fixed recurring Indian market holidays across 2020..2035 (Republic Day, Maharashtra Day, Independence Day, Gandhi Jayanti, Christmas)
		var h []Date
		for y := 2020; y <= 2035; y++ {
			h = append(h,
				MustDate(y, 1, 26),
				MustDate(y, 5, 1),
				MustDate(y, 8, 15),
				MustDate(y, 10, 2),
				MustDate(y, 12, 25),
			)
		}
		return NewCalendar("IN_MUMBAI", h)
	case "US_NY", "SIFMA", "US":
		var h []Date
		for y := 2020; y <= 2035; y++ {
			h = append(h,
				MustDate(y, 1, 1),
				MustDate(y, 7, 4),
				MustDate(y, 11, 11),
				MustDate(y, 12, 25),
			)
		}
		return NewCalendar("US_NY", h)
	case "TARGET2", "EU":
		var h []Date
		for y := 2020; y <= 2035; y++ {
			h = append(h,
				MustDate(y, 1, 1),
				MustDate(y, 5, 1),
				MustDate(y, 12, 25),
				MustDate(y, 12, 26),
			)
		}
		return NewCalendar("TARGET2", h)
	default:
		return NewCalendar(name, nil)
	}
}

// IsWeekend reports whether d falls on a weekend for this calendar.
func (c *Calendar) IsWeekend(d Date) bool {
	if c == nil {
		w := d.Weekday()
		return w == time.Saturday || w == time.Sunday
	}
	return (c.weekendMask & (1 << uint(d.Weekday()))) != 0
}

// IsHoliday reports whether d is an explicit non-weekend holiday.
func (c *Calendar) IsHoliday(d Date) bool {
	if c == nil {
		return false
	}
	if d >= bitsetStartDate && d <= bitsetEndDate {
		idx := int(d - bitsetStartDate)
		return (c.bitset[idx>>6] & (uint64(1) << uint(idx&63))) != 0
	}
	i := sort.Search(len(c.extra), func(i int) bool { return c.extra[i] >= d })
	return i < len(c.extra) && c.extra[i] == d
}

// IsBusinessDay reports whether d is neither a weekend nor a holiday.
func (c *Calendar) IsBusinessDay(d Date) bool {
	return !c.IsWeekend(d) && !c.IsHoliday(d)
}

// Adjust rolls d according to conv.
func (c *Calendar) Adjust(d Date, conv BusinessDayConvention) Date {
	if conv == Unadjusted || conv == "" {
		return d
	}
	switch conv {
	case Following:
		for !c.IsBusinessDay(d) {
			d++
		}
		return d
	case ModifiedFollowing:
		origY, origM, _ := d.YMD()
		cur := d
		for !c.IsBusinessDay(cur) {
			cur++
		}
		newY, newM, _ := cur.YMD()
		if newY != origY || newM != origM {
			cur = d
			for !c.IsBusinessDay(cur) {
				cur--
			}
		}
		return cur
	case Preceding:
		for !c.IsBusinessDay(d) {
			d--
		}
		return d
	case ModifiedPreceding:
		origY, origM, _ := d.YMD()
		cur := d
		for !c.IsBusinessDay(cur) {
			cur--
		}
		newY, newM, _ := cur.YMD()
		if newY != origY || newM != origM {
			cur = d
			for !c.IsBusinessDay(cur) {
				cur++
			}
		}
		return cur
	default:
		return d
	}
}
