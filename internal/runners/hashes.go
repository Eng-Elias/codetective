package runners

// pinnedSHA256 pins the SHA256 of every scanner release artifact we
// distribute, keyed by asset basename. Auto-downloaded binaries are
// executed — a security tool cannot run unverified code. Values are
// computed from the official GitHub release artifacts; update together
// with the pinned versions and packaging/tools.lock.
var pinnedSHA256 = map[string]string{
	// opengrep v2.1.0
	"opengrep_linux_x86":     "d6a68a84c01a3d8ee933f60847decf1b4d0fd7791a26833b32b95922baf28974",
	"opengrep_linux_aarch64": "3abfc87d66f208efd143a1b408d489af934cea7d9968ab1f37dca001f9886092",
	"opengrep_osx_x86":       "4009b6fa5c45e027835b54837eedf7aa5ea7d778c77a9f98f27cfbc463b2a0da",
	"opengrep_osx_arm64":     "0beb60121c3f1702c0aee34c0a7ca02599902f16676f54e4a95f317838f19bdd",
	// trivy v0.76.2
	"trivy_0.76.2_Linux-64bit.tar.gz": "bc0fc726e017b8927a62b2d3531d7a84ee01769daf5c99ed866dced54089fdbf",
	"trivy_0.76.2_Linux-ARM64.tar.gz": "ab9d51f86e6a5fb936f605faff6b593ac51bc378fff4d3e8b9d58358b9c367c3",
	"trivy_0.76.2_macOS-64bit.tar.gz": "e08bb9ea449ecf66c6bfb03cbb8697c503ff33d35fc585c9747e3eaeb7ed4c7b",
	"trivy_0.76.2_macOS-ARM64.tar.gz": "ae7ea358326960406b703c77b2ac490190797d80b306b5b50c2a27221da0a5b8",
	// zizmor v1.33.1
	"zizmor-x86_64-unknown-linux-gnu.tar.gz":  "3e6a301c7a820a2501915f5a9de8c0486da82bdec7965f068477538a98743d43",
	"zizmor-aarch64-unknown-linux-gnu.tar.gz": "aa487c792a7cbbe86e4f8dccd3b66de33b3b51813c090aaa0842d7ea08a3fc35",
	"zizmor-x86_64-apple-darwin.tar.gz":       "8b609d38243c6dd6ddd29bf93d02d886eb507383fe4735b1cde73e66e4de4f29",
	"zizmor-aarch64-apple-darwin.tar.gz":      "68516d45723aac36e9c87c47d56e8418009fcb919c6ceb44514d85b9d0c1c011",
}
