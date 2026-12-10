// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"fmt"
	"sort"
	"strings"
)

func pickMediaURL(links []string, kind string) string {
	exts := []string{".png", ".jpg", ".jpeg", ".webp"}
	if kind == "video" {
		exts = []string{".mp4", ".webm", ".mov", ".m4v"}
	}

	mediaHosts := []string{
		"videodelivery.net", "cloudflarestream.com", "cloudflarestorage.com",
		"amazonaws.com", "storage.googleapis.com", "blob.core.windows.net",
		"musecdn", "cdn.muse", "muse-cdn",
	}
	mediaPaths := []string{"/media/", "/download", "/dl/", "/video", "/attachment", "/files/"}

	score := func(u string) int {
		if strings.HasPrefix(u, "blob:") {
			return 3
		}
		low := strings.ToLower(u)
		pathOnly := strings.SplitN(strings.SplitN(low, "?", 2)[0], "#", 2)[0]
		for _, ext := range exts {
			if strings.HasSuffix(pathOnly, ext) {
				return 3
			}
		}
		for _, h := range mediaHosts {
			if strings.Contains(low, h) {
				return 2
			}
		}
		for _, seg := range mediaPaths {
			if strings.Contains(low, seg) {
				return 1
			}
		}
		return 0
	}

	var cands []string
	for _, u := range links {
		if u != "" && !strings.HasPrefix(u, "mailto:") && !strings.HasPrefix(u, "javascript:") {
			cands = append(cands, u)
		}
	}

	sort.SliceStable(cands, func(i, j int) bool {
		return score(cands[i]) > score(cands[j])
	})

	if len(cands) > 0 && score(cands[0]) > 0 {
		return cands[0]
	}

	return ""
}

func formatMediaPrompt(prompt, kind, aspectRatio string, durationSeconds int) string {
	var hints []string
	if trimmedRatio := strings.TrimSpace(aspectRatio); trimmedRatio != "" {
		hints = append(hints, "aspect ratio "+trimmedRatio)
	}
	if kind == "video" && durationSeconds > 0 {
		hints = append(hints, fmt.Sprintf("%d seconds long", durationSeconds))
	}

	verb := "Generate an image"
	if kind == "video" {
		verb = "Generate a video"
	}

	if len(hints) == 0 {
		return verb + ": " + strings.TrimSpace(prompt)
	}

	return fmt.Sprintf("%s (%s): %s", verb, strings.Join(hints, ", "), strings.TrimSpace(prompt))
}

func defaultMIME(kind string) string {
	if kind == "video" {
		return "video/mp4"
	}

	return "image/png"
}
