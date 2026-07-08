package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	chunkSize = 8 << 20
	maxSize   = 10 << 30
)

var errIncomplete = errors.New("missing or incomplete part")

type transfer struct {
	Bucket         string
	ID, Key, Name  string
	Size           int64
	Expires        time.Time
	Lifetime       time.Duration
	Ready, Preview bool
	UploadID       string
}

func token() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (t transfer) count() int {
	return int((t.Size + chunkSize - 1) / chunkSize)
}

func (t transfer) partSize(n int) int64 {
	return min(chunkSize, t.Size-int64(n-1)*chunkSize)
}

func (t transfer) disposition() string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": t.Name})
}

type objects interface {
	begin(context.Context, *transfer) error
	partURL(context.Context, *transfer, int) (string, error)
	finish(context.Context, *transfer) error
	open(context.Context, *transfer) (io.ReadCloser, error)
	download(http.ResponseWriter, *http.Request, *transfer) error
	remove(context.Context, *transfer) error
}

type disk string

func (d disk) path(id, name string) string { return filepath.Join(string(d), id, name) }
func (d disk) save(t *transfer) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	temp := d.path(t.ID, "metadata.tmp")
	if err = os.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	return os.Rename(temp, d.path(t.ID, "metadata.json"))
}
func (d disk) load(id string) (*transfer, error) {
	data, err := os.ReadFile(d.path(id, "metadata.json"))
	if err != nil {
		return nil, err
	}
	var t transfer
	if err = json.Unmarshal(data, &t); err != nil {
		return nil, err
	}
	return &t, nil
}
func (d disk) begin(context.Context, *transfer) error { return nil }
func (d disk) partURL(_ context.Context, t *transfer, n int) (string, error) {
	return fmt.Sprintf("/api/files/%s/parts/%d", t.ID, n), nil
}
func (d disk) put(t *transfer, n int, src io.Reader) error {
	path := d.path(t.ID, strconv.Itoa(n))
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	size := t.partSize(n)
	wrote, err := io.Copy(f, io.LimitReader(src, size+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if wrote != size {
		return errIncomplete
	}
	return os.Rename(f.Name(), path)
}

func (d disk) finish(_ context.Context, t *transfer) error {
	target := d.path(t.ID, "original")
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	for i := 1; i <= t.count(); i++ {
		part, err := os.Open(d.path(t.ID, strconv.Itoa(i)))
		if err != nil {
			return errIncomplete
		}
		wrote, err := io.Copy(out, part)
		part.Close()
		if err != nil {
			return err
		}
		if wrote != t.partSize(i) {
			return errIncomplete
		}
	}
	return out.Sync()
}
func (d disk) open(_ context.Context, t *transfer) (io.ReadCloser, error) {
	return os.Open(d.path(t.ID, "original"))
}
func (d disk) download(w http.ResponseWriter, r *http.Request, t *transfer) error {
	f, err := os.Open(d.path(t.ID, "original"))
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", t.disposition())
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// The caller removes the whole directory, including incomplete parts.
func (d disk) remove(context.Context, *transfer) error { return nil }
