//go:build darwin

package darwin

import (
	"os"
	"testing"
	"time"
)

func TestVisionOCRFromFile(t *testing.T) {
	path := os.Getenv("GT_TEST_IMAGE")
	if path == "" {
		t.Skip("set GT_TEST_IMAGE to run live Vision OCR test")
	}

	t1 := time.Now()
	texts, err := ocrImageFileForTest(path, "zh-Hant")
	d1 := time.Since(t1)
	if err != nil {
		t.Fatalf("OCR call #1 error: %v", err)
	}
	t.Logf("call #1: %v, boxes=%d (%q)", d1, len(texts), texts)

	t2 := time.Now()
	texts2, err := ocrImageFileForTest(path, "zh-Hant")
	d2 := time.Since(t2)
	if err != nil {
		t.Fatalf("OCR call #2 error: %v", err)
	}
	t.Logf("call #2: %v, boxes=%d (%q)", d2, len(texts2), texts2)
}
