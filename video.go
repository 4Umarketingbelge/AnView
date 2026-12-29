package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"runtime"
	"sync"
	"time"
)

const tile = 64

type preset struct {
	maxW, q, fine int
	step          time.Duration
}

var presets = []preset{
	{1280, 50, 80, 25 * time.Millisecond}, // быстро
	{1920, 62, 90, 33 * time.Millisecond}, // баланс
	{8192, 80, 93, 33 * time.Millisecond}, // чётко
}

type irect struct{ x, y, w, h int }

func (s *session) videoLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer s.stop()
	g := &grabber{}
	defer g.close()
	var prev []byte
	var rough []bool
	var pw, ph int
	var src rect
	var seq uint32
	locked := false
	lastChange, lastBig := time.Now(), time.Now()
	lastPreset := int32(-1)
	for {
		start := time.Now()
		pi := s.quality.Load()
		ps := presets[pi]
		m := s.curMon()
		w, h := int(m.w()), int(m.h())
		if w > ps.maxW {
			h = h * ps.maxW / w
			w = ps.maxW
		}
		w, h = max(w, 16), max(h, 16)
		pix, ok := g.grab(m, w, h)
		if !ok {
			if !locked {
				locked = true
				if s.sc.sendJSON(map[string]any{"t": "lock", "b": true}) != nil {
					return
				}
			}
			if !s.sleep(400 * time.Millisecond) {
				return
			}
			continue
		}
		if locked {
			locked = false
			if s.sc.sendJSON(map[string]any{"t": "lock", "b": false}) != nil {
				return
			}
		}
		tw, th := (w+tile-1)/tile, (h+tile-1)/tile
		full := false
		if w != pw || h != ph || src != m || pi != lastPreset || s.refresh.Swap(false) || prev == nil {
			pw, ph, src, lastPreset = w, h, m, pi
			if len(prev) != w*h*4 {
				prev = make([]byte, w*h*4)
			}
			rough = make([]bool, tw*th)
			full = true
		}
		dirty := make([]bool, tw*th)
		n := diff(prev, pix, w, h, tw, th, dirty, full)
		q := ps.q
		if n > 0 {
			lastChange = time.Now()
			if n > 6 { // мигающий курсор или часы не повод работать на полной частоте
				lastBig = lastChange
			}
			for i, d := range dirty {
				if d {
					rough[i] = true
				}
			}
		} else if time.Since(lastChange) > 250*time.Millisecond {
			// Картинка замерла: один раз досылаем те же места в высоком качестве.
			for i, r := range rough {
				if r {
					dirty[i] = true
					n++
					rough[i] = false
				}
			}
			q = ps.fine
		}
		if n > 0 {
			rs := mergeTiles(dirty, tw, th, w, h)
			seq++
			if s.sc.send(encodeFrame(prev, w, h, seq, rs, q)) != nil {
				return
			}
			// Не больше двух кадров в пути: задержка не копится на слабом Wi-Fi.
			for seq-s.acked.Load() >= 2 {
				select {
				case <-s.done:
					return
				case <-s.ackCh:
				case <-time.After(5 * time.Second):
					return
				}
			}
		}
		step := ps.step
		quiet := time.Since(lastBig)
		if in := time.Since(time.UnixMilli(s.lastIn.Load())); in < quiet {
			quiet = in
		}
		if quiet > 6*time.Second {
			step = 250 * time.Millisecond
		} else if quiet > 1500*time.Millisecond {
			step = 100 * time.Millisecond
		}
		if !s.sleep(max(step-time.Since(start), 2*time.Millisecond)) {
			return
		}
	}
}

func (s *session) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.done:
		return false
	case <-t.C:
		return true
	}
}

// Сравнивает кадр с предыдущим по плиткам и переносит изменённые в prev.
func diff(prev, pix []byte, w, h, tw, th int, dirty []bool, full bool) int {
	n := 0
	for ty := 0; ty < th; ty++ {
		y0, y1 := ty*tile, min((ty+1)*tile, h)
		if !full && bytes.Equal(prev[y0*w*4:y1*w*4], pix[y0*w*4:y1*w*4]) {
			continue
		}
		for tx := 0; tx < tw; tx++ {
			x0, x1 := tx*tile*4, min((tx+1)*tile, w)*4
			d := full
			for y := y0; y < y1 && !d; y++ {
				o := y * w * 4
				d = !bytes.Equal(prev[o+x0:o+x1], pix[o+x0:o+x1])
			}
			if d {
				for y := y0; y < y1; y++ {
					o := y * w * 4
					copy(prev[o+x0:o+x1], pix[o+x0:o+x1])
				}
				dirty[ty*tw+tx] = true
				n++
			}
		}
	}
	return n
}

// Склеивает плитки в прямоугольники: меньше картинок, меньше накладных расходов.
func mergeTiles(d []bool, tw, th, w, h int) []irect {
	var out []irect
	const maxRows = 5 // высокие полосы делим, чтобы кодировать их параллельно
	for ty := 0; ty < th; ty++ {
		for tx := 0; tx < tw; tx++ {
			if !d[ty*tw+tx] {
				continue
			}
			x2 := tx
			for x2 < tw && d[ty*tw+x2] {
				x2++
			}
			y2 := ty + 1
		grow:
			for y2 < th && y2-ty < maxRows {
				for x := tx; x < x2; x++ {
					if !d[y2*tw+x] {
						break grow
					}
				}
				y2++
			}
			for y := ty; y < y2; y++ {
				for x := tx; x < x2; x++ {
					d[y*tw+x] = false
				}
			}
			x, y := tx*tile, ty*tile
			out = append(out, irect{x, y, min(x2*tile, w) - x, min(y2*tile, h) - y})
		}
	}
	return out
}

var workers = min(4, max(1, runtime.NumCPU()/2))

func encodeFrame(pix []byte, w, h int, seq uint32, rs []irect, q int) []byte {
	parts := make([][]byte, len(rs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i, r := range rs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			img := image.NewRGBA(image.Rect(0, 0, r.w, r.h))
			for y := 0; y < r.h; y++ {
				sp := pix[((r.y+y)*w+r.x)*4:][:r.w*4]
				dp := img.Pix[y*img.Stride:][:r.w*4]
				for x := 0; x+3 < len(sp); x += 4 {
					dp[x], dp[x+1], dp[x+2], dp[x+3] = sp[x+2], sp[x+1], sp[x], 255
				}
			}
			var b bytes.Buffer
			_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: q})
			parts[i] = b.Bytes()
		}()
	}
	wg.Wait()
	size := 11
	for _, p := range parts {
		size += 12 + len(p)
	}
	out := make([]byte, 0, size)
	le := binary.LittleEndian
	out = append(out, 2)
	out = le.AppendUint32(out, seq)
	out = le.AppendUint16(out, uint16(w))
	out = le.AppendUint16(out, uint16(h))
	out = le.AppendUint16(out, uint16(len(rs)))
	for i, r := range rs {
		out = le.AppendUint16(out, uint16(r.x))
		out = le.AppendUint16(out, uint16(r.y))
		out = le.AppendUint16(out, uint16(r.w))
		out = le.AppendUint16(out, uint16(r.h))
		out = le.AppendUint32(out, uint32(len(parts[i])))
		out = append(out, parts[i]...)
	}
	return out
}
