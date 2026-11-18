package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/resources/storage"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

func resourceMultipart(t *testing.T, name string, data []byte, extra bool) *multipart.Reader {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	p, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Write(data); err != nil {
		t.Fatal(err)
	}
	if extra {
		if err := w.WriteField("extra", "untrusted"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return multipart.NewReader(&b, w.Boundary())
}

func TestResourceMultipartStreamsAndHashesPrivateObject(t *testing.T) {
	store, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("resource data\n"), 120000)
	meta, err := storeResourceMultipart(context.Background(), store, resourceMultipart(t, "package.txt", payload, false), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	if meta.SHA256 != hex.EncodeToString(sum[:]) || meta.FileSizeBytes != int64(len(payload)) {
		t.Fatalf("incorrect integrity metadata: %+v", meta)
	}
	if meta.ObjectKey == "package.txt" || strings.ContainsAny(meta.ObjectKey, `/\\`) {
		t.Fatalf("object key is client-controlled: %q", meta.ObjectKey)
	}
	f, err := store.Open(meta.ObjectKey)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("stored payload differs: %v", err)
	}
}

func TestResourceMultipartRejectsOversizeAndExtraParts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		max   int64
		extra bool
		want  error
	}{
		{"oversize", 3, false, domain.ErrPayloadTooLarge}, {"extra", 100, true, domain.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := storage.NewLocal(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			_, err = storeResourceMultipart(context.Background(), store, resourceMultipart(t, "a.txt", []byte("abcd"), tc.extra), tc.max)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

type uploadPreflightStorage struct{ puts int }

func (s *uploadPreflightStorage) Put(_ context.Context, _ string, src io.Reader, _ int64) error {
	s.puts++
	_, err := io.Copy(io.Discard, src)
	return err
}
func (*uploadPreflightStorage) Open(string) (io.ReadCloser, error) {
	return nil, errors.New("unexpected Open")
}
func (*uploadPreflightStorage) Delete(string) error { return nil }

func TestResourceUploadPreflightRejectsBeforeWritingQuarantineObject(t *testing.T) {
	store := &uploadPreflightStorage{}
	reader := resourceMultipart(t, "package.zip", []byte("PK\x03\x04payload"), false)
	validate := func(context.Context, string, string) error { return domain.ErrNotFound }
	_, err := storeResourceMultipartForMerchant(
		context.Background(), validate, "other-merchant", "someone-elses-resource",
		store, reader, 1024,
	)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("upload preflight error = %v, want ErrNotFound", err)
	}
	if store.puts != 0 {
		t.Fatalf("unauthorized upload wrote %d quarantine objects before rejection", store.puts)
	}
	metadata, err := storeResourceMultipartForMerchant(
		context.Background(), func(context.Context, string, string) error { return nil },
		"owner", "owned-resource", store,
		resourceMultipart(t, "package.zip", []byte("PK\x03\x04payload"), false), 1024,
	)
	if err != nil || metadata.FileSizeBytes == 0 {
		t.Fatalf("authorized upload preflight = %+v, %v", metadata, err)
	}
	if store.puts != 1 {
		t.Fatalf("authorized upload wrote %d objects, want 1", store.puts)
	}
}

func TestResourceFileRejectsTraversalAndFormatMismatch(t *testing.T) {
	for _, name := range []string{"../a.zip", `C:\\a.zip`, "a\x00.zip", "a.exe.zip", "a.exe"} {
		if _, err := resourceFileType(name, []byte("not a ZIP")); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("accepted unsafe/mismatched file %q: %v", name, err)
		}
	}
	if _, err := resourceFileType("a.zip", []byte("PK\x03\x04data")); err != nil {
		t.Fatalf("valid ZIP rejected: %v", err)
	}
}

func TestResourceFileRecognizesZipMagicWhenSnifferReturnsGenericType(t *testing.T) {
	got, err := resourceFileType("package.zip", []byte("PK\x03\x04data"))
	if err != nil {
		t.Fatalf("ZIP signature rejected: %v", err)
	}
	if got != "application/zip" {
		t.Fatalf("content type = %q", got)
	}
}

func TestResourceDownloadResponseForcesAttachmentAndNoCache(t *testing.T) {
	response := resourceDownloadResponse{file: io.NopCloser(strings.NewReader("data")), metadata: service.ResourceDownloadFile{OriginalFilename: "资料.zip", FileSizeBytes: 4}}
	w := httptest.NewRecorder()
	if err := response.VisitDownloadResourceWithTicketResponse(w); err != nil {
		t.Fatal(err)
	}
	disposition, p, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || p["filename"] != "资料.zip" {
		t.Fatalf("unsafe attachment: %q", w.Header().Get("Content-Disposition"))
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Body.String() != "data" {
		t.Fatalf("unexpected download: %v %s", w.Header(), w.Body.String())
	}
}

func TestResourceDownloadTicketUsesStaticPath(t *testing.T) {
	table := buildRoutePolicy("mock", nil)
	if got := policyFor(resourceRoutePolicies(), http.MethodGet, "/api/v1/resources/download"); got.level != levelPublic {
		t.Fatalf("static ticket redemption policy = %d", got.level)
	}
	if got := policyFor(table, http.MethodGet, "/api/v1/resources/download/secret-ticket"); got.level != levelDeny {
		t.Fatalf("ticket path unexpectedly matched a route: %d", got.level)
	}
}
