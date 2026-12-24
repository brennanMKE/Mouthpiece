// Package spoken rewrites text so that a speech model says it the way a
// person would. It covers what the current model was heard to get wrong.
package spoken

import (
	"regexp"
	"strings"
)

var (
	numberRun = regexp.MustCompile(`\d[\d-]*\d`)
	phone     = regexp.MustCompile(`^(0\d{1,2}-\d{3,4}-\d{4}|1[5-9]\d{2}-\d{4}|01\d-?\d{3,4}-?\d{4})$`)
	digits    = strings.NewReplacer("0", "공", "1", "일", "2", "이", "3", "삼", "4", "사",
		"5", "오", "6", "육", "7", "칠", "8", "팔", "9", "구", "-", ", ")
)

// Longer names come first, so that "Apple TV" is not read as "Apple" and "TV".
var names = []struct {
	pattern *regexp.Regexp
	korean  string
}{
	{name(`apple\s?tv`), "애플 티브이"},
	{name(`wi-?fi`), "와이파이"},
	{name(`netflix`), "넷플릭스"},
	{name(`youtube`), "유튜브"},
	{name(`bluetooth`), "블루투스"},
	{name(`iphone`), "아이폰"},
	{name(`ipad`), "아이패드"},
	{name(`android`), "안드로이드"},
	{name(`samsung`), "삼성"},
	{name(`google`), "구글"},
	{name(`apple`), "애플"},
	{name(`hdmi`), "에이치디엠아이"},
	{name(`usb`), "유에스비"},
	{name(`lg`), "엘지"},
	{name(`qr`), "큐알"},
	{name(`tv`), "티브이"},
}

func name(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + pattern + `\b`)
}

// Text returns text ready to be spoken in language, an ISO 639-1 code.
func Text(text, language string) string {
	text = technical(text, language)
	if language != "ko" {
		return text
	}
	text = numberRun.ReplaceAllStringFunc(text, func(run string) string {
		if !phone.MatchString(run) {
			return run
		}
		if len(run) >= 10 && !strings.Contains(run, "-") {
			run = run[:3] + "-" + run[3:len(run)-4] + "-" + run[len(run)-4:]
		}
		return digits.Replace(run)
	})
	for _, n := range names {
		text = n.pattern.ReplaceAllString(text, n.korean)
	}
	return text
}
