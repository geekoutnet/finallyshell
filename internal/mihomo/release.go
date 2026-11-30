package mihomo

// The pinned kernel release: mihomo v1.19.34 of MetaCubeX/mihomo, the
// newest stable one on 2026-11-30. The app never asks GitHub for the
// newest: upgrading is a change of its own to Version and Assets, with the
// tests against the real kernel (kernel_live_test.go) passing.

// Version is the pinned mihomo version, as `mihomo -v` says it.
const Version = "v1.19.34"

// Asset is the pinned download for one system.
type Asset struct {
	GOOS, GOARCH string
	// Name is the file of the release; URL where it is downloaded.
	Name, URL string
	// SHA256 is the checksum of the file as downloaded (the archive), in
	// hex, as the GitHub release gives it.
	SHA256 string
	// Format is how it is unpacked: "zip" (Windows) or "gz" (a single
	// gzipped executable).
	Format string
}

// Assets are the pinned downloads. x86-64 takes the amd64-v1 build, which
// asks nothing of the CPU beyond x86-64 itself.
var Assets = []Asset{
	{GOOS: "windows", GOARCH: "amd64", Name: "mihomo-windows-amd64-v1-v1.19.34.zip", SHA256: "703e325bfeee582f874b06d054eaae55ab7c194645d1835411685aafa85da5ea", Format: "zip"},
	{GOOS: "windows", GOARCH: "arm64", Name: "mihomo-windows-arm64-v1.19.34.zip", SHA256: "076cb04a21377675bcf009b8d1dd83006ce2464aa537e37bce1faf6d3504f554", Format: "zip"},
	{GOOS: "darwin", GOARCH: "amd64", Name: "mihomo-darwin-amd64-v1-v1.19.34.gz", SHA256: "84af3a9ffd4699e02f14b89859c58b4fc380f6a2135037c6e88e6822347ae657", Format: "gz"},
	{GOOS: "darwin", GOARCH: "arm64", Name: "mihomo-darwin-arm64-v1.19.34.gz", SHA256: "1a7a20eca63fbbaec90137717465bfde488d0db2a3a79b8fadebf9b2545b6e4c", Format: "gz"},
	{GOOS: "linux", GOARCH: "amd64", Name: "mihomo-linux-amd64-v1-v1.19.34.gz", SHA256: "0c07340a01408d033dda4088ea2a4c1e4d82aeed7b2f84f7c046e93b6ff3290c", Format: "gz"},
	{GOOS: "linux", GOARCH: "arm64", Name: "mihomo-linux-arm64-v1.19.34.gz", SHA256: "daaf78a6240a282cdfd75bcbf98fe321f6bd52765cc29e79f344191198f0b50f", Format: "gz"},
}

// releaseBase is where the pinned release's files are.
const releaseBase = "https://github.com/MetaCubeX/mihomo/releases/download/" + Version + "/"

func init() {
	for i := range Assets {
		Assets[i].URL = releaseBase + Assets[i].Name
	}
}

// AssetFor is the pinned download for goos/goarch; ErrUnsupported for
// none.
func AssetFor(goos, goarch string) (Asset, error) {
	for _, a := range Assets {
		if a.GOOS == goos && a.GOARCH == goarch {
			return a, nil
		}
	}
	return Asset{}, ErrUnsupported
}
