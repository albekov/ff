package ff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
	path := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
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
