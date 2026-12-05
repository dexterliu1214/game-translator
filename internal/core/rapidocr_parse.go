package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"game-translator/internal/platform"
)

type rapidOCRResponse struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

type rapidOCRItem struct {
	Box   [][]float64 `json:"box"`
	Score float32     `json:"score"`
	Text  string      `json:"text"`
}

// ParseRapidOCRJSON parses a stdout JSON line from RapidOCR-json.exe into OCRBox rectangles.
//   - code == 100: text detected (data is array of polygon items)
//   - code == 101: no text detected in image (returns empty slice, nil error)
//   - other codes: returns descriptive error
func ParseRapidOCRJSON(line []byte) ([]platform.OCRBox, error) {
	var resp rapidOCRResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("解析 RapidOCR 回應失敗: %w", err)
	}

	if resp.Code == 101 {
		// No text found in image.
		return nil, nil
	}
	if resp.Code != 100 {
		var errStr string
		_ = json.Unmarshal(resp.Data, &errStr)
		if errStr == "" {
			errStr = string(resp.Data)
		}
		return nil, fmt.Errorf("RapidOCR 錯誤 (code=%d): %s", resp.Code, strings.TrimSpace(errStr))
	}

	var items []rapidOCRItem
	if err := json.Unmarshal(resp.Data, &items); err != nil {
		return nil, fmt.Errorf("解析 RapidOCR 文字框失敗: %w", err)
	}

	boxes := make([]platform.OCRBox, 0, len(items))
	for _, it := range items {
		txt := strings.TrimSpace(it.Text)
		if txt == "" || len(it.Box) < 2 {
			continue
		}
		minX, minY := math.MaxFloat64, math.MaxFloat64
		maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
		for _, pt := range it.Box {
			if len(pt) < 2 {
				continue
			}
			if pt[0] < minX {
				minX = pt[0]
			}
			if pt[1] < minY {
				minY = pt[1]
			}
			if pt[0] > maxX {
				maxX = pt[0]
			}
			if pt[1] > maxY {
				maxY = pt[1]
			}
		}
		if maxX <= minX || maxY <= minY {
			continue
		}
		boxes = append(boxes, platform.OCRBox{
			Text: txt,
			Rect: platform.Rect{
				X: minX,
				Y: minY,
				W: maxX - minX,
				H: maxY - minY,
			},
			Confidence: it.Score,
		})
	}
	return boxes, nil
}

// ErrRapidOCRNotReady indicates the RapidOCR model bundle is still downloading or not installed yet.
var ErrRapidOCRNotReady = errors.New("PaddleOCR 離線模型尚未就緒")
