package translate

import "testing"

func TestParseGoogleSingleResponse(t *testing.T) {
	sample := `[[["新任務解鎖。","New Quest Unlocked.",null,null,10],["按右 Ctrl 進行翻譯","Press Right Ctrl to translate",null,null,10]],null,"en"]`
	got, err := parseGoogleSingleResponse([]byte(sample))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "新任務解鎖。按右 Ctrl 進行翻譯"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestMapGoogleLang(t *testing.T) {
	cases := map[string]string{
		"auto":    "auto",
		"zh-Hant": "zh-TW",
		"zh-Hans": "zh-CN",
		"en":      "en",
		"ja":      "ja",
	}
	for in, want := range cases {
		if got := mapGoogleLang(in); got != want {
			t.Fatalf("mapGoogleLang(%q) = %q, want %q", in, got, want)
		}
	}
}
