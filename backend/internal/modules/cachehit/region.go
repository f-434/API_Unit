package cachehit

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

// 不同网关返回 Region 的响应头名称不统一，因此先用头名正则找疑似字段，
// 再用值正则从全部响应头里兜底匹配。两个正则都可以通过高级配置覆盖。
const defaultRegionHeaderRegex = `(?i)(?:^|[-_])(?:region|location|zone|area|geo|colo)(?:$|[-_])`

// 常见云厂商的 Region 写法。这里用 \b 代替 Python 版的负向环视，
// 因为 Go 的 RE2 不支持 lookbehind。
var defaultRegionValuePatterns = []*regexp.Regexp{
	// AWS / 阿里云（含数字可用区）：us-east-1、ap-southeast-2a、us-gov-west-1
	regexp.MustCompile(`(?i)\b(?:us-gov|us-iso[a-z]?|us|eu|ap|cn|ca|sa|me|af|il|mx)-(?:[a-z]{2,12}-)?\d{1,2}[a-z]?\b`),
	// 国内云商常见无数字 Region：cn-hangzhou、ap-shanghai、cn-hongkong
	regexp.MustCompile(`(?i)\b(?:cn|ap|us|eu)-(?:hangzhou|shanghai|beijing|shenzhen|guangzhou|hongkong|chengdu|qingdao|zhangjiakou|huhehaote|wulanchabu|hefei|nanjing|fuzhou|guilin|nanning)\b`),
	// GCP：us-central1、asia-northeast1、europe-west12
	regexp.MustCompile(`(?i)\b(?:us|europe|asia|australia|southamerica|northamerica|africa|me)-(?:[a-z]{2,12}-)?[a-z]{2,12}\d{1,2}\b`),
	// 可读格式：East US 2、Southeast Asia、Sweden Central、Japan East
	regexp.MustCompile(`(?i)\b(?:(?:east|west|north|south|central|southeast|northeast|southwest|northwest)[ _-]*(?:us|usa|eu|europe|asia|india|uk|japan|korea|australia|canada|brazil|china|france|germany|switzerland|uae|qatar|norway|sweden|poland|italy|spain|mexico|southafrica|south[ _]africa)[ _-]*\d?|(?:sweden|norway|japan|korea|brazil|canada|australia|india|france|germany|switzerland|italy|spain|poland|israel|uae|qatar)[ _-]+(?:central|east|west|north|south))\b`),
	// Azure 紧凑格式：eastus2、westeurope、japaneast、southeastasia
	regexp.MustCompile(`(?i)\b(?:east|west|north|south|central|southeast|northeast|southwest|northwest)(?:us\d?|usa|europe|asia|india|uk|japan|korea|australia|canada|brazil|china|france|germany|switzerland|uae|qatar|norway|sweden|poland|italy|spain|mexico|southafrica)\b`),
	regexp.MustCompile(`(?i)\b(?:sweden|norway|japan|korea|brazil|canada|australia|india|france|germany|switzerland|italy|spain|poland|israel|uae|qatar)(?:central|east|west|north|south)\b`),
	// 纯短码，仅当整个头的值就是短码时才判定：US、EU、HKG、SIN
	regexp.MustCompile(`(?i)^\s*(?:US|EU|AP|CN|HK|SG|JP|KR|TW|AU|IN|BR|DE|FR|UK|CA|ZA|ME|AE|HKG|SIN|NRT|FRA|LHR|IAD|SJC)\d?\s*$`),
	// Cloudflare cf-ray 尾部机场码：8a1b2c3d4e5f-HKG -> HKG
	regexp.MustCompile(`^[0-9a-f]{8,}-([A-Z]{3})$`),
}

type RegionExtractor struct {
	headerRe *regexp.Regexp
	valueRes []*regexp.Regexp
}

func NewRegionExtractor(headerRegex, valueRegex string) (*RegionExtractor, error) {
	if strings.TrimSpace(headerRegex) == "" {
		headerRegex = defaultRegionHeaderRegex
	}
	// http.Header 的键会被规范化为 X-Region 形式；用户填写 x-region 时也应命中。
	headerRe, err := regexp.Compile("(?i)(?:" + headerRegex + ")")
	if err != nil {
		return nil, fmt.Errorf("Region 头名正则无效: %w", err)
	}

	valueRes := defaultRegionValuePatterns
	if strings.TrimSpace(valueRegex) != "" {
		valueRes = nil
		for _, line := range strings.Split(valueRegex, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			re, err := regexp.Compile(line)
			if err != nil {
				return nil, fmt.Errorf("Region 值正则无效: %w", err)
			}
			valueRes = append(valueRes, re)
		}
	}
	if len(valueRes) == 0 {
		return nil, fmt.Errorf("Region 值正则为空")
	}
	return &RegionExtractor{headerRe: headerRe, valueRes: valueRes}, nil
}

type headerValue struct {
	name  string
	value string
}

// Extract 返回 (region, 来源响应头名)；未识别时返回 ("-", "")。
func (r *RegionExtractor) Extract(headers http.Header) (string, string) {
	items := make([]headerValue, 0, len(headers))
	for name, values := range headers {
		for _, value := range values {
			items = append(items, headerValue{name: name, value: value})
		}
	}
	// 同优先级的头按名称和值排序，保证同一组响应头的 Region 结果可复现。
	sort.SliceStable(items, func(i, j int) bool {
		pi, pj := headerPriority(items[i].name), headerPriority(items[j].name)
		if pi != pj {
			return pi < pj
		}
		if items[i].name != items[j].name {
			return items[i].name < items[j].name
		}
		return items[i].value < items[j].value
	})

	for _, item := range items {
		if !r.headerRe.MatchString(item.name) {
			continue
		}
		candidate := cleanRegionValue(item.value)
		if candidate == "" || !plausibleRegionValue(candidate) {
			continue
		}
		if matched := r.matchValue(candidate); matched != "" {
			return matched, item.name
		}
		// 只有头名明确包含 region/location 时才接受未匹配内置规则的值，
		// 避免 X-Cache-Zone: HIT、Content-Location: /assets/app.js 之类误判。
		if strongRegionHeader(item.name) {
			return candidate, item.name
		}
	}
	for _, item := range items {
		if !plausibleRegionValue(item.value) {
			continue
		}
		if matched := r.matchValue(item.value); matched != "" {
			return matched, item.name
		}
	}
	return "-", ""
}

func strongRegionHeader(name string) bool {
	lowered := strings.ToLower(name)
	return strings.Contains(lowered, "region") || strings.Contains(lowered, "location")
}

func plausibleRegionValue(value string) bool {
	if value == "" || len(value) > 32 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == ' ', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func headerPriority(name string) int {
	lowered := strings.ToLower(name)
	if strings.Contains(lowered, "region") {
		return 0
	}
	if strings.Contains(lowered, "location") {
		return 1
	}
	return 2
}

func (r *RegionExtractor) matchValue(value string) string {
	for _, re := range r.valueRes {
		m := re.FindStringSubmatch(value)
		if len(m) == 0 {
			continue
		}
		if len(m) > 1 && m[1] != "" {
			return strings.TrimSpace(m[1])
		}
		return strings.TrimSpace(m[0])
	}
	return ""
}

func cleanRegionValue(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	value = strings.Trim(value, " \t;,.")
	if value == "" || len(value) > 48 {
		return ""
	}
	if strings.Contains(value, "://") || strings.ContainsAny(value, "{}<>") {
		return ""
	}
	return value
}
