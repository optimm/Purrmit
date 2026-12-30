package localmodel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

const downloadURL = "https://huggingface.co/unsloth/Qwen3.5-2B-GGUF/resolve/f6d5376be1edb4d416d56da11e5397a961aca8ae/" + filename

var errDownload = errors.New("could not download the pinned model from Hugging Face")

func download(ctx context.Context) (io.ReadCloser, error) {
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	return fetchModel(ctx, transport, Size)
}

func fetchModel(ctx context.Context, transport http.RoundTripper, size int64) (io.ReadCloser, error) {
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: checkRedirect,
		Timeout:       time.Hour,
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, errDownload
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errDownload
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != "" ||
		(response.ContentLength >= 0 && response.ContentLength != size) {
		response.Body.Close()
		return nil, errDownload
	}
	return response.Body, nil
}

func checkRedirect(request *http.Request, previous []*http.Request) error {
	if len(previous) >= 10 || !allowedRedirect(request.URL) {
		return errDownload
	}
	// Go's default redirect referrer includes the previous URL's signed query.
	request.Header.Del("Referer")
	return nil
}

func allowedRedirect(target *url.URL) bool {
	if target.Scheme != "https" || target.User != nil || target.Opaque != "" {
		return false
	}
	switch target.Host {
	case "huggingface.co", "us.aws.cdn.hf.co", "eu.aws.cdn.hf.co",
		"cdn-lfs.hf.co", "cdn-lfs-us-1.hf.co", "cdn-lfs-eu-1.hf.co",
		"cdn-lfs.huggingface.co", "cdn-lfs-us-1.huggingface.co", "cdn-lfs-eu-1.huggingface.co",
		"cas-bridge.xethub.hf.co":
		return true
	default:
		return false
	}
}
