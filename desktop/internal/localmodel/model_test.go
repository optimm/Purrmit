//go:build (darwin && !ios) || (linux && !android)

package localmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixture = "GGUF example"

func fixtureModel(contents string) modelSpec {
	sum := sha256.Sum256([]byte(fixture))
	return modelSpec{
		size:   int64(len(fixture)),
		digest: hex.EncodeToString(sum[:]),
		download: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(contents)), nil
		},
	}
}

func testDir(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallAndVerify(t *testing.T) {
	root := testDir(t)
	path := filepath.Join(root, "Purrmit", "models")
	source := filepath.Join(root, "import.gguf")
	if err := os.WriteFile(source, []byte(fixture), 0644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	model := fixtureModel("")
	var progress int64
	if err := model.install(ctx, path, source, func(n int64) { progress = n }); err != nil {
		t.Fatal(err)
	}
	if progress != model.size {
		t.Fatalf("progress = %d, want %d", progress, model.size)
	}
	file, err := model.verify(ctx, path)
	if want := filepath.Join(path, filename); err != nil || file != want {
		t.Fatalf("verify = %q, %v, want %q", file, err, want)
	}
	for _, name := range []string{filepath.Dir(path), path, file} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		}
		if info.Mode().Perm() != want {
			t.Fatalf("%q permissions = %o, want %o", name, info.Mode().Perm(), want)
		}
	}
	if err := os.WriteFile(file, []byte("bad! example"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := model.verify(ctx, path); !errors.Is(err, errInvalid) {
		t.Fatalf("corrupt cache verify = %v", err)
	}
	if err := model.install(ctx, path, source, nil); err != nil {
		t.Fatalf("replace corrupt cache = %v", err)
	}
	if _, err := model.verify(ctx, path); err != nil {
		t.Fatal(err)
	}
}

func TestFailedDownloadKeepsCache(t *testing.T) {
	path := filepath.Join(testDir(t), "Purrmit", "models")
	ctx := context.Background()
	good := fixtureModel(fixture)
	if err := good.install(ctx, path, "", nil); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{"short", fixture + "long", "bad! example"} {
		model := fixtureModel(payload)
		if err := model.install(ctx, path, "", nil); !errors.Is(err, errInvalid) {
			t.Fatalf("invalid payload install = %v", err)
		}
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := good.install(cancelCtx, path, "", func(int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled install = %v", err)
	}
	if _, err := good.verify(ctx, path); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(path)
	if err != nil || len(files) != 1 || files[0].Name() != filename {
		t.Fatalf("cache after failure = %v, %v", files, err)
	}
}

func TestInstallRejectsUnsafeCachePaths(t *testing.T) {
	root := testDir(t)
	app := filepath.Join(root, "Purrmit")
	path := filepath.Join(app, "models")
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, app); err != nil {
		t.Fatal(err)
	}
	good := fixtureModel(fixture)
	ctx := context.Background()
	if err := good.install(ctx, path, "", nil); !errors.Is(err, errCache) {
		t.Fatalf("symlink parent install = %v", err)
	}
	if err := os.Remove(app); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(app, 0770); err != nil {
		t.Fatal(err)
	}
	if err := good.install(ctx, path, "", nil); !errors.Is(err, errCache) {
		t.Fatalf("writable parent install = %v", err)
	}
	if err := os.Chmod(app, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, filename)
	if err := os.WriteFile(target, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(path, filename)); err != nil {
		t.Fatal(err)
	}
	if err := good.install(ctx, path, "", nil); !errors.Is(err, errCache) {
		t.Fatalf("symlink destination install = %v", err)
	}
	if _, err := good.verify(ctx, path); !errors.Is(err, errCache) {
		t.Fatalf("symlink destination verify = %v", err)
	}
	if contents, err := os.ReadFile(target); err != nil || string(contents) != fixture {
		t.Fatalf("symlink target changed: %q, %v", contents, err)
	}
}
