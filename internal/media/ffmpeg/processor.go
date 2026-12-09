package ffmpeg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type MediaInfo struct {
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	DurationSec float64 `json:"duration_sec"`
	VideoCodec  string  `json:"video_codec"`
	AudioCodec  string  `json:"audio_codec"`
	SizeBytes   int64   `json:"size_bytes"`
}

type RunnerFunc func(ctx context.Context, bin string, args []string) ([]byte, error)

type Processor struct {
	ffmpegBin  string
	ffprobeBin string
	runner     RunnerFunc
}

func New(ffmpegBin, ffprobeBin string) *Processor {
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}

	if ffprobeBin == "" {
		ffprobeBin = "ffprobe"
	}

	return &Processor{
		ffmpegBin:  ffmpegBin,
		ffprobeBin: ffprobeBin,
		runner:     defaultRunner,
	}
}

func (p *Processor) WithRunner(runner RunnerFunc) *Processor {
	p.runner = runner
	return p
}

func SafePath(rootDir, targetPath string) (string, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}

	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", err
	}

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root %q", targetPath, rootDir)
	}

	return absTarget, nil
}

func (p *Processor) Probe(ctx context.Context, path string) (MediaInfo, error) {
	args := []string{"-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", path}
	out, err := p.runner(ctx, p.ffprobeBin, args)
	if err != nil {
		return MediaInfo{}, fmt.Errorf("ffprobe failed: %w", err)
	}

	return parseProbeJSON(out)
}

func (p *Processor) AssembleReel(ctx context.Context, inputPath, outputPath, subtitleSRT string) error {
	args := buildReelArgs(inputPath, outputPath, subtitleSRT)
	if _, err := p.runner(ctx, p.ffmpegBin, args); err != nil {
		return fmt.Errorf("ffmpeg assemble failed: %w", err)
	}

	return nil
}

func buildReelArgs(inputPath, outputPath, subtitleSRT string) []string {
	vf := "scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2"
	if strings.TrimSpace(subtitleSRT) != "" {
		vf = vf + ",subtitles=" + subtitleSRT
	}

	return []string{
		"-y",
		"-i", inputPath,
		"-vf", vf,
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-movflags", "+faststart",
		outputPath,
	}
}

func parseProbeJSON(raw []byte) (MediaInfo, error) {
	var parsed struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
			Size     string `json:"size"`
		} `json:"format"`
	}

	if err := json.Unmarshal(raw, &parsed); err != nil {
		return MediaInfo{}, fmt.Errorf("parse ffprobe json: %w", err)
	}

	var info MediaInfo
	info.DurationSec, _ = strconv.ParseFloat(parsed.Format.Duration, 64)
	info.SizeBytes, _ = strconv.ParseInt(parsed.Format.Size, 10, 64)

	for _, s := range parsed.Streams {
		if s.CodecType == "video" && info.VideoCodec == "" {
			info.VideoCodec = s.CodecName
			info.Width = s.Width
			info.Height = s.Height
		}

		if s.CodecType == "audio" && info.AudioCodec == "" {
			info.AudioCodec = s.CodecName
		}
	}

	return info, nil
}

func defaultRunner(ctx context.Context, bin string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}

	return stdout.Bytes(), nil
}
