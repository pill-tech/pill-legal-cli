// Package safeparse holds the hardened decoders pill-legal uses on provider
// payloads: ZIP with entry/size/ratio caps, strict XML without entity
// expansion, a formula-free XLSX cell reader and ISO-8859-1 decoding.
package safeparse

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	MaxZipEntries     = 2000
	MaxEntryBytes     = 128 << 20
	MaxTotalExpanded  = 128 << 20
	MaxCompressedZip  = 64 << 20
	MaxZipRatio       = 200
	minRatioCheckSize = 1 << 20
)

// ErrLimit marks a cap violation.
var ErrLimit = errors.New("safeparse: size limit exceeded")

// Zip is an opened, pre-validated archive.
type Zip struct {
	r     *zip.Reader
	total int64
}

// OpenZip validates the archive directory before any entry is read.
func OpenZip(data []byte) (*Zip, error) {
	if len(data) > MaxCompressedZip {
		return nil, fmt.Errorf("%w: archive is %d bytes", ErrLimit, len(data))
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("safeparse: bad zip: %v", err)
	}
	if len(r.File) > MaxZipEntries {
		return nil, fmt.Errorf("%w: %d zip entries", ErrLimit, len(r.File))
	}
	var declared uint64
	for _, f := range r.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") || strings.Contains(f.Name, "\\") {
			return nil, fmt.Errorf("safeparse: unsafe zip entry name %q", f.Name)
		}
		if f.UncompressedSize64 > MaxEntryBytes {
			return nil, fmt.Errorf("%w: entry %q declares %d bytes", ErrLimit, f.Name, f.UncompressedSize64)
		}
		declared += f.UncompressedSize64
	}
	if declared > MaxTotalExpanded {
		return nil, fmt.Errorf("%w: archive declares %d expanded bytes", ErrLimit, declared)
	}
	return &Zip{r: r}, nil
}

// Names lists entry names.
func (z *Zip) Names() []string {
	out := make([]string, 0, len(z.r.File))
	for _, f := range z.r.File {
		out = append(out, f.Name)
	}
	return out
}

// Read returns one entry's bytes, enforcing actual (not just declared) sizes
// and a compression-ratio guard.
func (z *Zip) Read(name string) ([]byte, error) {
	for _, f := range z.r.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("safeparse: open %q: %v", name, err)
		}
		defer rc.Close()
		limit := int64(MaxEntryBytes)
		if rem := MaxTotalExpanded - z.total; rem < limit {
			limit = rem
		}
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil {
			return nil, fmt.Errorf("safeparse: read %q: %v", name, err)
		}
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("%w: entry %q", ErrLimit, name)
		}
		if len(b) > minRatioCheckSize && f.CompressedSize64 > 0 && uint64(len(b))/f.CompressedSize64 > MaxZipRatio {
			return nil, fmt.Errorf("%w: entry %q compression ratio", ErrLimit, name)
		}
		z.total += int64(len(b))
		return b, nil
	}
	return nil, fmt.Errorf("safeparse: zip entry %q not found", name)
}
