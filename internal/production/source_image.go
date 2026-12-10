package production

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	maxSourceHTMLBytes  = 1 << 20  // 1 MB
	maxSourceImageBytes = 15 << 20 // 15 MB
	minSourceImageDim   = 200
)

var (
	metaTagRe  = regexp.MustCompile(`(?is)<meta\s+[^>]+>`)
	metaAttrRe = regexp.MustCompile(`(?is)(property|name|content)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func (s *Service) fetchSourceImage(ctx context.Context, workflowID string, revAttempt int, sourceRefs []string) (provider.Artifact, string, error) {
	client := s.sourceHTTP
	allowPrivate := true
	if client == nil {
		allowPrivate = false
		client = &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				return validateExternalURL(req.URL, false)
			},
		}
	}

	limit := len(sourceRefs)
	if limit > 3 {
		limit = 3
	}

	var lastErr error
	for _, rawRef := range sourceRefs[:limit] {
		art, imgURL, err := s.tryArticleSourceImage(ctx, client, allowPrivate, workflowID, revAttempt, rawRef)
		if err == nil {
			return art, imgURL, nil
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("no source references provided")
	}
	return provider.Artifact{}, "", lastErr
}

func (s *Service) tryArticleSourceImage(ctx context.Context, client *http.Client, allowPrivate bool, workflowID string, revAttempt int, rawArticleURL string) (provider.Artifact, string, error) {
	articleURL, err := url.Parse(strings.TrimSpace(rawArticleURL))
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("invalid source URL: %w", err)
	}
	if err := validateExternalURL(articleURL, allowPrivate); err != nil {
		return provider.Artifact{}, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, articleURL.String(), nil)
	if err != nil {
		return provider.Artifact{}, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; MediaSwarm/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := client.Do(req)
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("fetch source page: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return provider.Artifact{}, "", fmt.Errorf("source page HTTP %d", resp.StatusCode)
	}

	htmlBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceHTMLBytes))
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("read source page: %w", err)
	}

	rawImgURL := extractOGImageURL(string(htmlBytes))
	if rawImgURL == "" {
		return provider.Artifact{}, "", fmt.Errorf("no og:image found in source page")
	}

	imgURL, err := resp.Request.URL.Parse(rawImgURL)
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("parse og:image URL: %w", err)
	}
	if err := validateExternalURL(imgURL, allowPrivate); err != nil {
		return provider.Artifact{}, "", err
	}

	imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL.String(), nil)
	if err != nil {
		return provider.Artifact{}, "", err
	}
	imgReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; MediaSwarm/1.0)")
	imgReq.Header.Set("Accept", "image/jpeg,image/png,image/*")

	imgResp, err := client.Do(imgReq)
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("download source image: %w", err)
	}
	defer imgResp.Body.Close()

	if imgResp.StatusCode >= 400 {
		return provider.Artifact{}, "", fmt.Errorf("source image HTTP %d", imgResp.StatusCode)
	}

	imgData, err := io.ReadAll(io.LimitReader(imgResp.Body, maxSourceImageBytes+1))
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("read source image: %w", err)
	}
	if len(imgData) == 0 || len(imgData) > maxSourceImageBytes {
		return provider.Artifact{}, "", fmt.Errorf("source image size out of bounds")
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(imgData))
	if err != nil {
		return provider.Artifact{}, "", fmt.Errorf("source image is not a decodable JPEG/PNG: %w", err)
	}
	if cfg.Width < minSourceImageDim || cfg.Height < minSourceImageDim {
		return provider.Artifact{}, "", fmt.Errorf("source image too small (%dx%d)", cfg.Width, cfg.Height)
	}

	ext := ".jpg"
	mimeType := "image/jpeg"
	if format == "png" {
		ext = ".png"
		mimeType = "image/png"
	}

	sum := sha256.Sum256(imgData)
	hashHex := hex.EncodeToString(sum[:])

	dir := filepath.Join(s.dataDir, "artifacts", filepath.Base(workflowID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return provider.Artifact{}, "", fmt.Errorf("create artifact dir: %w", err)
	}

	outPath := filepath.Join(dir, fmt.Sprintf("source_rev%d_%s%s", revAttempt, hashHex[:8], ext))
	if err := os.WriteFile(outPath, imgData, 0o644); err != nil {
		return provider.Artifact{}, "", fmt.Errorf("write source image: %w", err)
	}

	return provider.Artifact{
		Path:      outPath,
		SHA256:    hashHex,
		MIME:      mimeType,
		SizeBytes: int64(len(imgData)),
	}, imgURL.String(), nil
}

func extractOGImageURL(doc string) string {
	var twitterFallback string
	for _, tag := range metaTagRe.FindAllString(doc, -1) {
		var key, content string
		for _, m := range metaAttrRe.FindAllStringSubmatch(tag, -1) {
			attrName := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			switch attrName {
			case "property", "name":
				key = strings.ToLower(strings.TrimSpace(val))
			case "content":
				content = strings.TrimSpace(html.UnescapeString(val))
			}
		}
		if content == "" {
			continue
		}
		if key == "og:image" || key == "og:image:secure_url" {
			return content
		}
		if (key == "twitter:image" || key == "twitter:image:src") && twitterFallback == "" {
			twitterFallback = content
		}
	}
	return twitterFallback
}

func validateExternalURL(u *url.URL, allowPrivate bool) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("unsupported URL scheme or host")
	}
	if allowPrivate {
		return nil
	}

	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("private host blocked")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("private IP blocked")
		}
	}
	return nil
}
