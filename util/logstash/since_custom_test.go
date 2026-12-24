package logstash

import (
	"testing"

	jww "github.com/spf13/jwalterweatherman"
	"github.com/stretchr/testify/assert"
)

// TestSince: the new lines of both buffers in the order they came, also once the buffers wrapped
func TestSince(t *testing.T) {
	l := New(3)
	write := func(lines ...string) {
		for _, s := range lines {
			_, _ = l.Write([]byte(s))
		}
	}

	text, seq := l.since(0, jww.LevelTrace)
	assert.Empty(t, text)

	write("[a] TRACE 1", "[b] INFO 2\n", "[a] TRACE 3")
	text, seq = l.since(seq, jww.LevelTrace)
	assert.Equal(t, "[a] TRACE 1\n[b] INFO 2\n[a] TRACE 3\n", text)

	write("[b] INFO 4", "[b] DEBUG 5", "[a] TRACE 6")
	text, _ = l.since(seq, jww.LevelInfo)
	assert.Equal(t, "[b] INFO 4\n", text)

	write("[b] INFO 7", "[b] INFO 8")
	text, seq = l.since(seq, jww.LevelTrace)
	assert.Equal(t, "[b] DEBUG 5\n[a] TRACE 6\n[b] INFO 7\n[b] INFO 8\n", text)
	assert.EqualValues(t, 8, seq)
}
