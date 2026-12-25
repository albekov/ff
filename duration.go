package ff

import (
	"context"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const detectTimeout = 10 * time.Second

// detectDuration estimates the output length of an ffmpeg command by probing its
// inputs. It returns 0 if it cannot tell, and never fails: ffmpeg itself reports
// any problem with an input.
func (c *Client) detectDuration(ctx context.Context, args []string) time.Duration {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	return estimateDuration(args, func(input string) time.Duration {
		if !canProbe(input) {
			return 0
		}
		info, err := c.Probe(ctx, input)
		if err != nil || isImage(info.Format.Name) {
			return 0
		}
		return info.Format.Duration
	})
}

// estimateDuration applies the trims in args to the lengths returned by probe,
// where 0 means unknown.
func estimateDuration(args []string, probe func(input string) time.Duration) time.Duration {
	type input struct {
		trim trim
		url  string
		skip bool
	}
	var inputs []input
	start := 0
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-i" {
			continue
		}
		opts := args[start:i]
		t, ok := parseTrim(opts)
		if !ok || slices.Contains(opts, "-stream_loop") {
			return 0
		}
		// Options after -f, such as raw video sizes, would be needed to probe.
		inputs = append(inputs, input{t, args[i+1], slices.Contains(opts, "-f")})
		i++
		start = i + 1
	}
	output, ok := parseTrim(args[start:])
	if !ok || output.repeated { // repeated: several outputs of different length
		return 0
	}

	shortest := slices.Contains(args, "-shortest")
	var total time.Duration
	for _, in := range inputs {
		var d time.Duration
		if !in.skip {
			d = probe(in.url)
		}
		d = in.trim.apply(d)
		if d > 0 && (total == 0 || (d < total) == shortest) {
			total = d
		}
	}
	return output.apply(total)
}

// trim holds the -ss, -t and -to options of one input or output.
type trim struct {
	ss, t, to time.Duration
	repeated  bool
}

// parseTrim reports false if a trim is present that it does not understand.
func parseTrim(opts []string) (trim, bool) {
	var tr trim
	seen := map[string]bool{}
	for i := 0; i < len(opts); i++ {
		var dst *time.Duration
		switch opts[i] {
		case "-ss":
			dst = &tr.ss
		case "-t":
			dst = &tr.t
		case "-to":
			dst = &tr.to
		case "-sseof":
			return trim{}, false
		default:
			continue
		}
		if i+1 == len(opts) {
			return trim{}, false
		}
		d, ok := parseTime(opts[i+1])
		if !ok {
			return trim{}, false
		}
		*dst = d
		tr.repeated = tr.repeated || seen[opts[i]]
		seen[opts[i]] = true
		i++
	}
	return tr, true
}

// apply returns the trimmed length of d. Both d and the result are 0 if unknown.
// An explicit end gives a length even if d is unknown.
func (tr trim) apply(d time.Duration) time.Duration {
	limit := tr.t // takes priority over -to, as in ffmpeg
	if limit == 0 && tr.to > 0 {
		limit = tr.to - tr.ss
	}
	if d > 0 {
		d -= tr.ss
		if d <= 0 {
			return 0
		}
		if limit == 0 || d < limit {
			return d
		}
	}
	return max(limit, 0)
}

// parseTime parses ffmpeg's time syntax, "[HH:]MM:SS[.m]" or "S[.m][s|ms|us]".
// It rejects negative values.
func parseTime(s string) (time.Duration, bool) {
	scale := 1.0
	parts := strings.Split(s, ":")
	switch {
	case len(parts) > 3:
		return 0, false
	case len(parts) > 1:
	case strings.HasSuffix(s, "us"):
		parts[0], scale = strings.TrimSuffix(s, "us"), 1e-6
	case strings.HasSuffix(s, "ms"):
		parts[0], scale = strings.TrimSuffix(s, "ms"), 1e-3
	default:
		parts[0] = strings.TrimSuffix(s, "s")
	}
	var sec float64
	for _, p := range parts {
		f, err := strconv.ParseFloat(p, 64)
		if err != nil || !(f >= 0) || math.IsInf(f, 0) {
			return 0, false
		}
		sec = sec*60 + f
	}
	return secondsToDuration(sec * scale), true
}

// canProbe reports whether input can be read twice: a regular file or HTTP(S).
// Probing a pipe or device would take data away from ffmpeg.
func canProbe(input string) bool {
	if scheme, rest, ok := strings.Cut(input, ":"); ok && isScheme(scheme) {
		switch strings.ToLower(scheme) {
		case "http", "https":
			return true
		case "file":
			input = rest
		default:
			return false
		}
	}
	fi, err := os.Stat(input)
	return err == nil && fi.Mode().IsRegular()
}

func isScheme(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+-.", r)) {
			return false
		}
	}
	return s != ""
}

// isImage reports whether an ffprobe format name is a still image. ffprobe gives
// some of them the length of one frame, which says nothing about the output.
func isImage(format string) bool {
	return format == "image2" || strings.HasSuffix(format, "_pipe")
}
