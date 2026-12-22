// Command harness2-gif ports scripts/render_readme_typing.py: render
// installation, JobBench setup, and a run in one terminal line as an animated
// GIF.
//
// Deviation from the Python original: Pillow is not available to a stdlib-only
// Go build, so the text is rasterised with a built-in 5x7 bitmap font scaled by
// SCALE instead of a TrueType font. The frame sequence, durations, palette
// quantisation and layout geometry are the same.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"strings"
)

const (
	width  = 640
	height = 64
	scale  = 4
)

var (
	background = color.RGBA{0x23, 0x2d, 0x43, 0xff}
	textColor  = color.RGBA{0xf2, 0xef, 0xfa, 0xff}
	purple     = color.RGBA{0xc6, 0xac, 0xf5, 0xff}
	border     = color.RGBA{0x46, 0x51, 0x6b, 0xff}
	white      = color.RGBA{0xff, 0xff, 0xff, 0xff}
)

var commands = []string{
	"go build -o harness2 ./cmd/harness2",
	"harness2 setup jb",
	"harness2 --bench jb --k 1 --mode parallel",
}

// font5x7 is a minimal 5x7 bitmap font: printable ASCII 32..126.
var font5x7 = map[rune][7]uint8{}

func init() {
	// A compact 5x7 font covering the characters the three commands use plus
	// digits and punctuation.
	glyphs := map[rune][7]uint8{
		' ':  {0, 0, 0, 0, 0, 0, 0},
		'!':  {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
		'\'': {0x04, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00},
		'-':  {0x00, 0x00, 0x00, 0x1f, 0x00, 0x00, 0x00},
		'.':  {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04},
		'[':  {0x0e, 0x08, 0x08, 0x08, 0x08, 0x08, 0x0e},
		']':  {0x0e, 0x02, 0x02, 0x02, 0x02, 0x02, 0x0e},
		'0':  {0x0e, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0e},
		'1':  {0x04, 0x0c, 0x04, 0x04, 0x04, 0x04, 0x0e},
		'2':  {0x0e, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1f},
		'3':  {0x1f, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0e},
		'4':  {0x02, 0x06, 0x0a, 0x12, 0x1f, 0x02, 0x02},
		'5':  {0x1f, 0x10, 0x1e, 0x01, 0x01, 0x11, 0x0e},
		'6':  {0x06, 0x08, 0x10, 0x1e, 0x11, 0x11, 0x0e},
		'7':  {0x1f, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
		'8':  {0x0e, 0x11, 0x11, 0x0e, 0x11, 0x11, 0x0e},
		'9':  {0x0e, 0x11, 0x11, 0x0f, 0x01, 0x02, 0x0c},
		'a':  {0x00, 0x00, 0x0e, 0x01, 0x0f, 0x11, 0x0f},
		'b':  {0x10, 0x10, 0x1e, 0x11, 0x11, 0x11, 0x1e},
		'c':  {0x00, 0x00, 0x0e, 0x10, 0x10, 0x11, 0x0e},
		'd':  {0x01, 0x01, 0x0f, 0x11, 0x11, 0x11, 0x0f},
		'e':  {0x00, 0x00, 0x0e, 0x11, 0x1f, 0x10, 0x0e},
		'f':  {0x06, 0x09, 0x08, 0x1c, 0x08, 0x08, 0x08},
		'g':  {0x00, 0x0f, 0x11, 0x11, 0x0f, 0x01, 0x0e},
		'h':  {0x10, 0x10, 0x1e, 0x11, 0x11, 0x11, 0x11},
		'i':  {0x04, 0x00, 0x0c, 0x04, 0x04, 0x04, 0x0e},
		'j':  {0x02, 0x00, 0x06, 0x02, 0x02, 0x12, 0x0c},
		'k':  {0x10, 0x10, 0x12, 0x14, 0x18, 0x14, 0x12},
		'l':  {0x0c, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0e},
		'm':  {0x00, 0x00, 0x1a, 0x15, 0x15, 0x15, 0x15},
		'n':  {0x00, 0x00, 0x1e, 0x11, 0x11, 0x11, 0x11},
		'o':  {0x00, 0x00, 0x0e, 0x11, 0x11, 0x11, 0x0e},
		'p':  {0x00, 0x1e, 0x11, 0x11, 0x1e, 0x10, 0x10},
		'q':  {0x00, 0x0f, 0x11, 0x11, 0x0f, 0x01, 0x01},
		'r':  {0x00, 0x00, 0x16, 0x19, 0x10, 0x10, 0x10},
		's':  {0x00, 0x00, 0x0f, 0x10, 0x0e, 0x01, 0x1e},
		't':  {0x08, 0x08, 0x1c, 0x08, 0x08, 0x09, 0x06},
		'u':  {0x00, 0x00, 0x11, 0x11, 0x11, 0x13, 0x0d},
		'v':  {0x00, 0x00, 0x11, 0x11, 0x11, 0x0a, 0x04},
		'w':  {0x00, 0x00, 0x11, 0x11, 0x15, 0x15, 0x0a},
		'x':  {0x00, 0x00, 0x11, 0x0a, 0x04, 0x0a, 0x11},
		'y':  {0x00, 0x11, 0x11, 0x11, 0x0f, 0x01, 0x0e},
		'z':  {0x00, 0x00, 0x1f, 0x02, 0x04, 0x08, 0x1f},
		'$':  {0x04, 0x0f, 0x14, 0x0e, 0x05, 0x1e, 0x04},
		'/':  {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
		'=':  {0x00, 0x00, 0x1f, 0x00, 0x1f, 0x00, 0x00},
		'|':  {0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	}
	for r, g := range glyphs {
		font5x7[r] = g
	}
}

func drawText(img *image.RGBA, x, y int, s string, col color.RGBA) int {
	cx := x
	for _, r := range s {
		g, ok := font5x7[r]
		if !ok {
			g = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := g[row]
			for col2 := 0; col2 < 5; col2++ {
				if bits&(1<<(4-col2)) != 0 {
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							px := cx + col2*scale + dx
							py := y + row*scale + dy
							if px >= 0 && px < img.Bounds().Dx() && py >= 0 && py < img.Bounds().Dy() {
								img.SetRGBA(px, py, col)
							}
						}
					}
				}
			}
		}
		cx += 6 * scale
	}
	return cx
}

func textWidth(s string) int { return len([]rune(s)) * 6 * scale }

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x >= 0 && x < img.Bounds().Dx() && y >= 0 && y < img.Bounds().Dy() {
				img.SetRGBA(x, y, col)
			}
		}
	}
}

func fillEllipse(img *image.RGBA, cx, cy, rx, ry int, col color.RGBA) {
	for y := cy - ry; y <= cy+ry; y++ {
		for x := cx - rx; x <= cx+rx; x++ {
			dx := float64(x-cx) / float64(rx)
			dy := float64(y-cy) / float64(ry)
			if dx*dx+dy*dy <= 1 {
				if x >= 0 && x < img.Bounds().Dx() && y >= 0 && y < img.Bounds().Dy() {
					img.SetRGBA(x, y, col)
				}
			}
		}
	}
}

func renderFrame(command string, length int, cursor bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width*scale, height*scale))
	fillRect(img, 0, 0, width*scale, height*scale, white)
	// rounded-ish body: fill inner rect with background and a 1px border
	fillRect(img, scale, scale, (width-1)*scale, (height-1)*scale, background)
	fillRect(img, scale, scale, (width-1)*scale, scale*2, border)
	fillRect(img, scale, (height-2)*scale, (width-1)*scale, (height-1)*scale, border)
	fillRect(img, scale, scale, scale*2, (height-1)*scale, border)
	fillRect(img, (width-2)*scale, scale, (width-1)*scale, (height-1)*scale, border)

	for _, c := range []struct {
		x   int
		col color.RGBA
	}{{21, color.RGBA{0x63, 0x70, 0x8b, 0xff}}, {33, color.RGBA{0x8b, 0x7d, 0xaf, 0xff}}, {45, color.RGBA{0xb3, 0x9a, 0xce, 0xff}}} {
		fillEllipse(img, c.x*scale, 32*scale, 3*scale, 3*scale, c.col)
	}
	fillRect(img, 61*scale, 20*scale, 62*scale, 44*scale, border)

	textX := 102 * scale
	baseline := 39 * scale
	drawText(img, 77*scale, baseline-7*scale, "$", purple)
	visible := command
	if length < len(visible) {
		visible = visible[:length]
	}
	nameLen := len(strings.SplitN(command, " ", 2)[0])
	executable := visible
	if len(executable) > nameLen {
		executable = executable[:nameLen]
	}
	arguments := ""
	if len(visible) > nameLen {
		arguments = visible[nameLen:]
	}
	drawText(img, textX, baseline-7*scale, executable, purple)
	argsX := textX + textWidth(executable)
	drawText(img, argsX, baseline-7*scale, arguments, textColor)
	if cursor {
		right := textX + textWidth(visible) + 3*scale
		fillRect(img, right, 21*scale, right+2*scale, 43*scale, purple)
	}
	return img
}

func main() {
	out := filepath.Join("assets", "harness2-setup.gif")
	for i := 0; i < len(os.Args); i++ {
		if os.Args[i] == "--output" && i+1 < len(os.Args) {
			out = os.Args[i+1]
		}
	}
	// Verify the commands still match the documentation.
	doc := ""
	for _, p := range []string{"README.md", filepath.Join("docs", "BENCHMARKS.md")} {
		if data, err := os.ReadFile(p); err == nil {
			doc += string(data) + "\n"
		}
	}
	for _, c := range commands {
		if !strings.Contains(doc, c) {
			fmt.Fprintf(os.Stderr, "Command no longer matches the setup documentation: %s\n", c)
			os.Exit(1)
		}
	}
	var frames []*image.Paletted
	var durations []int
	// Use a fixed 256-colour palette derived from the colours used.
	pal := make(color.Palette, 0, 8)
	pal = append(pal, background, textColor, purple, border, white)
	add := func(cmd string, length int, dur int, cursor bool) {
		img := renderFrame(cmd, length, cursor)
		p := image.NewPaletted(img.Bounds(), pal)
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				p.Set(x, y, img.At(x, y))
			}
		}
		frames = append(frames, p)
		durations = append(durations, dur)
	}
	for _, cmd := range commands {
		add(cmd, 0, 400, true)
		for l := 1; l <= len(cmd); l++ {
			d := 60
			if cmd[l-1] == ' ' {
				d = 100
			}
			add(cmd, l, d, true)
		}
		for i := 0; i < 3; i++ {
			add(cmd, len(cmd), 450, false)
			add(cmd, len(cmd), 450, true)
		}
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	f, err := os.Create(out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()
	g := &gif.GIF{Image: frames, Delay: durations, LoopCount: 0, Disposal: make([]byte, len(frames))}
	for i := range g.Disposal {
		g.Disposal[i] = gif.DisposalBackground
	}
	if err := gif.EncodeAll(f, g); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	st, _ := os.Stat(out)
	fmt.Printf("Saved %s: %dx%d (display %dx%d), %d frames, %.0f KiB\n", out, width*scale, height*scale, width, height, len(frames), float64(st.Size())/1024)
}
