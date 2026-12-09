package web

// DefaultTheme is the theme name baked into index.html's <html> tag. The
// server swaps it for the configured default; -theme sets that.
const DefaultTheme = "indigo-night"

// themes is the allowlist of palettes in index.html. It must match the
// THEMES map in the head script of the page and the options of the picker.
// The tests in theme_test.go check all three.
var themes = []string{
	"bento",
	"melon",
	"catppuccin-latte",
	"lotus-garden",
	"ink-wash",
	"cotton-candy-skies",
	"sharp-edge",
	"tropical-punch",
	"indigo-night",
	"violet-dusk",
	"catppuccin-mocha",
	"dracula",
	"cinder-rose",
	"deep-forest-night",
	"shadowed-copper",
}

// ValidTheme reports whether name is a theme embedded in the page.
func ValidTheme(name string) bool {
	for _, t := range themes {
		if t == name {
			return true
		}
	}
	return false
}

// Themes returns the valid theme names.
func Themes() []string {
	out := make([]string, len(themes))
	copy(out, themes)
	return out
}
