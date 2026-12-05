package core

import "testing"

func TestEnhancePixelFontBGRAContrastAndBounds(t *testing.T) {
	// 100x50 test frame: dark Minecraft tooltip (#100010) with bright blue enchantment text (#5555FF).
	w, h := 100, 50
	bgra := make([]byte, w*h*4)
	for i := 0; i < w*h; i++ {
		bgra[i*4] = 0x10   // B
		bgra[i*4+1] = 0x00 // G
		bgra[i*4+2] = 0x10 // R
		bgra[i*4+3] = 0xFF // A
	}
	// Paint a 20x10 block of Minecraft blue (#5555FF) in the middle.
	for y := 20; y < 30; y++ {
		for x := 40; x < 60; x++ {
			off := (y*w + x) * 4
			bgra[off] = 0xFF   // B
			bgra[off+1] = 0x55 // G
			bgra[off+2] = 0x55 // R
			bgra[off+3] = 0xFF // A
		}
	}

	out, outW, outH, sx, sy := EnhancePixelFontBGRA(bgra, w, h, 3840)
	if outW != 200 || outH != 100 || sx != 2.0 || sy != 2.0 {
		t.Fatalf("expected 2x upscale (200x100), got %dx%d (scale %.2f, %.2f)", outW, outH, sx, sy)
	}

	// Check background pixel is very dark and blue-text center pixel is very bright.
	bgVal := out[(4*outW+4)*4]
	fgVal := out[(50*outW+100)*4]
	if bgVal > 20 {
		t.Fatalf("expected dark background (<20), got %d", bgVal)
	}
	if fgVal < 200 {
		t.Fatalf("expected Minecraft blue text boosted to bright (>200), got %d", fgVal)
	}

	// Verify maxDim capping for ultrawide/4K displays (never exceed Windows OCR 4096px limit).
	_, capW, capH, _, _ := EnhancePixelFontBGRA(make([]byte, 2560*1080*4), 2560, 1080, 3840)
	if capW > 3840 || capH > 3840 {
		t.Fatalf("expected capped dimensions <= 3840, got %dx%d", capW, capH)
	}

	// Verify full-color 2x upscale preserves RGB colors.
	cOut, cW, cH, csx, csy := UpscaleColorBGRA(bgra, w, h, 3200)
	if cW != 200 || cH != 100 || csx != 2.0 || csy != 2.0 {
		t.Fatalf("expected 2x color upscale (200x100), got %dx%d", cW, cH)
	}
	centerOff := (50*cW + 100) * 4
	if cOut[centerOff] < 240 || cOut[centerOff+2] > 100 {
		t.Fatalf("expected preserved blue channel (B>240, R<100), got B=%d G=%d R=%d", cOut[centerOff], cOut[centerOff+1], cOut[centerOff+2])
	}
}
