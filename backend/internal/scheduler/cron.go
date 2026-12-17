package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron 是标准的 5 段 Cron 表达式：分 时 日 月 周。
type Cron struct {
	minutes uint64
	hours   uint64
	doms    uint64
	months  uint64
	dows    uint64
	domAny  bool
	dowAny  bool
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// ParseCron 解析 5 段 Cron 表达式，支持 *、列表、范围、步长与英文月/周缩写。
func ParseCron(expr string) (*Cron, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("Cron 表达式需要 5 段（分 时 日 月 周）")
	}
	minutes, _, err := parseCronField(fields[0], 0, 59, nil)
	if err != nil {
		return nil, fmt.Errorf("分钟字段无效: %w", err)
	}
	hours, _, err := parseCronField(fields[1], 0, 23, nil)
	if err != nil {
		return nil, fmt.Errorf("小时字段无效: %w", err)
	}
	doms, _, err := parseCronField(fields[2], 1, 31, nil)
	if err != nil {
		return nil, fmt.Errorf("日期字段无效: %w", err)
	}
	months, _, err := parseCronField(fields[3], 1, 12, monthNames)
	if err != nil {
		return nil, fmt.Errorf("月份字段无效: %w", err)
	}
	dows, _, err := parseCronField(fields[4], 0, 7, dowNames)
	if err != nil {
		return nil, fmt.Errorf("星期字段无效: %w", err)
	}
	// 7 也表示周日，映射到 0。
	if dows&(1<<7) != 0 {
		dows |= 1
		dows &^= 1 << 7
	}
	return &Cron{
		minutes: minutes, hours: hours, doms: doms, months: months, dows: dows,
		domAny: strings.TrimSpace(fields[2]) == "*",
		dowAny: strings.TrimSpace(fields[4]) == "*",
	}, nil
}

func parseCronField(raw string, min, max int, names map[string]int) (uint64, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, fmt.Errorf("字段为空")
	}
	var mask uint64
	any := raw == "*"
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, false, fmt.Errorf("存在空项")
		}
		step := 1
		hasStep := false
		if idx := strings.Index(part, "/"); idx >= 0 {
			stepText := strings.TrimSpace(part[idx+1:])
			n, err := strconv.Atoi(stepText)
			if err != nil || n <= 0 {
				return 0, false, fmt.Errorf("步长无效: %s", part)
			}
			step = n
			hasStep = true
			part = strings.TrimSpace(part[:idx])
		}
		start, end := min, max
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			segs := strings.Split(part, "-")
			if len(segs) != 2 {
				return 0, false, fmt.Errorf("范围无效: %s", part)
			}
			a, err := parseCronValue(segs[0], names)
			if err != nil {
				return 0, false, err
			}
			b, err := parseCronValue(segs[1], names)
			if err != nil {
				return 0, false, err
			}
			start, end = a, b
		default:
			v, err := parseCronValue(part, names)
			if err != nil {
				return 0, false, err
			}
			start, end = v, v
			// 标准 Cron 的 “5/15” 表示从 5 开始按步长展开到字段最大值。
			if hasStep {
				end = max
			}
		}
		if start < min || end > max || start > end {
			return 0, false, fmt.Errorf("取值超出范围: %s", part)
		}
		for v := start; v <= end; v += step {
			mask |= 1 << uint(v)
		}
	}
	if mask == 0 {
		return 0, false, fmt.Errorf("没有匹配值")
	}
	return mask, any, nil
}

func parseCronValue(raw string, names map[string]int) (int, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if names != nil {
		if v, ok := names[raw]; ok {
			return v, nil
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("值无效: %s", raw)
	}
	return n, nil
}

// Next 返回 t 之后的下一次触发时间（精确到分钟）。
func (c *Cron) Next(t time.Time) time.Time {
	start := t.Truncate(time.Minute).Add(time.Minute)
	startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	limit := start.AddDate(5, 0, 0)
	for day := startDay; !day.After(limit); day = day.AddDate(0, 0, 1) {
		if c.months&(1<<uint(day.Month())) == 0 {
			continue
		}
		if !c.dayMatches(day) {
			continue
		}
		for hour := 0; hour < 24; hour++ {
			if c.hours&(1<<uint(hour)) == 0 {
				continue
			}
			for minute := 0; minute < 60; minute++ {
				if c.minutes&(1<<uint(minute)) == 0 {
					continue
				}
				cand := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, start.Location())
				if !cand.Before(start) {
					return cand
				}
			}
		}
	}
	return time.Time{}
}

func (c *Cron) dayMatches(day time.Time) bool {
	domOK := c.doms&(1<<uint(day.Day())) != 0
	dowOK := c.dows&(1<<uint(int(day.Weekday()))) != 0
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dowOK
	case c.dowAny:
		return domOK
	default:
		// 与常见 Cron 语义一致：日期和星期都受限时，任一命中即可。
		return domOK || dowOK
	}
}
