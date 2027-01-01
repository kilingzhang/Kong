package textmarks

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron represents a validated 5-field standard cron schedule.
type Cron struct {
	Min     [60]bool
	Hour    [24]bool
	Dom     [32]bool
	Month   [13]bool
	Dow     [7]bool
	DomWild bool
	DowWild bool
	Fields  [5]string
}

var cronMonthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var cronDowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
}

// ParseCron parses a strict 5-field cron expression (min hour dom month dow).
func ParseCron(expr string) (*Cron, bool) {
	s := strings.TrimSpace(expr)
	if len(s) < 9 || len(s) > 64 {
		return nil, false
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return nil, false
	}
	// Require at least one wildcard/step/range so normal 5-number strings don't match.
	hasCronSyntax := false
	for _, f := range fields {
		if strings.ContainsAny(f, "*/-,") {
			hasCronSyntax = true
			break
		}
	}
	if !hasCronSyntax {
		return nil, false
	}
	cs := &Cron{}
	copy(cs.Fields[:], fields)
	if !parseCronField(fields[0], 0, 59, nil, cs.Min[:]) {
		return nil, false
	}
	if !parseCronField(fields[1], 0, 23, nil, cs.Hour[:]) {
		return nil, false
	}
	if !parseCronField(fields[2], 1, 31, nil, cs.Dom[:]) {
		return nil, false
	}
	if !parseCronField(fields[3], 1, 12, cronMonthNames, cs.Month[:]) {
		return nil, false
	}
	var dowTmp [8]bool
	if !parseCronField(fields[4], 0, 7, cronDowNames, dowTmp[:]) {
		return nil, false
	}
	for i := range 7 {
		cs.Dow[i] = dowTmp[i]
	}
	if dowTmp[7] {
		cs.Dow[0] = true
	}
	cs.DomWild = fields[2] == "*"
	cs.DowWild = fields[4] == "*"
	return cs, true
}

func parseCronField(field string, minV, maxV int, names map[string]int, out []bool) bool {
	if field == "" {
		return false
	}
	parts := strings.Split(field, ",")
	for _, p := range parts {
		if p == "" {
			return false
		}
		step := 1
		rangePart := p
		if slash := strings.IndexByte(p, '/'); slash >= 0 {
			if strings.IndexByte(p[slash+1:], '/') >= 0 {
				return false
			}
			st, err := strconv.Atoi(p[slash+1:])
			if err != nil || st <= 0 || st > maxV-minV+1 {
				return false
			}
			step = st
			rangePart = p[:slash]
		}
		var lo, hi int
		if rangePart == "*" {
			lo, hi = minV, maxV
		} else if dash := strings.IndexByte(rangePart, '-'); dash >= 0 {
			if strings.IndexByte(rangePart[dash+1:], '-') >= 0 {
				return false
			}
			var ok1, ok2 bool
			lo, ok1 = parseCronAtom(rangePart[:dash], minV, maxV, names)
			hi, ok2 = parseCronAtom(rangePart[dash+1:], minV, maxV, names)
			if !ok1 || !ok2 || lo > hi {
				return false
			}
		} else {
			var ok bool
			lo, ok = parseCronAtom(rangePart, minV, maxV, names)
			if !ok {
				return false
			}
			if strings.ContainsRune(p, '/') {
				hi = maxV
			} else {
				hi = lo
			}
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	return true
}

func parseCronAtom(s string, minV, maxV int, names map[string]int) (int, bool) {
	if s == "" {
		return 0, false
	}
	if names != nil {
		if v, ok := names[strings.ToUpper(s)]; ok {
			return v, true
		}
	}
	if !isAllDigits(s) {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < minV || v > maxV {
		return 0, false
	}
	return v, true
}

func (cs *Cron) matchesDay(t time.Time) bool {
	if !cs.Month[int(t.Month())] {
		return false
	}
	domOK := cs.Dom[t.Day()]
	dowOK := cs.Dow[int(t.Weekday())]
	if cs.DomWild && cs.DowWild {
		return true
	}
	if cs.DomWild {
		return dowOK
	}
	if cs.DowWild {
		return domOK
	}
	return domOK || dowOK
}

// NextRuns computes up to n upcoming run times strictly after from (in from's location).
func (cs *Cron) NextRuns(from time.Time, n int) []time.Time {
	if cs == nil || n <= 0 {
		return nil
	}
	cur := from.Truncate(time.Minute).Add(time.Minute)
	limit := cur.AddDate(4, 0, 0)
	runs := make([]time.Time, 0, n)
	for len(runs) < n && cur.Before(limit) {
		if !cs.Month[int(cur.Month())] {
			cur = time.Date(cur.Year(), cur.Month()+1, 1, 0, 0, 0, 0, cur.Location())
			continue
		}
		if !cs.matchesDay(cur) {
			cur = time.Date(cur.Year(), cur.Month(), cur.Day()+1, 0, 0, 0, 0, cur.Location())
			continue
		}
		if !cs.Hour[cur.Hour()] {
			cur = time.Date(cur.Year(), cur.Month(), cur.Day(), cur.Hour()+1, 0, 0, 0, cur.Location())
			continue
		}
		if !cs.Min[cur.Minute()] {
			cur = cur.Add(time.Minute)
			continue
		}
		runs = append(runs, cur)
		cur = cur.Add(time.Minute)
	}
	return runs
}

// Describe returns a concise human-readable summary in Chinese (zh=true) or English.
func (cs *Cron) Describe(zh bool) string {
	f := cs.Fields
	minF, hourF, domF, monF, dowF := f[0], f[1], f[2], f[3], f[4]

	if minF == "*" && hourF == "*" && domF == "*" && monF == "*" && dowF == "*" {
		if zh {
			return "每分钟执行"
		}
		return "Every minute"
	}
	if strings.HasPrefix(minF, "*/") && hourF == "*" && domF == "*" && monF == "*" && dowF == "*" {
		n := minF[2:]
		if zh {
			return fmt.Sprintf("每 %s 分钟执行", n)
		}
		return fmt.Sprintf("Every %s minutes", n)
	}
	if isAllDigits(minF) && strings.HasPrefix(hourF, "*/") && domF == "*" && monF == "*" && dowF == "*" {
		m, _ := strconv.Atoi(minF)
		h := hourF[2:]
		if zh {
			if m == 0 {
				return fmt.Sprintf("每 %s 小时整点执行", h)
			}
			return fmt.Sprintf("每 %s 小时的第 %02d 分执行", h, m)
		}
		if m == 0 {
			return fmt.Sprintf("Every %s hours at :00", h)
		}
		return fmt.Sprintf("Every %s hours at :%02d", h, m)
	}
	if isAllDigits(minF) && hourF == "*" && domF == "*" && monF == "*" && dowF == "*" {
		m, _ := strconv.Atoi(minF)
		if zh {
			if m == 0 {
				return "每小时整点执行"
			}
			return fmt.Sprintf("每小时第 %02d 分执行", m)
		}
		if m == 0 {
			return "Every hour on the hour"
		}
		return fmt.Sprintf("Every hour at :%02d", m)
	}
	if isAllDigits(minF) && isAllDigits(hourF) && monF == "*" {
		m, _ := strconv.Atoi(minF)
		h, _ := strconv.Atoi(hourF)
		hm := fmt.Sprintf("%02d:%02d", h, m)
		if domF == "*" && dowF == "*" {
			if zh {
				return "每天 " + hm
			}
			return "Every day at " + hm
		}
		if domF == "*" && (dowF == "1-5" || strings.EqualFold(dowF, "MON-FRI")) {
			if zh {
				return "每个工作日 " + hm
			}
			return "Weekdays (Mon–Fri) at " + hm
		}
		if domF == "*" && (dowF == "0,6" || dowF == "6,0" || strings.EqualFold(dowF, "SAT,SUN")) {
			if zh {
				return "每周末 " + hm
			}
			return "Weekends (Sat–Sun) at " + hm
		}
		if domF == "*" {
			if d, ok := parseCronAtom(dowF, 0, 7, cronDowNames); ok {
				if d == 7 {
					d = 0
				}
				if zh {
					names := [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
					return "每" + names[d] + " " + hm
				}
				names := [...]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
				return "Every " + names[d] + " at " + hm
			}
		}
		if dowF == "*" && isAllDigits(domF) {
			if zh {
				return fmt.Sprintf("每月 %s 日 %s", domF, hm)
			}
			return fmt.Sprintf("Day %s of every month at %s", domF, hm)
		}
	}
	if zh {
		return fmt.Sprintf("分 %s · 时 %s · 日 %s · 月 %s · 周 %s", minF, hourF, domF, monF, dowF)
	}
	return fmt.Sprintf("min %s · hour %s · dom %s · mon %s · dow %s", minF, hourF, domF, monF, dowF)
}
