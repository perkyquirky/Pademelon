package web

import (
	"encoding/json"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// pluralForms are the CLDR plural categories. A catalog can have
// "key.one", "key.few" and so on for a key that en.json has as
// "key.one" and "key.other".
var pluralForms = []string{"zero", "one", "two", "few", "many", "other"}

func pages() map[string]string {
	return map[string]string{"index.html": string(indexHTML), "console.html": string(consoleHTML)}
}

// TestI18nLanguagesMatchCatalogs makes sure that each language in the
// allowlist has a catalog, and each catalog has a language.
func TestI18nLanguagesMatchCatalogs(t *testing.T) {
	files, err := fs.Glob(catalogFS, "i18n/*.json")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range files {
		code := strings.TrimSuffix(strings.TrimPrefix(f, "i18n/"), ".json")
		have[code] = true
		if _, ok := languageByCode(code); !ok {
			t.Errorf("catalog %s has no entry in languages", f)
		}
	}
	for _, l := range languages {
		if !have[l.Code] {
			t.Errorf("language %s has no catalog", l.Code)
		}
	}
	if languages[0].Code != "en" {
		t.Errorf("the first language must be en, the fallback; got %s", languages[0].Code)
	}
}

var (
	startTag = regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9]*)(\s[^>]*)?>`)
	attrRe   = regexp.MustCompile(`([a-zA-Z][\w-]*)(?:="([^"]*)")?`)
	// trCall matches a literal key. A key that the code builds, such as
	// tr("unit." + name), does not match; its parts are in en.json.
	trCall = regexp.MustCompile(`\btrh?\(\s*"([^"]+)"\s*[,)]`)
	varRe  = regexp.MustCompile(`\{(\w+)\}`)
)

// closeOf finds the end tag that closes the element whose start tag ends
// at pos. It counts nested elements with the same name.
func closeOf(page, tag string, pos int) int {
	depth := 1
	open := regexp.MustCompile(`(?i)<` + tag + `[\s>]`)
	end := "</" + tag + ">"
	for i := pos; i < len(page); {
		e := strings.Index(page[i:], end)
		if e < 0 {
			return -1
		}
		o := open.FindStringIndex(page[i : i+e])
		if o != nil {
			depth++
			i += o[1]
			continue
		}
		depth--
		if depth == 0 {
			return i + e
		}
		i += e + len(end)
	}
	return -1
}

// TestI18nStaticTextMatchesEnglish makes sure that the English text in
// the HTML and the text in en.json are the same. The HTML text shows
// when the page has no catalog. en.json is what the translators see.
func TestI18nStaticTextMatchesEnglish(t *testing.T) {
	en := catalogs["en"]
	for name, page := range pages() {
		for _, m := range startTag.FindAllStringSubmatchIndex(page, -1) {
			tag := page[m[2]:m[3]]
			attrs := map[string]string{}
			if m[4] >= 0 {
				for _, a := range attrRe.FindAllStringSubmatch(page[m[4]:m[5]], -1) {
					attrs[a[1]] = html.UnescapeString(a[2])
				}
			}
			check := func(key, got string) {
				want, ok := en[key]
				if !ok {
					t.Errorf("%s: key %q is not in en.json", name, key)
					return
				}
				if strings.TrimSpace(got) != want {
					t.Errorf("%s: key %q: the HTML has %q, en.json has %q", name, key, strings.TrimSpace(got), want)
				}
			}
			if k, ok := attrs["data-i18n"]; ok {
				rest := page[m[1]:]
				check(k, html.UnescapeString(rest[:strings.Index(rest, "<")]))
			}
			if k, ok := attrs["data-i18n-html"]; ok {
				end := closeOf(page, tag, m[1])
				if end < 0 {
					t.Errorf("%s: key %q: no end tag", name, k)
					continue
				}
				check(k, page[m[1]:end])
			}
			for _, pair := range [][2]string{{"data-i18n-title", "title"}, {"data-i18n-placeholder", "placeholder"},
				{"data-i18n-aria", "aria-label"}, {"data-i18n-label", "label"}} {
				if k, ok := attrs[pair[0]]; ok {
					check(k, attrs[pair[1]])
				}
			}
		}
	}
}

// hasKey tells if cat has key, as a plain key or as a plural key.
func hasKey(cat map[string]string, key string) bool {
	if _, ok := cat[key]; ok {
		return true
	}
	_, ok := cat[key+".other"]
	return ok
}

// keyLike matches a quoted string in the form of a catalog key, for
// example "vm.disk_full". The code can pass a key through a variable or
// a "?:" choice, where trCall does not see it.
var keyLike = regexp.MustCompile(`"([a-z][a-z0-9-]*\.[a-z0-9_]+(?:\.[a-z0-9_]+)*)"`)

// TestI18nKeysUsedExist makes sure that each key in the pages has English
// text: each tr("key"), and each quoted string with the prefix of a
// catalog key, such as "vm." or "common.".
func TestI18nKeysUsedExist(t *testing.T) {
	en := catalogs["en"]
	prefixes := map[string]bool{}
	for k := range en {
		p, _, _ := strings.Cut(k, ".")
		prefixes[p] = true
	}
	for name, page := range pages() {
		for _, m := range trCall.FindAllStringSubmatch(page, -1) {
			if !hasKey(en, m[1]) {
				t.Errorf("%s: tr(%q) has no text in en.json", name, m[1])
			}
		}
		for _, m := range keyLike.FindAllStringSubmatch(page, -1) {
			p, _, _ := strings.Cut(m[1], ".")
			if prefixes[p] && !hasKey(en, m[1]) {
				t.Errorf("%s: key %q has no text in en.json", name, m[1])
			}
		}
	}
}

// baseKey gives the key without a plural suffix, and tells if it had one.
func baseKey(key string) (string, bool) {
	for _, f := range pluralForms {
		if strings.HasSuffix(key, "."+f) {
			return strings.TrimSuffix(key, "."+f), true
		}
	}
	return key, false
}

func vars(s string) string {
	var out []string
	for _, m := range varRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// TestI18nCatalogs checks each translation against en.json:
//   - each key must be in en.json (a plural form needs "key.other" there);
//   - each text must have the same {placeholders} as the English text.
//
// A key that a translation does not have is not an error: the page shows
// the English text. The test logs the count of these keys, so a
// translator can find the gaps with "go test -run I18nCatalogs -v".
func TestI18nCatalogs(t *testing.T) {
	en := catalogs["en"]
	for _, l := range languages[1:] {
		cat := catalogs[l.Code]
		for k, v := range cat {
			ref, ok := en[k]
			if !ok {
				base, plural := baseKey(k)
				ref, ok = en[base+".other"]
				if !plural || !ok {
					t.Errorf("%s: key %q is not in en.json", l.Code, k)
					continue
				}
			}
			if vars(v) != vars(ref) {
				t.Errorf("%s: key %q has placeholders {%s}, en.json has {%s}", l.Code, k, vars(v), vars(ref))
			}
		}
		missing := 0
		for k := range en {
			base, plural := baseKey(k)
			if plural {
				if !hasKey(cat, base) {
					missing++
				}
				continue
			}
			if _, ok := cat[k]; !ok {
				missing++
			}
		}
		t.Logf("%s: %d of %d texts translated, %d missing", l.Code, len(en)-missing, len(en), missing)
	}
}

// TestI18nRequestLanguage checks the choice of language: the cookie
// first, then Accept-Language, then English.
func TestI18nRequestLanguage(t *testing.T) {
	cases := []struct {
		cookie, accept, want string
	}{
		{"", "", "en"},
		{"", "xx-YY", "en"},
		{"nope", "", "en"},
		{"en", "de-DE", "en"},
	}
	for _, l := range languages {
		cases = append(cases, struct{ cookie, accept, want string }{l.Code, "", l.Code})
		cases = append(cases, struct{ cookie, accept, want string }{"", "xx, " + l.Code + ";q=0.8", l.Code})
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: langCookie, Value: c.cookie})
		}
		if c.accept != "" {
			r.Header.Set("Accept-Language", c.accept)
		}
		if got := requestLanguage(r).Code; got != c.want {
			t.Errorf("cookie %q, Accept-Language %q: got %s, want %s", c.cookie, c.accept, got, c.want)
		}
	}
}

// TestI18nLocalize checks that the server fills the JSON block and the
// <html> tag in both pages.
func TestI18nLocalize(t *testing.T) {
	for name, page := range pages() {
		if !strings.Contains(page, i18nPlaceholder) {
			t.Errorf("%s: no i18n placeholder block", name)
		}
		if !strings.Contains(page, htmlLangPlaceholder) {
			t.Errorf("%s: no %s tag", name, htmlLangPlaceholder)
		}
		for _, l := range languages {
			out := string(localize([]byte(page), l))
			if strings.Contains(out, i18nPlaceholder) {
				t.Errorf("%s/%s: the block is still empty", name, l.Code)
			}
			if !strings.Contains(out, `<html lang="`+l.Code+`" dir="`) {
				t.Errorf("%s/%s: the <html> tag has no lang and dir", name, l.Code)
			}
			start := strings.Index(out, `<script id="pd-i18n" type="application/json">`)
			body := out[start+len(`<script id="pd-i18n" type="application/json">`):]
			body = body[:strings.Index(body, "</script>")]
			var b i18nBlock
			if err := json.Unmarshal([]byte(body), &b); err != nil {
				t.Errorf("%s/%s: the block is not JSON: %v", name, l.Code, err)
			}
			if b.Lang != l.Code || len(b.En) == 0 {
				t.Errorf("%s/%s: block lang %q, %d English texts", name, l.Code, b.Lang, len(b.En))
			}
		}
	}
}

// TestI18nServerTextsExist makes sure that each "srv." text in en.json
// is still a message in the Go code. serverText() translates a server
// message only if the text is the same. A changed message in Go makes
// its key useless, and this test finds it.
func TestI18nServerTextsExist(t *testing.T) {
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	all := src.String()
	for k, v := range catalogs["en"] {
		if !strings.HasPrefix(k, "srv.") {
			continue
		}
		quoted := strings.TrimSuffix(strings.TrimPrefix(strconv.Quote(v), `"`), `"`)
		if !strings.Contains(all, `"`+quoted+`"`) {
			t.Errorf("key %q: no Go message %q; update or remove the key", k, v)
		}
	}
}
