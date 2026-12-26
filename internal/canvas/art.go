package canvas

import (
	"golang.org/x/image/draw"
	"image"
	"image/color"
)

// The two open corners share a link. Small templates omit the backdrop.
func Mark(size int, template, white bool) *image.RGBA {
	k := max(1, 768/size)
	n := size * k
	p := painter{k: float64(n) / 160, img: image.NewRGBA(image.Rect(0, 0, n, n))}
	a, b := uint32(0xf6f5f2), uint32(0xe4b295)
	if !template {
		p.box(4, 4, 152, 152, 36, 0x242526)
	} else {
		a = pick(white, uint32(0xffffff), uint32(0x171717))
		b = a
	}
	sw := pick(size <= 32, 11., 8.)
	if template {
		p.k *= 1.17
	}
	path := func(c uint32, xy ...float64) {
		if template {
			for i := range xy {
				xy[i] -= 12
			}
		}
		p.line(c, sw, xy...)
	}
	path(a, 55, 96, 39, 96, 35, 95, 31, 92, 29, 87, 29, 50, 31, 45, 36, 42, 41, 42, 90, 42, 95, 44, 98, 48, 98, 53, 98, 61)
	path(b, 105, 64, 122, 64, 127, 66, 131, 71, 131, 110, 129, 114, 124, 118, 71, 118, 66, 116, 63, 112, 63, 99)
	path(a, 59, 86, 80, 65, 84, 64)
	path(b, 76, 96, 80, 95, 101, 74)
	im := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(im, im.Bounds(), p.img, p.img.Bounds(), draw.Src, nil)
	if template && !white {
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				a := im.RGBAAt(x, y).A
				im.SetRGBA(x, y, color.RGBA{0, 0, 0, a})
			}
		}
	}
	return im
}
