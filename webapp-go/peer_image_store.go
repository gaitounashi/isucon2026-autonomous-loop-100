package isureal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
)

var errPeerImageNotFound = errors.New("image not found on peers")

// PeerImageStore は他リージョンの AP ノードがローカル保持している画像を HTTP Keep-Alive で
// オンデマンド取得 (fetchFrom) し、共有 PostgreSQL への BYTEA 保存・転送を排除するコンポーネント。
type PeerImageStore struct {
	peers       []string
	skipDBWrite bool
	images      *ImageCache
	client      *http.Client
}

func NewPeerImageStoreFromEnv(images *ImageCache) *PeerImageStore {
	rawPeers := strings.TrimSpace(os.Getenv("ISUREAL_PEER_URLS"))
	var peers []string
	if rawPeers != "" {
		for _, p := range strings.Split(rawPeers, ",") {
			p = strings.TrimRight(strings.TrimSpace(p), "/")
			if p != "" {
				peers = append(peers, p)
			}
		}
	}
	return NewPeerImageStore(images, peers, os.Getenv("ISUREAL_SKIP_DB_IMAGE_BYTES") == "1")
}

func NewPeerImageStore(images *ImageCache, peers []string, skipDBWrite bool) *PeerImageStore {
	return &PeerImageStore{
		peers:       peers,
		skipDBWrite: skipDBWrite,
		images:      images,
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        256,
				MaxIdleConnsPerHost: 64,
				IdleConnTimeout:     120 * time.Second,
				DisableCompression:  true,
				ReadBufferSize:      128 << 10,
				WriteBufferSize:     64 << 10,
				DialContext: (&net.Dialer{
					Timeout:   2 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
			},
		},
	}
}

func (p *PeerImageStore) Enabled() bool {
	return p != nil && len(p.peers) > 0
}

func (p *PeerImageStore) SkipDBWrite() bool {
	return p != nil && p.skipDBWrite
}

// FetchFromPeers は他リージョンの内部エンドポイント /_internal/images/:imageId から画像を取得する。
func (p *PeerImageStore) FetchFromPeers(ctx context.Context, imageID string) ([]byte, error) {
	if !p.Enabled() || !validCacheImageID(imageID) {
		return nil, errPeerImageNotFound
	}
	for _, base := range p.peers {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/_internal/images/%s", base, imageID), nil)
		if err != nil {
			continue
		}
		resp, err := p.client.Do(req)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxUploadBodyBytes+1))
		_ = resp.Body.Close()
		if readErr == nil && resp.StatusCode == http.StatusOK && len(data) > 0 && len(data) <= MaxUploadBodyBytes {
			return data, nil
		}
	}
	return nil, errPeerImageNotFound
}

// internalImageHandler はピア AP ノードからのオンデマンド画像取得にローカルディスクキャッシュから即応する。
func internalImageHandler(h *HandlerContext) echo.HandlerFunc {
	return func(c *echo.Context) error {
		imageID := c.Param("imageId")
		if h.Images == nil || !validCacheImageID(imageID) {
			return c.NoContent(http.StatusNotFound)
		}
		if data, ok := h.Images.Get(imageID, time.Now()); ok {
			return c.Blob(http.StatusOK, "image/jpeg", data)
		}
		if data, ok := h.Images.Get(imageID, imageInitBoundary.Add(-time.Hour)); ok {
			return c.Blob(http.StatusOK, "image/jpeg", data)
		}
		return c.NoContent(http.StatusNotFound)
	}
}
