package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type server struct {
	data  disk
	store objects
	locks [256]sync.Mutex
}

func main() {
	root := os.Getenv("DATA_DIR")
	if root == "" {
		root = "data"
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		log.Fatal(err)
	}
	s := &server{data: disk(root), store: disk(root)}
	if name := os.Getenv("S3_BUCKET"); name != "" {
		backend, err := newBucket(name)
		if err != nil {
			log.Fatal(err)
		}
		s.store = backend
	}
	go func() {
		for {
			s.cleanup()
			time.Sleep(time.Minute)
		}
	}()
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8087"
	}
	log.Printf("Parcel listening on http://%s", addr)
	srv := http.Server{Addr: addr, Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, IdleTimeout: 60 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/files", s.create)
	mux.HandleFunc("/api/files/{id}", s.handle)
	mux.HandleFunc("POST /api/files/{id}/parts/{part}", s.handle)
	mux.HandleFunc("PUT /api/files/{id}/parts/{part}", s.handle)
	mux.HandleFunc("POST /api/files/{id}/finish", s.handle)
	mux.HandleFunc("GET /api/files/{id}/download", s.handle)
	mux.HandleFunc("GET /api/files/{id}/preview", s.handle)
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		_, local := s.store.(disk)
		jsonReply(w, map[string]any{"local": local, "maxSize": maxSize, "chunkSize": chunkSize})
	})
	mux.HandleFunc("/api/", http.NotFound)
	mux.HandleFunc("GET /f/{id}", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "web/dist/index.html") })
	mux.Handle("GET /", http.FileServer(http.Dir("web/dist")))
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "private, no-store")
		mux.ServeHTTP(w, r)
	}))
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string
		Size  int64
		Hours int
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	if err != nil || req.Size < 1 || req.Size > maxSize || len(req.Name) > 255 || strings.TrimSpace(req.Name) == "" ||
		strings.ContainsAny(req.Name, "/\\\x00\r\n") || (req.Hours != 1 && req.Hours != 24 && req.Hours != 168) {
		http.Error(w, "Check your file and its expiry.", 400)
		return
	}
	t := transfer{ID: token(), Key: token(), Name: req.Name, Size: req.Size, Lifetime: time.Duration(req.Hours) * time.Hour, Expires: time.Now().Add(24 * time.Hour)}
	dir := s.data.path(t.ID, "")
	if err := os.Mkdir(dir, 0700); err != nil {
		fail(w, err)
		return
	}
	if err := s.store.begin(r.Context(), &t); err != nil {
		os.Remove(dir)
		fail(w, err)
		return
	}
	if err := s.data.save(&t); err != nil {
		s.store.remove(r.Context(), &t)
		os.RemoveAll(dir)
		fail(w, err)
		return
	}
	jsonReply(w, map[string]string{"id": t.ID, "key": t.Key})
}

var validID = regexp.MustCompile("^[a-f0-9]{32}$")

func (s *server) lock(id string) func() {
	i, _ := strconv.ParseUint(id[:2], 16, 8)
	s.locks[i].Lock()
	return s.locks[i].Unlock
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, errIncomplete) {
		http.Error(w, "An upload part is missing. Try again.", 409)
		return
	}
	log.Printf("storage error: %v", err)
	http.Error(w, "Storage is unavailable. Try again.", 500)
}

func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	unlock := s.lock(id)
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	t, err := s.load(id)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if !time.Now().Before(t.Expires) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	if r.Method == "GET" || r.Method == "HEAD" {
		if !t.Ready {
			http.NotFound(w, r)
			return
		}
		// Long downloads must not hold a lock across other uploads.
		unlock()
		unlock = nil
		if strings.HasSuffix(r.URL.Path, "/preview") {
			if !t.Preview {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			http.ServeFile(w, r, s.data.path(id, "preview.jpg"))
		} else if strings.HasSuffix(r.URL.Path, "/download") {
			if err := s.store.download(w, r, t); err != nil {
				fail(w, err)
			}
		} else {
			jsonReply(w, map[string]any{"name": t.Name, "size": t.Size, "expires": t.Expires, "preview": t.Preview})
		}
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+t.Key)) != 1 {
		http.Error(w, "Not authorized", 403)
		return
	}
	switch {
	case r.Method == "DELETE":
		err = s.erase(ctx, t)
	case t.Ready:
		http.Error(w, "This upload is already complete.", 409)
		return
	case r.PathValue("part") != "":
		n, parse := strconv.Atoi(r.PathValue("part"))
		if parse != nil || n < 1 || n > t.count() {
			http.Error(w, "Invalid part", 400)
			return
		}
		if r.Method == "POST" {
			url, err := s.store.partURL(ctx, t, n)
			if err != nil {
				fail(w, err)
				return
			}
			jsonReply(w, map[string]string{"url": url})
			return
		}
		local, ok := s.store.(disk)
		if !ok {
			http.NotFound(w, r)
			return
		}
		err = local.put(t, n, r.Body)
	case strings.HasSuffix(r.URL.Path, "/finish"):
		if err = s.store.finish(ctx, t); err == nil {
			t.Preview = s.preview(ctx, t)
			t.Ready = true
			t.Expires = time.Now().Add(t.Lifetime)
			err = s.data.save(t)
			if err == nil {
				if _, ok := s.store.(disk); ok {
					for i := 1; i <= t.count(); i++ {
						os.Remove(s.data.path(id, strconv.Itoa(i)))
					}
				}
			}
		}
	default:
		http.Error(w, "Unsupported method", 405)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) erase(ctx context.Context, t *transfer) error {
	if err := s.store.remove(ctx, t); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(string(s.data), t.ID))
}

func (s *server) cleanup() {
	dirs, err := os.ReadDir(string(s.data))
	if err != nil {
		log.Print(err)
		return
	}
	for _, dir := range dirs {
		if !dir.IsDir() || !validID.MatchString(dir.Name()) {
			continue
		}
		unlock := s.lock(dir.Name())
		t, err := s.load(dir.Name())
		if err == nil && !time.Now().Before(t.Expires) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err = s.erase(ctx, t); err != nil {
				log.Print(fmt.Errorf("cleanup: %w", err))
			}
			cancel()
		}
		unlock()
	}
}

// Different storage configurations can share a data directory without sharing objects.
func (s *server) load(id string) (*transfer, error) {
	t, err := s.data.load(id)
	if err != nil {
		return nil, err
	}
	remote, ok := s.store.(*bucket)
	if (ok && *remote.name != t.Bucket) || (!ok && t.Bucket != "") {
		return nil, os.ErrNotExist
	}
	return t, nil
}
