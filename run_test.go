package ff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const stubbornEnv = "FF_TEST_STUBBORN"

// TestMain lets the test binary stand in for an ffmpeg that sends one progress
// report and ignores interrupts. Unlike script, this also works on Windows.
func TestMain(m *testing.M) {
	if os.Getenv(stubbornEnv) != "" {
		signal.Ignore(os.Interrupt)
		fmt.Print("out_time_us=1000000\nprogress=continue\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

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

// The progress pipe depends on Stdout, and must never mix with the media.
func TestRunProgressWithAndWithoutStdout(t *testing.T) {
	needFFmpeg(t)
	in := File(clip(t, "2"))
	dir := t.TempDir()
	run := func(t *testing.T, out string, stdout io.Writer) {
		t.Helper()
		var got []Progress
		err := Run(context.Background(),
			[]string{"-stats_period", "0.05", "-readrate", "4", "-i", in, "-c", "copy", "-f", "matroska", out},
			&RunOptions{Stdout: stdout, OnProgress: func(p Progress) { got = append(got, p) }})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) < 3 {
			t.Fatalf("got only %d reports", len(got))
		}
		if last := got[len(got)-1]; !last.Done || last.Percent != 100 {
			t.Errorf("last: %+v", last)
		}
	}
	check := func(t *testing.T, path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("progress=")) {
			t.Error("the output contains progress reports")
		}
		if info, err := Probe(context.Background(), File(path)); err != nil || len(info.Streams) != 2 {
			t.Errorf("output: %+v, %v", info, err)
		}
	}

	t.Run("nil", func(t *testing.T) {
		out := filepath.Join(dir, "nil.mkv")
		run(t, File(out), nil)
		check(t, out)
	})
	t.Run("writer", func(t *testing.T) {
		skipOnWindows(t, "Stdout is not supported")
		var buf bytes.Buffer
		run(t, "pipe:1", &buf)
		out := filepath.Join(dir, "writer.mkv")
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		check(t, out)
	})
	t.Run("file", func(t *testing.T) {
		skipOnWindows(t, "Stdout is not supported")
		out := filepath.Join(dir, "file.mkv")
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		run(t, "pipe:1", f)
		check(t, out)
	})
}

func TestRunRejectsStdoutOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only on Windows")
	}
	started := false
	err := Run(context.Background(), []string{"-version"},
		&RunOptions{Stdout: io.Discard, OnStart: func(int) { started = true }})
	if err == nil || !strings.Contains(err.Error(), "not supported on Windows") || started {
		t.Errorf("got %v, started %v", err, started)
	}
}

func TestRunOnStart(t *testing.T) {
	var pids []int
	var log bytes.Buffer
	reported := false
	err := (&Client{FFmpegPath: script(t, "echo $$ >&2\necho progress=continue")}).Run(context.Background(), nil, &RunOptions{
		Stderr: &log,
		OnStart: func(pid int) {
			if reported {
				t.Error("called after OnProgress")
			}
			pids = append(pids, pid)
		},
		OnProgress: func(Progress) { reported = true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(log.String()); len(pids) != 1 || strconv.Itoa(pids[0]) != want {
		t.Errorf("got pids %v, want one call with %s", pids, want)
	}
	if !reported {
		t.Error("no progress")
	}
}

func TestRunOnStartNotCalledOnFailedStart(t *testing.T) {
	opts := &RunOptions{OnStart: func(pid int) { t.Errorf("called with pid %d", pid) }}
	for _, path := range []string{"ff-no-such-binary", t.TempDir()} { // the second is found, but cannot be executed
		if err := (&Client{FFmpegPath: path}).Run(context.Background(), nil, opts); err == nil {
			t.Errorf("%s: no error", path)
		}
	}
}

func TestRunStdinToStdout(t *testing.T) {
	needFFmpeg(t)
	skipOnWindows(t, "Stdout is not supported")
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

// ffmpeg 6.1 to 8.0 exits with 0 when it refuses to overwrite a file.
func TestRunDoesNotOverwriteExitCodeZero(t *testing.T) {
	c := &Client{FFmpegPath: script(t, `echo "File 'o.mp4' already exists. Exiting." >&2`)}
	err := c.Run(context.Background(), []string{"-i", "in.mp4", "o.mp4"}, nil)
	var e *Error
	if !errors.As(err, &e) || e.ExitCode != 0 {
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
	skipOnWindows(t, "needs an interrupt")
	out := filepath.Join(t.TempDir(), "out.mp4")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var last Progress
	var pid int
	err := Run(ctx, []string{"-stats_period", "0.05", "-re", "-i", clip(t, "20"), "-c:v", "mpeg4", out},
		&RunOptions{
			OnStart: func(p int) { pid = p },
			OnProgress: func(p Progress) {
				last = p
				if p.OutTime > time.Second {
					cancel()
				}
			},
		})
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
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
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
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(stubbornEnv, "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelled time.Time
	err = (&Client{FFmpegPath: exe}).Run(ctx, nil, &RunOptions{
		StopTimeout: 300 * time.Millisecond,
		OnProgress: func(p Progress) {
			if !p.Done {
				cancelled = time.Now()
				cancel()
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(cancelled); took < 300*time.Millisecond || took > 3*time.Second {
		t.Errorf("took %v", took)
	}
}

// An interrupt that cannot be sent does not mean that ffmpeg is gone.
func TestStopOnCancelWhenInterruptFails(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Signals to a released process fail, but not with os.ErrProcessDone.
	if err := cmd.Process.Release(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(os.Interrupt); err == nil || errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal: got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	stop := func(timeout time.Duration, exited <-chan struct{}, abandon chan<- struct{}) <-chan bool {
		j := &job{cmd: cmd, opts: RunOptions{StopTimeout: timeout}}
		result := make(chan bool, 1)
		go func() { result <- j.stopOnCancel(ctx, exited, abandon) }()
		return result
	}
	t.Run("still running", func(t *testing.T) {
		exited, abandon := make(chan struct{}), make(chan struct{})
		result := stop(50*time.Millisecond, exited, abandon)
		select {
		case <-abandon:
		case <-time.After(5 * time.Second):
			t.Error("waits without a limit")
		}
		close(exited)
		if !<-result {
			t.Error("got false for a killed process")
		}
	})
	t.Run("finishes by itself", func(t *testing.T) {
		exited := make(chan struct{})
		result := stop(5*time.Second, exited, make(chan struct{}))
		time.AfterFunc(50*time.Millisecond, func() { close(exited) })
		if <-result {
			t.Error("got true, but nothing stopped the process")
		}
	})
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
	c := &Client{FFmpegPath: script(t, "exit 0")}
	done := make(chan error, 1)
	go func() {
		done <- c.Run(context.Background(), nil, &RunOptions{Stdin: r})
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
