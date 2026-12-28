package azure

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
)

func TestNewProviderRequiresAccountAndContainer(t *testing.T) {
	t.Setenv(envAccount, "")
	t.Setenv(envContainer, "superplane")
	_, err := NewProvider()
	require.Error(t, err)
	assert.Contains(t, err.Error(), envAccount)

	t.Setenv(envAccount, "superplanefiles")
	t.Setenv(envContainer, "")
	_, err = NewProvider()
	require.Error(t, err)
	assert.Contains(t, err.Error(), envContainer)
}

func TestSignedBlobURLKeepsPathSegmentsAndMarker(t *testing.T) {
	signed := signedBlobURL("acct", "superplane", "orgs/id/file name", "sv=2024-11-04&sig=abc")
	assert.Contains(t, signed, "https://acct.blob.core.windows.net/superplane/orgs/id/file%20name?")
	assert.Contains(t, signed, blob.SignedURLMarkerParam+"="+blob.SignedURLMarkerValue)
	assert.Contains(t, signed, "sig=abc")
}

func TestIsNotFoundMapsBlob404(t *testing.T) {
	assert.True(t, isNotFound(&azcore.ResponseError{StatusCode: http.StatusNotFound}))
	assert.False(t, isNotFound(&azcore.ResponseError{StatusCode: http.StatusForbidden}))
	assert.False(t, isNotFound(assert.AnError))
}

func TestGetReturnsStoredGzipBytes(t *testing.T) {
	var stored bytes.Buffer
	writer := gzip.NewWriter(&stored)
	_, err := writer.Write([]byte("archived log\n"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(stored.Bytes())
	}))
	t.Cleanup(server.Close)
	client, err := azblob.NewClientWithNoCredential(server.URL, nil)
	require.NoError(t, err)

	store := &Store{container: "superplane", client: client}
	reader, err := store.Get(t.Context(), "logs/final.gz")
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	content, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, stored.Bytes(), content)
}
