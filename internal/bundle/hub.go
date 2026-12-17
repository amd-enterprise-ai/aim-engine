// MIT License
//
// Copyright (c) 2026 Advanced Micro Devices, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package bundle

import (
	"context"
	"crypto/sha1" //nolint:gosec // git blob IDs are SHA-1; this verifies them, it does not secure anything
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultHubEndpoint = "https://huggingface.co"
	// downloadStallTimeout aborts an attempt that receives nothing for this
	// long, so a dead connection is retried instead of hanging.
	downloadStallTimeout = 60 * time.Second
	downloadAttempts     = 5
)

// Hub reads model repositories from the Hugging Face Hub, or the mirror
// HF_ENDPOINT names, with the token the hf CLI would use.
type Hub struct {
	Endpoint string
	token    string
	client   *http.Client
}

// Repository is the file list of a Hub repository at a pinned revision.
type Repository struct {
	Revision string
	Files    []LockedFile
}

// NewHub returns a Hub configured from the environment like the hf CLI:
// HF_ENDPOINT, then HF_TOKEN, HF_TOKEN_PATH or the token `hf auth login` saved.
func NewHub() *Hub {
	endpoint := strings.TrimRight(os.Getenv("HF_ENDPOINT"), "/")
	if endpoint == "" {
		endpoint = defaultHubEndpoint
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Minute
	return &Hub{Endpoint: endpoint, token: hubToken(), client: &http.Client{Transport: transport}}
}

// HasToken reports whether requests are authenticated.
func (h *Hub) HasToken() bool {
	return h.token != ""
}

// Host is the host name of the endpoint, for messages.
func (h *Hub) Host() string {
	if parsed, err := url.Parse(h.Endpoint); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return h.Endpoint
}

// Reachable reports whether the endpoint answers HTTP at all, whatever the
// status, so that an air-gapped machine can tell it has no Hub access before
// it tries to download.
func (h *Hub) Reachable(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, h.Endpoint, nil)
	if err != nil {
		return err
	}
	response, err := h.client.Do(request)
	if err != nil {
		return fmt.Errorf("reach %s: %w", h.Endpoint, err)
	}
	return response.Body.Close()
}

func hubToken() string {
	for _, name := range []string{"HF_TOKEN", "HUGGING_FACE_HUB_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token
		}
	}
	tokenPath := os.Getenv("HF_TOKEN_PATH")
	if tokenPath == "" {
		home := os.Getenv("HF_HOME")
		if home == "" {
			userHome, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			home = filepath.Join(userHome, ".cache", "huggingface")
		}
		tokenPath = filepath.Join(home, "token")
	}
	content, err := os.ReadFile(tokenPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

// Repository returns the files of the model repository repo at revision, and
// the commit the revision points to.
func (h *Hub) Repository(ctx context.Context, repo, revision string) (*Repository, error) {
	endpoint := fmt.Sprintf("%s/api/models/%s/revision/%s?blobs=true", h.Endpoint, escapePath(repo), url.PathEscape(revision))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	h.authorize(request)
	response, err := h.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("reach %s: %w", h.Endpoint, err)
	}
	defer func() { _ = response.Body.Close() }()
	if err := h.checkStatus(response, repo); err != nil {
		return nil, err
	}

	var info struct {
		SHA      string `json:"sha"`
		Siblings []struct {
			Path   string `json:"rfilename"`
			Size   int64  `json:"size"`
			BlobID string `json:"blobId"`
			LFS    *struct {
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"lfs"`
		} `json:"siblings"`
	}
	if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("read the file list of %s: %w", repo, err)
	}
	repository := &Repository{Revision: info.SHA}
	for _, sibling := range info.Siblings {
		file := LockedFile{Path: sibling.Path, Size: sibling.Size, GitSHA1: sibling.BlobID}
		if sibling.LFS != nil {
			file.Size = sibling.LFS.Size
			file.SHA256 = sibling.LFS.SHA256
			file.GitSHA1 = ""
		}
		repository.Files = append(repository.Files, file)
	}
	return repository, nil
}

func (h *Hub) checkStatus(response *http.Response, repo string) error {
	switch {
	case response.StatusCode < 300:
		return nil
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		if h.HasToken() {
			return fmt.Errorf("the Hugging Face token has no access to %s: accept its license on the Hub, or use a token that can read it", repo)
		}
		return fmt.Errorf("%s needs a Hugging Face token: set HF_TOKEN, or run `hf auth login`", repo)
	case response.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s has no model %s", h.Endpoint, repo)
	default:
		return &retryableError{fmt.Errorf("%s answered %s for %s", h.Endpoint, response.Status, repo)}
	}
}

// Download writes file of repo at revision to dest, resuming a partial
// download, and checks its checksum. progress receives the bytes as they
// arrive. Failed attempts are retried, continuing where they stopped.
func (h *Hub) Download(ctx context.Context, repo, revision string, file LockedFile, dest string, progress func(int64)) error {
	var err error
	for attempt := 1; attempt <= downloadAttempts; attempt++ {
		err = h.downloadOnce(ctx, repo, revision, file, dest, progress)
		if err == nil || ctx.Err() != nil || !isRetryable(err) {
			return err
		}
		if attempt < downloadAttempts {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<(attempt-1)) * time.Second):
			}
		}
	}
	return fmt.Errorf("%s: gave up after %d attempts: %w", file.Path, downloadAttempts, err)
}

func (h *Hub) downloadOnce(ctx context.Context, repo, revision string, file LockedFile, dest string, progress func(int64)) error {
	partial := dest + ".incomplete"
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	output, err := os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = output.Close() }()

	checksum := newFileChecksum(file)
	offset, err := io.Copy(checksum, output)
	if err != nil {
		return err
	}
	if offset > file.Size {
		if err := restart(output, checksum); err != nil {
			return err
		}
		offset = 0
	}

	if offset < file.Size {
		if err := h.fetchRange(ctx, repo, revision, file, offset, output, checksum, progress); err != nil {
			return err
		}
	}
	if err := output.Close(); err != nil {
		return err
	}
	if err := checksum.verify(); err != nil {
		_ = os.Remove(partial)
		return &retryableError{fmt.Errorf("%s: %w", file.Path, err)}
	}
	return os.Rename(partial, dest)
}

func (h *Hub) fetchRange(
	ctx context.Context,
	repo, revision string,
	file LockedFile,
	offset int64,
	output *os.File,
	checksum *fileChecksum,
	progress func(int64),
) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	endpoint := fmt.Sprintf("%s/%s/resolve/%s/%s", h.Endpoint, escapePath(repo), url.PathEscape(revision), escapePath(file.Path))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	h.authorize(request)
	if offset > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	response, err := h.client.Do(request)
	if err != nil {
		return &retryableError{fmt.Errorf("%s: %w", file.Path, err)}
	}
	defer func() { _ = response.Body.Close() }()

	switch response.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		if offset > 0 {
			if err := restart(output, checksum); err != nil {
				return err
			}
		}
	default:
		if err := h.checkStatus(response, repo); err != nil {
			return err
		}
		return &retryableError{fmt.Errorf("%s: unexpected %s", file.Path, response.Status)}
	}

	var lastRead atomic.Int64
	lastRead.Store(time.Now().UnixNano())
	go watchStall(ctx, cancel, &lastRead)
	body := &progressReader{reader: response.Body, progress: progress, lastRead: &lastRead}
	if _, err := io.Copy(io.MultiWriter(output, checksum), body); err != nil {
		if cause := context.Cause(ctx); errors.Is(cause, errStalled) {
			err = cause
		}
		return &retryableError{fmt.Errorf("%s: %w", file.Path, err)}
	}
	return nil
}

var errStalled = fmt.Errorf("no data for %s", downloadStallTimeout)

func watchStall(ctx context.Context, cancel context.CancelCauseFunc, lastRead *atomic.Int64) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Since(time.Unix(0, lastRead.Load())) > downloadStallTimeout {
				cancel(errStalled)
				return
			}
		}
	}
}

func restart(output *os.File, checksum *fileChecksum) error {
	if err := output.Truncate(0); err != nil {
		return err
	}
	if _, err := output.Seek(0, io.SeekStart); err != nil {
		return err
	}
	checksum.reset()
	return nil
}

func (h *Hub) authorize(request *http.Request) {
	if h.token != "" {
		request.Header.Set("Authorization", "Bearer "+h.token)
	}
}

func escapePath(p string) string {
	segments := strings.Split(p, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

type progressReader struct {
	reader   io.Reader
	progress func(int64)
	lastRead *atomic.Int64
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.lastRead.Store(time.Now().UnixNano())
		if r.progress != nil {
			r.progress(int64(n))
		}
	}
	return n, err
}

// retryableError is a failure a later attempt can get past: a dropped
// connection, a server error, or a corrupted transfer.
type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func isRetryable(err error) bool {
	var retryable *retryableError
	var netErr net.Error
	return errors.As(err, &retryable) || errors.As(err, &netErr)
}

// fileChecksum computes the checksum a LockedFile records: the SHA-256 of
// the content, or the git blob SHA-1 of a small file.
type fileChecksum struct {
	file LockedFile
	hash hash.Hash
}

func newFileChecksum(file LockedFile) *fileChecksum {
	c := &fileChecksum{file: file}
	c.reset()
	return c
}

func (c *fileChecksum) reset() {
	if c.file.SHA256 != "" {
		c.hash = sha256.New()
		return
	}
	c.hash = sha1.New() //nolint:gosec // see the import
	_, _ = fmt.Fprintf(c.hash, "blob %d\x00", c.file.Size)
}

func (c *fileChecksum) Write(p []byte) (int, error) {
	return c.hash.Write(p)
}

func (c *fileChecksum) verify() error {
	want := c.file.SHA256
	if want == "" {
		want = c.file.GitSHA1
	}
	if want == "" {
		return nil
	}
	if got := hex.EncodeToString(c.hash.Sum(nil)); got != want {
		return fmt.Errorf("checksum mismatch: got %s, want %s", got, want)
	}
	return nil
}
