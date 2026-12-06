//go:build demogif

// Command demogif records the README demo: it drives a real anant binary through a
// scripted session in a pty, snapshots the emulated screen and renders it to a GIF.
//
//	make demo-gif   # or: go run -tags demogif ./tools/demogif -out docs/demo.gif
//
// Rendering uses Menlo with symbol fallbacks, so it runs on macOS.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/venkag/anant/internal/vt10x"
)

const (
	cols, rows = 118, 30
	fontSize   = 15
	frameEvery = 100 * time.Millisecond
	pad        = 14
)

const demoConfig = `
shell: /bin/sh
groups:
  - name: shop
    terminals:
      - name: shell
      - name: api
        command: ./api.sh
        interactive: false
      - name: web
        command: ./web.sh
        interactive: false
      - name: worker
        command: ./worker.sh
        interactive: false
supervisor:
  enabled: true
  # A stand-in for an AI agent such as claude: it only prints what anant sends.
  command: ./stand-in-agent.sh
`

// Scripts the demo terminals run, so the UI shows tidy commands.
var demoScripts = map[string]string{
	"api.sh": `#!/bin/sh
i=0
while true; do
  i=$((i+1)); printf 'GET /api/orders/%d  200  %dms\n' $i $((i % 7 + 3)); sleep 0.4
done
`,
	"web.sh": `#!/bin/sh
echo "vite dev server running at http://localhost:5173"
while true; do sleep 2; echo "hmr update /src/App.tsx"; done
`,
	"worker.sh": `#!/bin/sh
echo "worker: processing queue 'emails'"
sleep 15
echo 'Traceback (most recent call last):'
echo '  File "worker.py", line 42, in <module>'
echo '    conn = db.connect(DATABASE_URL)'
echo 'ConnectionRefusedError: [Errno 61] could not connect to postgres:5432'
exit 1
`,
	"stand-in-agent.sh": `#!/bin/sh
stty -echo
printf '\033[2J\033[H\033[2m(stand-in for an AI agent such as claude: it prints what anant sends)\033[0m\n\n'
exec cat
`,
}

type recorder struct {
	vt     vt10x.Terminal
	f      *os.File
	mu     sync.Mutex
	frames []snapshot
}

type snapshot struct {
	cells []vt10x.Glyph
	at    time.Time
}

func (r *recorder) capture() {
	r.vt.Lock()
	s := snapshot{cells: make([]vt10x.Glyph, 0, cols*rows), at: time.Now()}
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			s.cells = append(s.cells, r.vt.Cell(x, y))
		}
	}
	r.vt.Unlock()
	r.mu.Lock()
	r.frames = append(r.frames, s)
	r.mu.Unlock()
}

func (r *recorder) screen() string { return r.vt.String() }

func (r *recorder) waitFor(s string, d time.Duration) {
	deadline := time.Now().Add(d)
	for !strings.Contains(r.screen(), s) {
		if time.Now().After(deadline) {
			log.Fatalf("timed out waiting for %q:\n%s", s, r.screen())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// typeText types like a person.
func (r *recorder) typeText(s string) {
	for _, c := range s {
		r.f.Write([]byte(string(c)))
		time.Sleep(70 * time.Millisecond)
	}
}

func (r *recorder) key(s string) { r.f.Write([]byte(s)); time.Sleep(150 * time.Millisecond) }

func (r *recorder) command(cmd string) {
	r.key("\x1f") // ctrl+/
	time.Sleep(300 * time.Millisecond)
	r.typeText(cmd)
	time.Sleep(400 * time.Millisecond)
	r.key("\r")
}

func (r *recorder) wheelUp(n int) {
	for i := 0; i < n; i++ {
		r.key(fmt.Sprintf("\x1b[<64;%d;%d", 70, 12) + "M")
	}
}

func main() {
	out := flag.String("out", "docs/demo.gif", "output GIF")
	flag.Parse()

	// A short, fixed location so the UI shows ~/shop (HOME is pointed at its parent).
	home := "/private/tmp/anant-demo"
	os.RemoveAll(home)
	work := filepath.Join(home, "shop")
	if err := os.MkdirAll(work, 0o755); err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(home)
	for name, body := range demoScripts {
		os.WriteFile(filepath.Join(work, name), []byte(body), 0o755)
	}
	bin := filepath.Join(home, "bin", "anant")
	if b, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		log.Fatalf("build: %v\n%s", err, b)
	}
	cfg := filepath.Join(work, "anant.yaml")
	os.WriteFile(cfg, []byte(demoConfig), 0o644)

	cmd := exec.Command(bin, "-c", cfg)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+filepath.Dir(bin)+":"+os.Getenv("PATH"),
		"ANANT_STATE_DIR="+filepath.Join(home, "state"),
		"TERM=xterm-256color", "COLORTERM=truecolor", "SHELL=/bin/sh", "PS1=$ ")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		log.Fatal(err)
	}
	r := &recorder{vt: vt10x.New(vt10x.WithWriter(f), vt10x.WithSize(cols, rows)), f: f}
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				r.vt.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(frameEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				r.capture()
			}
		}
	}()

	// --- the scripted session ---
	r.waitFor("shop › shell", 10*time.Second)
	time.Sleep(1500 * time.Millisecond)
	r.typeText("echo \"one window, every terminal\"")
	r.key("\r")
	time.Sleep(1200 * time.Millisecond)

	r.command("go api")
	time.Sleep(1800 * time.Millisecond)
	r.wheelUp(5) // scrollback
	time.Sleep(1500 * time.Millisecond)
	r.command("latest")
	time.Sleep(800 * time.Millisecond)

	r.command("go web")
	time.Sleep(1500 * time.Millisecond)

	r.command("go worker")
	r.waitFor("✕ worker", 20*time.Second) // it crashes while we watch
	r.waitFor("to the supervisor", 10*time.Second)
	time.Sleep(2000 * time.Millisecond)

	r.command("go supervisor")
	r.waitFor("[anant] Report", 10*time.Second)
	time.Sleep(5000 * time.Millisecond)

	close(stop)
	f.Write([]byte("\x07q"))
	cmd.Wait()

	if err := render(r.frames, *out); err != nil {
		log.Fatal(err)
	}
}

// ---- rendering ----

var (
	defaultFG = color.RGBA{0xd8, 0xdb, 0xe2, 0xff}
	defaultBG = color.RGBA{0x16, 0x18, 0x22, 0xff}
	ansi16    = []color.RGBA{
		{0x1d, 0x1f, 0x29, 0xff}, {0xf0, 0x71, 0x78, 0xff}, {0x9e, 0xce, 0x6a, 0xff}, {0xe0, 0xaf, 0x68, 0xff},
		{0x7a, 0xa2, 0xf7, 0xff}, {0xbb, 0x9a, 0xf7, 0xff}, {0x7d, 0xcf, 0xff, 0xff}, {0xa9, 0xb1, 0xd6, 0xff},
		{0x56, 0x5f, 0x89, 0xff}, {0xf7, 0x76, 0x8e, 0xff}, {0xb9, 0xf2, 0x7c, 0xff}, {0xff, 0x9e, 0x64, 0xff},
		{0x7d, 0xa6, 0xff, 0xff}, {0xc6, 0xa0, 0xf6, 0xff}, {0xb4, 0xf9, 0xf8, 0xff}, {0xff, 0xff, 0xff, 0xff},
	}
)

func toRGBA(c vt10x.Color, fg bool) color.RGBA {
	switch {
	case c == vt10x.DefaultFG:
		return defaultFG
	case c == vt10x.DefaultBG:
		return defaultBG
	case c == vt10x.DefaultCursor:
		return defaultFG
	case c < 16:
		return ansi16[c]
	case c < 232:
		i := int(c) - 16
		lvl := func(v int) uint8 {
			if v == 0 {
				return 0
			}
			return uint8(55 + v*40)
		}
		return color.RGBA{lvl(i / 36), lvl(i / 6 % 6), lvl(i % 6), 0xff}
	case c < 256:
		g := uint8(8 + (int(c)-232)*10)
		return color.RGBA{g, g, g, 0xff}
	}
	return color.RGBA{uint8(c >> 16), uint8(c >> 8), uint8(c), 0xff}
}

type faces struct{ list []font.Face }

func loadFaces() (*faces, error) {
	var fs faces
	add := func(path string, index int) {
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		var f *opentype.Font
		if strings.HasSuffix(path, ".ttc") {
			coll, err := opentype.ParseCollection(data)
			if err != nil {
				return
			}
			f, err = coll.Font(index)
			if err != nil {
				return
			}
		} else if f, err = opentype.Parse(data); err != nil {
			return
		}
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: fontSize, DPI: 72, Hinting: font.HintingFull})
		if err == nil {
			fs.list = append(fs.list, face)
		}
	}
	add("/System/Library/Fonts/Menlo.ttc", 0)
	add("/System/Library/Fonts/Apple Symbols.ttf", 0)
	add("/System/Library/Fonts/Supplemental/Arial Unicode.ttf", 0)
	if len(fs.list) == 0 {
		return nil, fmt.Errorf("no fonts found (this tool expects macOS fonts)")
	}
	return &fs, nil
}

func (fs *faces) face(r rune) font.Face {
	for _, f := range fs.list {
		if _, ok := f.GlyphAdvance(r); ok {
			return f
		}
	}
	return fs.list[0]
}

func render(frames []snapshot, out string) error {
	fs, err := loadFaces()
	if err != nil {
		return err
	}
	base := fs.list[0]
	adv, _ := base.GlyphAdvance('M')
	cw := adv.Ceil()
	m := base.Metrics()
	ch := (m.Ascent + m.Descent).Ceil() + 2
	w, h := cols*cw+2*pad, rows*ch+2*pad

	// Drop consecutive identical frames, extending the previous frame's delay instead.
	type kept struct {
		s     snapshot
		delay time.Duration
	}
	var ks []kept
	for i, f := range frames {
		if i > 0 && len(ks) > 0 && sameCells(ks[len(ks)-1].s.cells, f.cells) {
			ks[len(ks)-1].delay += frameEvery
			continue
		}
		ks = append(ks, kept{s: f, delay: frameEvery})
	}
	ks[len(ks)-1].delay += 3 * time.Second

	pal := palette(frames)
	anim := &gif.GIF{}
	for _, k := range ks {
		img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		draw.Draw(img, img.Bounds(), &image.Uniform{defaultBG}, image.Point{}, draw.Src)
		for y := 0; y < rows; y++ {
			for x := 0; x < cols; x++ {
				g := k.s.cells[y*cols+x]
				fg, bg := toRGBA(g.FG, true), toRGBA(g.BG, false)
				if g.Mode&1 != 0 && (g.FG == vt10x.DefaultBG || g.BG == vt10x.DefaultFG) {
					// Reverse video of default colours (vt10x swaps the sentinels).
					fg, bg = defaultBG, defaultFG
				}
				px, py := pad+x*cw, pad+y*ch
				if bg != defaultBG {
					draw.Draw(img, image.Rect(px, py, px+cw, py+ch), &image.Uniform{bg}, image.Point{}, draw.Src)
				}
				if g.Char <= ' ' {
					continue
				}
				d := font.Drawer{Dst: img, Src: &image.Uniform{fg}, Face: fs.face(g.Char),
					Dot: fixed.P(px, py+m.Ascent.Ceil()+1)}
				d.DrawString(string(g.Char))
			}
		}
		anim.Image = append(anim.Image, img)
		anim.Delay = append(anim.Delay, int(k.delay/(10*time.Millisecond)))
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		return err
	}
	log.Printf("%s: %d frames, %dx%d, %.1f MB", out, len(anim.Image), w, h, float64(buf.Len())/1e6)
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

func sameCells(a, b []vt10x.Glyph) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// palette collects the colours used, plus anti-aliasing blends between each
// foreground and the default background, capped at 256 entries.
func palette(frames []snapshot) color.Palette {
	seen := map[color.RGBA]bool{defaultBG: true, defaultFG: true}
	pal := color.Palette{defaultBG, defaultFG}
	addc := func(c color.RGBA) {
		if !seen[c] && len(pal) < 256 {
			seen[c] = true
			pal = append(pal, c)
		}
	}
	var fgs []color.RGBA
	for _, f := range frames {
		for _, g := range f.cells {
			fg, bg := toRGBA(g.FG, true), toRGBA(g.BG, false)
			if !seen[fg] {
				fgs = append(fgs, fg)
			}
			addc(fg)
			addc(bg)
		}
	}
	fgs = append(fgs, defaultFG)
	for _, step := range []float64{0.25, 0.5, 0.75} {
		for _, c := range fgs {
			addc(blend(defaultBG, c, step))
		}
	}
	return pal
}

func blend(a, b color.RGBA, t float64) color.RGBA {
	mix := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 0xff}
}
