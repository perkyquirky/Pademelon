package web

import (
	"regexp"
	"strings"
	"testing"
)

// The tests in this file keep the accessibility fixes of the pages in
// place. They check the static HTML and the CSS. A keyboard and screen
// reader check in a real browser is still necessary; see the plan in the
// pull request.

var (
	dialogTag  = regexp.MustCompile(`<dialog[^>]*>`)
	labelledBy = regexp.MustCompile(`aria-labelledby="([^"]+)"`)
	cssRule    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	noOutline  = regexp.MustCompile(`outline:\s*(none|0)\b`)
	pxFont     = regexp.MustCompile(`font(-size)?:\s*(\d{3}\s+)?\d+(\.\d+)?px`)
)

// styleOf gives the text of the first <style> element of a page.
func styleOf(page string) string {
	a := strings.Index(page, "<style>")
	b := strings.Index(page, "</style>")
	if a < 0 || b < a {
		return ""
	}
	return page[a:b]
}

// TestA11yDialogsHaveNames makes sure that each <dialog> has
// aria-labelledby, and that the element it names exists. A screen reader
// reads the name when the dialog opens.
func TestA11yDialogsHaveNames(t *testing.T) {
	page := string(indexHTML)
	tags := dialogTag.FindAllString(page, -1)
	if len(tags) == 0 {
		t.Fatal("no <dialog> found; did the markup change shape?")
	}
	for _, tag := range tags {
		m := labelledBy.FindStringSubmatch(tag)
		if m == nil {
			t.Errorf("%s has no aria-labelledby", tag)
			continue
		}
		if !strings.Contains(page, `id="`+m[1]+`"`) {
			t.Errorf("%s names id %q, and no element has it", tag, m[1])
		}
	}
}

// TestA11yFocusOutlineStays makes sure that no CSS rule removes the focus
// outline. The only exception is a rule for :focus:not(:focus-visible),
// which is a focus that the code set, not a keyboard focus.
func TestA11yFocusOutlineStays(t *testing.T) {
	for name, page := range pages() {
		for _, m := range cssRule.FindAllStringSubmatch(styleOf(page), -1) {
			if !noOutline.MatchString(m[2]) {
				continue
			}
			if strings.Contains(m[1], ":not(:focus-visible)") {
				continue
			}
			t.Errorf("%s: rule %q removes the focus outline", name, strings.TrimSpace(m[1]))
		}
	}
}

// TestA11yFontSizesScale makes sure that the CSS gives font sizes in rem,
// not px. A size in px does not follow the text size setting of the
// browser.
func TestA11yFontSizesScale(t *testing.T) {
	for name, page := range pages() {
		for _, m := range pxFont.FindAllString(styleOf(page), -1) {
			t.Errorf("%s: %q is in px; use rem", name, m)
		}
	}
}

// TestA11yNoBrokenARIA finds ARIA patterns that promise more than the
// page does: a grid role needs rows and cells, and aria-haspopup promises
// a menu with arrow keys.
func TestA11yNoBrokenARIA(t *testing.T) {
	for name, page := range pages() {
		for _, bad := range []string{`role="grid"`, `aria-haspopup`} {
			if strings.Contains(page, bad) {
				t.Errorf("%s: %s is not allowed; see a11y_test.go", name, bad)
			}
		}
	}
}

// TestA11yPageLandmarks checks the parts of the main page that the
// checklist asks for: a skip link to the VM list, a live region for
// announcements, and one h1.
func TestA11yPageLandmarks(t *testing.T) {
	page := string(indexHTML)
	for _, want := range []string{
		`<a class="skip-link" href="#vms-title"`,
		`id="vms-title"`,
		`id="announce" role="status" aria-live="polite"`,
		`<main`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html has no %s", want)
		}
	}
	if n := strings.Count(page, "<h1"); n != 1 {
		t.Errorf("index.html has %d h1 elements, want 1", n)
	}
}
