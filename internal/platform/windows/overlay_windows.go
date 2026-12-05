//go:build windows

package windows

import (
	"math"
	"syscall"
	"unsafe"

	"game-translator/internal/platform"
)

type overlayRenderState struct {
	display platform.DisplayInfo
	items   []platform.OverlayItem
	banner  string
}

type drawnPill struct {
	x, y, w, h int
	radius     float64
	alpha      uint8
}

// renderOverlayOnUIThread renders all translated items and the floating status banner
// onto a 32-bit premultiplied BGRA DIB and presents it via UpdateLayeredWindow without stealing focus.
func (h *Host) renderOverlayOnUIThread(st overlayRenderState) {
	if h.overlayHwnd == 0 {
		return
	}
	w := int(st.display.Width)
	hPx := int(st.display.Height)
	if w <= 0 || hPx <= 0 {
		return
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(hPx) // top-down 32-bit BGRA
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0, 0,
	)
	if hBmp == 0 || bits == nil {
		return
	}
	defer procDeleteObject.Call(hBmp)

	oldBmp, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldBmp)

	pixels := unsafe.Slice((*byte)(bits), w*hPx*4)
	// Start completely transparent (zeroed by CreateDIBSection, clear explicitly for safety).
	clear(pixels)

	_, _, _ = procSetBkMode.Call(memDC, bkTransparent)
	fontFace := utf16Ptr("Microsoft JhengHei UI")

	pills := make([]drawnPill, 0, len(st.items)+1)

	// 1. Draw translated in-place overlay items.
	for _, it := range st.items {
		if it.Text == "" {
			continue
		}
		padX := 6
		padY := 3
		bx := clampInt(int(it.Rect.X)-padX, 2, w-24)
		by := clampInt(int(it.Rect.Y)-padY, 2, hPx-18)
		bw := clampInt(int(it.Rect.W)+padX*2, 24, w-bx-2)
		bh := clampInt(int(it.Rect.H)+padY*2, 18, hPx-by-2)

		innerPadX := 5
		innerPadY := 2
		availW := maxInt(16, bw-innerPadX*2)
		availH := maxInt(14, bh-innerPadY*2)

		// Auto-fit font size inside the exact original text box (shrink down to 10px before expanding).
		startSize := clampInt(int(math.Round(it.Rect.H*0.76)), 11, 28)
		chosenSize := 10
		measuredH := availH
		u16Text, _ := syscall.UTF16FromString(it.Text)
		textLen := len(u16Text) - 1
		if textLen <= 0 {
			continue
		}

		for sz := startSize; sz >= 10; sz -= 1 {
			hFont := createUIFont(sz, fwMedium, fontFace)
			if hFont == 0 {
				continue
			}
			oldFont, _, _ := procSelectObject.Call(memDC, hFont)
			rc := rect{Left: 0, Top: 0, Right: int32(availW), Bottom: 0}
			_, _, _ = procDrawTextW.Call(
				memDC,
				uintptr(unsafe.Pointer(&u16Text[0])),
				uintptr(textLen),
				uintptr(unsafe.Pointer(&rc)),
				dtLeft|dtWordBreak|dtNoPrefix|dtEditControl|dtCalcRect,
			)
			_, _, _ = procSelectObject.Call(memDC, oldFont)
			_, _, _ = procDeleteObject.Call(hFont)

			chosenSize = sz
			measuredH = int(rc.Bottom - rc.Top)
			if measuredH <= availH+2 {
				break
			}
		}

		// Keep box tightly locked to original text position (allow only minimal vertical expansion).
		neededH := measuredH + innerPadY*2
		if neededH > bh {
			expanded := minInt(neededH, bh+10)
			if by+expanded <= hPx-2 {
				bh = expanded
			}
		}

		// Paint un-premultiplied opaque background first so GDI anti-aliased text blends cleanly.
		luma := 0.299*float64(it.BgColor.R) + 0.587*float64(it.BgColor.G) + 0.114*float64(it.BgColor.B)
		borderCol := platform.Color{R: 255, G: 255, B: 255, A: 42}
		if luma > 155 {
			borderCol = platform.Color{R: 0, G: 0, B: 0, A: 42}
		}
		fillRoundedRectOpaque(pixels, w, hPx, bx, by, bw, bh, 6.0, it.BgColor, borderCol)

		// Render translated text via GDI.
		hFont := createUIFont(chosenSize, fwMedium, fontFace)
		if hFont != 0 {
			oldFont, _, _ := procSelectObject.Call(memDC, hFont)
			_, _, _ = procSetTextColor.Call(memDC, colorRef(it.TextColor.R, it.TextColor.G, it.TextColor.B))

			textTop := by + maxInt(innerPadY, (bh-measuredH)/2)
			drawRC := rect{
				Left:   int32(bx + innerPadX),
				Top:    int32(textTop),
				Right:  int32(bx + bw - innerPadX),
				Bottom: int32(by + bh - innerPadY),
			}
			_, _, _ = procDrawTextW.Call(
				memDC,
				uintptr(unsafe.Pointer(&u16Text[0])),
				uintptr(textLen),
				uintptr(unsafe.Pointer(&drawRC)),
				dtLeft|dtWordBreak|dtNoPrefix|dtEditControl,
			)
			_, _, _ = procSelectObject.Call(memDC, oldFont)
			_, _, _ = procDeleteObject.Call(hFont)
		}

		alpha := it.BgColor.A
		if alpha == 0 {
			alpha = 248
		}
		pills = append(pills, drawnPill{x: bx, y: by, w: bw, h: bh, radius: 6.0, alpha: alpha})
	}

	// 2. Draw compact top-center status banner.
	if st.banner != "" {
		u16Banner, _ := syscall.UTF16FromString(st.banner)
		bLen := len(u16Banner) - 1
		if bLen > 0 {
			bFontSize := clampInt(int(math.Round(15.0*maxFloat(1.0, st.display.Scale))), 15, 28)
			hFont := createUIFont(bFontSize, fwSemibold, fontFace)
			if hFont != 0 {
				oldFont, _, _ := procSelectObject.Call(memDC, hFont)
				maxW := maxInt(160, w-120)
				calcRC := rect{Left: 0, Top: 0, Right: int32(maxW), Bottom: 0}
				_, _, _ = procDrawTextW.Call(
					memDC,
					uintptr(unsafe.Pointer(&u16Banner[0])),
					uintptr(bLen),
					uintptr(unsafe.Pointer(&calcRC)),
					dtCenter|dtWordBreak|dtNoPrefix|dtCalcRect,
				)
				tw := int(calcRC.Right - calcRC.Left)
				th := int(calcRC.Bottom - calcRC.Top)
				padX := 18
				padY := 9
				pw := minInt(w-40, tw+padX*2)
				ph := th + padY*2
				px := (w - pw) / 2
				py := 20
				radius := math.Min(float64(ph)*0.5, 16.0)

				bannerBg := platform.Color{R: 18, G: 20, B: 28, A: 232}
				bannerBorder := platform.Color{R: 255, G: 255, B: 255, A: 58}
				fillRoundedRectOpaque(pixels, w, hPx, px, py, pw, ph, radius, bannerBg, bannerBorder)

				_, _, _ = procSetTextColor.Call(memDC, colorRef(248, 248, 252))
				drawRC := rect{
					Left:   int32(px + padX),
					Top:    int32(py + padY),
					Right:  int32(px + pw - padX),
					Bottom: int32(py + ph - padY),
				}
				_, _, _ = procDrawTextW.Call(
					memDC,
					uintptr(unsafe.Pointer(&u16Banner[0])),
					uintptr(bLen),
					uintptr(unsafe.Pointer(&drawRC)),
					dtCenter|dtWordBreak|dtNoPrefix,
				)
				_, _, _ = procSelectObject.Call(memDC, oldFont)
				_, _, _ = procDeleteObject.Call(hFont)

				pills = append(pills, drawnPill{x: px, y: py, w: pw, h: ph, radius: radius, alpha: 232})
			}
		}
	}

	// 3. Apply smooth rounded-corner alpha mask & premultiply BGRA for UpdateLayeredWindow.
	for _, p := range pills {
		applyRoundedAlphaPremultiply(pixels, w, hPx, p)
	}

	dstPos := point{X: int32(st.display.FrameX), Y: int32(st.display.FrameY)}
	wndSize := size{CX: int32(w), CY: int32(hPx)}
	srcPos := point{X: 0, Y: 0}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}

	_, _, _ = procUpdateLayeredWindow.Call(
		h.overlayHwnd,
		screenDC,
		uintptr(unsafe.Pointer(&dstPos)),
		uintptr(unsafe.Pointer(&wndSize)),
		memDC,
		uintptr(unsafe.Pointer(&srcPos)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)

	_, _, _ = procSetWindowPos.Call(
		h.overlayHwnd,
		hwndTopmost,
		uintptr(int32(st.display.FrameX)),
		uintptr(int32(st.display.FrameY)),
		uintptr(int32(w)),
		uintptr(int32(hPx)),
		swpNoActivate|swpShowWindow,
	)
}

func (h *Host) hideOverlayOnUIThread() {
	if h.overlayHwnd != 0 {
		_, _, _ = procShowWindow.Call(h.overlayHwnd, swHide)
	}
}

func createUIFont(heightPx int, weight int, faceName *uint16) uintptr {
	hFont, _, _ := procCreateFontW.Call(
		uintptr(int32(-heightPx)), // negative = character height in pixels
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultCharset,
		outDefaultPrecis,
		clipDefaultPrecis,
		antialiasedQuality,
		defaultPitch,
		uintptr(unsafe.Pointer(faceName)),
	)
	return hFont
}

// signedDistRoundedRect returns signed distance from point (px, py) to a rounded rect boundary.
func signedDistRoundedRect(px, py, cx, cy, hx, hy, r float64) float64 {
	qx := math.Abs(px-cx) - (hx - r)
	qy := math.Abs(py-cy) - (hy - r)
	outX := math.Max(qx, 0)
	outY := math.Max(qy, 0)
	outside := math.Hypot(outX, outY)
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

func fillRoundedRectOpaque(pixels []byte, bufW, bufH, x, y, rw, rh int, radius float64, fillCol, borderCol platform.Color) {
	cx := float64(x) + float64(rw)*0.5
	cy := float64(y) + float64(rh)*0.5
	hx := float64(rw) * 0.5
	hy := float64(rh) * 0.5
	r := math.Min(radius, math.Min(hx, hy))

	x0 := clampInt(x, 0, bufW-1)
	y0 := clampInt(y, 0, bufH-1)
	x1 := clampInt(x+rw, 0, bufW)
	y1 := clampInt(y+rh, 0, bufH)

	ba := float64(borderCol.A) / 255.0
	bR := uint8(math.Round(float64(fillCol.R)*(1-ba) + float64(borderCol.R)*ba))
	bG := uint8(math.Round(float64(fillCol.G)*(1-ba) + float64(borderCol.G)*ba))
	bB := uint8(math.Round(float64(fillCol.B)*(1-ba) + float64(borderCol.B)*ba))

	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := signedDistRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hx, hy, r)
			if d > 0.75 {
				continue
			}
			off := (py*bufW + px) * 4
			if d >= -1.1 {
				pixels[off] = bB
				pixels[off+1] = bG
				pixels[off+2] = bR
			} else {
				pixels[off] = fillCol.B
				pixels[off+1] = fillCol.G
				pixels[off+2] = fillCol.R
			}
			pixels[off+3] = 255
		}
	}
}

func applyRoundedAlphaPremultiply(pixels []byte, bufW, bufH int, p drawnPill) {
	cx := float64(p.x) + float64(p.w)*0.5
	cy := float64(p.y) + float64(p.h)*0.5
	hx := float64(p.w) * 0.5
	hy := float64(p.h) * 0.5
	r := math.Min(p.radius, math.Min(hx, hy))

	x0 := clampInt(p.x, 0, bufW-1)
	y0 := clampInt(p.y, 0, bufH-1)
	x1 := clampInt(p.x+p.w, 0, bufW)
	y1 := clampInt(p.y+p.h, 0, bufH)

	baseAlpha := float64(p.alpha)
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := signedDistRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hx, hy, r)
			off := (py*bufW + px) * 4
			if d > 0.75 {
				pixels[off] = 0
				pixels[off+1] = 0
				pixels[off+2] = 0
				pixels[off+3] = 0
				continue
			}
			cov := 1.0
			if d > -0.5 {
				cov = math.Max(0, math.Min(1, 0.5-d))
			}
			a := uint8(math.Round(baseAlpha * cov))
			af := float64(a) / 255.0
			pixels[off] = uint8(math.Round(float64(pixels[off]) * af))
			pixels[off+1] = uint8(math.Round(float64(pixels[off+1]) * af))
			pixels[off+2] = uint8(math.Round(float64(pixels[off+2]) * af))
			pixels[off+3] = a
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
