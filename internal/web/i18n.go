package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// The catalogs hold the text of the page, one JSON file for each
// language. en.json is the source: every other catalog has a subset of
// its keys. A key that a catalog does not have shows in English.
//
//go:embed i18n/*.json
var catalogFS embed.FS

// i18nJS is the client part: tr(), applyI18n() and the language switch.
// Both pages load it before their own scripts.
//
//go:embed i18n.js
var i18nJS []byte

// handleI18nJS serves i18n.js. "no-cache" makes the browser check for
// a new build before it uses its copy.
func handleI18nJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(i18nJS)
}

// Language is one language that the page offers.
type Language struct {
	Code string // BCP 47 tag, also the catalog file name
	Name string // the name of the language in that language
	RTL  bool   // the script reads from right to left
}

// languages is the allowlist of catalogs, in the order of the picker.
// TestI18nLanguagesMatchCatalogs checks it against the files in i18n/.
var languages = []Language{
	{Code: "en", Name: "English"},
	{Code: "es", Name: "Español"},
	{Code: "fr", Name: "Français"},
	{Code: "de", Name: "Deutsch"},
	{Code: "pt-BR", Name: "Português (Brasil)"},
	{Code: "it", Name: "Italiano"},
	{Code: "ru", Name: "Русский"},
	{Code: "pl", Name: "Polski"},
	{Code: "hi", Name: "हिन्दी"},
	{Code: "zh-Hans", Name: "简体中文"},
	{Code: "ja", Name: "日本語"},
	{Code: "ko", Name: "한국어"},
	{Code: "ar", Name: "العربية", RTL: true},
}

// langCookie holds the language that the user chose in settings. A
// cookie, not localStorage, because the server reads it to put the
// right catalog in the page.
const langCookie = "pademelon_lang"

// i18nPlaceholder is the empty JSON block in index.html and console.html.
// The server replaces it with the catalogs for the request.
const i18nPlaceholder = `<script id="pd-i18n" type="application/json">{}</script>`

// htmlLangPlaceholder is the lang attribute of the <html> tag. The
// server replaces it with the language and the text direction.
const htmlLangPlaceholder = `<html lang="en"`

// catalogs maps a language code to its parsed catalog. The parse runs
// once at start. A bad catalog stops the program, and the tests find it
// first.
var catalogs = mustLoadCatalogs()

func mustLoadCatalogs() map[string]map[string]string {
	out := make(map[string]map[string]string, len(languages))
	for _, l := range languages {
		raw, err := catalogFS.ReadFile("i18n/" + l.Code + ".json")
		if err != nil {
			panic(fmt.Sprintf("i18n: no catalog for %s: %v", l.Code, err))
		}
		var cat map[string]string
		if err := json.Unmarshal(raw, &cat); err != nil {
			panic(fmt.Sprintf("i18n: bad catalog %s: %v", l.Code, err))
		}
		// Keys that start with "_" are notes for translators, such as
		// "_meta". The page does not need them.
		for k := range cat {
			if strings.HasPrefix(k, "_") {
				delete(cat, k)
			}
		}
		out[l.Code] = cat
	}
	return out
}

// languageByCode finds a language by its exact code, with no case
// difference.
func languageByCode(code string) (Language, bool) {
	for _, l := range languages {
		if strings.EqualFold(l.Code, code) {
			return l, true
		}
	}
	return Language{}, false
}

// matchLanguage finds the best language for one BCP 47 tag. It tries
// the full tag first ("pt-BR"), then a script match for Chinese
// ("zh-CN" and "zh-SG" use Simplified Chinese), then the base language
// ("de-AT" gives "de", "pt-PT" gives "pt-BR").
func matchLanguage(tag string) (Language, bool) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return Language{}, false
	}
	if l, ok := languageByCode(tag); ok {
		return l, true
	}
	base, rest, _ := strings.Cut(tag, "-")
	base = strings.ToLower(base)
	if base == "zh" {
		// Traditional Chinese (zh-TW, zh-HK, zh-Hant) has no catalog.
		// Simplified text is better than English for most of these
		// readers, but a reader of Traditional Chinese can choose.
		rest = strings.ToLower(rest)
		if rest == "" || strings.HasPrefix(rest, "hans") || rest == "cn" || rest == "sg" {
			return languageByCode("zh-Hans")
		}
		return Language{}, false
	}
	for _, l := range languages {
		lb, _, _ := strings.Cut(l.Code, "-")
		if strings.EqualFold(lb, base) {
			return l, true
		}
	}
	return Language{}, false
}

// requestLanguage gives the language for a page request: the cookie
// first, then the Accept-Language header in its order, then English.
// The header order is enough: browsers send the tags with q values that
// fall in the same order.
func requestLanguage(r *http.Request) Language {
	if c, err := r.Cookie(langCookie); err == nil {
		if l, ok := languageByCode(c.Value); ok {
			return l
		}
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(part, ";")
		if l, ok := matchLanguage(tag); ok {
			return l
		}
	}
	return languages[0]
}

// i18nBlock is the JSON that the page reads at start.
type i18nBlock struct {
	Lang      string            `json:"lang"`
	Dir       string            `json:"dir"`
	En        map[string]string `json:"en"`
	Cat       map[string]string `json:"cat"`
	Languages []langOption      `json:"languages"`
}

type langOption struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// localize puts the catalogs for lang into a page. It sets the lang and
// dir attributes of the <html> tag and fills the JSON block. The JSON
// encoder escapes "<", ">" and "&", so the text of a catalog cannot end
// the script element.
func localize(page []byte, lang Language) []byte {
	dir := "ltr"
	if lang.RTL {
		dir = "rtl"
	}
	block := i18nBlock{Lang: lang.Code, Dir: dir, En: catalogs["en"], Cat: map[string]string{}}
	if lang.Code != "en" {
		block.Cat = catalogs[lang.Code]
	}
	for _, l := range languages {
		block.Languages = append(block.Languages, langOption{Code: l.Code, Name: l.Name})
	}
	js, err := json.Marshal(block)
	if err != nil {
		// The block has only strings and slices of strings, so Marshal
		// cannot fail. Send the page in English if it does.
		return page
	}
	page = bytes.Replace(page, []byte(i18nPlaceholder),
		[]byte(`<script id="pd-i18n" type="application/json">`+string(js)+`</script>`), 1)
	return bytes.Replace(page, []byte(htmlLangPlaceholder),
		[]byte(`<html lang="`+lang.Code+`" dir="`+dir+`"`), 1)
}
