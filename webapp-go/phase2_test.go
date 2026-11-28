package isureal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image"
	"image/color"
	"image/jpeg"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
)

type countingInfiniteReader struct {
	prefix    []byte
	bytesRead int64
}

func (r *countingInfiniteReader) Read(p []byte) (int, error) {
	if r.bytesRead < int64(len(r.prefix)) {
		rem := r.prefix[r.bytesRead:]
		n := copy(p, rem)
		r.bytesRead += int64(n)
		return n, nil
	}
	for i := range p {
		p[i] = 0xAA
	}
	r.bytesRead += int64(len(p))
	return len(p), nil
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBoundedProfileJPEGEarlyReject(t *testing.T) {
	// 1. 巨大な非JPEGストリームが先頭 64KB のみで即座に拒否されることを検証
	stream := &countingInfiniteReader{prefix: []byte("NOT_A_JPEG_HEADER")}
	_, valid, dimTooLarge, payloadTooBig, err := ReadBoundedProfileJPEG(stream, -1, MaxUploadBodyBytes, 512)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if valid || dimTooLarge || payloadTooBig {
		t.Fatalf("expected invalid non-jpeg rejection, got valid=%v dimTooLarge=%v payloadTooBig=%v", valid, dimTooLarge, payloadTooBig)
	}
	if stream.bytesRead > ProfileImageProbeBytes {
		t.Fatalf("read too many bytes before rejecting non-JPEG stream: %d > %d", stream.bytesRead, ProfileImageProbeBytes)
	}

	// 2. 513x513 の寸法超過 JPEG が拒否されることを検証
	overJPEG := makeTestJPEG(t, 513, 513)
	_, valid, dimTooLarge, _, err = ReadBoundedProfileJPEG(bytes.NewReader(overJPEG), int64(len(overJPEG)), MaxUploadBodyBytes, 512)
	if err != nil || !valid || !dimTooLarge {
		t.Fatalf("expected 513x513 JPEG to be flagged dimTooLarge: valid=%v dimTooLarge=%v err=%v", valid, dimTooLarge, err)
	}

	// 3. 256x256 の正常 JPEG が通過することを検証
	okJPEG := makeTestJPEG(t, 256, 256)
	got, valid, dimTooLarge, payloadTooBig, err := ReadBoundedProfileJPEG(bytes.NewReader(okJPEG), int64(len(okJPEG)), MaxUploadBodyBytes, 512)
	if err != nil || !valid || dimTooLarge || payloadTooBig || !bytes.Equal(got, okJPEG) {
		t.Fatalf("expected valid 256x256 JPEG to pass")
	}
}

func TestSignatureBucketWithinOfficialLifetime(t *testing.T) {
	ResetSignatureCache()
	now := time.Now()
	maxOfficial := now.Add(24*time.Hour + time.Minute)

	keyBytes := sha256.Sum256([]byte("official-bench-secret"))
	u := User{ImageKey: keyBytes[:]}
	rawURL := signedImageURL(u, "550e8400-e29b-41d4-a716-446655440099")
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	exp, err := strconv.ParseInt(parsed.Query().Get("exp"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	expTime := time.Unix(exp, 0)
	if !expTime.After(now.Add(19*time.Hour)) || expTime.After(maxOfficial) {
		t.Fatalf("exp %v out of official safe range (%v .. %v]", expTime, now, maxOfficial)
	}

	// 同一時間バケット内で O(1) 完全一致URLが返ることを検証
	rawURL2 := signedImageURL(u, "550e8400-e29b-41d4-a716-446655440099")
	if rawURL != rawURL2 {
		t.Fatalf("expected identical cached URL within bucket, got %s vs %s", rawURL, rawURL2)
	}
}

func TestPeerImageStoreFetchFromPeers(t *testing.T) {
	originDir := t.TempDir()
	replicaDir := t.TempDir()
	originCache := NewImageCache(originDir)
	replicaCache := NewImageCache(replicaDir)

	imgID := "550e8400-e29b-41d4-a716-446655440123"
	imgBytes := makeTestJPEG(t, 64, 64)
	originCache.Put(imgID, time.Now(), imgBytes)

	e := echo.New()
	originCtx := &HandlerContext{Images: originCache}
	e.GET("/_internal/images/:imageId", internalImageHandler(originCtx))
	srv := httptest.NewServer(e)
	defer srv.Close()

	peerStore := NewPeerImageStore(replicaCache, []string{srv.URL}, true)
	fetched, err := peerStore.FetchFromPeers(context.Background(), imgID)
	if err != nil {
		t.Fatalf("FetchFromPeers failed: %v", err)
	}
	if !bytes.Equal(fetched, imgBytes) {
		t.Fatalf("fetched image bytes mismatch")
	}
}
