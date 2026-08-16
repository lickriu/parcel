package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func localServer(t *testing.T) *server {
	d := disk(t.TempDir())
	return &server{data: d, store: d}
}

func call(t *testing.T, s *server, method, path, key string, body io.Reader, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, body)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w
}

func start(t *testing.T, s *server, name string, size int) (string, string) {
	t.Helper()
	body := fmt.Sprintf("{\"name\":%q,\"size\":%d,\"hours\":1}", name, size)
	w := call(t, s, "POST", "/api/files", "", strings.NewReader(body), 200)
	var resp struct{ ID, Key string }
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return "/api/files/" + resp.ID, resp.Key
}

func TestShare(t *testing.T) {
	s := localServer(t)
	first := bytes.Repeat([]byte{1}, chunkSize)
	path, key := start(t, s, "notes.txt", len(first)+3)
	call(t, s, "GET", path, "", nil, 404)
	call(t, s, "POST", path+"/finish", key, nil, 409)
	call(t, s, "PUT", path+"/parts/2", "", strings.NewReader("end"), 403)
	call(t, s, "PUT", path+"/parts/3", key, strings.NewReader("end"), 400)
	call(t, s, "PUT", path+"/parts/2", key, strings.NewReader("en"), 409)
	call(t, s, "PUT", path+"/parts/2", key, strings.NewReader("end"), 204)
	call(t, s, "PUT", path+"/parts/1", key, bytes.NewReader(first), 204)
	call(t, s, "POST", path+"/finish", key, nil, 204)
	call(t, s, "PUT", path+"/parts/2", key, strings.NewReader("alt"), 409)
	// A new process only needs the data directory.
	s = &server{data: s.data, store: s.store}
	info := call(t, s, "GET", path, "", nil, 200)
	if strings.Contains(info.Body.String(), key) {
		t.Fatal("management key in public metadata")
	}
	out := call(t, s, "GET", path+"/download", "", nil, 200)
	if !bytes.Equal(out.Body.Bytes(), append(first, []byte("end")...)) || !strings.HasPrefix(out.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("download mismatch")
	}
	call(t, s, "DELETE", path, "", nil, 403)
	call(t, s, "DELETE", path, key, nil, 204)
	call(t, s, "GET", path+"/download", "", nil, 404)
}

func TestPreviewAndExpiry(t *testing.T) {
	s := localServer(t)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1500, 1000))); err != nil {
		t.Fatal(err)
	}
	path, key := start(t, s, "photo.png", data.Len())
	call(t, s, "PUT", path+"/parts/1", key, &data, 204)
	call(t, s, "POST", path+"/finish", key, nil, 204)
	w := call(t, s, "GET", path+"/preview", "", nil, 200)
	cfg, err := jpeg.DecodeConfig(w.Body)
	if err != nil || cfg.Width != 960 || cfg.Height != 640 {
		t.Fatalf("invalid preview %v %v", cfg, err)
	}
	id := strings.TrimPrefix(path, "/api/files/")
	f, err := s.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(f.Expires); left > time.Hour || left < time.Hour-time.Minute {
		t.Fatal(left)
	}
	f.Expires = time.Now().Add(-time.Second)
	if err = s.data.save(f); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "/preview", "/download"} {
		call(t, s, "GET", path+suffix, "", nil, 404)
	}
	s.cleanup()
	if _, err = os.Stat(s.data.path(id, "")); !os.IsNotExist(err) {
		t.Fatal("directory still exists")
	}
}

func TestInvalidUpload(t *testing.T) {
	s := localServer(t)
	for _, body := range []string{
		`{"name":"../escape","size":5,"hours":1}`,
		`{"name":"empty","size":0,"hours":24}`,
		`{"name":"big","size":1099511627776,"hours":1}`,
		`{"name":"expired","size":5,"hours":-1}`,
	} {
		call(t, s, "POST", "/api/files", "", strings.NewReader(body), 400)
	}
}

func TestPresigning(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "example")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == "POST" && r.URL.Query().Has("uploads"):
			fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>session</UploadId></InitiateMultipartUploadResult>")
		case r.Method == "GET" && r.URL.Query().Get("uploadId") == "session":
			fmt.Fprint(w, "<ListPartsResult><Part><PartNumber>1</PartNumber><Size>5</Size><ETag>abcd</ETag></Part></ListPartsResult>")
		case r.Method == "POST" && r.URL.Query().Get("uploadId") == "session":
			data, _ := io.ReadAll(r.Body)
			if !bytes.Contains(data, []byte("abcd")) {
				t.Error("missing ETag")
			}
			fmt.Fprint(w, "<CompleteMultipartUploadResult/>")
		default:
			t.Errorf("unexpected storage request: %s %s", r.Method, r.URL)
		}
	}))
	defer stub.Close()
	t.Setenv("AWS_ENDPOINT_URL_S3", stub.URL)
	s := localServer(t)
	b, err := newBucket("test-bucket")
	if err != nil {
		t.Fatal(err)
	}
	s.store = b
	path, key := start(t, s, "go.txt", 5)
	response := call(t, s, "POST", path+"/parts/1", key, nil, 200)
	var part struct{ URL string }
	if err = json.NewDecoder(response.Body).Decode(&part); err != nil {
		t.Fatal(err)
	}
	p, err := url.Parse(part.URL)
	if err != nil || p.Query().Get("X-Amz-Signature") == "" || p.Query().Get("partNumber") != "1" || p.Query().Get("uploadId") != "session" {
		t.Fatal(part.URL)
	}
	call(t, s, "POST", path+"/finish", key, nil, 204)
	head := call(t, s, "HEAD", path+"/download", "", nil, 200)
	if head.Header().Get("Content-Length") != "5" || head.Header().Get("Location") != "" || head.Body.Len() != 0 {
		t.Fatalf("expected metadata without a redirect: %v", head.Header())
	}
	redirect := call(t, s, "GET", path+"/download", "", nil, 302)
	location, err := url.Parse(redirect.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	seconds, _ := strconv.Atoi(location.Query().Get("X-Amz-Expires"))
	if location.Query().Get("X-Amz-Signature") == "" || seconds < 1 || seconds > 300 {
		t.Fatal(location)
	}
}
