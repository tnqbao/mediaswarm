package ops

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type BackupManifest struct {
	Version   int               `json:"version"`
	CreatedAt string            `json:"created_at"`
	Files     map[string]string `json:"files"`
}

type BackupOptions struct {
	DBPath        string
	DataDir       string
	MasterKeyFile string
	DestPath      string
}

type RestoreResult struct {
	CreatedAt string   `json:"created_at"`
	Files     []string `json:"files"`
	DryRun    bool     `json:"dry_run"`
}

// CreateBackup snapshots the SQLite database online via VACUUM INTO and bundles it
// with encrypted session/key files and a SHA-256 manifest into a .tar.gz archive.
func CreateBackup(ctx context.Context, db *sql.DB, opts BackupOptions) (BackupManifest, error) {
	if strings.TrimSpace(opts.DestPath) == "" {
		return BackupManifest{}, fmt.Errorf("backup destination path is required")
	}

	tmpDir, err := os.MkdirTemp("", "mediaswarm-backup-*")
	if err != nil {
		return BackupManifest{}, fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	snapDB := filepath.Join(tmpDir, "mediaswarm.db")
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, snapDB); err != nil {
		return BackupManifest{}, fmt.Errorf("sqlite vacuum into snapshot: %w", err)
	}

	sources := map[string]string{
		"mediaswarm.db": snapDB,
	}

	keyPath := strings.TrimSpace(opts.MasterKeyFile)
	if keyPath == "" && opts.DataDir != "" {
		keyPath = filepath.Join(opts.DataDir, "master.key")
	}
	if keyPath != "" {
		if _, statErr := os.Stat(keyPath); statErr == nil {
			sources["master.key"] = keyPath
		}
	}

	if opts.DataDir != "" {
		sessPath := filepath.Join(opts.DataDir, "muse-sessions.enc")
		if _, statErr := os.Stat(sessPath); statErr == nil {
			sources["muse-sessions.enc"] = sessPath
		}
	}

	manifest := BackupManifest{
		Version:   1,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Files:     make(map[string]string, len(sources)),
	}

	for name, path := range sources {
		sum, hashErr := hashFile(path)
		if hashErr != nil {
			return BackupManifest{}, fmt.Errorf("hash %s: %w", name, hashErr)
		}
		manifest.Files[name] = sum
	}

	if err := os.MkdirAll(filepath.Dir(opts.DestPath), 0o750); err != nil {
		return BackupManifest{}, fmt.Errorf("prepare backup dir: %w", err)
	}

	outFile, err := os.OpenFile(opts.DestPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("create backup archive: %w", err)
	}
	defer func() { _ = outFile.Close() }()

	gz := gzip.NewWriter(outFile)
	tw := tar.NewWriter(gz)

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupManifest{}, fmt.Errorf("marshal manifest: %w", err)
	}

	if err := writeTarBytes(tw, "manifest.json", manifestBytes); err != nil {
		return BackupManifest{}, err
	}

	for name, path := range sources {
		if err := writeTarFile(tw, name, path); err != nil {
			return BackupManifest{}, err
		}
	}

	if err := tw.Close(); err != nil {
		return BackupManifest{}, fmt.Errorf("close tar writer: %w", err)
	}
	if err := gz.Close(); err != nil {
		return BackupManifest{}, fmt.Errorf("close gzip writer: %w", err)
	}

	return manifest, nil
}

// RestoreBackup verifies archive integrity against manifest.json SHA-256 digests and,
// unless dryRun is true, extracts files safely into targetDir with 0600 permissions.
func RestoreBackup(srcPath, targetDir string, dryRun bool) (RestoreResult, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("open backup archive: %w", err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("open gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	extracted := make(map[string][]byte)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return RestoreResult{}, fmt.Errorf("read tar entry: %w", err)
		}

		clean := filepath.Clean(hdr.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || strings.Contains(clean, string(filepath.Separator)) || filepath.IsAbs(clean) {
			return RestoreResult{}, fmt.Errorf("unsafe archive entry path %q", hdr.Name)
		}

		data, err := io.ReadAll(io.LimitReader(tr, 256<<20))
		if err != nil {
			return RestoreResult{}, fmt.Errorf("read archive entry %s: %w", clean, err)
		}

		extracted[clean] = data
	}

	rawManifest, ok := extracted["manifest.json"]
	if !ok {
		return RestoreResult{}, fmt.Errorf("backup archive missing manifest.json")
	}

	var manifest BackupManifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return RestoreResult{}, fmt.Errorf("parse backup manifest: %w", err)
	}

	if len(manifest.Files) == 0 {
		return RestoreResult{}, fmt.Errorf("backup manifest lists no files")
	}

	fileNames := make([]string, 0, len(manifest.Files))
	for name, expectedHash := range manifest.Files {
		data, exists := extracted[name]
		if !exists {
			return RestoreResult{}, fmt.Errorf("backup archive missing declared file %q", name)
		}

		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != expectedHash {
			return RestoreResult{}, fmt.Errorf("checksum mismatch for %q", name)
		}

		fileNames = append(fileNames, name)
	}

	if dryRun {
		return RestoreResult{CreatedAt: manifest.CreatedAt, Files: fileNames, DryRun: true}, nil
	}

	if strings.TrimSpace(targetDir) == "" {
		return RestoreResult{}, fmt.Errorf("restore target directory is required")
	}

	if err := os.MkdirAll(targetDir, 0o750); err != nil {
		return RestoreResult{}, fmt.Errorf("create restore target dir: %w", err)
	}

	for _, name := range fileNames {
		dest := filepath.Join(targetDir, name)
		if err := os.WriteFile(dest, extracted[name], 0o600); err != nil {
			return RestoreResult{}, fmt.Errorf("write restored file %s: %w", name, err)
		}
	}

	return RestoreResult{CreatedAt: manifest.CreatedAt, Files: fileNames, DryRun: false}, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeTarBytes(tw *tar.Writer, name string, data []byte) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    int64(len(data)),
		ModTime: time.Now().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write tar header %s: %w", name, err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("write tar body %s: %w", name, err)
	}

	return nil
}

func writeTarFile(tw *tar.Writer, name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", name, err)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()

	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write tar header %s: %w", name, err)
	}
	if _, err := io.Copy(tw, f); err != nil {
		return fmt.Errorf("copy tar body %s: %w", name, err)
	}

	return nil
}
