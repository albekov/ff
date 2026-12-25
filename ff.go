// Package ff is a small wrapper around the ffmpeg and ffprobe commands.
//
// [Probe] returns typed information about a media file. [Run] runs ffmpeg with
// any arguments and reports progress while it works.
//
// Arguments and inputs have the full power of the ffmpeg command line,
// including access to files and the network. Do not pass untrusted values
// without checking them first.
package ff

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Client holds the locations of the ffmpeg and ffprobe binaries. The zero value
// is ready to use and finds both in PATH. A Client is safe for concurrent use
// as long as its fields are not modified.
type Client struct {
	FFmpegPath  string // default "ffmpeg"
	FFprobePath string // default "ffprobe"
}

// Probe calls [Client.Probe] on a zero-value Client.
func Probe(ctx context.Context, input string, args ...string) (*MediaInfo, error) {
	return (&Client{}).Probe(ctx, input, args...)
}

// Run calls [Client.Run] on a zero-value Client.
func Run(ctx context.Context, args []string, opts *RunOptions) error {
	return (&Client{}).Run(ctx, args, opts)
}

// File returns "file:" + path, which ffmpeg and ffprobe always read as the name
// of a local file. Without it, "-a.mp4" can be taken for an option and
// "Movie: Part 2.mp4" for a URL.
//
// It is optional, and works for [Probe], "-i" inputs and output paths. Use it
// only for local files, not for URLs or names such as "pipe:0". The prefix also
// appears in Format.Filename.
func File(path string) string { return "file:" + path }

// Error describes a failed ffmpeg or ffprobe command.
type Error struct {
	Tool     string   // "ffmpeg" or "ffprobe"
	Args     []string // full argument list; may contain credentials
	ExitCode int      // -1 if the process did not start or was ended by a signal; can be 0
	Stderr   string   // end of the tool's log, at most 64 KB
	Err      error    // underlying error, such as context.Canceled or *exec.ExitError
}

// Error returns a short message with the last lines of the tool's log. It leaves
// out Args, but the log itself can mention input and output names.
func (e *Error) Error() string {
	msg := fmt.Sprintf("%s: %v", e.Tool, e.Err)
	if log := lastLines(e.Stderr, 3); log != "" {
		msg += ": " + log
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// lastLines joins the last n non-blank lines of s.
func lastLines(s string, n int) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "; ")
}

const maxTail = 64 << 10

// tailBuffer keeps the last maxTail bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - maxTail; extra > 0 {
		t.buf = append(t.buf[:0], t.buf[extra:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
