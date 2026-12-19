package remote

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

// Run alone so other packages' test cases cannot affect process-wide samples.
// RELAY_TEST_SSH_LOAD=1 go test -parallel=4 -count=1 -v -run '^TestRecoveryLoad$' ./internal/desktop/remote
func TestRecoveryLoad(t *testing.T) {
	if os.Getenv("RELAY_TEST_SSH_LOAD") != "1" {
		t.Skip("set RELAY_TEST_SSH_LOAD=1 for the loopback SSH load test")
	}
	for batch := 0; batch <= 10; batch++ {
		// The parent waits for parallel children and all their SSH cleanup hooks.
		if !t.Run(fmt.Sprintf("batch-%02d", batch), func(t *testing.T) {
			for i := range 20 {
				t.Run(fmt.Sprintf("connection-%02d", i), func(t *testing.T) {
					t.Parallel()
					if i%2 == 0 {
						TestRecoverySessionReuse(t)
					} else {
						TestCancelRecoverySession(t)
					}
				})
			}
		}) {
			return
		}
		fds, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		status, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		_, after, ok := strings.Cut(string(status), "VmRSS:")
		if !ok {
			t.Fatal("VmRSS unavailable")
		}
		rss, _, _ := strings.Cut(after, "\n")
		t.Logf("sample=%d goroutines=%d fds=%d rss=%s", batch, runtime.NumGoroutine(), len(fds), strings.TrimSpace(rss))
	}
}
