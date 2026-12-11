package webdav

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/mediarepo"
)

// Only generated archive names are sent to replica destinations. Never copy
// arbitrary user-supplied paths, and never overwrite an existing destination.
func ValidateFolder(address string) error {
	if len(address) > 2048 {
		return errors.New("адрес WebDAV слишком длинный")
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(address, "\r\n") {
		return errors.New("WebDAV: нужен HTTPS URL папки без логина, пароля, запроса или фрагмента")
	}
	for _, part := range strings.Split(u.EscapedPath(), "/") {
		unescaped, err := url.PathUnescape(part)
		if err != nil || unescaped == ".." || unescaped == "." || strings.ContainsAny(unescaped, "\\\x00") || strings.Contains(unescaped, "/") {
			return errors.New("WebDAV: небезопасный путь папки")
		}
	}
	return nil
}

type Client struct {
	base           string
	client         *http.Client
	user, password string
}

// NewClient creates a bounded, no-redirect client for a validated HTTPS
// WebDAV folder. Credentials are read only from the configured environment.
func NewClient(folder string, client *http.Client) (*Client, error) {
	if err := ValidateFolder(folder); err != nil {
		return nil, err
	}
	u, err := url.Parse(folder)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("WebDAV требует HTTPS URL без логина и query")
	}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: strings.TrimRight(folder, "/"), client: &copyClient, user: os.Getenv("JEYVO_BACKUP_WEBDAV_USER"), password: os.Getenv("JEYVO_BACKUP_WEBDAV_PASSWORD")}, nil
}
func (d *Client) Send(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	endpoint := d.base
	if path != "" {
		for _, part := range strings.Split(path, "/") {
			if part == "" || part == "." || part == ".." {
				return nil, 0, errors.New("неверный путь WebDAV")
			}
			endpoint += "/" + url.PathEscape(part)
		}
	}
	var input io.Reader
	if body != nil {
		input = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, input)
	if err != nil {
		return nil, 0, err
	}
	if d.user != "" {
		req.SetBasicAuth(d.user, d.password)
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("If-None-Match", "*")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("WebDAV соединение: %w", err)
	}
	defer resp.Body.Close()
	max := int64(mediarepo.MaxSnapshotBytes + 256)
	if method != "GET" {
		max = 4096
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(raw)) > max {
		return nil, 0, errors.New("ответ WebDAV превышает лимит")
	}
	return raw, resp.StatusCode, nil
}
func (d *Client) Mkdir(ctx context.Context, path string) error {
	_, code, err := d.Send(ctx, "MKCOL", path, nil)
	if err != nil {
		return err
	}
	if code == 201 || code == 200 || code == 204 || code == 405 {
		return nil
	}
	return fmt.Errorf("WebDAV MKCOL %s: HTTP %d", path, code)
}
func (d *Client) SendVerified(ctx context.Context, path string, expected []byte) error {
	raw, code, err := d.Send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code == 200 {
		if sha256.Sum256(raw) != sha256.Sum256(expected) {
			return fmt.Errorf("удалённый файл %s повреждён", path)
		}
		return nil
	}
	if code != 404 {
		return fmt.Errorf("WebDAV GET %s: HTTP %d", path, code)
	}
	_, code, err = d.Send(ctx, http.MethodPut, path, expected)
	if err != nil {
		return err
	}
	if code != 200 && code != 201 && code != 204 && code != 412 {
		return fmt.Errorf("WebDAV PUT %s: HTTP %d", path, code)
	}
	raw, code, err = d.Send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code != 200 || sha256.Sum256(raw) != sha256.Sum256(expected) {
		return fmt.Errorf("WebDAV: проверка SHA-256 %s не прошла", path)
	}
	return nil
}
