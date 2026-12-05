package core

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"game-translator/internal/platform"
)

// TextGroup is a merged paragraph/block formed from one or more adjacent OCR lines.
type TextGroup struct {
	Rect      platform.Rect
	Text      string
	BgColor   platform.Color
	TextColor platform.Color
}

// GroupOCRBoxes filters noisy fragments and merges adjacent OCR lines belonging to
// the same dialogue box or tooltip into coherent translation blocks.
func GroupOCRBoxes(boxes []platform.OCRBox, sourceLang string) []TextGroup {
	filtered := make([]platform.OCRBox, 0, len(boxes))
	for _, b := range boxes {
		txt := strings.TrimSpace(b.Text)
		if txt == "" || !hasMeaningfulText(txt) {
			continue
		}
		if b.Rect.W < 6 || b.Rect.H < 6 {
			continue
		}
		if b.Confidence > 0 && b.Confidence < 0.25 {
			continue
		}
		b.Text = txt
		filtered = append(filtered, b)
	}
	if len(filtered) == 0 {
		return nil
	}

	// Sort top-to-bottom, then left-to-right.
	sort.Slice(filtered, func(i, j int) bool {
		dy := filtered[i].Rect.Y - filtered[j].Rect.Y
		if math.Abs(dy) > math.Min(filtered[i].Rect.H, filtered[j].Rect.H)*0.5 {
			return filtered[i].Rect.Y < filtered[j].Rect.Y
		}
		return filtered[i].Rect.X < filtered[j].Rect.X
	})

	type cluster struct {
		lines      []platform.OCRBox
		rect       platform.Rect
		avgLineH   float64
		sumR, sumG float64
		sumB       float64
	}

	var clusters []*cluster

	for _, box := range filtered {
		var best *cluster
		bestScore := math.MaxFloat64

		for _, cl := range clusters {
			last := cl.lines[len(cl.lines)-1]
			if !canMergeLines(cl.rect, last.Rect, box.Rect, cl.avgLineH) {
				continue
			}
			vGap := box.Rect.Y - (cl.rect.Y + cl.rect.H)
			if vGap < 0 {
				vGap = 0
			}
			hDelta := math.Abs(box.Rect.X - cl.rect.X)
			score := vGap*2.0 + hDelta*0.25
			if score < bestScore {
				bestScore = score
				best = cl
			}
		}

		if best == nil {
			clusters = append(clusters, &cluster{
				lines:    []platform.OCRBox{box},
				rect:     box.Rect,
				avgLineH: box.Rect.H,
				sumR:     float64(box.BgColor.R),
				sumG:     float64(box.BgColor.G),
				sumB:     float64(box.BgColor.B),
			})
		} else {
			n := float64(len(best.lines))
			best.lines = append(best.lines, box)
			best.rect = unionRect(best.rect, box.Rect)
			best.avgLineH = (best.avgLineH*n + box.Rect.H) / (n + 1)
			best.sumR += float64(box.BgColor.R)
			best.sumG += float64(box.BgColor.G)
			best.sumB += float64(box.BgColor.B)
		}
	}

	result := make([]TextGroup, 0, len(clusters))
	for _, cl := range clusters {
		n := float64(len(cl.lines))
		bg := platform.Color{
			R: uint8(math.Round(cl.sumR / n)),
			G: uint8(math.Round(cl.sumG / n)),
			B: uint8(math.Round(cl.sumB / n)),
			A: 235,
		}
		joined := joinLines(cl.lines, sourceLang)
		result = append(result, TextGroup{
			Rect:      cl.rect,
			Text:      joined,
			BgColor:   bg,
			TextColor: ContrastingTextColor(bg),
		})
	}
	return result
}

func canMergeLines(clusterRect, lastLine, nextLine platform.Rect, avgLineH float64) bool {
	// Font height must be reasonably similar (avoid merging giant headers with small body text).
	hRatio := nextLine.H / avgLineH
	if hRatio < 0.62 || hRatio > 1.62 {
		return false
	}

	// Vertical proximity: nextLine should sit right below clusterRect (or slightly overlap).
	vGap := nextLine.Y - (clusterRect.Y + clusterRect.H)
	if vGap < -avgLineH*0.35 || vGap > avgLineH*0.85 {
		return false
	}

	// Horizontal overlap or alignment check (left-aligned or center-aligned paragraph).
	overlapLeft := math.Max(clusterRect.X, nextLine.X)
	overlapRight := math.Min(clusterRect.X+clusterRect.W, nextLine.X+nextLine.W)
	overlap := overlapRight - overlapLeft
	minW := math.Min(clusterRect.W, nextLine.W)

	leftAligned := math.Abs(clusterRect.X-nextLine.X) <= avgLineH*1.5
	centerCluster := clusterRect.X + clusterRect.W/2
	centerNext := nextLine.X + nextLine.W/2
	centerAligned := math.Abs(centerCluster-centerNext) <= avgLineH*2.2

	// Also ensure there isn't a huge horizontal gap between the last line and next line.
	if overlap >= minW*0.25 {
		return true
	}
	if overlap > 0 && (leftAligned || centerAligned) {
		return true
	}
	_ = lastLine
	return false
}

func unionRect(a, b platform.Rect) platform.Rect {
	minX := math.Min(a.X, b.X)
	minY := math.Min(a.Y, b.Y)
	maxX := math.Max(a.X+a.W, b.X+b.W)
	maxY := math.Max(a.Y+a.H, b.Y+b.H)
	return platform.Rect{
		X: minX,
		Y: minY,
		W: maxX - minX,
		H: maxY - minY,
	}
}

func joinLines(lines []platform.OCRBox, sourceLang string) string {
	if len(lines) == 1 {
		return lines[0].Text
	}
	noSpace := sourceLang == "ja" || sourceLang == "zh-Hans" || sourceLang == "zh-Hant"
	var sb strings.Builder
	for i, l := range lines {
		if i > 0 {
			if noSpace || isCJKString(l.Text) {
				// No extra space needed between CJK lines.
			} else {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(l.Text)
	}
	return sb.String()
}

func isCJKString(s string) bool {
	var cjk, total int
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		total++
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			cjk++
		}
	}
	return total > 0 && float64(cjk)/float64(total) >= 0.5
}

func hasMeaningfulText(s string) bool {
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	// Require at least 1 letter (skip pure numbers/HUD counters like "999", "12:30", "100%").
	return letters >= 1
}

// ContrastingTextColor picks crisp white or near-black text based on WCAG relative luminance.
func ContrastingTextColor(bg platform.Color) platform.Color {
	luma := 0.299*float64(bg.R) + 0.587*float64(bg.G) + 0.114*float64(bg.B)
	if luma > 155 {
		return platform.Color{R: 18, G: 18, B: 22, A: 255}
	}
	return platform.Color{R: 248, G: 248, B: 252, A: 255}
}
