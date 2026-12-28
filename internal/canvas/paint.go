// Package canvas paints the desktop control surface. It never handles video,
// input packets, credentials, the filesystem or network connections.
package canvas

import (
	"embed"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"sync"
)

//go:embed fonts/*
var files embed.FS
var initFonts sync.Once
var fonts [3]*opentype.Font

func loadFonts() {
	for i, name := range []string{"Regular", "Bold", "Italic"} {
		b, _ := files.ReadFile("fonts/PT_Serif-Web-" + name + ".ttf")
		f, e := opentype.Parse(b)
		if e != nil {
			panic(e)
		}
		fonts[i] = f
	}
}

type painter struct {
	palette
	img   *image.RGBA
	k     float64
	dark  bool
	faces map[[2]int]font.Face
	hits  []Hit
}

func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
func clamp(v float64) float64 { return min(1, max(0, v)) }
func mix(a, b uint32, t float64) uint32 {
	w := uint32(clamp(t)*256 + 0.5)
	return (((a&0xff00ff)*(256-w)+(b&0xff00ff)*w)>>8)&0xff00ff | (((a&0xff00)*(256-w)+(b&0xff00)*w)>>8)&0xff00
}
func (p *painter) dot(x, y int, c uint32, alpha float64) {
	i := y*p.img.Stride + x*4
	b := p.img.Pix[i : i+4 : i+4]
	if alpha < 1 {
		if b[3] < 255 {
			inv := 1 - alpha
			b[0] = byte(float64(byte(c>>16))*alpha + float64(b[0])*inv + .5)
			b[1] = byte(float64(byte(c>>8))*alpha + float64(b[1])*inv + .5)
			b[2] = byte(float64(byte(c))*alpha + float64(b[2])*inv + .5)
			b[3] = byte(255*alpha + float64(b[3])*inv + .5)
			return
		}
		c = mix(uint32(b[0])<<16|uint32(b[1])<<8|uint32(b[2]), c, alpha)
	}
	b[0], b[1], b[2], b[3] = byte(c>>16), byte(c>>8), byte(c), 255
}
func grain(x, y int) float64 {
	v := uint32(x)*1597334677 ^ uint32(y)*3812015801 ^ 41
	v = (v ^ (v >> 16)) * 2246822519
	return float64((v^(v>>13))&255)/255 - .5
}
func (p *painter) ground() {
	a, b, c, m, x0, y0 := 1., 246., 208., .52, .2, .2
	a = 255
	if p.dark {
		a, b, c, m, x0, y0 = 68, 40, 16, .56, .18, .16
	}
	w, h := p.img.Rect.Dx(), p.img.Rect.Dy()
	for y := 0; y < h; y++ {
		dy := float64(y)/float64(h) - y0
		for x := 0; x < w; x++ {
			dx := float64(x)/float64(w) - x0
			r := min(1, math.Sqrt(dx*dx+dy*dy))
			v := a + (b-a)*r/m
			if r > m {
				v = b + (c-b)*(r-m)/(1-m)
			}
			gray := uint32((v*.88+float64(p.base&255)*.12)*.975 + 3.2 + grain(x, y)*3 + .5)
			p.dot(x, y, gray*0x010101, 1)
		}
	}
}

// Analytic rounded-rect coverage, with an offset Gaussian falloff outside
// the edge. All coordinates, including the shadow, use the same design scale.
func (p *painter) shape(x, y, w, h, r float64, c uint32, opacity float64, glass bool, blur float64) {
	if w <= 0 || h <= 0 {
		return
	}
	s := p.k
	if blur > 0 {
		dx, dy := blur*.667, blur
		if blur == 11 {
			dx, dy = 7, 10
		}
		p.shape(x+dx, y+dy, w, h, r, 0, pick(blur == 3, .17, .15)*opacity, false, -blur)
	}
	r = min(r, w/2, h/2)
	pad := 1 + max(0, -blur*3)
	x1, x2 := max(0, int((x-pad)*s)), min(p.img.Rect.Dx(), int(math.Ceil((x+w+pad)*s)))
	y1, y2 := max(0, int((y-pad)*s)), min(p.img.Rect.Dy(), int(math.Ceil((y+h+pad)*s)))
	for j := y1; j < y2; j++ {
		v := (float64(j)+.5)/s - y
		dy := math.Abs(v-h/2) - h/2 + r
		for i := x1; i < x2; i++ {
			u := (float64(i)+.5)/s - x
			dx := math.Abs(u-w/2) - w/2 + r
			dist := max(dx, dy) - r
			if min(dx, dy) > 0 {
				dist = math.Sqrt(dx*dx+dy*dy) - r
			}
			if blur < 0 {
				if dist > -3*blur {
					continue
				}
				z := max(0, dist/(-blur)+1.2)
				p.dot(i, j, 0, opacity/(1+z*z*z*.55))
				continue
			}
			a := clamp(.5 - dist*s)
			if a == 0 {
				continue
			}
			p.dot(i, j, c, opacity*a)
			if glass {
				t := clamp((.8*u/w + v/h) / 1.64)
				light, mid, end, split, to := .45, .03, .13, .62, uint32(0xbbbbbb)
				if p.dark {
					light, mid, end, split, to = .105, .015, .12, .66, 0
				}
				col, alpha := uint32(0xffffff), light+(mid-light)*t/split
				if t > split {
					z := (t - split) / (1 - split)
					col = mix(col, to, z)
					alpha = mid + (end-mid)*z
				}
				p.dot(i, j, col, alpha*.77*a)
				p.dot(i, j, uint32(128+grain(i, j)*78)*0x10101, .035*a)
			}
		}
	}
}
func (p *painter) box(x, y, w, h, r float64, c uint32) { p.shape(x, y, w, h, r, c, 1, false, 0) }
func (p *painter) circle(x, y, r float64, c uint32)    { p.box(x-r, y-r, 2*r, 2*r, r, c) }
func (p *painter) glass(x, y, w, h, r float64, c uint32, a float64, shadow bool) {
	p.shape(x, y, w, h, r, c, a, true, pick(shadow, 11., 0.))
}
func (p *painter) line(c uint32, sw float64, points ...float64) {
	s := p.k
	r := sw / 2
	for j := 2; j < len(points); j += 2 {
		x, y, u, v := points[j-2], points[j-1], points[j], points[j+1]
		dx, dy := u-x, v-y
		d := max(.000001, dx*dx+dy*dy)
		for b := max(0, int((min(y, v)-r)*s)-1); b < min(p.img.Rect.Dy(), int((max(y, v)+r)*s)+2); b++ {
			for a := max(0, int((min(x, u)-r)*s)-1); a < min(p.img.Rect.Dx(), int((max(x, u)+r)*s)+2); a++ {
				q, l := (float64(a)+.5)/s-x, (float64(b)+.5)/s-y
				t := clamp((q*dx + l*dy) / d)
				q -= t * dx
				l -= t * dy
				alpha := clamp(.5 + (r-math.Sqrt(q*q+l*l))*s)
				if alpha > 0 {
					p.dot(a, b, c, alpha)
				}
			}
		}
	}
}
func (p *painter) gear() {
	for i := 2; i < len(teeth); i += 6 {
		p.line(p.ink, 1.6, 1034+teeth[i-2], 29+teeth[i-1], 1034+teeth[i+4], 29+teeth[i+5])
	}
	var v []float64
	for i := 0; i <= 24; i++ {
		t := float64(i) * math.Pi / 12
		v = append(v, 1049.5+4.089*math.Cos(t), 44.5+4.089*math.Sin(t))
	}
	p.line(p.ink, 1.6, v...)
}
func (p *painter) text(x, y float64, size int, c uint32, title string, limit float64, align, style int) {
	if title == "" {
		return
	}
	key := [2]int{size, style}
	face := p.faces[key]
	if face == nil {
		face, _ = opentype.NewFace(fonts[style], &opentype.FaceOptions{Size: float64(size) * p.k, DPI: 72, Hinting: font.HintingNone})
		p.faces[key] = face
	}
	title = strings.Map(func(r rune) rune {
		if r < 32 {
			return ' '
		}
		return r
	}, title)
	ru := []rune(title)
	if len(ru) > 128 {
		ru = ru[:128]
		title = string(ru)
	}
	w := font.MeasureString(face, title)
	if limit > 0 && float64(w)/64 > limit*p.k {
		lo, hi := 0, len(ru)
		for lo < hi {
			m := (lo + hi + 1) / 2
			if float64(font.MeasureString(face, string(ru[:m])+"…"))/64 <= limit*p.k {
				lo = m
			} else {
				hi = m - 1
			}
		}
		title = string(ru[:lo]) + "…"
		w = font.MeasureString(face, title)
	}
	d := font.Drawer{Dst: p.img, Src: image.NewUniform(color.RGBA{byte(c >> 16), byte(c >> 8), byte(c), 255}), Face: face, Dot: fixed.Point26_6{X: fixed.Int26_6(x*p.k*64) - w*fixed.Int26_6(align)/2, Y: fixed.Int26_6(y * p.k * 64)}}
	d.DrawString(title)
}
func (p *painter) label(x, y float64, size int, c uint32, title string, limit float64) {
	p.text(x, y, size, c, title, limit, 0, 0)
}
func (p *painter) frame(x, y, w, h, r float64, c uint32) {
	p.box(x, y, w, h, r, c)
}
func (p *painter) finish() {
	for _, face := range p.faces {
		face.Close()
	}
}

var backgrounds struct {
	sync.Mutex
	dark bool
	img  *image.RGBA
}

func (p *painter) background() {
	backgrounds.Lock()
	defer backgrounds.Unlock()
	if backgrounds.img == nil || backgrounds.dark != p.dark || backgrounds.img.Rect != p.img.Rect {
		backgrounds.dark = p.dark
		p.ground()
		backgrounds.img = image.NewRGBA(p.img.Rect)
		copy(backgrounds.img.Pix, p.img.Pix)
	} else {
		draw.Draw(p.img, p.img.Bounds(), backgrounds.img, image.Point{}, draw.Src)
	}
}
