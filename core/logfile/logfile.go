// Package logfile writes the log in daily files (custom extension), set in the ui on the log
// page. Every 2 seconds the new lines of the log page's buffer (already redacted) are appended to
// <dir>/evcc-YYYY-MM-DD.log. Once an hour the days before are packed and files over the retention
// or the size limit deleted. Without a stored setting nothing is written and no folder created.
package logfile

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/logstash"
)

// Config is the stored setting
type Config struct {
	Enabled bool   `json:"enabled"`
	Level   string `json:"level"` // error, warn, info, debug or trace
	Days    int    `json:"days"`  // retention, counting today
}

// File is a file of the folder
type File struct {
	Name    string `json:"name"`
	Day     string `json:"day"` // YYYY-MM-DD
	Size    int64  `json:"size"`
	Current bool   `json:"current"` // the one being written
}

// State is what the ui shows
type State struct {
	Config
	Dir   string `json:"dir"`
	List  []File `json:"list"` // newest first
	Error string `json:"error,omitempty"`
}

var (
	nameRE   = regexp.MustCompile(`^evcc-(\d{4}-\d{2}-\d{2})\.log(\.gz)?$`)
	defaults = Config{Level: "debug", Days: 14}

	// replaced in tests, also of the server
	now             = time.Now
	Folder          = func() string { return folderFor("/config", db.FilePath()) }
	sizeLimit int64 = 1 << 30 // all files together

	start = sync.OnceFunc(func() {
		every := func(f func()) {
			for range time.Tick(2 * time.Second) {
				f()
			}
		}
		go every(Flush)
		go every(clean) // on its own, packing a day takes a while
	})

	setMu   sync.Mutex // saving and applying one setting belong together
	mu      sync.Mutex // guards all below
	cfg     = defaults
	dir     string
	seq     uint64 // of the last line written
	day     string // of the last write, empty after a new setting
	full    string // day whose file alone reached the size limit, paused until the next
	cleaned string // hour of the last clean-up
	failed  error  // why nothing is written, kept until the next setting or start
)

// folderFor returns /config/logs where /config is a folder (the add-on, reachable through its
// share), else logs next to the database file. Empty without either, e.g. an in-memory database.
func folderFor(config, file string) string {
	if fi, err := os.Stat(config); err == nil && fi.IsDir() {
		return filepath.Join(config, "logs")
	}
	if file == "" || strings.Contains(file, ":memory:") || strings.Contains(file, "mode=memory") {
		return ""
	}
	return filepath.Join(filepath.Dir(file), "logs")
}

func (c Config) validate() error {
	if !slices.Contains([]string{"error", "warn", "info", "debug", "trace"}, c.Level) {
		return fmt.Errorf("invalid log level: %q", c.Level)
	}
	if c.Days < 1 || c.Days > 90 {
		return fmt.Errorf("invalid retention: %d days, allowed 1 to 90", c.Days)
	}
	return nil
}

// Restore applies the stored setting
func Restore() {
	c := defaults
	if err := settings.Json(keys.LogFile, &c); err != nil || c.validate() != nil {
		c = defaults
	}
	apply(c)
}

// Set stores and applies the setting
func Set(c Config) error {
	c.Level = strings.ToLower(c.Level)
	if err := c.validate(); err != nil {
		return err
	}
	setMu.Lock()
	defer setMu.Unlock()
	if err := settings.SetJson(keys.LogFile, c); err != nil {
		return err
	}
	apply(c)
	return nil
}

func apply(c Config) {
	Flush() // what came until now, with the setting until now

	mu.Lock()
	cfg, dir, day, full, cleaned, failed = c, Folder(), "", "", "", nil
	mu.Unlock()

	if c.Enabled {
		Flush() // the buffer, so the file is there at once
		start()
	}
}

// Flush appends the lines since the last one to today's file
func Flush() {
	mu.Lock()
	defer mu.Unlock()

	today := now().Format(time.DateOnly)
	if !cfg.Enabled || failed != nil || full == today {
		return
	}

	text, last := logstash.Since(seq, logstash.LogLevelToThreshold(cfg.Level))
	if day != today {
		text = fmt.Sprintf("[logfil] INFO %s evcc %s, level %s\n", now().Format("2006/01/02 15:04:05"), util.FormattedVersion(), cfg.Level) + text
	}

	if text != "" {
		if failed = write(filepath.Join(dir, "evcc-"+today+".log"), text); failed != nil {
			util.NewLogger("logfil").ERROR.Printf("log file switched off: %v", failed)
			return
		}
	}
	seq, day = last, today
}

func write(path, text string) error {
	if dir == "" {
		return errors.New("no folder for the log files")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

// list returns the files of the folder, newest first
func list(dir string) []File {
	res := []File{} // [] for the ui, not null
	entries, _ := os.ReadDir(dir)
	for _, e := range slices.Backward(entries) { // sorted by name, so by day
		m := nameRE.FindStringSubmatch(e.Name())
		if fi, err := e.Info(); m != nil && err == nil && fi.Mode().IsRegular() {
			res = append(res, File{Name: e.Name(), Day: m[1], Size: fi.Size()})
		}
	}
	return res
}

// clean packs the days before and deletes what is over the retention or the size limit, once an
// hour. Without the lock, so writing goes on meanwhile; it runs from its ticker only.
func clean() {
	mu.Lock()
	t, c, dir, paused := now(), cfg, dir, full
	hour := t.Format("2006-01-02 15")
	due := c.Enabled && failed == nil && hour != cleaned
	cleaned = hour
	mu.Unlock()

	if !due {
		return
	}

	log := util.NewLogger("logfil")
	today, first := t.Format(time.DateOnly), t.AddDate(0, 0, 1-c.Days).Format(time.DateOnly)

	// left by a stop while packing
	tmp, _ := filepath.Glob(filepath.Join(dir, "evcc-*.log.gz.tmp"))
	for _, name := range tmp {
		_ = os.Remove(name)
	}

	for _, f := range list(dir) {
		if f.Day < today && f.Day >= first && !strings.HasSuffix(f.Name, ".gz") {
			if err := pack(filepath.Join(dir, f.Name)); err != nil {
				log.WARN.Printf("log file %s not packed: %v", f.Name, err)
			}
		}
	}

	var size int64
	for _, f := range list(dir) { // newest first: from the first over the limit on all go
		size += f.Size
		over := size > sizeLimit

		switch {
		case f.Day < first, f.Day < today && over:
			if err := os.Remove(filepath.Join(dir, f.Name)); err != nil {
				log.WARN.Printf("log file %s not deleted: %v", f.Name, err)
			} else if f.Day >= first { // the retention deletes without a word
				log.WARN.Printf("log files over %d MB, deleted %s", sizeLimit>>20, f.Name)
			}
		case over && f.Day == today && paused != today:
			log.WARN.Printf("log file reached %d MB, paused until the next day", sizeLimit>>20)
			Flush() // the note into the file
			mu.Lock()
			full = today
			mu.Unlock()
		}
	}
}

// pack compresses a file and deletes the original. The temporary name keeps a half packed file out
// of the list and the download; stopped in between, the next run starts over.
func pack(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	tmp := path + ".gz.tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return errors.Join(err, in.Close())
	}

	zw := gzip.NewWriter(out)
	_, err = io.Copy(zw, in)
	err = errors.Join(err, zw.Close(), out.Sync(), out.Close(), in.Close())
	if err == nil {
		err = os.Rename(tmp, path+".gz")
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return os.Remove(path)
}

// Status returns the setting and the files
func Status() State {
	mu.Lock()
	defer mu.Unlock()

	res := State{Config: cfg, Dir: dir, List: list(dir)}
	if failed != nil {
		res.Error = failed.Error()
	} else if cfg.Enabled && len(res.List) > 0 {
		res.List[0].Current = res.List[0].Day == day
	}
	return res
}

// Open opens a file of the folder for download, today's with the lines up to now. Every other name
// is os.ErrNotExist.
func Open(name string) (*os.File, error) {
	Flush()

	mu.Lock()
	defer mu.Unlock()

	if !slices.ContainsFunc(list(dir), func(f File) bool { return f.Name == name }) {
		return nil, os.ErrNotExist
	}
	return os.Open(filepath.Join(dir, name))
}
