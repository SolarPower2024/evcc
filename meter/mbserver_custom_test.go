package meter

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// idleListener knows if the modbus test server waits in Accept. Stop sets the server's
// listener to nil without waiting for its accept goroutine, which then crashes on it when
// it is just about to call Accept again.
type idleListener struct {
	net.Listener
	waiting atomic.Bool
}

func (l *idleListener) Accept() (net.Conn, error) {
	l.waiting.Store(true)
	c, err := l.Listener.Accept()
	if err == nil {
		l.waiting.Store(false)
	}
	return c, err
}

// waitIdle returns once the server may be stopped, its clients are served
func (l *idleListener) waitIdle(t *testing.T) {
	t.Helper()
	require.Eventually(t, l.waiting.Load, 10*time.Second, time.Millisecond)
}
