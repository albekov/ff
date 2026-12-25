package ff

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Progress is one progress report. Values that ffmpeg stops reporting partway
// through a job keep their last known value.
type Progress struct {
	Frame      int64
	FPS        float64
	Bitrate    float64       // bits per second
	TotalSize  int64         // bytes written
	OutTime    time.Duration // position in the output
	DupFrames  int64
	DropFrames int64
	Speed      float64       // 1.0 = real time
	Percent    float64       // 0-100, or -1 if the duration is unknown
	ETA        time.Duration // -1 if unknown

	// Done marks the last report, sent after ffmpeg has exited. It does not mean
	// success: check the error returned by Run.
	Done bool
}

// progressReader turns the output of ffmpeg's -progress option into reports.
type progressReader struct {
	total   time.Duration // 0 if unknown
	fn      func(Progress)
	cur     Progress
	seen    bool
	stopped atomic.Bool // no more callbacks
}

func newProgressReader(total time.Duration, fn func(Progress)) *progressReader {
	if fn == nil {
		fn = func(Progress) {}
	}
	return &progressReader{total: total, fn: fn, cur: Progress{Percent: -1, ETA: -1}}
}

// read consumes r until EOF, sending every report except the last one.
func (p *progressReader) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		p.line(sc.Text())
	}
	// Keep draining after a malformed line, so ffmpeg never blocks on the pipe.
	_, _ = io.Copy(io.Discard, r)
}

func (p *progressReader) line(s string) {
	key, val, ok := strings.Cut(s, "=")
	if !ok {
		return
	}
	val = strings.TrimSpace(val)
	switch strings.TrimSpace(key) {
	case "frame":
		setInt(&p.cur.Frame, val)
	case "fps":
		setFloat(&p.cur.FPS, val, 1)
	case "bitrate":
		setFloat(&p.cur.Bitrate, strings.TrimSuffix(val, "kbits/s"), 1000)
	case "total_size":
		setInt(&p.cur.TotalSize, val)
	case "out_time_us", "out_time_ms": // both are in microseconds
		us, err := strconv.ParseInt(val, 10, 64)
		if d := time.Duration(us) * time.Microsecond; err == nil && d > p.cur.OutTime {
			p.cur.OutTime = d
		}
	case "dup_frames":
		setInt(&p.cur.DupFrames, val)
	case "drop_frames":
		setInt(&p.cur.DropFrames, val)
	case "speed":
		setFloat(&p.cur.Speed, strings.TrimSuffix(val, "x"), 1)
	case "progress": // ends each report
		p.seen = true
		p.estimate()
		if val != "end" && !p.stopped.Load() {
			p.fn(p.cur)
		}
	}
}

func (p *progressReader) estimate() {
	if p.total <= 0 {
		return
	}
	p.cur.Percent = min(99, 100*float64(p.cur.OutTime)/float64(p.total))
	p.cur.ETA = -1
	if left := p.total - p.cur.OutTime; left > 0 && p.cur.Speed > 0 {
		p.cur.ETA = secondsToDuration(left.Seconds() / p.cur.Speed)
	}
}

// finish sends the last report. It sends nothing if ffmpeg never reported.
func (p *progressReader) finish(success bool) {
	if !p.seen {
		return
	}
	p.cur.Done = true
	if success && p.total > 0 {
		p.cur.Percent = 100
		p.cur.ETA = 0
	}
	p.fn(p.cur)
}

func setInt(dst *int64, s string) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*dst = n
	}
}

func setFloat(dst *float64, s string, scale float64) {
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		*dst = f * scale
	}
}
