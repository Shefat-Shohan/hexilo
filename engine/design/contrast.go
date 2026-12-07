package design

import (
	"math"
	"regexp"
	"strconv"
)

// Contrast ratio between two #rrggbb colours (WCAG 2).
func Contrast(a, b string) float64 {
	x, ok1 := parseHex(a)
	y, ok2 := parseHex(b)
	if !ok1 || !ok2 {
		return 0
	}
	la, lb := luminance(x), luminance(y)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c [3]float64) float64 {
	ch := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c[0]) + 0.7152*ch(c[1]) + 0.0722*ch(c[2])
}

// FixContrast returns the colour closest to fg, mixed toward black or white
// (keeping its hue), that reaches ratio against bg, with a small margin.
func FixContrast(fg, bg string, ratio float64) (string, bool) {
	f, ok1 := parseHex(fg)
	if _, ok2 := parseHex(bg); !ok1 || !ok2 {
		return "", false
	}
	want := ratio + 0.15
	best, bestT := "", 2.0
	for _, to := range [][3]float64{{0, 0, 0}, {255, 255, 255}} {
		for t := 0.0; t <= 1.0001; t += 0.01 {
			c := [3]float64{f[0] + (to[0]-f[0])*t, f[1] + (to[1]-f[1])*t, f[2] + (to[2]-f[2])*t}
			if h := hex(c); Contrast(h, bg) >= want {
				if t < bestT {
					best, bestT = h, t
				}
				break
			}
		}
	}
	return best, best != ""
}

var axeContrastRe = regexp.MustCompile(`foreground color: (#[0-9a-fA-F]{6}), background color: (#[0-9a-fA-F]{6}).*?Expected contrast ratio of ([0-9.]+):1`)

// ContrastHint reads an axe contrast message and says which colour to use.
func ContrastHint(msg string) string {
	m := axeContrastRe.FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	ratio, err := strconv.ParseFloat(m[3], 64)
	if err != nil {
		return ""
	}
	fix, ok := FixContrast(m[1], m[2], ratio)
	if !ok {
		return ""
	}
	return "use " + fix + " instead of " + m[1] + " on " + m[2] + " (contrast " + strconv.FormatFloat(Contrast(fix, m[2]), 'f', 2, 64) + ")"
}
