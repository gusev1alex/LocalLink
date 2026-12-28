package canvas

import (
	"image"
	"math"
)

// DesktopFonts provides private font resources to native Win32 controls.
func DesktopFonts() [][]byte {
	var out [][]byte
	for _, style := range []string{"Regular", "Bold", "Italic"} {
		data, err := files.ReadFile("fonts/PT_Serif-Web-" + style + ".ttf")
		if err == nil && len(data) > 0 {
			out = append(out, data)
		}
	}
	return out
}

// WindowsDIB returns top-down BGRA for StretchDIBits. Callers use Pix only.
func WindowsDIB(state State, width int) (*image.RGBA, []Hit) {
	img, hits := Render(state, width)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
	}
	return img, hits
}

// The hit area starts 12 design units before the actual 435-unit track.
func SliderPercent(x, width int) int {
	return int(math.Round(clamp((float64(x)*460/float64(max(1, width))-12)/435) * 100))
}
