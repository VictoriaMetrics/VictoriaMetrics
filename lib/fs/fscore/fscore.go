package fscore

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	passwordHTTPTimeout        = 5 * time.Second
	passwordHTTPMaxBodySize    = 16 * 1024
	configHTTPTimeout          = 30 * time.Second
	configHTTPMaxBodySize      = 16 * 1024 * 1024
	httpErrorResponseSnippetSz = 4 * 1024
)

var (
	passwordHTTPClient = newHTTPClient(3*time.Second, 5*time.Second, 5*time.Second, passwordHTTPTimeout)
	configHTTPClient   = newHTTPClient(5*time.Second, 10*time.Second, 10*time.Second, configHTTPTimeout)
)

func newHTTPClient(dialTimeout, tlsHandshakeTimeout, responseHeaderTimeout, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	tr.TLSHandshakeTimeout = tlsHandshakeTimeout
	tr.ResponseHeaderTimeout = responseHeaderTimeout
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

// ReadPasswordFromFileOrHTTP reads password for the give path.
//
// The path can be an url - then the password is read from url.
func ReadPasswordFromFileOrHTTP(path string) (string, error) {
	data, err := readFileOrHTTP(path, passwordHTTPClient, passwordHTTPMaxBodySize)
	if err != nil {
		return "", err
	}
	pass := strings.TrimRightFunc(string(data), unicode.IsSpace)
	return pass, nil
}

// ReadFileOrHTTP reads path either from local filesystem or from http if path starts with http or https.
func ReadFileOrHTTP(path string) ([]byte, error) {
	return readFileOrHTTP(path, configHTTPClient, configHTTPMaxBodySize)
}

func readFileOrHTTP(path string, client *http.Client, maxBodySize int64) ([]byte, error) {
	if isHTTPURL(path) {
		// reads remote file via http or https, if url is given
		resp, err := client.Get(path)
		if err != nil {
			return nil, fmt.Errorf("cannot fetch %q: %w", path, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if len(data) > httpErrorResponseSnippetSz {
				data = data[:httpErrorResponseSnippetSz]
			}
			return nil, fmt.Errorf("unexpected status code when fetching %q: %d, expecting %d; response: %q", path, resp.StatusCode, http.StatusOK, data)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read %q: %w", path, err)
		}
		if int64(len(data)) > maxBodySize {
			return nil, fmt.Errorf("response body size exceeds %d bytes when fetching %q", maxBodySize, path)
		}
		return data, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %q: %w", path, err)
	}
	return data, nil
}

// GetFilepath returns full path to file for the given baseDir and path.
func GetFilepath(baseDir, path string) string {
	if filepath.IsAbs(path) || isHTTPURL(path) {
		return path
	}
	return filepath.Join(baseDir, path)
}

// isHTTPURL checks if a given targetURL is valid and contains a valid http scheme
func isHTTPURL(targetURL string) bool {
	parsed, err := url.Parse(targetURL)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""

}
