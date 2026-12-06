package metrics

import (
	"testing"
	"time"
)

// setLocal sets time.Local for the test and restores it on cleanup.
// time.Local is process-global: not usable together with t.Parallel.
func setLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })
}
