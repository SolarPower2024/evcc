package logfile

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/logstash"
	jww "github.com/spf13/jwalterweatherman"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var noon = time.Date(2026, 10, 5, 12, 0, 0, 0, time.Local)

// setup starts from nothing with a folder that does not exist yet, today is 2026-10-05
func setup(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "logs")

	start = func() {} // the tests call Flush and clean
	now = func() time.Time { return noon }
	Folder = func() string { return d }
	_, seq = logstash.Since(0, 0)
	cfg, dir, day, full, cleaned, failed, sizeLimit = defaults, "", "", "", "", nil, 1<<30
	t.Cleanup(func() { cfg = defaults; _ = settings.Delete(keys.LogFile) })

	return d
}

func put(t *testing.T, dir, name string, size int) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644))
}

func names(dir string) []string {
	var res []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		res = append(res, e.Name())
	}
	return res
}

func read(t *testing.T, name string) string {
	t.Helper()
	f, err := Open(name)
	require.NoError(t, err)
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(name, ".gz") {
		r, err = gzip.NewReader(f)
		require.NoError(t, err)
	}
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
}

func TestFolderFor(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	for _, tc := range []struct{ config, db, want string }{
		{root, "/var/lib/evcc/evcc.db", filepath.Join(root, "logs")},
		{root + "/none", "/var/lib/evcc/evcc.db", filepath.Join("/var/lib/evcc", "logs")},
		{file, "/var/lib/evcc/evcc.db", filepath.Join("/var/lib/evcc", "logs")},
		{root + "/none", "", ""},
		{root + "/none", ":memory:", ""},
		{root + "/none", "file::memory:?cache=shared", ""},
	} {
		assert.Equal(t, tc.want, folderFor(tc.config, tc.db), "%+v", tc)
	}
}

// TestSetting: off without a stored one, on again after a restart, an invalid one is refused
func TestSetting(t *testing.T) {
	d := setup(t)
	Restore()
	Flush()
	assert.Equal(t, State{Config: defaults, Dir: d, List: []File{}}, Status())
	assert.NoDirExists(t, d, "nothing written")

	for _, c := range []Config{{true, "loud", 14}, {true, "", 14}, {true, "debug", 0}, {true, "debug", 91}} {
		assert.Error(t, Set(c), "%+v", c)
	}
	assert.False(t, settings.Exists(keys.LogFile))

	require.NoError(t, Set(Config{true, "INFO", 30}))
	cfg = defaults
	Restore()
	assert.Equal(t, Config{true, "info", 30}, Status().Config)

	settings.SetString(keys.LogFile, `{"enabled":true,"level":"loud","days":14}`)
	Restore()
	assert.False(t, Status().Enabled)
}

// TestLines: the buffer first, each line once and in order, from the level on, over changes of the setting
func TestLines(t *testing.T) {
	setup(t)
	log := util.NewLogger("tstfile").Redact("pwd") // the replacement is as long
	log.DEBUG.Print("one pwd")
	log.INFO.Print("two")
	log.TRACE.Print("not at debug")
	log.INFO.Print("three\n")

	require.NoError(t, Set(Config{true, "debug", 14}))
	log.DEBUG.Print("four")
	require.NoError(t, Set(Config{true, "info", 14}))
	log.DEBUG.Print("not at info")
	require.NoError(t, Set(Config{false, "info", 14}))
	assert.False(t, Status().List[0].Current, "switched off")
	log.INFO.Print("while off")
	require.NoError(t, Set(Config{true, "info", 14}))
	assert.True(t, Status().List[0].Current)

	// without area and time
	got := regexp.MustCompile("(?m)^.*:\\d\\d (evcc .*, )?").ReplaceAllString(read(t, "evcc-2026-10-05.log"), "")
	assert.Equal(t, "level debug\none ***\ntwo\nthree\nfour\nlevel info\nlevel info\nwhile off\n", got)
}

// TestDays: a new day has a file of its own, the days before are packed and deleted after the retention
func TestDays(t *testing.T) {
	d := setup(t)
	put(t, d, "evcc-2026-09-28.log", 1)    // 8th day: deleted
	put(t, d, "evcc-2026-09-29.log.gz", 1) // 7th day counting today: kept
	put(t, d, "evcc-2026-10-03.log", 1)    // left by a stop while packing
	put(t, d, "evcc-2026-10-03.log.gz", 1)
	put(t, d, "evcc-2026-09-20.log.gz.tmp", 1) // the same, its day is gone
	put(t, d, "notes.txt", 1)

	require.NoError(t, Set(Config{true, "info", 7}))
	util.NewLogger("tstfile").INFO.Print("day one")
	Flush()
	clean()
	assert.Equal(t, []string{"evcc-2026-09-29.log.gz", "evcc-2026-10-03.log.gz", "evcc-2026-10-05.log", "notes.txt"}, names(d))
	assert.Equal(t, "\x00", read(t, "evcc-2026-10-03.log.gz"))

	now = func() time.Time { return noon.AddDate(0, 0, 1) }
	Flush()
	clean()
	assert.Equal(t, []string{"evcc-2026-10-03.log.gz", "evcc-2026-10-05.log.gz", "evcc-2026-10-06.log", "notes.txt"}, names(d))
	assert.Contains(t, read(t, "evcc-2026-10-05.log.gz"), "day one")
	assert.Equal(t, "evcc-2026-10-06.log", Status().List[0].Name, "newest first")
}

// TestSizeLimit: the oldest go with a warning, those over the retention without; today's file stays
// and pauses with a note until the next day
func TestSizeLimit(t *testing.T) {
	d := setup(t)
	put(t, d, "evcc-2026-09-01.log.gz", 20000) // over the retention
	put(t, d, "evcc-2026-10-02.log.gz", 6000)
	put(t, d, "evcc-2026-10-03.log.gz", 6000)
	put(t, d, "evcc-2026-10-04.log.gz", 6000)
	sizeLimit = 14000

	require.NoError(t, Set(Config{true, "info", 14}))
	_, mark := logstash.Since(0, 0)
	clean()
	assert.Equal(t, []string{"evcc-2026-10-03.log.gz", "evcc-2026-10-04.log.gz", "evcc-2026-10-05.log"}, names(d))
	warns, _ := logstash.Since(mark, jww.LevelWarn)
	assert.Equal(t, 1, strings.Count(warns, "\n"), warns)
	assert.Contains(t, warns, "deleted evcc-2026-10-02.log.gz")

	sizeLimit, cleaned = 10, ""
	clean()
	assert.Equal(t, []string{"evcc-2026-10-05.log"}, names(d))
	util.NewLogger("tstfile").ERROR.Print("during the pause")
	got := read(t, "evcc-2026-10-05.log")
	assert.Contains(t, got, "paused until the next day")
	assert.NotContains(t, got, "during the pause")

	now = func() time.Time { return noon.AddDate(0, 0, 1) }
	Flush()
	assert.Contains(t, read(t, "evcc-2026-10-06.log"), "during the pause")

	cleaned = ""
	clean()
	util.NewLogger("tstfile").ERROR.Print("second pause")
	assert.NotContains(t, read(t, "evcc-2026-10-06.log"), "second pause")
	sizeLimit = 1 << 30
	require.NoError(t, Set(Config{true, "info", 14}))
	assert.Contains(t, read(t, "evcc-2026-10-06.log"), "second pause", "a new setting ends the pause")
}

// TestFailure: a folder that cannot be written is shown, the setting stays on, the next setting tries again
func TestFailure(t *testing.T) {
	d := setup(t)
	require.NoError(t, os.WriteFile(d, nil, 0o644)) // a file in the way
	require.NoError(t, Set(Config{true, "info", 14}))
	assert.True(t, Status().Enabled)
	assert.NotEmpty(t, Status().Error)

	require.NoError(t, os.Remove(d))
	Flush()
	assert.NoDirExists(t, d, "off until the next setting or start")
	require.NoError(t, Set(Config{true, "info", 14}))
	assert.Empty(t, Status().Error)

	// failing while running
	require.NoError(t, os.RemoveAll(d))
	require.NoError(t, os.WriteFile(d, nil, 0o644))
	util.NewLogger("tstfile").INFO.Print("not written")
	Flush()
	assert.NotEmpty(t, Status().Error)

	Folder = func() string { return "" }
	require.NoError(t, Set(Config{true, "info", 14}))
	assert.NotEmpty(t, Status().Error)
}

// TestConcurrent: lines of other goroutines while the file is switched on and written end up in it
// once and in order
func TestConcurrent(t *testing.T) {
	setup(t)
	log := util.NewLogger("tstfile")

	const writers, lines = 8, 500
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range lines {
				log.DEBUG.Printf("w%d-%d;", w, i)
			}
		})
	}
	require.NoError(t, Set(Config{true, "debug", 14}))
	for range 20 {
		Flush()
	}
	wg.Wait()

	next := make([]int, writers)
	for _, m := range regexp.MustCompile(`w(\d+)-(\d+);`).FindAllStringSubmatch(read(t, "evcc-2026-10-05.log"), -1) {
		w, _ := strconv.Atoi(m[1])
		i, _ := strconv.Atoi(m[2])
		require.Equal(t, next[w], i, "writer %d", w)
		next[w]++
	}
	for w := range writers {
		assert.Equal(t, lines, next[w], "writer %d", w)
	}
}

// TestOpenRejects: only regular files of the pattern in the folder
func TestOpenRejects(t *testing.T) {
	d := setup(t)
	put(t, d, "other.log", 1)
	require.NoError(t, os.Mkdir(filepath.Join(d, "evcc-2026-10-02.log"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(d, "other.log"), filepath.Join(d, "evcc-2026-10-03.log")))
	Restore()

	for _, name := range []string{"", "other.log", "../logs/other.log", "evcc-2026-10-01.log", "evcc-2026-10-02.log", "evcc-2026-10-03.log"} {
		_, err := Open(name)
		assert.ErrorIs(t, err, os.ErrNotExist, name)
	}
}
