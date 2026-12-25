package ff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEstimateDuration(t *testing.T) {
	lengths := map[string]time.Duration{"v20": 20 * time.Second, "a12": 12 * time.Second}
	tests := []struct {
		args string
		want float64 // seconds, 0 = unknown
	}{
		{"-i v20 out", 20},
		{"-ss 5 -t 6 -i v20 out", 6},
		{"-ss 5 -to 9 -i v20 out", 4},
		{"-ss 15 -t 10 -i v20 out", 5},
		{"-i v20 -ss 5 out", 15},
		{"-i v20 -ss 5 -to 00:00:09 out", 4},
		{"-ss 5 -i v20 -t 3 out", 3},
		{"-i v20 -t 3 -to 9 out", 3},
		{"-i v20 -ss 30 out", 0},
		{"-i v20 -i a12 out", 20},
		{"-i a12 -i v20 out", 20},
		{"-i v20 -i a12 -shortest out", 12},
		{"-i a12 -i v20 -shortest out", 12},
		{"-i v20 -i logo out", 20},
		{"-loop 1 -i logo -i a12 -shortest out", 12},
		{"-loop 1 -t 5 -i logo out", 5},
		{"-i live -t 60 out", 60},
		{"-i live out", 0},
		{"-f lavfi -i v20 out", 0},
		{"-f lavfi -i v20 -i a12 out", 12},
		{"-i v20 -t 3 out1 -t 5 out2", 0},
		{"-i v20 -t soon out", 0},
		{"-sseof -5 -i v20 out", 0},
		{"-stream_loop 2 -i v20 out", 0},
		{"-version", 0},
		{"-i", 0},
		{"", 0},
	}
	for _, tt := range tests {
		got := estimateDuration(strings.Fields(tt.args), func(in string) time.Duration { return lengths[in] })
		if got != secondsToDuration(tt.want) {
			t.Errorf("%q: got %v, want %vs", tt.args, got, tt.want)
		}
	}
}

func TestParseTime(t *testing.T) {
	tests := map[string]time.Duration{
		"5": 5 * time.Second, "5.25": 5250 * time.Millisecond, "5s": 5 * time.Second,
		"200ms": 200 * time.Millisecond, "200us": 200 * time.Microsecond,
		"01:30": 90 * time.Second, "01:02:03.5": time.Hour + 2*time.Minute + 3500*time.Millisecond,
	}
	for in, want := range tests {
		if got, ok := parseTime(in); !ok || got != want {
			t.Errorf("%q: got %v, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "-5", "x", "1:2:3:4", "nan", "inf", "1:"} {
		if got, ok := parseTime(in); ok {
			t.Errorf("%q: got %v, want failure", in, got)
		}
	}
}

func TestCanProbe(t *testing.T) {
	skipOnWindows(t, "needs mkfifo and Unix paths")
	dir := t.TempDir()
	file := filepath.Join(dir, "a.mp4")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if out, err := exec.Command("mkfifo", fifo).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v %s", err, out)
	}
	tests := map[string]bool{
		file: true, "file:" + file: true, "http://x/a.mp4": true, "HTTPS://x/a.mp4": true,
		fifo: false, dir: false, "-": false, "": false, "pipe:0": false, "rtsp://x": false,
		"/dev/null": false, filepath.Join(dir, "missing.mp4"): false,
	}
	for in, want := range tests {
		if got := canProbe(in); got != want {
			t.Errorf("canProbe(%q) = %v", in, got)
		}
	}
}

func TestDetectDurationWithRealFiles(t *testing.T) {
	needFFmpeg(t)
	video, audio := clip(t, "4"), tone(t, "2")
	src := []string{"-f", "lavfi", "-i", "testsrc=s=64x64:d=1", "-frames:v", "1", "-update", "1"}
	png, jpg := generate(t, "logo.png", src...), generate(t, "logo.jpg", src...)
	tests := []struct {
		name string
		args []string
		want time.Duration
	}{
		{"one input", []string{"-i", video, "o.mp4"}, 4 * time.Second},
		{"trim", []string{"-ss", "1", "-i", video, "-t", "2", "o.mp4"}, 2 * time.Second},
		{"two files", []string{"-i", video, "-i", audio, "o.mp4"}, 4 * time.Second},
		{"shortest", []string{"-i", video, "-i", audio, "-shortest", "o.mp4"}, 2 * time.Second},
		{"png logo", []string{"-i", video, "-i", png, "-shortest", "o.mp4"}, 4 * time.Second},
		{"jpg cover", []string{"-loop", "1", "-i", jpg, "-i", audio, "-shortest", "o.mp4"}, 2 * time.Second},
	}
	for _, tt := range tests {
		got := (&Client{}).detectDuration(context.Background(), tt.args)
		if (got - tt.want).Abs() > 100*time.Millisecond {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}
