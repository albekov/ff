package ff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

const (
	defaultStopTimeout = 5 * time.Second

	// drainTimeout is how long to wait for output to be handled after a kill.
	drainTimeout = 500 * time.Millisecond
)

// RunOptions are the optional settings for [Client.Run].
type RunOptions struct {
	// Duration is the expected length of the output, used for Progress.Percent
	// and Progress.ETA. If it is zero and OnProgress is set, Run estimates it by
	// probing the inputs. Set it when the output length differs from the input,
	// for example with the concat, setpts or atempo filters.
	Duration time.Duration

	// OnProgress receives progress reports, one at a time. It should return
	// quickly, because a slow callback can stall ffmpeg.
	OnProgress func(Progress)

	// Stdin is the data for a "pipe:0" input. Unless it is an *os.File, a Read
	// that is blocked when ffmpeg exits can outlive Run.
	Stdin io.Reader

	// Stdout receives the data of a "pipe:1" output.
	Stdout io.Writer

	// Stderr receives a live copy of the ffmpeg log. Its write errors are ignored.
	Stderr io.Writer

	// StopTimeout is how long ffmpeg may take to finish its output after the
	// context is cancelled, before it is killed. The default is 5 seconds.
	StopTimeout time.Duration
}

// Run runs ffmpeg and waits for it to finish. args are everything that would
// follow "ffmpeg" on the command line, except "-progress", which Run uses
// itself. No shell is involved. opts may be nil.
//
// Run never adds "-y": without it, ffmpeg fails if the output already exists.
//
// Cancelling ctx interrupts ffmpeg, which lets it finalise the output. Partial
// output is not deleted. A failed command is returned as an [*Error].
func (c *Client) Run(ctx context.Context, args []string, opts *RunOptions) error {
	var o RunOptions
	if opts != nil {
		o = *opts
	}
	if o.StopTimeout <= 0 {
		o.StopTimeout = defaultStopTimeout
	}
	for _, a := range args {
		if a == "-progress" {
			return errors.New("ff: -progress is reserved, use RunOptions.OnProgress")
		}
	}
	if o.OnProgress != nil && o.Duration <= 0 {
		o.Duration = c.detectDuration(ctx, args)
	}

	path := c.FFmpegPath
	if path == "" {
		path = "ffmpeg"
	}
	full := append([]string{"-hide_banner", "-nostdin", "-nostats", "-progress", "pipe:3"}, args...)
	j := &job{
		opts:     o,
		cmd:      exec.Command(path, full...),
		progress: newProgressReader(o.Duration, o.OnProgress),
	}
	if err := j.run(ctx); err != nil {
		return &Error{Tool: "ffmpeg", Args: full, ExitCode: exitCode(j.cmd), Stderr: j.log.String(), Err: err}
	}
	return nil
}

// job is one ffmpeg process and the goroutines that serve its pipes.
type job struct {
	opts     RunOptions
	cmd      *exec.Cmd
	progress *progressReader
	log      tailBuffer

	readers   sync.WaitGroup // goroutines reading ffmpeg's output
	stdinErr  chan error     // failure of opts.Stdin
	stdoutErr chan error     // failure of opts.Stdout
}

func (j *job) run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	progressR, err := j.start()
	if err != nil {
		return err
	}
	defer progressR.Close()

	drained := make(chan struct{})
	go func() {
		j.readers.Wait()
		close(drained)
	}()
	exited := make(chan struct{})
	abandon := make(chan struct{})
	interrupted := make(chan bool, 1)
	go func() { interrupted <- j.stopOnCancel(ctx, exited, abandon) }()

	// Output must be read to the end before cmd.Wait, which closes the pipes.
	complete := true
	select {
	case <-drained:
	case <-abandon:
		complete = false
		j.progress.stopped.Store(true)
	}
	err = j.cmd.Wait()
	close(exited)
	wasInterrupted := <-interrupted

	switch {
	case ctx.Err() != nil && (err != nil || wasInterrupted):
		err = ctx.Err()
	default:
		select {
		case e := <-j.stdinErr:
			err = fmt.Errorf("read stdin: %w", e)
		case e := <-j.stdoutErr:
			err = fmt.Errorf("write stdout: %w", e)
		default:
		}
	}
	if complete {
		j.progress.finish(err == nil)
	}
	return err
}

// start starts ffmpeg and the goroutines for its pipes. The caller must close
// the returned progress pipe.
func (j *job) start() (progressR *os.File, err error) {
	j.stdinErr = make(chan error, 1)
	j.stdoutErr = make(chan error, 1)

	progressR, progressW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer progressW.Close() // ffmpeg has its own copy after Start
	defer func() {
		if err != nil {
			progressR.Close()
		}
	}()
	j.cmd.ExtraFiles = []*os.File{progressW} // file descriptor 3

	var stdin io.WriteCloser
	if f, ok := j.opts.Stdin.(*os.File); ok {
		j.cmd.Stdin = f
	} else if j.opts.Stdin != nil {
		if stdin, err = j.cmd.StdinPipe(); err != nil {
			return nil, err
		}
	}
	var stdout io.ReadCloser
	if f, ok := j.opts.Stdout.(*os.File); ok {
		j.cmd.Stdout = f
	} else if j.opts.Stdout != nil {
		if stdout, err = j.cmd.StdoutPipe(); err != nil {
			return nil, err
		}
	}
	stderr, err := j.cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err = j.cmd.Start(); err != nil {
		return nil, err
	}

	if stdin != nil {
		go j.feedStdin(stdin)
	}
	if stdout != nil {
		j.goRead(func() {
			w := &errWriter{w: j.opts.Stdout}
			_, _ = io.Copy(w, stdout)
			if w.err != nil {
				j.stdoutErr <- w.err
				stdout.Close() // makes ffmpeg fail instead of block
			}
		})
	}
	j.goRead(func() {
		var w io.Writer = &j.log
		if j.opts.Stderr != nil {
			w = io.MultiWriter(&j.log, ignoreErrors{j.opts.Stderr})
		}
		_, _ = io.Copy(w, stderr)
	})
	j.goRead(func() { j.progress.read(progressR) })
	return progressR, nil
}

func (j *job) goRead(f func()) {
	j.readers.Add(1)
	go func() {
		defer j.readers.Done()
		f()
	}()
}

// feedStdin is not waited for, because opts.Stdin may block forever.
func (j *job) feedStdin(stdin io.WriteCloser) {
	r := &errReader{r: j.opts.Stdin}
	_, _ = io.Copy(stdin, r) // write errors only mean ffmpeg has read enough
	if r.err != nil {
		j.stdinErr <- r.err // before Close, so it is seen when ffmpeg exits
	}
	stdin.Close()
}

// stopOnCancel interrupts ffmpeg when ctx is done and kills it if it does not
// exit in time. If output is still not drained after that, it closes abandon.
// It returns once exited is closed and reports whether it interrupted ffmpeg.
func (j *job) stopOnCancel(ctx context.Context, exited <-chan struct{}, abandon chan<- struct{}) bool {
	select {
	case <-exited:
		return false
	case <-ctx.Done():
	}
	if err := j.cmd.Process.Signal(os.Interrupt); err != nil {
		<-exited // already gone
		return false
	}
	if !closedWithin(exited, j.opts.StopTimeout) {
		_ = j.cmd.Process.Kill() // fails only if it has just exited
		if !closedWithin(exited, drainTimeout) {
			close(abandon)
			<-exited
		}
	}
	return true
}

func closedWithin(ch <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}

// errReader and errWriter record the caller's error, to tell it apart from an
// error on the pipe at the other end of io.Copy.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.err = err
	}
	return n, err
}

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	n, err := e.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	e.err = err
	return n, err
}

type ignoreErrors struct{ w io.Writer }

func (i ignoreErrors) Write(p []byte) (int, error) {
	_, _ = i.w.Write(p)
	return len(p), nil
}
