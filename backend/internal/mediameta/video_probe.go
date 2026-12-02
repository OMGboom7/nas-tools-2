package mediameta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var errProbe = errors.New("video metadata unavailable")

type probeBuffer struct{ buf bytes.Buffer }

func (b *probeBuffer) Write(p []byte) (int, error) {
	if len(p) > (8<<20)-b.buf.Len() {
		return 0, errProbe
	}
	return b.buf.Write(p)
}

// Give ffprobe only the open file. Its format and protocol allowlists exclude
// manifests and nested file or network inputs, even for a renamed playlist.
func probeVideo(ctx context.Context, f *os.File) (json.RawMessage, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errProbe
	}
	exe, err := exec.LookPath("ffprobe")
	if err != nil || !filepath.IsAbs(exe) {
		return nil, errProbe
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const formats = "matroska,webm,mov,mp4,m4a,3gp,3g2,mj2,mpegts,avi,mpeg,mpegvideo,flv,asf,ogg,rm,flac,ape,wav"
	run := func(input string) (json.RawMessage, string, error) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, "", err
		}
		cmd := exec.CommandContext(ctx, exe, "-v", "error", "-protocol_whitelist", "fd,pipe", "-format_whitelist", formats, "-print_format", "json", "-show_format", "-show_streams", "-i", input)
		var out, diagnostic probeBuffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = f, &out, &diagnostic
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Run(); err != nil {
			return nil, diagnostic.buf.String(), err
		}
		if !json.Valid(out.buf.Bytes()) {
			return nil, "", errProbe
		}
		return json.RawMessage(out.buf.Bytes()), "", nil
	}
	doc, detail, err := run("fd:")
	// Older ffprobe releases read standard input via pipe:0.
	if err != nil && strings.Contains(detail, "Protocol not found") && ctx.Err() == nil {
		doc, _, err = run("pipe:0")
	}
	return doc, err
}

func heightLabel(h int) string {
	switch {
	case h <= 144:
		return "144p"
	case h <= 288:
		return "288p"
	case h <= 360:
		return "360p"
	case h <= 480:
		return "480p"
	case h <= 576:
		return "576p"
	case h <= 720:
		return "720p"
	case h < 960:
		return "" // The classic recognizer leaves this range unlabeled.
	case h < 1080:
		return "960p"
	case h < 1440:
		return "1080p"
	case h < 2160:
		return "2K"
	case h < 4320:
		return "4K"
	default:
		return "4K+"
	}
}
func videoLabels(raw json.RawMessage) string {
	var doc struct {
		Streams []struct {
			Type   string            `json:"codec_type"`
			Codec  string            `json:"codec_name"`
			Height *int              `json:"height"`
			Color  string            `json:"color_space"`
			Tags   map[string]string `json:"tags"`
		}
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	var heightSeen bool
	var resolution, color, dolby, video, audio string
	for _, s := range doc.Streams {
		switch s.Type {
		case "audio":
			if audio == "" && strings.TrimSpace(s.Codec) != "" {
				audio = strings.ToUpper(s.Codec)
			}
		case "video":
			if !heightSeen && s.Height != nil {
				resolution = heightLabel(*s.Height)
				heightSeen = true
			}
			if video == "" && strings.TrimSpace(s.Codec) != "" {
				video = strings.ToUpper(s.Codec)
			}
			if color == "" {
				space := strings.ReplaceAll(strings.ToLower(s.Color), ".", "")
				switch {
				case strings.Contains(space, "bt709") || strings.Contains(space, "rec709"):
					color = "SDR"
				case strings.Contains(space, "bt2020") || strings.Contains(space, "rec2020"):
					color = "HDR"
				}
			}
			for _, tag := range s.Tags {
				if strings.Contains(strings.ToLower(tag), "dolby") {
					dolby = "DV"
					break
				}
			}
		}
	}
	var labels []string
	for _, v := range []string{resolution, color, dolby, video, audio} {
		if v != "" {
			labels = append(labels, v)
		}
	}
	return strings.Join(labels, ".")
}

func ProbeLabels(ctx context.Context, f *os.File) string {
	doc, err := probeVideo(ctx, f)
	if err != nil {
		return ""
	}
	return videoLabels(doc)
}

func AppendVideoLabels(title, labels string) string {
	if title == "" || labels == "" {
		return title
	}
	ext := filepath.Ext(title)
	// splitext treats leading dots as part of the filename.
	if strings.Trim(strings.TrimSuffix(filepath.Base(title), ext), ".") == "" {
		ext = ""
	}
	return strings.TrimSuffix(title, ext) + "." + labels + "." + strings.TrimPrefix(ext, ".")
}

func VideoProbeCommand(ctx context.Context, op string, in io.Reader, out io.Writer) error {
	var q struct{ Path, Title string }
	input := &io.LimitedReader{R: in, N: 256 << 10}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 || q.Path == "" {
		return errProbe
	}
	if op != "title" && op != "metadata" {
		return errProbe
	}
	var raw json.RawMessage
	if info, err := os.Stat(q.Path); err == nil && info.Mode().IsRegular() {
		f, err := os.OpenFile(q.Path, ProbeReadFlags, 0)
		if err == nil {
			defer f.Close()
			if pinned, err := f.Stat(); err == nil && os.SameFile(info, pinned) {
				raw, _ = probeVideo(ctx, f)
			}
		}
	}
	enc := json.NewEncoder(out)
	if op == "title" {
		return enc.Encode(AppendVideoLabels(q.Title, videoLabels(raw)))
	}
	if raw == nil {
		return enc.Encode(nil)
	}
	// Keep the public metadata document identical to probing the original path.
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return errProbe
	}
	if format, ok := doc["format"]; ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(format, &fields) != nil || fields == nil {
			return errProbe
		}
		fields["filename"], _ = json.Marshal(q.Path)
		doc["format"], _ = json.Marshal(fields)
	}
	return enc.Encode(doc)
}
