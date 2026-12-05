package version

// Overridden at build time via -ldflags:
//
//	-X game-translator/internal/version.Commit=<short_sha>
//	-X game-translator/internal/version.Tag=<tag>
var (
	Commit = "dev"
	Tag    = "dev"
)

const (
	GitHubRepo  = "dexterliu1214/game-translator"
	ManifestURL = "https://github.com/" + GitHubRepo + "/releases/latest/download/version.json"
)
