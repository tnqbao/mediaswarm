package ffmpeg

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSafePath(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "jobs", "out.mp4")

	if _, err := SafePath(root, valid); err != nil {
		t.Fatalf("expected valid path, got %v", err)
	}

	escaped := filepath.Join(root, "..", "etc", "passwd")
	if _, err := SafePath(root, escaped); err == nil {
		t.Fatal("expected error for escaped path")
	}
}

func TestProbeAndAssembleReel(t *testing.T) {
	const sampleProbe = `{
		"streams": [
			{"codec_type": "video", "codec_name": "h264", "width": 1080, "height": 1920},
			{"codec_type": "audio", "codec_name": "aac"}
		],
		"format": {"duration": "15.5", "size": "2048000"}
	}`

	proc := New("ffmpeg", "ffprobe").WithRunner(func(_ context.Context, bin string, args []string) ([]byte, error) {
		if bin == "ffprobe" {
			return []byte(sampleProbe), nil
		}

		return nil, nil
	})

	info, err := proc.Probe(context.Background(), "/tmp/in.mp4")
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}

	if info.Width != 1080 || info.Height != 1920 || info.VideoCodec != "h264" || info.AudioCodec != "aac" {
		t.Fatalf("unexpected probe info: %+v", info)
	}

	if err := proc.AssembleReel(context.Background(), "/tmp/in.mp4", "/tmp/out.mp4", ""); err != nil {
		t.Fatalf("AssembleReel failed: %v", err)
	}
}
