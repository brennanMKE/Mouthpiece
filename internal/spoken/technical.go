package spoken

import (
	"regexp"
	"strings"
)

// The rules here are for what coding agents write: file names, addresses,
// commits and options. The model reads the dot in "main.go" as the end of a
// sentence, and guesses at the rest.

var (
	address   = regexp.MustCompile(`\bhttps?://([A-Za-z0-9.-]*[A-Za-z0-9])(?::(\d+))?(/[A-Za-z0-9_~%&=?#/.+-]*[A-Za-z0-9_~%&=#/+-]|/)?`)
	localhost = regexp.MustCompile(`\b(?:localhost|127\.0\.0\.1)(?::(\d+))?\b`)
	fileName  = regexp.MustCompile(`(?:~?/|\b)?(?:[A-Za-z0-9_.@-]+/)*[A-Za-z0-9_.-]*[A-Za-z0-9_-]\.(` + extensionList() + `)\b`)
	commit    = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	option    = regexp.MustCompile(`(^|[\s(\x60"'])--([A-Za-z][A-Za-z0-9-]*)`)
	and       = regexp.MustCompile(`\s+&&\s+`)
	ampersand = regexp.MustCompile(`\s+&\s+`)
	readme    = regexp.MustCompile(`\bREADME\b`)
	orMore    = regexp.MustCompile(`(\d)\+(\s|[.,;:)]|$)`)
	units     = regexp.MustCompile(`(\d)\s?(KB|MB|GB|TB|ms)\b`)
)

// extensions are said after "dot". The Korean is for the Korean voice.
var extensions = []struct{ name, english, korean string }{
	{"css", "C S S", "씨에스에스"},
	{"csv", "C S V", "씨에스브이"},
	{"go", "go", "고"},
	{"html", "H T M L", "에이치티엠엘"},
	{"js", "J S", "제이에스"},
	{"json", "jason", "제이슨"},
	{"log", "log", "로그"},
	{"md", "M D", "엠디"},
	{"mjs", "M J S", "엠제이에스"},
	{"mp3", "M P 3", "엠피쓰리"},
	{"pdf", "P D F", "피디에프"},
	{"plist", "P list", "피리스트"},
	{"png", "P N G", "피엔지"},
	{"py", "P Y", "파이"},
	{"rs", "R S", "알에스"},
	{"sh", "S H", "에스에이치"},
	{"swift", "swift", "스위프트"},
	{"toml", "tommel", "토믈"},
	{"ts", "T S", "티에스"},
	{"tsx", "T S X", "티에스엑스"},
	{"txt", "text", "텍스트"},
	{"wav", "wave", "웨이브"},
	{"yaml", "yammel", "야믈"},
	{"yml", "yammel", "야믈"},
}

func extensionList() string {
	var all []string
	for _, e := range extensions {
		all = append(all, e.name)
	}
	return strings.Join(all, "|")
}

// Words that the English voice was heard to get wrong.
var english = []struct {
	pattern *regexp.Regexp
	spoken  string
}{
	{regexp.MustCompile(`\bmacOS\b`), "mac O S"},
	{regexp.MustCompile(`\biOS\b`), "i O S"},
	{regexp.MustCompile(`\bnpm\b`), "N P M"},
	{regexp.MustCompile(`(?i)\bjson\b`), "jason"},
}

var koreanUnits = map[string]string{"KB": "킬로바이트", "MB": "메가바이트", "GB": "기가바이트", "TB": "테라바이트", "ms": "밀리초"}

type wording struct{ dot, slash, port, localhost, and, readme, more string }

var wordings = map[string]wording{
	"en": {" dot ", " slash ", " port ", "local host", " and ", "read me", " or more"},
	"ar": {" نقطة ", " شرطة مائلة ", " منفذ ", "localhost", " و ", "read me", " أو أكثر"},
	"cs": {" tečka ", " lomítko ", " port ", "localhost", " a ", "read me", " nebo více"},
	"de": {" Punkt ", " Schrägstrich ", " Port ", "localhost", " und ", "read me", " oder höher"},
	"es": {" punto ", " barra ", " puerto ", "localhost", " y ", "read me", " o más"},
	"fa": {" نقطه ", " اسلش ", " پورت ", "لوکال هاست", " و ", "read me", " یا بیشتر"},
	"fr": {" point ", " slash ", " port ", "localhost", " et ", "read me", " ou plus"},
	"hi": {" डॉट ", " स्लैश ", " पोर्ट ", "लोकलहोस्ट", " और ", "read me", " या अधिक"},
	"it": {" punto ", " barra ", " porta ", "localhost", " e ", "read me", " o più"},
	"pt": {" ponto ", " barra ", " porta ", "localhost", " e ", "read me", " ou mais"},
	"ru": {" точка ", " слэш ", " порт ", "localhost", " и ", "read me", " или больше"},
	"uk": {" крапка ", " слеш ", " порт ", "локалхост", " і ", "read me", " або більше"},
	"zh": {" 点 ", " 斜杠 ", " 端口 ", "localhost", " 和 ", "read me", " 或更高"},
	"ko": {" 점 ", " 슬래시 ", " 포트 ", "로컬호스트", " 그리고 ", "리드미", " 이상"},
}

func technical(text, language string) string {
	w, ok := wordings[language]
	if !ok {
		return text
	}
	withPort := func(host, port string) string {
		if port != "" {
			host += w.port + portNumber(port, language)
		}
		return host
	}
	// Of a web address, say where it leads, and not the path.
	text = address.ReplaceAllStringFunc(text, func(found string) string {
		parts := address.FindStringSubmatch(found)
		if localhost.FindString(parts[1]) == parts[1] {
			return withPort(w.localhost, parts[2])
		}
		return withPort(strings.ReplaceAll(parts[1], ".", w.dot), parts[2])
	})
	text = localhost.ReplaceAllStringFunc(text, func(found string) string {
		return withPort(w.localhost, localhost.FindStringSubmatch(found)[1])
	})
	text = fileName.ReplaceAllStringFunc(text, func(found string) string { return w.file(found, language) })
	text = readme.ReplaceAllString(text, w.readme)
	text = commit.ReplaceAllStringFunc(text, func(found string) string {
		if !strings.ContainsAny(found, "0123456789") || !strings.ContainsAny(found, "abcdef") {
			return found // a number or a word
		}
		return strings.ToUpper(strings.Join(strings.Split(found[:7], ""), " "))
	})
	text = option.ReplaceAllStringFunc(text, func(found string) string {
		parts := option.FindStringSubmatch(found)
		return parts[1] + strings.ReplaceAll(parts[2], "-", " ")
	})
	text = and.ReplaceAllString(text, w.and)
	text = ampersand.ReplaceAllString(text, w.and)
	text = orMore.ReplaceAllString(text, "${1}"+w.more+"${2}")
	if language == "ko" {
		return units.ReplaceAllStringFunc(text, func(found string) string {
			parts := units.FindStringSubmatch(found)
			return parts[1] + koreanUnits[parts[2]]
		})
	}
	if language != "en" {
		return text
	}
	for _, e := range english {
		text = e.pattern.ReplaceAllString(text, e.spoken)
	}
	return text
}

// portNumber returns a port as it is said. As one large number, some voices garble it.
func portNumber(port, language string) string {
	switch language {
	case "ko":
		return digits.Replace(port)
	case "ar", "fa", "hi", "ru", "uk":
		if len(port) == 4 && port[0] != '0' && port[2] != '0' {
			return port[:2] + " " + port[2:]
		}
	}
	return port
}

var separators = strings.NewReplacer("_", " ", "-", " ")

func (w wording) file(found, language string) string {
	i := strings.LastIndex(found, ".")
	base, extension := strings.TrimLeft(found[:i], "~/."), found[i+1:]
	for _, e := range extensions {
		if e.name == extension {
			switch {
			case language == "ko":
				extension = e.korean
			case language == "en", strings.Contains(e.english, " "): // letters
				extension = e.english
			}
			break
		}
	}
	base = readme.ReplaceAllString(base, w.readme)
	base = strings.NewReplacer("/", w.slash, ".", w.dot).Replace(separators.Replace(base))
	return strings.TrimSpace(base) + w.dot + extension
}
