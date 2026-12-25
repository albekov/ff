package ff

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// MediaInfo is the information ffprobe returns about an input. Values that
// ffprobe does not know are zero.
type MediaInfo struct {
	Format   Format
	Streams  []Stream
	Chapters []Chapter
	Raw      json.RawMessage // complete ffprobe output
}

// Format describes the container.
type Format struct {
	Filename  string
	Name      string // e.g. "mov,mp4,m4a,3gp,3g2,mj2"
	LongName  string
	StartTime time.Duration
	Duration  time.Duration
	Size      int64 // bytes
	BitRate   int64 // bits per second
	Tags      map[string]string
}

// Stream describes one stream. Fields that do not apply to its Type are zero.
type Stream struct {
	Index         int
	Type          string // "video", "audio", "subtitle", "data" or "attachment"
	CodecName     string
	CodecLongName string
	Profile       string
	StartTime     time.Duration
	Duration      time.Duration
	BitRate       int64 // bits per second
	Language      string
	Title         string
	Default       bool
	Forced        bool
	AttachedPic   bool // cover art
	Tags          map[string]string

	// Video.
	Width              int // as stored, before rotation
	Height             int // as stored, before rotation
	PixFmt             string
	FrameRate          float64 // average frames per second
	SampleAspectRatio  string  // e.g. "1:1"
	DisplayAspectRatio string  // e.g. "16:9"
	Rotation           int     // degrees counterclockwise, as reported by ffprobe
	FrameCount         int64
	ColorSpace         string
	ColorTransfer      string
	ColorPrimaries     string
	ColorRange         string

	// Audio.
	SampleRate    int
	Channels      int
	ChannelLayout string
	SampleFmt     string
}

// Chapter describes one chapter.
type Chapter struct {
	ID    int64
	Start time.Duration
	End   time.Duration
	Title string
	Tags  map[string]string
}

// Video returns the first video stream that is not cover art, or nil.
func (m *MediaInfo) Video() *Stream {
	for i := range m.Streams {
		if s := &m.Streams[i]; s.Type == "video" && !s.AttachedPic {
			return s
		}
	}
	return nil
}

// Audio returns the first audio stream, or nil.
func (m *MediaInfo) Audio() *Stream {
	for i := range m.Streams {
		if s := &m.Streams[i]; s.Type == "audio" {
			return s
		}
	}
	return nil
}

// Probe runs ffprobe on input, which can be a file or any URL ffprobe supports.
// Extra args are placed before the input, for options such as "-headers".
//
// A failure of ffprobe itself is returned as an [*Error].
func (c *Client) Probe(ctx context.Context, input string, args ...string) (*MediaInfo, error) {
	full := []string{"-v", "error", "-show_error", "-of", "json",
		"-show_format", "-show_streams", "-show_chapters"}
	full = append(full, args...)
	full = append(full, "-i", input)

	path := c.FFprobePath
	if path == "" {
		path = "ffprobe"
	}
	var stdout bytes.Buffer
	var stderr tailBuffer
	cmd := exec.CommandContext(ctx, path, full...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second

	fail := func(err error) error {
		log := stderr.String()
		if log == "" { // the caller may have silenced the log
			log = probeErrorString(stdout.Bytes())
		}
		return &Error{Tool: "ffprobe", Args: full, ExitCode: exitCode(cmd), Stderr: log, Err: err}
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fail(err)
	}
	info, err := parseProbe(stdout.Bytes())
	if err != nil {
		return nil, fail(fmt.Errorf("decode output: %w", err))
	}
	return info, nil
}

func exitCode(cmd *exec.Cmd) int {
	if cmd.ProcessState == nil {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}

func probeErrorString(data []byte) string {
	var out struct {
		Error struct {
			String string `json:"string"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &out) // best effort: there may be no JSON at all
	return out.Error.String
}

// scalar accepts a JSON string or number, because ffprobe uses both. Its
// conversions return zero for missing or malformed values such as "N/A".
type scalar string

func (s *scalar) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, (*string)(s))
	}
	*s = scalar(data)
	return nil
}

func (s scalar) int64() int64 {
	n, err := strconv.ParseInt(string(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (s scalar) int() int { return int(s.int64()) }

func (s scalar) seconds() time.Duration {
	f, err := strconv.ParseFloat(string(s), 64)
	if err != nil {
		return 0
	}
	return secondsToDuration(f)
}

// ratio parses "30000/1001".
func (s scalar) ratio() float64 {
	num, den, _ := strings.Cut(string(s), "/")
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || d == 0 {
		return 0
	}
	return n / d
}

// secondsToDuration rounds to microseconds, the precision ffmpeg works in.
// Values a Duration cannot hold become zero.
func secondsToDuration(s float64) time.Duration {
	ns := s * float64(time.Second)
	if math.IsNaN(ns) || math.Abs(ns) >= math.MaxInt64 {
		return 0
	}
	return time.Duration(ns).Round(time.Microsecond)
}

type probeOutput struct {
	Format struct {
		Filename  string            `json:"filename"`
		Name      string            `json:"format_name"`
		LongName  string            `json:"format_long_name"`
		StartTime scalar            `json:"start_time"`
		Duration  scalar            `json:"duration"`
		Size      scalar            `json:"size"`
		BitRate   scalar            `json:"bit_rate"`
		Tags      map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		Index              scalar            `json:"index"`
		Type               string            `json:"codec_type"`
		CodecName          string            `json:"codec_name"`
		CodecLongName      string            `json:"codec_long_name"`
		Profile            scalar            `json:"profile"`
		StartTime          scalar            `json:"start_time"`
		Duration           scalar            `json:"duration"`
		BitRate            scalar            `json:"bit_rate"`
		Disposition        map[string]scalar `json:"disposition"`
		Tags               map[string]string `json:"tags"`
		Width              scalar            `json:"width"`
		Height             scalar            `json:"height"`
		PixFmt             string            `json:"pix_fmt"`
		AvgFrameRate       scalar            `json:"avg_frame_rate"`
		RFrameRate         scalar            `json:"r_frame_rate"`
		SampleAspectRatio  string            `json:"sample_aspect_ratio"`
		DisplayAspectRatio string            `json:"display_aspect_ratio"`
		FrameCount         scalar            `json:"nb_frames"`
		ColorSpace         string            `json:"color_space"`
		ColorTransfer      string            `json:"color_transfer"`
		ColorPrimaries     string            `json:"color_primaries"`
		ColorRange         string            `json:"color_range"`
		SampleRate         scalar            `json:"sample_rate"`
		Channels           scalar            `json:"channels"`
		ChannelLayout      string            `json:"channel_layout"`
		SampleFmt          string            `json:"sample_fmt"`
		SideData           []struct {
			Rotation scalar `json:"rotation"`
		} `json:"side_data_list"`
	} `json:"streams"`
	Chapters []struct {
		ID    scalar            `json:"id"`
		Start scalar            `json:"start_time"`
		End   scalar            `json:"end_time"`
		Tags  map[string]string `json:"tags"`
	} `json:"chapters"`
}

func parseProbe(data []byte) (*MediaInfo, error) {
	var out probeOutput
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	f := out.Format
	info := &MediaInfo{
		Raw: json.RawMessage(data),
		Format: Format{
			Filename:  f.Filename,
			Name:      f.Name,
			LongName:  f.LongName,
			StartTime: f.StartTime.seconds(),
			Duration:  f.Duration.seconds(),
			Size:      f.Size.int64(),
			BitRate:   f.BitRate.int64(),
			Tags:      f.Tags,
		},
	}
	for _, s := range out.Streams {
		st := Stream{
			Index:         s.Index.int(),
			Type:          s.Type,
			CodecName:     s.CodecName,
			CodecLongName: s.CodecLongName,
			Profile:       string(s.Profile),
			StartTime:     s.StartTime.seconds(),
			Duration:      s.Duration.seconds(),
			BitRate:       s.BitRate.int64(),
			Language:      tag(s.Tags, "language"),
			Title:         tag(s.Tags, "title"),
			Default:       s.Disposition["default"].int() != 0,
			Forced:        s.Disposition["forced"].int() != 0,
			AttachedPic:   s.Disposition["attached_pic"].int() != 0,
			Tags:          s.Tags,
		}
		switch s.Type {
		case "video":
			st.Width = s.Width.int()
			st.Height = s.Height.int()
			st.PixFmt = s.PixFmt
			st.FrameRate = s.AvgFrameRate.ratio()
			if st.FrameRate == 0 {
				st.FrameRate = s.RFrameRate.ratio()
			}
			st.SampleAspectRatio = aspect(s.SampleAspectRatio)
			st.DisplayAspectRatio = aspect(s.DisplayAspectRatio)
			for _, sd := range s.SideData {
				if sd.Rotation != "" {
					st.Rotation = sd.Rotation.int()
				}
			}
			st.FrameCount = s.FrameCount.int64()
			st.ColorSpace = s.ColorSpace
			st.ColorTransfer = s.ColorTransfer
			st.ColorPrimaries = s.ColorPrimaries
			st.ColorRange = s.ColorRange
		case "audio":
			st.SampleRate = s.SampleRate.int()
			st.Channels = s.Channels.int()
			st.ChannelLayout = s.ChannelLayout
			st.SampleFmt = s.SampleFmt
		}
		info.Streams = append(info.Streams, st)
	}
	for _, c := range out.Chapters {
		info.Chapters = append(info.Chapters, Chapter{
			ID:    c.ID.int64(),
			Start: c.Start.seconds(),
			End:   c.End.seconds(),
			Title: tag(c.Tags, "title"),
			Tags:  c.Tags,
		})
	}
	return info, nil
}

// tag looks up a tag. Some containers store the names in upper case.
func tag(tags map[string]string, name string) string {
	if v, ok := tags[name]; ok {
		return v
	}
	return tags[strings.ToUpper(name)]
}

// aspect clears the values ffprobe uses for an unknown aspect ratio.
func aspect(s string) string {
	if s == "N/A" || s == "0:1" {
		return ""
	}
	return s
}
