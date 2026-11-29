// official_router.go - ISUCON2026 公式 Router + isureal-digest + 地域間 WAN 遅延/帯域エミュレータ
//
// docs/router.md の仕様を Windows/Linux ネイティブの単一軽量 Go バイナリで忠実に再現:
//   1. X-Country-Code (JP/KR/CN/AU -> asia, GB/DE/FR -> europe, US/CA/MX -> america) 厳密検証 (不正値は 400)
//   2. Host 接頭辞 (asia., europe., america.) による固定サーバー振り分け
//   3. クライアント国リージョン ≠ ターゲット AP リージョン時の RTT 100ms 遅延注入
//   4. /api/notifications (SSE) のバッファリングなし即時フラッシュ中継
//   5. X-Benchmark-Request-Id + X-Benchmark-Digest: sha256 に対する X-Body-Sha256 / X-Body-Length 応答
//   6. サーバー間通信 (europe/america <-> asia2 シーケンサ) 用の片道 50ms (RTT 100ms) + 200Mbps TCP リレー
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type routerBufPool struct {
	pool sync.Pool
}

func newRouterBufPool() *routerBufPool {
	return &routerBufPool{
		pool: sync.Pool{New: func() any {
			b := make([]byte, 64<<10)
			return &b
		}},
	}
}

func (p *routerBufPool) Get() []byte  { return *(p.pool.Get().(*[]byte)) }
func (p *routerBufPool) Put(b []byte) { p.pool.Put(&b) }

type queuedListener struct {
	net.Listener
	ch chan net.Conn
}

func listenFastAccept(addr string) (net.Listener, error) {
	rawLn, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	ql := &queuedListener{Listener: rawLn, ch: make(chan net.Conn, 8192)}
	go func() {
		runtime.LockOSThread()
		for {
			c, err := rawLn.Accept()
			if err != nil {
				close(ql.ch)
				return
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			ql.ch <- c
		}
	}()
	return ql, nil
}

func (ql *queuedListener) Accept() (net.Conn, error) {
	c, ok := <-ql.ch
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}

var countryToRegion = map[string]string{
	"JP": "asia",
	"KR": "asia",
	"CN": "asia",
	"AU": "asia",
	"GB": "europe",
	"DE": "europe",
	"FR": "europe",
	"US": "america",
	"CA": "america",
	"MX": "america",
}

type tokenBucket struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	rateBps  float64 // bytes per second
	lastTime time.Time
}

func newTokenBucket(bitsPerSec int64) *tokenBucket {
	bytesPerSec := float64(bitsPerSec) / 8.0
	return &tokenBucket{
		tokens:   bytesPerSec,
		capacity: bytesPerSec,
		rateBps:  bytesPerSec,
		lastTime: time.Now(),
	}
}

func (tb *tokenBucket) waitBytes(n int) {
	if tb == nil || tb.rateBps <= 0 || n <= 0 {
		return
	}
	tb.mu.Lock()
	now := time.Now()
	elapsed := now.Sub(tb.lastTime).Seconds()
	if elapsed > 0 {
		tb.tokens += elapsed * tb.rateBps
		if tb.tokens > tb.capacity {
			tb.tokens = tb.capacity
		}
		tb.lastTime = now
	}
	tb.tokens -= float64(n)
	var waitDur time.Duration
	if tb.tokens < 0 {
		waitDur = time.Duration((-tb.tokens / tb.rateBps) * float64(time.Second))
	}
	tb.mu.Unlock()
	if waitDur > 0 {
		time.Sleep(waitDur)
	}
}

// startDelayedTCPRelay はサーバー間 (例: europe/america -> asia2 シーケンサ) の片道遅延 (50ms) と帯域制限 (200Mbps) を再現する
func startDelayedTCPRelay(listenAddr, targetAddr string, oneWayDelay time.Duration, bandwidthBitsPerSec int64) error {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	upBucket := newTokenBucket(bandwidthBitsPerSec)
	downBucket := newTokenBucket(bandwidthBitsPerSec)

	go func() {
		for {
			clientConn, err := ln.Accept()
			if err != nil {
				continue
			}
			go func(c net.Conn) {
				defer c.Close()
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetNoDelay(true)
				}
				if oneWayDelay > 0 {
					time.Sleep(oneWayDelay)
				}
				upstreamConn, err := net.DialTimeout("tcp", targetAddr, 3*time.Second)
				if err != nil {
					return
				}
				defer upstreamConn.Close()
				if tc, ok := upstreamConn.(*net.TCPConn); ok {
					_ = tc.SetNoDelay(true)
				}

				type delayedChunk struct {
					deliverAt time.Time
					data      []byte
				}
				var wg sync.WaitGroup
				wg.Add(2)
				pipeWithDelay := func(dst, src net.Conn, b *tokenBucket) {
					defer wg.Done()
					q := make(chan delayedChunk, 8192)
					go func() {
						defer close(q)
						buf := make([]byte, 64*1024)
						for {
							n, rerr := src.Read(buf)
							if n > 0 {
								chunk := make([]byte, n)
								copy(chunk, buf[:n])
								b.waitBytes(n)
								q <- delayedChunk{
									deliverAt: time.Now().Add(oneWayDelay),
									data:      chunk,
								}
							}
							if rerr != nil {
								return
							}
						}
					}()
					for item := range q {
						if wait := time.Until(item.deliverAt); wait > 0 {
							time.Sleep(wait)
						}
						if _, werr := dst.Write(item.data); werr != nil {
							_ = src.Close()
							return
						}
					}
					if tc, ok := dst.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}
				go pipeWithDelay(upstreamConn, c, upBucket)
				go pipeWithDelay(c, upstreamConn, downBucket)
				wg.Wait()
			}(clientConn)
		}
	}()
	return nil
}

func main() {
	debug.SetGCPercent(400)
	listenAddr := flag.String("listen", "127.0.0.1:18090", "router HTTP listen address")
	asiaTarget := flag.String("asia", "http://127.0.0.1:18081", "asia1 upstream URL")
	europeTarget := flag.String("europe", "http://127.0.0.1:18082", "europe1 upstream URL")
	americaTarget := flag.String("america", "http://127.0.0.1:18083", "america1 upstream URL")
	defaultCountry := flag.String("default-country", "JP", "default X-Country-Code when absent")
	crossRegionDelay := flag.Duration("cross-delay", 100*time.Millisecond, "HTTP cross-region RTT delay")
	wanRelayListen := flag.String("wan-relay-listen", "127.0.0.1:18095", "TCP relay listen addr for cross-region SMR (50ms each way)")
	wanRelayTarget := flag.String("wan-relay-target", "127.0.0.1:18091", "asia2 central sequencer TCP addr")
	wanOneWayDelay := flag.Duration("wan-oneway-delay", 50*time.Millisecond, "one-way WAN delay for TCP relay")
	wanBandwidthBps := flag.Int64("wan-bw-bps", 200_000_000, "cross-region bandwidth ceiling in bits/sec")
	flag.Parse()

	if *wanRelayListen != "" && *wanRelayTarget != "" {
		if err := startDelayedTCPRelay(*wanRelayListen, *wanRelayTarget, *wanOneWayDelay, *wanBandwidthBps); err != nil {
			log.Fatalf("failed to start WAN TCP relay: %v", err)
		}
		log.Printf("[router] WAN TCP relay %s -> %s (one-way=%s, bw=%d Mbps)", *wanRelayListen, *wanRelayTarget, *wanOneWayDelay, *wanBandwidthBps/1_000_000)
	}

	targets := map[string][]*url.URL{}
	for reg, rawList := range map[string]string{"asia": *asiaTarget, "europe": *europeTarget, "america": *americaTarget} {
		for _, raw := range strings.Split(rawList, ",") {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil {
				log.Fatalf("invalid upstream URL for %s: %v", reg, err)
			}
			targets[reg] = append(targets[reg], u)
		}
	}
	var rrSeq atomic.Uint64
	pickTarget := func(reg string) *url.URL {
		list := targets[reg]
		if len(list) == 1 {
			return list[0]
		}
		return list[int(rrSeq.Add(1))%len(list)]
	}

	baseTransport := &http.Transport{
		MaxIdleConns:          4096,
		MaxIdleConnsPerHost:   2048,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true,
		ResponseHeaderTimeout: 60 * time.Second,
		ReadBufferSize:        64 << 10,
		WriteBufferSize:       64 << 10,
		DialContext: (&net.Dialer{
			Timeout:   2 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}

	bufPool := newRouterBufPool()
	stdProxies := map[string]*httputil.ReverseProxy{}
	sseProxies := map[string]*httputil.ReverseProxy{}
	for reg := range targets {
		regionName := reg
		mkProxy := func(flush time.Duration) *httputil.ReverseProxy {
			rp := &httputil.ReverseProxy{
				Director: func(req *http.Request) {
					u := pickTarget(regionName)
					req.URL.Scheme = u.Scheme
					req.URL.Host = u.Host
				},
				Transport:     baseTransport,
				BufferPool:    bufPool,
				FlushInterval: flush,
				ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
					http.Error(w, `{"error":"bad_gateway"}`, http.StatusServiceUnavailable)
				},
			}
			return rp
		}
		stdProxies[reg] = mkProxy(0)
		sseProxies[reg] = mkProxy(-1)
	}

	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}

		// 1. X-Country-Code 検証 (docs/router.md 準拠: 複数ヘッダ・空値・小文字・未知値は 400)
		ccVals := r.Header.Values("X-Country-Code")
		var cc string
		if len(ccVals) == 0 {
			cc = *defaultCountry
			r.Header.Set("X-Country-Code", cc)
		} else if len(ccVals) == 1 {
			cc = ccVals[0]
		} else {
			http.Error(w, "invalid X-Country-Code", http.StatusBadRequest)
			return
		}
		clientRegion, ok := countryToRegion[cc]
		if !ok {
			http.Error(w, "unknown X-Country-Code", http.StatusBadRequest)
			return
		}

		// 2. X-Client-IP 付与
		if r.Header.Get("X-Client-IP") == "" {
			hostIP, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				hostIP = r.RemoteAddr
			}
			r.Header.Set("X-Client-IP", hostIP)
		}

		// 3. 宛先リージョン決定 (Host 接頭辞 asia. / europe. / america. 優先)
		targetRegion := clientRegion
		hostLower := strings.ToLower(r.Host)
		switch {
		case strings.HasPrefix(hostLower, "asia."):
			targetRegion = "asia"
		case strings.HasPrefix(hostLower, "europe."):
			targetRegion = "europe"
		case strings.HasPrefix(hostLower, "america."):
			targetRegion = "america"
		}

		// 4. クライアント国と宛先サーバーのリージョンが異なる場合は RTT 100ms 遅延を注入
		if clientRegion != targetRegion && *crossRegionDelay > 0 {
			time.Sleep(*crossRegionDelay)
		}

		// 5. SSE (/api/notifications) は即時フラッシュプロキシへ
		if r.URL.Path == "/api/notifications" {
			sseProxies[targetRegion].ServeHTTP(w, r)
			return
		}

		// 6. isureal-digest 互換: X-Benchmark-Request-Id + X-Benchmark-Digest: sha256 の画像取得
		if r.Method == http.MethodGet &&
			strings.HasPrefix(r.URL.Path, "/api/images/") &&
			r.Header.Get("X-Benchmark-Request-Id") != "" &&
			r.Header.Get("X-Benchmark-Digest") == "sha256" {

			u := pickTarget(targetRegion)
			outReq := new(http.Request)
			*outReq = *r
			outURL := *r.URL
			outURL.Scheme = u.Scheme
			outURL.Host = u.Host
			outReq.URL = &outURL
			outReq.RequestURI = ""
			resp, err := baseTransport.RoundTrip(outReq)
			if err != nil {
				http.Error(w, `{"error":"bad_gateway"}`, http.StatusServiceUnavailable)
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Encoding") == "" {
				h := sha256.New()
				cb := bufPool.Get()
				n, err := io.CopyBuffer(h, resp.Body, cb)
				bufPool.Put(cb)
				if err != nil {
					http.Error(w, `{"error":"upstream_read_error"}`, http.StatusBadGateway)
					return
				}
				for k, vv := range resp.Header {
					if strings.EqualFold(k, "Content-Length") {
						continue
					}
					for _, v := range vv {
						w.Header().Add(k, v)
					}
				}
				sumHex := hex.EncodeToString(h.Sum(nil))
				w.Header().Set("X-Body-Sha256", sumHex)
				w.Header().Set("X-Body-Length", strconv.FormatInt(n, 10))
				w.Header().Set("Content-Length", "0")
				w.WriteHeader(http.StatusOK)
				return
			}

			for k, vv := range resp.Header {
				for _, v := range vv {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
			return
		}

		stdProxies[targetRegion].ServeHTTP(w, r)
	})

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ln, err := listenFastAccept(*listenAddr)
	if err != nil {
		log.Fatalf("failed to listen on %s: %v", *listenAddr, err)
	}
	log.Printf("[router] Official-compatible Router listening on http://%s (asia=%s, europe=%s, america=%s, cross-delay=%s)",
		*listenAddr, *asiaTarget, *europeTarget, *americaTarget, *crossRegionDelay)
	log.Fatal(srv.Serve(ln))
}
