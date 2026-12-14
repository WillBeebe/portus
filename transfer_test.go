//go:build darwin || linux

package portus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func approve(data []byte) Approval {
	return Approval{SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
}

type readerAt func([]byte, int64) (int, error)

func (f readerAt) ReadAt(buf []byte, off int64) (int, error) { return f(buf, off) }

func partialFile(t *testing.T, dest string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(dest), ".portus-*.part"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one partial file, got %v, %v", files, err)
	}
	return files[0]
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, got %v", path, err)
	}
}

func TestResumeBoundedTransfer(t *testing.T) {
	data := bytes.Repeat([]byte("new artifact, same approval\n"), 100_000)
	dest := filepath.Join(t.TempDir(), "output.bin")
	approval := approve(data)
	next := int64(0)
	source := readerAt(func(p []byte, off int64) (int, error) {
		if off != next || len(p) > bufferSize || off+int64(len(p)) > approval.Size {
			t.Fatalf("unexpected read at %d for %d bytes, want offset %d", off, len(p), next)
		}
		next += int64(len(p))
		return copy(p, data[off:]), nil
	})
	const budget = 600_001
	for next < approval.Size {
		start := next
		got, err := Transfer(t.Context(), source, dest, approval, Options{MaxBytes: budget})
		if got.ResumedBytes != start || got.WrittenBytes != min(budget, approval.Size-start) {
			t.Fatalf("incorrect progress: %+v", got)
		}
		if next < approval.Size {
			if !errors.Is(err, ErrInterrupted) || got.SHA256 != "" {
				t.Fatalf("interrupted: %+v, %v", got, err)
			}
			absent(t, dest)
			if info, err := os.Lstat(partialFile(t, dest)); err != nil || info.Size() != next || info.Mode() != 0600 {
				t.Fatalf("incorrect checkpoint: %+v, %v", info, err)
			}
		} else if err != nil || got.SHA256 != approval.SHA256 {
			t.Fatalf("completed: %+v, %v", got, err)
		}
	}
	out, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(out, data) {
		t.Fatalf("wrong artifact: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(dest)); err != nil || len(entries) != 1 {
		t.Fatalf("leftover partial: %v, %v", entries, err)
	}
}

func TestApprovalAndIntegrity(t *testing.T) {
	data := []byte("approved")
	ok := approve(data)
	for _, tc := range []struct {
		name string
		a    Approval
	}{
		{"empty", Approval{}},
		{"invalid digest", Approval{SHA256: strings.Repeat("x", 64), Size: ok.Size}},
		{"negative size", Approval{SHA256: ok.SHA256, Size: -1}},
		{"different data", approve([]byte("replaced"))},
		{"longer file", approve(data[:3])},
		{"truncated file", approve(append(data, 'x'))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "out")
			if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, tc.a, Options{}); err == nil {
				t.Fatal("invalid transfer succeeded")
			}
			absent(t, dest)
		})
	}
	dest := filepath.Join(t.TempDir(), "out")
	if _, err := Transfer(t.Context(), bytes.NewReader(nil), dest, approve(nil), Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestCorruptPartialIsNeverPublished(t *testing.T) {
	data := []byte("the complete artifact")
	dest := filepath.Join(t.TempDir(), "out")
	a := approve(data)
	if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, a, Options{MaxBytes: 5}); !errors.Is(err, ErrInterrupted) {
		t.Fatal(err)
	}
	if err := os.WriteFile(partialFile(t, dest), []byte("wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, a, Options{}); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("corrupt prefix: %v", err)
	}
	absent(t, dest)
	result, err := Transfer(t.Context(), bytes.NewReader(data), dest, a, Options{})
	if err != nil || result.ResumedBytes != 0 {
		t.Fatalf("retry: %+v, %v", result, err)
	}
}

func TestCancellationAndReadFailure(t *testing.T) {
	data := make([]byte, bufferSize*3)
	a := approve(data)
	dest := filepath.Join(t.TempDir(), "out")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := readerAt(func(p []byte, off int64) (int, error) {
		cancel()
		return copy(p, data[off:]), nil
	})
	if _, err := Transfer(ctx, input, dest, a, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	absent(t, dest)
	disconnected := errors.New("disconnected")
	input = func(p []byte, off int64) (int, error) { return 0, disconnected }
	if _, err := Transfer(t.Context(), input, dest, a, Options{}); !errors.Is(err, disconnected) {
		t.Fatalf("read failure: %v", err)
	}
	absent(t, dest)
	input = func(p []byte, off int64) (int, error) { return len(p) - 1, io.EOF }
	if _, err := Transfer(t.Context(), input, dest, a, Options{}); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("early EOF: %v", err)
	}
	absent(t, dest)
	if result, err := Transfer(t.Context(), bytes.NewReader(data), dest, a, Options{}); err != nil || result.ResumedBytes != bufferSize {
		t.Fatalf("resume: %+v, %v", result, err)
	}
}

func TestDestinationAndPartialLinks(t *testing.T) {
	data := []byte("incoming")
	dir := t.TempDir()
	target := filepath.Join(dir, "untouched")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	deferredCheck := func() {
		t.Helper()
		b, err := os.ReadFile(target)
		if err != nil || string(b) != "old" {
			t.Fatalf("target changed: %q, %v", b, err)
		}
	}
	if err := os.Symlink(dir, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{target, dir + "/alias/out", dir + "/link", dir + "/../out", dir + "/.portus-conflict"} {
		if _, err := Transfer(t.Context(), bytes.NewReader(data), path, approve(data), Options{}); err == nil {
			t.Fatalf("unsafe path accepted: %s", path)
		}
		deferredCheck()
	}
	dest := filepath.Join(dir, "out")
	if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, approve(data), Options{MaxBytes: 1}); !errors.Is(err, ErrInterrupted) {
		t.Fatal(err)
	}
	part := partialFile(t, dest)
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		if err := os.Remove(part); err != nil {
			t.Fatal(err)
		}
		if err := link(target, part); err != nil {
			t.Fatal(err)
		}
		if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, approve(data), Options{}); err == nil {
			t.Fatal("partial link accepted")
		}
		deferredCheck()
		absent(t, dest)
	}
}

func TestBusyAndNoOverwriteOnPublication(t *testing.T) {
	data := []byte("incoming")
	dest := filepath.Join(t.TempDir(), "out")
	a := approve(data)
	input := readerAt(func(b []byte, off int64) (int, error) {
		if _, err := Transfer(t.Context(), bytes.NewReader(data), dest, a, Options{}); !errors.Is(err, ErrBusy) {
			t.Fatalf("want busy, got %v", err)
		}
		if err := os.WriteFile(dest, []byte("created while transferring"), 0600); err != nil {
			t.Fatal(err)
		}
		return copy(b, data[off:]), nil
	})
	if _, err := Transfer(t.Context(), input, dest, a, Options{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("want refusal to overwrite, got %v", err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "created while transferring" {
		t.Fatalf("racing destination overwritten: %q, %v", got, err)
	}
}
