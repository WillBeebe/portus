// Package portus transfers one approved artifact into a local, owner-controlled
// directory. The caller authenticates the approval and opens the source. No
// names, paths or permissions are taken from the remote party.
package portus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Approval pins the exact content authorized by the local owner.
type Approval struct {
	SHA256 string `json:"sha256"` // 64 lowercase hexadecimal characters
	Size   int64  `json:"size"`
}

type Options struct {
	MaxBytes int64 // Stop after this many new bytes. Zero allows the whole file.
}

type Result struct {
	ResumedBytes int64  `json:"resumed_bytes"`
	WrittenBytes int64  `json:"written_bytes"`
	SHA256       string `json:"sha256,omitempty"` // Populated only after publication.
}

var (
	ErrInterrupted = errors.New("portus: byte limit reached, resume with the same approval")
	ErrIntegrity   = errors.New("portus: content does not match approval")
	ErrBusy        = errors.New("portus: another transfer owns this partial file")
)

const bufferSize = 256 << 10

// Transfer reads only [0, approved.Size) from src. Supply a locally selected
// destination in an existing, trusted directory on a local filesystem supporting
// hard links and file locks. An existing destination is never replaced.
//
// On interruption, repeat with the same destination and approval. A private
// partial file holds the progress. Its length is an untrusted offset. Before
// publication the whole staged file is checked against the original digest.
// Cancellation is observed between reads, including during verification.
func Transfer(ctx context.Context, src io.ReaderAt, dest string, approved Approval, opts Options) (result Result, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	digest, err := hex.DecodeString(approved.SHA256)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != approved.SHA256 ||
		approved.Size < 0 || opts.MaxBytes < 0 || src == nil {
		return result, errors.New("portus: invalid approval, source or byte limit")
	}
	// A generic ReaderAt may represent a bounded range. Never probe outside
	// the approval, even to check for an extra byte.
	switch s := src.(type) {
	case interface{ Stat() (os.FileInfo, error) }:
		info, statErr := s.Stat()
		if statErr != nil {
			return result, statErr
		}
		if !info.Mode().IsRegular() || info.Size() != approved.Size {
			return result, ErrIntegrity
		}
	case interface{ Size() int64 }:
		if s.Size() != approved.Size {
			return result, ErrIntegrity
		}
	}
	root, name, err := openDestination(dest)
	if err != nil {
		return result, err
	}
	defer root.Close()
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return result, err
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%s", approved.SHA256, approved.Size, name))
	part := fmt.Sprintf(".portus-%x.part", key)
	f, err := lockPartial(root, part)
	if err != nil {
		return result, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return result, err
	}
	offset := info.Size()
	if offset > approved.Size {
		return result, ErrIntegrity
	}
	result.ResumedBytes = offset
	end := approved.Size
	if opts.MaxBytes > 0 && opts.MaxBytes < end-offset {
		end = offset + opts.MaxBytes
	}
	buf := make([]byte, bufferSize)
	for offset < end {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		block := buf[:min(int64(len(buf)), end-offset)]
		n, err := src.ReadAt(block, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return result, err
		}
		if n != len(block) {
			return result, ErrIntegrity
		}
		written, err := f.WriteAt(block, offset)
		result.WrittenBytes += int64(written)
		if err != nil {
			return result, err
		}
		offset += int64(written)
	}
	if err := f.Sync(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if offset < approved.Size {
		return result, ErrInterrupted
	}
	// Verify the bytes at rest, including everything left by earlier attempts.
	hash := sha256.New()
	for pos := int64(0); pos < approved.Size; {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		block := buf[:min(int64(len(buf)), approved.Size-pos)]
		if _, err := f.ReadAt(block, pos); err != nil {
			return result, err
		}
		hash.Write(block)
		pos += int64(len(block))
	}
	current, err := root.Lstat(part)
	if err != nil || !os.SameFile(info, current) || current.Size() != approved.Size {
		return result, ErrIntegrity
	}
	if hex.EncodeToString(hash.Sum(nil)) != approved.SHA256 {
		return result, errors.Join(ErrIntegrity, root.Remove(part))
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// Link is atomic and fails if another writer created name in the meantime.
	if err := root.Link(part, name); err != nil {
		return result, err
	}
	result.SHA256 = approved.SHA256
	return result, root.Remove(part)
}

func openDestination(dest string) (*os.Root, string, error) {
	name := filepath.Base(dest)
	if dest == "" || filepath.Clean(dest) != dest || name == "." || name == ".." ||
		name == string(filepath.Separator) || strings.HasPrefix(strings.ToLower(name), ".portus-") ||
		(!filepath.IsAbs(dest) && !filepath.IsLocal(dest)) {
		return nil, "", errors.New("portus: invalid destination")
	}
	dir, err := filepath.Abs(filepath.Dir(dest))
	if err != nil {
		return nil, "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, "", err
	}
	// macOS places its standard temporary directories below /private.
	systemAlias := runtime.GOOS == "darwin" && real == "/private"+dir &&
		(strings.HasPrefix(dir+"/", "/tmp/") || strings.HasPrefix(dir+"/", "/var/"))
	if real != dir && !systemAlias {
		return nil, "", errors.New("portus: symlink in destination directory")
	}
	root, err := os.OpenRoot(real)
	return root, name, err
}
