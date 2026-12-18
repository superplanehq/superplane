package blob

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	SignedURLMarkerParam = "sp_file"
	SignedURLMarkerValue = "1"
)

func SigningKey() ([]byte, error) {
	value := strings.TrimSpace(os.Getenv("BLOB_STORAGE_SIGNING_KEY"))
	if value == "" {
		return nil, fmt.Errorf("BLOB_STORAGE_SIGNING_KEY is not set")
	}
	return []byte(value), nil
}

func PublicBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/")
	if base != "" {
		return base
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}
	return fmt.Sprintf("http://localhost:%s", port)
}

func FileAccessURL(fileID uuid.UUID, ttl time.Duration, key []byte) (string, error) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	expires := StableExpiry(ttl).Unix()
	sig, err := SignFileAccess(fileID, expires, key)
	if err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("expires", strconv.FormatInt(expires, 10))
	query.Set("sig", sig)
	query.Set(SignedURLMarkerParam, SignedURLMarkerValue)
	return fmt.Sprintf("%s/api/v1/public/files/%s?%s", PublicBaseURL(), fileID, query.Encode()), nil
}

func SignFileAccess(fileID uuid.UUID, expires int64, key []byte) (string, error) {
	if fileID == uuid.Nil {
		return "", fmt.Errorf("file id is required")
	}
	if len(key) == 0 {
		return "", fmt.Errorf("signing key is required")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s.%d", fileID, expires)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func VerifyFileAccess(fileID uuid.UUID, expires int64, sig string, key []byte) error {
	if time.Now().Unix() > expires {
		return fmt.Errorf("file URL has expired")
	}
	expected, err := SignFileAccess(fileID, expires, key)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(strings.ToLower(expected))) {
		return fmt.Errorf("invalid file URL signature")
	}
	return nil
}

var httpURLPattern = regexp.MustCompile(`https?://[^\s)\]>"']+`)

// MarkdownFileURLCandidates finds links for stored-file reference restoration.
// These candidates are not authorized download URLs.
func MarkdownFileURLCandidates(markdown string) []string {
	seen := map[string]struct{}{}
	var urls []string
	for _, match := range httpURLPattern.FindAllString(markdown, -1) {
		if _, ok := FileIDFromMarkdownURLCandidate(match); !ok {
			continue
		}
		if _, exists := seen[match]; exists {
			continue
		}
		seen[match] = struct{}{}
		urls = append(urls, match)
	}
	return urls
}

// FileIDFromMarkdownURLCandidate extracts a possible file ID from a historical link.
// It does not verify the origin, signature, or expiry, and cannot authorize a download.
func FileIDFromMarkdownURLCandidate(raw string) (uuid.UUID, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return uuid.Nil, false
	}
	if parsed.Query().Get(SignedURLMarkerParam) != SignedURLMarkerValue {
		return uuid.Nil, false
	}
	if id, ok := fileIDFromPublicFilePath(parsed); ok {
		return id, true
	}
	return fileIDFromObjectStoragePath(parsed)
}

func fileIDFromPublicFilePath(parsed *url.URL) (uuid.UUID, bool) {
	trimmed := strings.Trim(parsed.Path, "/")
	prefix := "api/v1/public/files/"
	if !strings.HasPrefix(trimmed, prefix) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimPrefix(trimmed, prefix))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

func isObjectStorageHost(host string) bool {
	host = strings.ToLower(host)
	if host == "storage.googleapis.com" || strings.HasSuffix(host, ".storage.googleapis.com") {
		return true
	}
	if strings.HasSuffix(host, ".blob.core.windows.net") {
		return true
	}
	if host == "s3.amazonaws.com" || strings.HasSuffix(host, ".s3.amazonaws.com") {
		return true
	}
	if !strings.HasSuffix(host, ".amazonaws.com") {
		return false
	}
	return strings.HasPrefix(host, "s3.") || strings.Contains(host, ".s3.") || strings.Contains(host, ".s3-")
}

func fileIDFromObjectStoragePath(parsed *url.URL) (uuid.UUID, bool) {
	if !isObjectStorageHost(parsed.Hostname()) {
		return uuid.Nil, false
	}
	base := path.Base(strings.Trim(parsed.Path, "/"))
	id, err := uuid.Parse(base)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

// RewriteMarkdownFileURLCandidates rewrites text without fetching candidate URLs.
// The caller must check file scope in replace. Rejected candidates are removed.
func RewriteMarkdownFileURLCandidates(markdown string, replace func(uuid.UUID) (string, bool)) string {
	next := markdown
	for _, raw := range MarkdownFileURLCandidates(markdown) {
		id, ok := FileIDFromMarkdownURLCandidate(raw)
		if !ok {
			next = strings.ReplaceAll(next, raw, "")
			continue
		}
		replacement, found := replace(id)
		if !found {
			next = strings.ReplaceAll(next, raw, "")
			continue
		}
		next = strings.ReplaceAll(next, raw, replacement)
	}
	return next
}

func ResolveDownloadURL(ctx context.Context, provider Provider, storageKey string, fileID uuid.UUID, ttl time.Duration) (string, error) {
	if provider == nil {
		return "", ErrProviderNotConfigured
	}
	signed, err := provider.SignedGetURL(ctx, storageKey, ttl)
	if err == nil {
		return signed, nil
	}
	if !errors.Is(err, ErrSignedURLUnsupported) {
		return "", err
	}
	key, err := SigningKey()
	if err != nil {
		return "", err
	}
	return FileAccessURL(fileID, ttl, key)
}
