# ff

A small Go wrapper for the `ffmpeg` and `ffprobe` commands.

- `Probe` returns typed information about a media file.
- `Run` runs ffmpeg with any arguments and reports progress.

It uses only the standard library and works on Linux, macOS and, with [some limits](#windows), Windows. It needs Go 1.22 or later, and `ffmpeg` and `ffprobe` in `PATH`.

```
go get github.com/albekov/ff
```

## Probe

```go
info, err := ff.Probe(ctx, "in.mov")
if err != nil {
    return err
}
fmt.Println(info.Format.Duration)
if v := info.Video(); v != nil {
    fmt.Println(v.CodecName, v.Width, v.Height, v.FrameRate)
}
```

Values that ffprobe does not know are zero. `info.Raw` holds the complete JSON for anything that has no field.

## Run

```go
args := []string{"-y", "-i", "in.mov", "-c:v", "libx264", "-crf", "23", "out.mp4"}
err := ff.Run(ctx, args, &ff.RunOptions{
    OnProgress: func(p ff.Progress) {
        fmt.Printf("%.1f%% at %.2fx, %s left\n", p.Percent, p.Speed, p.ETA)
    },
})
```

- Arguments are passed as they are, without a shell. Only `-progress` is reserved.
- Without `-y`, ffmpeg fails if the output already exists.
- Cancelling `ctx` lets ffmpeg finish the file properly. It is killed if that takes longer than `StopTimeout` (5 seconds by default).
- `Stdin` and `Stdout` connect to `pipe:0` and `pipe:1`.
- An output to `pipe:1` (or `-`) needs `Stdout` to be set. When it is nil, `Run` reads progress from ffmpeg's standard output, so other data there is lost and can corrupt the reports.
- `OnStart` receives the process ID right after ffmpeg starts, for example to set its priority or to monitor it. It must return quickly.
- Only a nil error means success. `Progress.Done` just marks the last report.

### File names

ffmpeg can read a name like `-a.mp4` as an option and `Movie: Part 2.mp4` as a URL. `ff.File` adds the `file:` prefix, which makes it a local file in every case:

```go
info, err := ff.Probe(ctx, ff.File(in))
err = ff.Run(ctx, []string{"-i", ff.File(in), ff.File(out)}, nil)
```

It is optional: `Probe` and `Run` never change the arguments you pass. Do not use it for URLs or pipes.

### Percent and ETA

`Run` probes the inputs to work out the output length. This covers single inputs, `-ss`/`-t`/`-to` trims, separate video and audio files, logo overlays and `-shortest`.

Set `RunOptions.Duration` yourself in these cases:

- **The estimate would be wrong:** filters that change the length (`concat`, `setpts`, `atempo`), or mapping only the shorter input.
- **There is no estimate, so `Percent` and `ETA` are -1:** stdin, inputs with an explicit `-f`, protocols other than HTTP(S), `-stream_loop`, `-sseof`, or trims on several outputs. A single output `-t` still gives an estimate for these inputs.

A wrong or missing estimate never affects the job itself.

## Errors

A failed command returns an `*ff.Error` with the exit code and the end of the log. `errors.Is` works with `context.Canceled`, `context.DeadlineExceeded` and `exec.ErrNotFound`.

## Windows

`Probe` and `Run` work on Windows, with these limits:

- `Stdout` is not supported. `Run` returns an error if it is set.
- Cancelling cannot interrupt ffmpeg. It keeps working for `StopTimeout` and is then killed, so the output may not be playable. Set a short `StopTimeout` to stop sooner.
- `Percent` and `ETA` are -1 for inputs with a drive letter, such as `C:\in.mp4`, unless you use `ff.File` or set `Duration`.

## Binary locations

```go
c := &ff.Client{FFmpegPath: "/opt/ffmpeg/bin/ffmpeg", FFprobePath: "/opt/ffmpeg/bin/ffprobe"}
```

## Security

Arguments and inputs have the full power of the ffmpeg command line: they can read and write files and open network connections. `ff` does not sandbox or filter them, so check untrusted values before passing them in.

ffmpeg's log, which is included in error messages, can contain input and output URLs. Take care when logging errors for URLs with credentials.
