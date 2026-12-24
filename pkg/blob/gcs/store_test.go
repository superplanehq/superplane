package gcs

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetReturnsStoredGzipBytes(t *testing.T) {
	var stored bytes.Buffer
	writer := gzip.NewWriter(&stored)
	_, err := writer.Write([]byte("archived log\n"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("X-Goog-Stored-Content-Encoding", "gzip")
		_, _ = w.Write(stored.Bytes())
	}))
	t.Cleanup(server.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", server.URL)
	t.Setenv("BLOB_STORAGE_BUCKET", "superplane")
	t.Setenv("BLOB_STORAGE_CREDENTIALS_FILE", "")

	store, err := NewProvider()
	require.NoError(t, err)
	reader, err := store.Get(t.Context(), "logs/final.gz")
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	content, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, stored.Bytes(), content)
}
