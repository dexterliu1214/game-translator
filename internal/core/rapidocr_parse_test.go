package core

import "testing"

func TestParseRapidOCRJSONSuccessAndEmpty(t *testing.T) {
	line := `{"code":100,"data":[{"box":[[10,20],[110,20],[110,45],[10,45]],"score":0.97,"text":"Diamond Sword"},{"box":[[12,50],[150,52],[148,74],[12,72]],"score":0.92,"text":"Sharpness V"}]}`
	boxes, err := ParseRapidOCRJSON([]byte(line))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(boxes) != 2 {
		t.Fatalf("expected 2 boxes, got %d", len(boxes))
	}
	if boxes[0].Text != "Diamond Sword" || boxes[0].Rect.X != 10 || boxes[0].Rect.Y != 20 || boxes[0].Rect.W != 100 || boxes[0].Rect.H != 25 {
		t.Fatalf("unexpected box[0]: %+v", boxes[0])
	}
	if boxes[1].Text != "Sharpness V" {
		t.Fatalf("unexpected box[1]: %+v", boxes[1])
	}

	// Code 101 means blank screen / no text found -> empty slice, nil error.
	emptyLine := `{"code":101,"data":"No text found in image."}`
	emptyBoxes, err := ParseRapidOCRJSON([]byte(emptyLine))
	if err != nil {
		t.Fatalf("expected nil error on code 101, got %v", err)
	}
	if len(emptyBoxes) != 0 {
		t.Fatalf("expected 0 boxes on code 101, got %d", len(emptyBoxes))
	}
}
