package ff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func skipOnWindows(t *testing.T, reason string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("not on Windows: " + reason)
	}
}

// needFFmpeg skips the test if the real binaries are not installed.
func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not installed", bin)
		}
	}
}

// generate creates a media file with ffmpeg and returns its path.
func generate(t *testing.T, name string, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	full := append([]string{"-v", "error", "-nostdin", "-y"}, args...)
	if out, err := exec.Command("ffmpeg", append(full, path)...).CombinedOutput(); err != nil {
		t.Fatalf("generate %s: %v\n%s", name, err, out)
	}
	return path
}

func clip(t *testing.T, seconds string) string {
	return generate(t, "clip.mp4",
		"-f", "lavfi", "-i", "testsrc=s=320x180:r=30:d="+seconds,
		"-f", "lavfi", "-i", "sine=d="+seconds,
		"-c:v", "mpeg4", "-c:a", "aac")
}

func tone(t *testing.T, seconds string) string {
	return generate(t, "tone.m4a", "-f", "lavfi", "-i", "sine=d="+seconds, "-c:a", "aac")
}

// script writes an executable shell script that stands in for a binary.
func script(t *testing.T, body string) string {
	t.Helper()
	skipOnWindows(t, "needs a shell")
	path := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// chdir changes the working directory until the end of the test.
func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	})
}

func TestFile(t *testing.T) {
	needFFmpeg(t)
	src := clip(t, "2")
	names := []string{"-a.mp4"}
	if runtime.GOOS != "windows" { // which does not allow colons in names
		names = append(names, "Movie: Part 2.mp4")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			chdir(t, t.TempDir()) // the names are only special without a directory
			out := "-out " + name
			var got []Progress
			err := Run(context.Background(), []string{"-i", File(src), "-c", "copy", File(name)}, nil)
			if err != nil {
				t.Fatalf("output: %v", err)
			}
			err = Run(context.Background(), []string{"-i", File(name), "-c", "copy", File(out)},
				&RunOptions{OnProgress: func(p Progress) { got = append(got, p) }})
			if err != nil {
				t.Fatalf("input: %v", err)
			}
			if len(got) == 0 || got[len(got)-1].Percent != 100 { // -1 if the duration was not detected
				t.Errorf("progress: %+v", got)
			}

			entries, err := os.ReadDir(".")
			if err != nil {
				t.Fatal(err)
			}
			var files []string
			for _, e := range entries {
				files = append(files, e.Name())
			}
			want := []string{name, out}
			slices.Sort(want)
			if !slices.Equal(files, want) {
				t.Errorf("files: got %q, want %q", files, want)
			}
			for _, f := range want {
				info, err := Probe(context.Background(), File(f))
				if err != nil {
					t.Errorf("probe: %v", err)
				} else if d := info.Format.Duration; (d - 2*time.Second).Abs() > 100*time.Millisecond {
					t.Errorf("probe %q: duration %v", f, d)
				}
			}
		})
	}
}

func TestErrorMessage(t *testing.T) {
	err := &Error{
		Tool:   "ffmpeg",
		Args:   []string{"-headers", "secret"},
		Stderr: "one\ntwo\n\nthree\nfour\n",
		Err:    errors.New("exit status 1"),
	}
	if got, want := err.Error(), "ffmpeg: exit status 1: two; three; four"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTailBuffer(t *testing.T) {
	var b tailBuffer
	b.Write([]byte(strings.Repeat("a", maxTail)))
	b.Write([]byte("end"))
	if s := b.String(); len(s) != maxTail || !strings.HasSuffix(s, "aend") {
		t.Errorf("len %d, suffix %q", len(s), s[len(s)-4:])
	}
}

func TestBinaryNotFound(t *testing.T) {
	c := &Client{FFmpegPath: "ff-no-such-binary", FFprobePath: "ff-no-such-binary"}
	_, probeErr := c.Probe(context.Background(), "x")
	runErr := c.Run(context.Background(), []string{"-version"}, nil)
	for _, err := range []error{probeErr, runErr} {
		var e *Error
		if !errors.Is(err, exec.ErrNotFound) || !errors.As(err, &e) || e.ExitCode != -1 {
			t.Errorf("got %#v", err)
		}
	}
}
