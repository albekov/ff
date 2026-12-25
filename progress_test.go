package ff

import (
	"strings"
	"testing"
	"time"
)

// A real sequence from ffmpeg: the position becomes N/A partway through.
const progressLog = `frame=0
fps=0.00
stream_0_0_q=0.0
bitrate=   0.1kbits/s
total_size=48
out_time_us=3111474
out_time_ms=3111474
out_time=00:00:03.111474
dup_frames=0
drop_frames=0
speed=6.22x
progress=continue
frame=67
fps=66.97
bitrate=N/A
total_size=48
out_time_us=N/A
out_time_ms=N/A
out_time=N/A
dup_frames=1
drop_frames=2
speed=N/A
progress=continue
frame=150
fps=110.54
bitrate= 127.1kbits/s
total_size=79434
out_time_us=5000000
out_time_ms=5000000
out_time=00:00:05.000000
speed=1.36e+03x
progress=end
`

func readProgress(total time.Duration, success bool) []Progress {
	var got []Progress
	p := newProgressReader(total, func(p Progress) { got = append(got, p) })
	p.read(strings.NewReader(progressLog))
	p.finish(success)
	return got
}

func TestProgress(t *testing.T) {
	got := readProgress(5*time.Second, true)
	if len(got) != 3 {
		t.Fatalf("got %d reports, want 3", len(got))
	}
	first, second, last := got[0], got[1], got[2]
	if first.OutTime != 3111474*time.Microsecond || int(first.Percent) != 62 || first.Speed != 6.22 ||
		first.Bitrate != 100 || first.ETA.Round(time.Millisecond) != 304*time.Millisecond || first.Done {
		t.Errorf("first: %+v", first)
	}
	if second.OutTime != first.OutTime || second.Percent != first.Percent || second.Frame != 67 ||
		second.DupFrames != 1 || second.DropFrames != 2 {
		t.Errorf("second: %+v", second)
	}
	if !last.Done || last.Percent != 100 || last.ETA != 0 || last.Speed != 1360 || last.TotalSize != 79434 {
		t.Errorf("last: %+v", last)
	}
}

func TestProgressFailedJobIsNotComplete(t *testing.T) {
	got := readProgress(5*time.Second, false)
	if last := got[len(got)-1]; !last.Done || last.Percent != 99 {
		t.Errorf("last: %+v", last)
	}
}

func TestProgressUnknownDuration(t *testing.T) {
	for _, p := range readProgress(0, true) {
		if p.Percent != -1 || p.ETA != -1 {
			t.Errorf("got %+v", p)
		}
	}
}

func TestProgressLowEstimate(t *testing.T) {
	got := readProgress(time.Second, true)
	if got[0].Percent != 99 || got[0].ETA != -1 || got[2].Percent != 100 {
		t.Errorf("got %+v", got)
	}
}

func TestProgressNothingReported(t *testing.T) {
	p := newProgressReader(time.Second, func(p Progress) { t.Errorf("unexpected report %+v", p) })
	p.read(strings.NewReader(""))
	p.finish(false)
}
