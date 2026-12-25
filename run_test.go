package ff

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunReportsProgress(t *testing.T) {
	needFFmpeg(t)
	out := filepath.Join(t.TempDir(), "out.mp4")
	var got []Progress
	err := Run(context.Background(),
		[]string{"-stats_period", "0.05", "-readrate", "4", "-i", clip(t, "3"), "-c:v", "mpeg4", out},
		&RunOptions{OnProgress: func(p Progress) { got = append(got, p) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 3 {
		t.Fatalf("got only %d reports", len(got))
	}
	midway := false
	for i, p := range got {
		if i > 0 && (p.Percent < got[i-1].Percent || p.OutTime < got[i-1].OutTime) {
			t.Errorf("report %d went backwards: %+v", i, p)
		}
		if p.Done != (i == len(got)-1) {
			t.Errorf("report %d: Done = %v", i, p.Done)
		}
		midway = midway || p.Percent > 10 && p.Percent < 90
	}
	if last := got[len(got)-1]; last.Percent != 100 || !midway {
		t.Errorf("midway %v, last %+v", midway, last)
	}
}

func TestRunStdinToStdout(t *testing.T) {
	needFFmpeg(t)
	mkv := generate(t, "in.mkv", "-i", clip(t, "1"), "-c", "copy")
	data, err := os.ReadFile(mkv)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	var last Progress
	err = Run(context.Background(), []string{"-i", "pipe:0", "-c", "copy", "-f", "matroska", "pipe:1"}, &RunOptions{
		Duration:   time.Second,
		Stdin:      bytes.NewReader(data),
		Stdout:     &stdout,
		Stderr:     &stderr,
		OnProgress: func(p Progress) { last = p },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !last.Done || last.Percent != 100 {
		t.Errorf("last: %+v", last)
	}
	if !strings.Contains(stderr.String(), "Input #0") {
		t.Errorf("log: %q", stderr.String())
	}
	out := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(out, stdout.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Streams) != 2 {
		t.Errorf("streams: %+v", info.Streams)
	}
}

func TestRunFailure(t *testing.T) {
	needFFmpeg(t)
	err := Run(context.Background(), []string{"-i", "/no/such/file.mp4", "out.mp4"},
		&RunOptions{OnProgress: func(Progress) {}}) // detection fails too
	var e *Error
	if !errors.As(err, &e) || e.ExitCode <= 0 || !strings.Contains(err.Error(), "No such file") {
		t.Errorf("got %v", err)
	}
}

func TestRunDoesNotOverwrite(t *testing.T) {
	needFFmpeg(t)
	in := clip(t, "1")
	err := Run(context.Background(), []string{"-i", in, "-c", "copy", tone(t, "1")}, nil)
	if err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("got %v", err)
	}
}

func TestRunFailedDetectionDoesNotAffectJob(t *testing.T) {
	needFFmpeg(t)
	c := &Client{FFprobePath: "ff-no-such-binary"}
	var last Progress
	err := c.Run(context.Background(), []string{"-i", clip(t, "1"), "-c", "copy", filepath.Join(t.TempDir(), "o.mp4")},
		&RunOptions{OnProgress: func(p Progress) { last = p }})
	if err != nil || !last.Done || last.Percent != -1 {
		t.Errorf("err %v, last %+v", err, last)
	}
}

func TestRunRejectsProgressFlag(t *testing.T) {
	if err := Run(context.Background(), []string{"-progress", "x"}, nil); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("got %v", err)
	}
}

func TestRunCancelKeepsOutputPlayable(t *testing.T) {
	needFFmpeg(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	c := &Client{FFmpegPath: script(t, "echo $$ > "+pidFile+"\nexec ffmpeg \"$@\" 3>&3")}
	out := filepath.Join(t.TempDir(), "out.mp4")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var last Progress
	err := c.Run(ctx, []string{"-stats_period", "0.05", "-re", "-i", clip(t, "20"), "-c:v", "mpeg4", out},
		&RunOptions{OnProgress: func(p Progress) {
			last = p
			if p.OutTime > time.Second {
				cancel()
			}
		}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if !last.Done || last.Percent >= 99 {
		t.Errorf("last: %+v", last)
	}
	info, err := Probe(context.Background(), out)
	if err != nil {
		t.Fatalf("output is not playable: %v", err)
	}
	if d := info.Format.Duration; d < 500*time.Millisecond || d > 15*time.Second {
		t.Errorf("duration: %v", d)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("process %d still exists: %v", pid, err)
	}
}

func TestRunAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	marker := filepath.Join(t.TempDir(), "started")
	err := (&Client{FFmpegPath: script(t, "touch "+marker)}).Run(ctx, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("ffmpeg was started")
	}
}

// runCancelled runs body as ffmpeg, cancels it, and checks how long Run takes.
func runCancelled(t *testing.T, body string, opts *RunOptions, atLeast, atMost time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := (&Client{FFmpegPath: script(t, body)}).Run(ctx, nil, opts)
	if took := time.Since(start); took < atLeast || took > atMost {
		t.Errorf("took %v, want %v to %v", took, atLeast, atMost)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestRunKillsAfterStopTimeout(t *testing.T) {
	runCancelled(t, "trap '' INT\nexec sleep 30",
		&RunOptions{StopTimeout: 300 * time.Millisecond}, 500*time.Millisecond, 3*time.Second)
}

func TestRunCancelWithBlockedWriter(t *testing.T) {
	r, w := io.Pipe() // nobody reads
	defer r.Close()
	runCancelled(t, "echo data\nexec sleep 30",
		&RunOptions{Stdout: w, StopTimeout: 300 * time.Millisecond}, 0, 3*time.Second)
}

func TestRunCancelWithOrphanHoldingPipes(t *testing.T) {
	runCancelled(t, "sleep 5 &\nexec sleep 30",
		&RunOptions{StopTimeout: 300 * time.Millisecond}, 0, 3*time.Second)
}

func TestRunDoesNotWaitForBlockedStdin(t *testing.T) {
	r, w := io.Pipe() // never written to
	defer w.Close()
	done := make(chan error, 1)
	go func() {
		done <- (&Client{FFmpegPath: script(t, "exit 0")}).Run(context.Background(), nil, &RunOptions{Stdin: r})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Run is blocked")
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error)  { return 0, f.err }
func (f failing) Write([]byte) (int, error) { return 0, f.err }

func TestRunCallerStreamErrors(t *testing.T) {
	want := errors.New("boom")
	run := func(body string, opts *RunOptions) error {
		return (&Client{FFmpegPath: script(t, body)}).Run(context.Background(), nil, opts)
	}
	if err := run("cat >/dev/null", &RunOptions{Stdin: failing{want}}); !errors.Is(err, want) {
		t.Errorf("stdin: got %v", err)
	}
	if err := run("echo data", &RunOptions{Stdout: failing{want}}); !errors.Is(err, want) {
		t.Errorf("stdout: got %v", err)
	}
	if err := run("echo log >&2", &RunOptions{Stderr: failing{want}}); err != nil {
		t.Errorf("stderr: got %v", err)
	}
}

func TestRunIgnoresUnreadStdin(t *testing.T) {
	big := bytes.NewReader(make([]byte, 1<<20))
	if err := (&Client{FFmpegPath: script(t, "exit 0")}).Run(context.Background(), nil, &RunOptions{Stdin: big}); err != nil {
		t.Errorf("got %v", err)
	}
}
