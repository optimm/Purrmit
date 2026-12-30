// Package localmodel installs and verifies the model used by the Access desk.
package localmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const (
	Size     int64 = 1280835840
	filename       = "Qwen3.5-2B-Q4_K_M.gguf"
	digest         = "aaf42c8b7c3cab2bf3d69c355048d4a0ee9973d48f16c731c0520ee914699223"
)

var (
	errCache   = errors.New("local model cache is missing or unsafe")
	errInvalid = errors.New("model file does not match the pinned size and SHA-256")
	errImport  = errors.New("could not read the selected model file")
	errWrite   = errors.New("could not write the local model cache")
)

type modelSpec struct {
	size     int64
	digest   string
	download func(context.Context) (io.ReadCloser, error)
}

var pinned = modelSpec{size: Size, digest: digest, download: download}

func cacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(dir) {
		return "", errCache
	}
	return filepath.Join(dir, "Purrmit", "models"), nil
}

// Present reports whether the cache has a private regular file of the pinned size.
func Present() bool {
	path, err := cacheDir()
	if err != nil {
		return false
	}
	dir, err := openCache(path, false)
	if err != nil {
		return false
	}
	defer dir.close()
	return dir.present(Size)
}

// Verify checks the complete cache contents and returns the absolute model path.
func Verify(ctx context.Context) (string, error) {
	path, err := cacheDir()
	if err != nil {
		return "", err
	}
	return pinned.verify(ctx, path)
}

func (m modelSpec) verify(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := openCache(path, false)
	if err != nil {
		return "", err
	}
	defer dir.close()
	file, err := dir.openModel(m.size)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if err := m.transfer(ctx, file, io.Discard, nil, errCache); err != nil {
		return "", err
	}
	if !dir.matches(path, file) {
		return "", errCache
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return filepath.Join(path, filename), nil
}

// Install installs the pinned model from an absolute file path or, when source is
// empty, from the pinned Hugging Face URL. Progress counts bytes written.
func Install(ctx context.Context, source string, progress func(int64)) error {
	path, err := cacheDir()
	if err != nil {
		return err
	}
	return pinned.install(ctx, path, source, progress)
}

func (m modelSpec) install(ctx context.Context, path, source string, progress func(int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := openCache(path, true)
	if err != nil {
		return err
	}
	defer dir.close()
	staged, err := dir.stage()
	if err != nil {
		return err
	}
	defer staged.discard()

	var input io.ReadCloser
	inputError := errImport
	if source == "" {
		input, err = m.download(ctx)
		inputError = errDownload
	} else if filepath.IsAbs(source) {
		input, err = openImport(source, m.size)
	} else {
		return errImport
	}
	if err != nil {
		return err
	}
	defer input.Close()

	if err := m.transfer(ctx, input, staged.file, progress, inputError); err != nil {
		return err
	}
	if staged.file.Sync() != nil {
		return errWrite
	}
	return staged.publish(ctx, path)
}

func (m modelSpec) transfer(ctx context.Context, src io.Reader, dst io.Writer, progress func(int64), inputError error) error {
	hash := sha256.New()
	buffer := make([]byte, 256*1024)
	for written := int64(0); written < m.size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buffer[:min(int64(len(buffer)), m.size-written)]
		n, err := io.ReadFull(src, chunk)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return errInvalid
		}
		if err != nil {
			return inputError
		}
		if count, err := dst.Write(chunk[:n]); err != nil || count != n {
			return errWrite
		}
		hash.Write(chunk[:n])
		written += int64(n)
		if progress != nil {
			progress(written)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := io.ReadFull(src, buffer[:1])
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if n != 0 {
		return errInvalid
	}
	if err != io.EOF {
		return inputError
	}
	if hex.EncodeToString(hash.Sum(nil)) != m.digest {
		return errInvalid
	}
	return nil
}
