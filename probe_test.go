package ff

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseProbe(t *testing.T) {
	info, err := parseProbe([]byte(`{
	  "streams": [
	    {"index": 0, "codec_type": "video", "codec_name": "mjpeg", "disposition": {"attached_pic": 1}},
	    {"index": 1, "codec_type": "video", "codec_name": "h264", "profile": "High",
	     "width": 1920, "height": 1080, "pix_fmt": "yuv420p",
	     "sample_aspect_ratio": "0:1", "display_aspect_ratio": "16:9",
	     "avg_frame_rate": "30000/1001", "r_frame_rate": "30/1", "nb_frames": "150",
	     "duration": "5.005000", "start_time": "-0.021000", "bit_rate": "46278",
	     "side_data_list": [{"side_data_type": "Display Matrix", "rotation": -90}, {"side_data_type": "Other"}],
	     "disposition": {"default": 1, "forced": 1}, "tags": {"language": "und"}},
	    {"index": 2, "codec_type": "audio", "sample_rate": "44100", "channels": 2,
	     "channel_layout": "stereo", "sample_fmt": "fltp", "avg_frame_rate": "0/0",
	     "tags": {"language": "eng", "TITLE": "Commentary"}},
	    {"index": 3, "codec_type": "video", "avg_frame_rate": "0/0", "r_frame_rate": "25/1", "duration": "N/A"}
	  ],
	  "chapters": [{"id": 8267542231398120971, "start_time": "0.000000", "end_time": "2.500000", "tags": {"title": "Intro"}}],
	  "format": {"filename": "a.mp4", "format_name": "mov,mp4", "duration": "5.005000",
	    "size": "79185", "bit_rate": "126696", "tags": {"title": "T"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if f := info.Format; f.Duration != 5005*time.Millisecond || f.Size != 79185 || f.BitRate != 126696 || f.Tags["title"] != "T" {
		t.Errorf("format: %+v", f)
	}
	v := info.Video()
	if v == nil || v.Index != 1 {
		t.Fatalf("Video() = %+v, want stream 1", v)
	}
	if math.Abs(v.FrameRate-29.97) > 0.001 || v.Rotation != -90 || v.Width != 1920 || v.Height != 1080 ||
		v.FrameCount != 150 || v.Duration != 5005*time.Millisecond || v.StartTime != -21*time.Millisecond ||
		v.SampleAspectRatio != "" || v.DisplayAspectRatio != "16:9" || !v.Default || !v.Forced || v.Profile != "High" {
		t.Errorf("video: %+v", v)
	}
	a := info.Audio()
	if a == nil || a.SampleRate != 44100 || a.Channels != 2 || a.ChannelLayout != "stereo" ||
		a.SampleFmt != "fltp" || a.Language != "eng" || a.Title != "Commentary" || a.FrameRate != 0 {
		t.Errorf("audio: %+v", a)
	}
	if s := info.Streams[3]; s.FrameRate != 25 || s.Duration != 0 {
		t.Errorf("fallbacks: %+v", s)
	}
	if c := info.Chapters[0]; c.ID != 8267542231398120971 || c.End != 2500*time.Millisecond || c.Title != "Intro" {
		t.Errorf("chapter: %+v", c)
	}
	if len(info.Raw) == 0 {
		t.Error("Raw is empty")
	}
}

func TestProbeVideoWithAudio(t *testing.T) {
	needFFmpeg(t)
	info, err := Probe(context.Background(), clip(t, "2"))
	if err != nil {
		t.Fatal(err)
	}
	v, a := info.Video(), info.Audio()
	if v == nil || v.Width != 320 || v.Height != 180 || v.FrameRate != 30 || v.CodecName != "mpeg4" || v.FrameCount != 60 {
		t.Errorf("video: %+v", v)
	}
	if a == nil || a.CodecName != "aac" || a.SampleRate != 44100 || a.Channels != 1 {
		t.Errorf("audio: %+v", a)
	}
	if d := info.Format.Duration; d < 1900*time.Millisecond || d > 2100*time.Millisecond {
		t.Errorf("duration: %v", d)
	}
}

func TestProbeAudioOnlyAndCoverArt(t *testing.T) {
	needFFmpeg(t)
	audio := tone(t, "1")
	info, err := Probe(context.Background(), audio)
	if err != nil {
		t.Fatal(err)
	}
	if info.Video() != nil || info.Audio() == nil {
		t.Errorf("audio only: %+v", info.Streams)
	}

	covered := generate(t, "cover.m4a", "-i", audio, "-f", "lavfi", "-i", "testsrc=s=64x64:d=1",
		"-map", "0", "-map", "1", "-c:a", "copy", "-c:v", "mjpeg", "-frames:v", "1", "-disposition:v", "attached_pic")
	if info, err = Probe(context.Background(), covered); err != nil {
		t.Fatal(err)
	}
	if len(info.Streams) != 2 || info.Video() != nil || !info.Streams[1].AttachedPic {
		t.Errorf("cover art: %+v", info.Streams)
	}
}

func TestProbeMissingDuration(t *testing.T) {
	needFFmpeg(t)
	info, err := Probe(context.Background(), generate(t, "raw.m4v", "-f", "lavfi", "-i", "testsrc=s=320x180:d=1", "-c:v", "mpeg4", "-f", "m4v"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Format.Duration != 0 || info.Video() == nil || info.Video().Width != 320 {
		t.Errorf("format %+v, streams %+v", info.Format, info.Streams)
	}
}

func TestProbeRotation(t *testing.T) {
	needFFmpeg(t)
	info, err := Probe(context.Background(), generate(t, "r.mp4", "-display_rotation", "90", "-i", clip(t, "1"), "-c", "copy"))
	if err != nil {
		t.Fatal(err)
	}
	if v := info.Video(); v.Rotation != 90 || v.Width != 320 {
		t.Errorf("rotation %d, width %d", v.Rotation, v.Width)
	}
}

func TestProbeChapters(t *testing.T) {
	needFFmpeg(t)
	meta := filepath.Join(t.TempDir(), "meta.txt")
	text := ";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=500\ntitle=One\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=500\nEND=1000\ntitle=Two\n"
	if err := os.WriteFile(meta, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(context.Background(), generate(t, "c.mkv", "-i", clip(t, "1"), "-i", meta, "-map_metadata", "1", "-c", "copy"))
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Chapters) != 2 || info.Chapters[1].Title != "Two" || info.Chapters[1].Start != 500*time.Millisecond {
		t.Errorf("chapters: %+v", info.Chapters)
	}
}

func TestProbeErrors(t *testing.T) {
	needFFmpeg(t)
	invalid := filepath.Join(t.TempDir(), "invalid.mp4")
	if err := os.WriteFile(invalid, []byte("not media"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, input, want string
		args              []string
	}{
		{"missing", "/no/such/file.mp4", "No such file", nil},
		{"missing, silent log", "/no/such/file.mp4", "No such file", []string{"-v", "quiet"}},
		{"invalid", invalid, "Invalid data", nil},
		{"dash in name", "-version", "No such file", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Probe(context.Background(), tt.input, tt.args...)
			var e *Error
			if !errors.As(err, &e) || e.Tool != "ffprobe" || e.ExitCode != 1 || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestProbeCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := (&Client{FFprobePath: script(t, "exec sleep 30")}).Probe(ctx, "x")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}
