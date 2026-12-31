package gateway

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronField struct {
	any  bool
	bits uint64 // bit i set if value i matches (max value 59 fits in uint64)
}

func (f cronField) match(v int) bool {
	if v < 0 || v > 63 {
		return false
	}
	return (f.bits & (1 << uint(v))) != 0
}

type cronSpec struct {
	minute cronField
	hour   cronField
	dom    cronField
	month  cronField
	dow    cronField
}

func normalizeCronPreset(expr string) string {
	switch strings.ToLower(strings.TrimSpace(expr)) {
	case "@hourly":
		return "0 * * * *"
	case "@daily", "@midnight":
		return "0 0 * * *"
	case "@weekly":
		return "0 0 * * 0"
	case "@monthly":
		return "0 0 1 * *"
	default:
		return strings.TrimSpace(expr)
	}
}

func parseCronField(raw string, minVal, maxVal int, allowSevenAsZero bool) (cronField, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return cronField{}, fmt.Errorf("Cron 表达式字段不能为空")
	}
	if raw == "*" {
		var bits uint64
		for i := minVal; i <= maxVal; i++ {
			bits |= 1 << uint(i)
		}
		return cronField{any: true, bits: bits}, nil
	}
	var bits uint64
	parts := strings.Split(raw, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return cronField{}, fmt.Errorf("Cron 表达式格式无效")
		}
		step := 1
		rangePart := part
		if strings.Contains(part, "/") {
			stepSplit := strings.Split(part, "/")
			if len(stepSplit) != 2 {
				return cronField{}, fmt.Errorf("Cron 表达式步长格式无效")
			}
			rangePart = strings.TrimSpace(stepSplit[0])
			n, err := strconv.Atoi(strings.TrimSpace(stepSplit[1]))
			if err != nil || n <= 0 {
				return cronField{}, fmt.Errorf("Cron 表达式步长必须是正整数")
			}
			step = n
		}
		var start, end int
		switch {
		case rangePart == "*":
			start, end = minVal, maxVal
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return cronField{}, fmt.Errorf("Cron 表达式范围格式无效")
			}
			a, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			b, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 != nil || err2 != nil {
				return cronField{}, fmt.Errorf("Cron 表达式数值无效")
			}
			if allowSevenAsZero && a == 7 {
				a = 0
			}
			if allowSevenAsZero && b == 7 {
				// 5-7 means Fri, Sat, Sun (5, 6, 0)
				if a >= minVal && a <= maxVal && a <= 6 {
					for i := a; i <= 6; i += step {
						bits |= 1 << uint(i)
					}
					if (7-a)%step == 0 {
						bits |= 1 << 0
					}
					continue
				}
				b = 0
			}
			if a < minVal || a > maxVal || b < minVal || b > maxVal || a > b {
				return cronField{}, fmt.Errorf("Cron 表达式范围超出允许值")
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(rangePart)
			if err != nil {
				return cronField{}, fmt.Errorf("Cron 表达式数值无效")
			}
			if allowSevenAsZero && v == 7 {
				v = 0
			}
			if v < minVal || v > maxVal {
				return cronField{}, fmt.Errorf("Cron 表达式数值超出允许范围")
			}
			start = v
			if strings.Contains(part, "/") {
				end = maxVal
			} else {
				end = v
			}
		}
		for i := start; i <= end; i += step {
			bits |= 1 << uint(i)
		}
	}
	if bits == 0 {
		return cronField{}, fmt.Errorf("Cron 表达式没有可匹配的时间")
	}
	return cronField{any: false, bits: bits}, nil
}

// parseCronSpec parses standard 5-field cron expressions: minute hour dom month dow.
func parseCronSpec(expr string) (*cronSpec, error) {
	normalized := normalizeCronPreset(expr)
	fields := strings.Fields(normalized)
	if len(fields) != 5 {
		return nil, fmt.Errorf("Cron 表达式必须包含 5 段（分 时 日 月 周）")
	}
	minute, err := parseCronField(fields[0], 0, 59, false)
	if err != nil {
		return nil, err
	}
	hour, err := parseCronField(fields[1], 0, 23, false)
	if err != nil {
		return nil, err
	}
	dom, err := parseCronField(fields[2], 1, 31, false)
	if err != nil {
		return nil, err
	}
	month, err := parseCronField(fields[3], 1, 12, false)
	if err != nil {
		return nil, err
	}
	dow, err := parseCronField(fields[4], 0, 6, true)
	if err != nil {
		return nil, err
	}
	return &cronSpec{
		minute: minute,
		hour:   hour,
		dom:    dom,
		month:  month,
		dow:    dow,
	}, nil
}

func (c *cronSpec) matchDay(t time.Time) bool {
	domMatch := c.dom.match(t.Day())
	dowMatch := c.dow.match(int(t.Weekday()))
	if c.dom.any && c.dow.any {
		return true
	}
	if c.dom.any {
		return dowMatch
	}
	if c.dow.any {
		return domMatch
	}
	// Standard cron: when both DOM and DOW are restricted, match either.
	return domMatch || dowMatch
}

// next returns the earliest time strictly after `after` (at minute granularity) matching the spec.
func (c *cronSpec) next(after time.Time) (time.Time, bool) {
	loc := after.Location()
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(4, 0, 0)

	for t.Before(limit) {
		if !c.month.match(int(t.Month())) {
			// Advance to the 1st of the next month at 00:00.
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !c.matchDay(t) {
			// Advance to the next day at 00:00.
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !c.hour.match(t.Hour()) {
			// Advance to the next hour at :00.
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			continue
		}
		if !c.minute.match(t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

func nextCronTime(expr string, after time.Time) (time.Time, error) {
	spec, err := parseCronSpec(expr)
	if err != nil {
		return time.Time{}, err
	}
	next, ok := spec.next(after)
	if !ok {
		return time.Time{}, fmt.Errorf("Cron 表达式在未来 4 年内没有可触发的时间")
	}
	return next, nil
}

func previewCronSchedule(expr string, now time.Time, count int) ([]string, error) {
	if count <= 0 {
		count = 3
	}
	if count > 10 {
		count = 10
	}
	spec, err := parseCronSpec(expr)
	if err != nil {
		return nil, err
	}
	cursor := now.In(time.Local)
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		next, ok := spec.next(cursor)
		if !ok {
			if i == 0 {
				return nil, fmt.Errorf("Cron 表达式在未来 4 年内没有可触发的时间")
			}
			break
		}
		out = append(out, next.UTC().Format(time.RFC3339))
		cursor = next
	}
	return out, nil
}

func batchIntervalDuration(value int, unit string) (time.Duration, error) {
	if value < 1 {
		return 0, fmt.Errorf("重复间隔必须大于等于 1")
	}
	var dur time.Duration
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "minute":
		dur = time.Duration(value) * time.Minute
	case "hour":
		dur = time.Duration(value) * time.Hour
	case "day":
		dur = time.Duration(value) * 24 * time.Hour
	default:
		return 0, fmt.Errorf("重复时间单位必须是 minute、hour 或 day")
	}
	if dur > 365*24*time.Hour {
		return 0, fmt.Errorf("重复间隔不能超过 365 天")
	}
	return dur, nil
}

func computeNextBatchRunAt(job BatchJob, now time.Time) (string, error) {
	if !job.RepeatEnabled || !job.Enabled {
		return "", nil
	}
	switch job.ScheduleKind {
	case "cron":
		next, err := nextCronTime(job.CronExpr, now.In(time.Local))
		if err != nil {
			return "", err
		}
		return next.UTC().Format(time.RFC3339), nil
	default:
		dur, err := batchIntervalDuration(job.IntervalValue, job.IntervalUnit)
		if err != nil {
			return "", err
		}
		return now.UTC().Add(dur).Format(time.RFC3339), nil
	}
}
