package core

import (
	"math"
	"runtime"
	"sync"
)

// sCurveLUT maps enhanced intensity [0..255] through a contrast-boosting S-curve
// that darkens hard drop shadows (e.g. Minecraft #3F3F3F) and boosts colored/light glyphs.
var sCurveLUT [256]uint8

func init() {
	for i := 0; i < 256; i++ {
		x := float64(i) / 255.0
		// Smooth logistic-style S-curve centered at 0.45 so dark drop shadows (~0.25)
		// sink cleanly into dark backgrounds while dark-gray text on light stone (~0.25 vs 0.78)
		// also gains strong separation.
		const k = 6.5
		const mid = 0.44
		lo := 1.0 / (1.0 + math.Exp(k*mid))
		hi := 1.0 / (1.0 + math.Exp(-k*(1.0-mid)))
		val := 1.0 / (1.0 + math.Exp(-k*(x-mid)))
		norm := (val - lo) / (hi - lo)
		if norm < 0 {
			norm = 0
		} else if norm > 1 {
			norm = 1
		}
		sCurveLUT[i] = uint8(math.Round(norm * 255.0))
	}
}

// EnhancePixelFontBGRA transforms a 32-bit top-down BGRA screenshot for pixel-font OCR (e.g. Minecraft):
//  1. Extracts a saturation-preserving intensity (0.65*maxRGB + 0.35*luma) passed through an S-curve
//     so colored text (blue/purple/green/gold on dark tooltips) pops with high contrast and dark
//     drop shadows separate from letter strokes.
//  2. Bilinearly upscales up to 2x (capped at maxDim to stay inside Windows OCR's 4096px limit).
//  3. Applies a fast separable 3x3 Gaussian blur ([1,2,1]/4) to turn jagged pixel staircases into
//     smooth anti-aliased strokes that document OCR engines recognize reliably.
//
// Returns the processed BGRA buffer, its dimensions, and (scaleX, scaleY) to map OCR coordinates back.
func EnhancePixelFontBGRA(bgra []byte, w, h, maxDim int) (out []byte, outW, outH int, scaleX, scaleY float64) {
	if w <= 0 || h <= 0 || len(bgra) < w*h*4 {
		return bgra, w, h, 1.0, 1.0
	}
	if maxDim <= 0 {
		maxDim = 3840
	}

	scale := 2.0
	if int(math.Round(float64(w)*scale)) > maxDim {
		scale = float64(maxDim) / float64(w)
	}
	if int(math.Round(float64(h)*scale)) > maxDim {
		scale = float64(maxDim) / float64(h)
	}
	if scale < 1.0 {
		scale = 1.0
	}

	outW = int(math.Round(float64(w) * scale))
	outH = int(math.Round(float64(h) * scale))
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	scaleX = float64(outW) / float64(w)
	scaleY = float64(outH) / float64(h)

	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > 16 {
		workers = 16
	}

	// Stage 1: Compute saturation-preserving contrast-boosted 1-channel plane at source size.
	srcGray := make([]uint8, w*h)
	parallelRows(h, workers, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			rowOff := y * w
			pixOff := rowOff * 4
			for x := 0; x < w; x++ {
				b := int(bgra[pixOff])
				g := int(bgra[pixOff+1])
				r := int(bgra[pixOff+2])
				pixOff += 4

				maxC := r
				if g > maxC {
					maxC = g
				}
				if b > maxC {
					maxC = b
				}
				// Integer luma approximation: (77*R + 150*G + 29*B) >> 8
				luma := (77*r + 150*g + 29*b) >> 8
				// Blend max channel + luma so saturated colored game text stays bright.
				v := (maxC*65 + luma*35) / 100
				if v > 255 {
					v = 255
				}
				srcGray[rowOff+x] = sCurveLUT[v]
			}
		}
	})

	// Stage 2: Bilinear upscale to (outW, outH).
	up := make([]uint8, outW*outH)
	invScaleX := float64(w) / float64(outW)
	invScaleY := float64(h) / float64(outH)

	parallelRows(outH, workers, func(y0, y1 int) {
		for dy := y0; dy < y1; dy++ {
			sy := (float64(dy)+0.5)*invScaleY - 0.5
			if sy < 0 {
				sy = 0
			}
			iy0 := int(sy)
			iy1 := iy0 + 1
			if iy1 >= h {
				iy1 = h - 1
			}
			fy := sy - float64(iy0)
			wy1 := int(math.Round(fy * 256.0))
			wy0 := 256 - wy1

			row0 := iy0 * w
			row1 := iy1 * w
			dstRow := dy * outW

			for dx := 0; dx < outW; dx++ {
				sx := (float64(dx)+0.5)*invScaleX - 0.5
				if sx < 0 {
					sx = 0
				}
				ix0 := int(sx)
				ix1 := ix0 + 1
				if ix1 >= w {
					ix1 = w - 1
				}
				fx := sx - float64(ix0)
				wx1 := int(math.Round(fx * 256.0))
				wx0 := 256 - wx1

				p00 := int(srcGray[row0+ix0])
				p10 := int(srcGray[row0+ix1])
				p01 := int(srcGray[row1+ix0])
				p11 := int(srcGray[row1+ix1])

				top := p00*wx0 + p10*wx1
				bot := p01*wx0 + p11*wx1
				val := (top*wy0 + bot*wy1 + 32768) >> 16
				up[dstRow+dx] = uint8(val)
			}
		}
	})

	// Stage 3: Fast separable 3x3 Gaussian blur ([1, 2, 1] / 4) to smooth pixel staircases.
	tmpH := make([]uint8, outW*outH)
	parallelRows(outH, workers, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := y * outW
			tmpH[row] = up[row]
			for x := 1; x < outW-1; x++ {
				tmpH[row+x] = uint8((int(up[row+x-1]) + int(up[row+x])*2 + int(up[row+x+1]) + 2) >> 2)
			}
			if outW > 1 {
				tmpH[row+outW-1] = up[row+outW-1]
			}
		}
	})

	out = make([]byte, outW*outH*4)
	parallelRows(outH, workers, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			ym := y - 1
			if ym < 0 {
				ym = 0
			}
			yp := y + 1
			if yp >= outH {
				yp = outH - 1
			}
			r0 := ym * outW
			r1 := y * outW
			r2 := yp * outW
			pixOff := r1 * 4
			for x := 0; x < outW; x++ {
				v := uint8((int(tmpH[r0+x]) + int(tmpH[r1+x])*2 + int(tmpH[r2+x]) + 2) >> 2)
				out[pixOff] = v
				out[pixOff+1] = v
				out[pixOff+2] = v
				out[pixOff+3] = 255
				pixOff += 4
			}
		}
	})

	return out, outW, outH, scaleX, scaleY
}

// UpscaleColorBGRA performs a fast multi-core full-color 2x bilinear upscale (capped at maxDim).
// Designed for deep-learning RGB OCR models (PaddleOCR / RapidOCR) so tiny pixel fonts (e.g. Minecraft 14px)
// become smooth 28px strokes while preserving full RGB color separation against textured game backgrounds.
func UpscaleColorBGRA(bgra []byte, w, h, maxDim int) (out []byte, outW, outH int, scaleX, scaleY float64) {
	if w <= 0 || h <= 0 || len(bgra) < w*h*4 {
		return bgra, w, h, 1.0, 1.0
	}
	if maxDim <= 0 {
		maxDim = 3200
	}

	scale := 2.0
	if int(math.Round(float64(w)*scale)) > maxDim {
		scale = float64(maxDim) / float64(w)
	}
	if int(math.Round(float64(h)*scale)) > maxDim {
		scale = float64(maxDim) / float64(h)
	}
	if scale <= 1.01 {
		return bgra, w, h, 1.0, 1.0
	}

	outW = int(math.Round(float64(w) * scale))
	outH = int(math.Round(float64(h) * scale))
	scaleX = float64(outW) / float64(w)
	scaleY = float64(outH) / float64(h)

	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > 16 {
		workers = 16
	}

	out = make([]byte, outW*outH*4)
	invScaleX := float64(w) / float64(outW)
	invScaleY := float64(h) / float64(outH)

	parallelRows(outH, workers, func(y0, y1 int) {
		for dy := y0; dy < y1; dy++ {
			sy := (float64(dy)+0.5)*invScaleY - 0.5
			if sy < 0 {
				sy = 0
			}
			iy0 := int(sy)
			iy1 := iy0 + 1
			if iy1 >= h {
				iy1 = h - 1
			}
			fy := sy - float64(iy0)
			wy1 := int(math.Round(fy * 256.0))
			wy0 := 256 - wy1

			row0 := iy0 * w * 4
			row1 := iy1 * w * 4
			dstOff := dy * outW * 4

			for dx := 0; dx < outW; dx++ {
				sx := (float64(dx)+0.5)*invScaleX - 0.5
				if sx < 0 {
					sx = 0
				}
				ix0 := int(sx)
				ix1 := ix0 + 1
				if ix1 >= w {
					ix1 = w - 1
				}
				fx := sx - float64(ix0)
				wx1 := int(math.Round(fx * 256.0))
				wx0 := 256 - wx1

				o00 := row0 + ix0*4
				o10 := row0 + ix1*4
				o01 := row1 + ix0*4
				o11 := row1 + ix1*4

				for c := 0; c < 3; c++ {
					top := int(bgra[o00+c])*wx0 + int(bgra[o10+c])*wx1
					bot := int(bgra[o01+c])*wx0 + int(bgra[o11+c])*wx1
					out[dstOff+c] = uint8((top*wy0 + bot*wy1 + 32768) >> 16)
				}
				out[dstOff+3] = 255
				dstOff += 4
			}
		}
	})

	return out, outW, outH, scaleX, scaleY
}

func parallelRows(height, workers int, fn func(y0, y1 int)) {
	if workers <= 1 || height < workers*4 {
		fn(0, height)
		return
	}
	var wg sync.WaitGroup
	step := (height + workers - 1) / workers
	for i := 0; i < workers; i++ {
		y0 := i * step
		if y0 >= height {
			break
		}
		y1 := y0 + step
		if y1 > height {
			y1 = height
		}
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			fn(start, end)
		}(y0, y1)
	}
	wg.Wait()
}
