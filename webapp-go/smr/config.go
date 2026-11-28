package smr

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

type Config struct {
	Region       string
	Node         uint8
	CentralAddr  string // 空なら、このノードが順序付け役 (asia2)
	ReplPort     int
	ReplAddr     string
	InternalPort int
	InternalAddr string
	HTTPAddr     string
	PackDir      string
	DataDir      string
	PublicDir    string
	AccessLog    string
	Peers        map[uint8]string
}

func ConfigFromEnv() *Config {
	node, _ := strconv.Atoi(envOrDefault("ISUREAL_NODE", "1"))
	replPort, _ := strconv.Atoi(envOrDefault("ISUREAL_REPL_PORT", "8091"))
	internalPort, _ := strconv.Atoi(envOrDefault("ISUREAL_INTERNAL_PORT", "8092"))
	if cw, err := strconv.ParseInt(os.Getenv("ISUREAL_COMMIT_WAIT_US"), 10, 64); err == nil && cw > 0 {
		commitWaitUS = cw
	}

	peers := map[uint8]string{
		1: "192.168.1.10",
		2: "192.168.2.10",
		3: "192.168.3.10",
		4: "192.168.4.10",
	}
	if rawPeers := os.Getenv("ISUREAL_PEERS"); rawPeers != "" {
		for _, item := range strings.Split(rawPeers, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(item), "=")
			if !ok {
				continue
			}
			if id, err := strconv.Atoi(strings.TrimSpace(k)); err == nil && id >= 1 && id <= 16 {
				peers[uint8(id)] = strings.TrimSpace(v)
			}
		}
	}

	return &Config{
		Region:       envOrDefault("ISUREAL_REGION", "asia"),
		Node:         uint8(node),
		CentralAddr:  os.Getenv("ISUREAL_CENTRAL_ADDR"),
		ReplPort:     replPort,
		ReplAddr:     envOrDefault("ISUREAL_REPL_ADDR", ":"+strconv.Itoa(replPort)),
		InternalPort: internalPort,
		InternalAddr: envOrDefault("ISUREAL_INTERNAL_ADDR", ":"+strconv.Itoa(internalPort)),
		HTTPAddr:     envOrDefault("ISUREAL_HTTP_ADDR", ":8080"),
		PackDir:      envOrDefault("ISUREAL_PACK_DIR", "/home/isucon/pack"),
		DataDir:      envOrDefault("ISUREAL_DATA_DIR", "/home/isucon/isureal-data"),
		PublicDir:    envOrDefault("ISUREAL_PUBLIC_DIR", "/home/isucon/webapp/public"),
		AccessLog:    os.Getenv("ISUREAL_ACCESS_LOG"),
		Peers:        peers,
	}
}

func RunFromEnv() error {
	gogc := 400
	if v, err := strconv.Atoi(os.Getenv("ISUREAL_GOGC")); err == nil {
		gogc = v
	}
	debug.SetGCPercent(gogc)
	debug.SetMemoryLimit(3 << 30)
	cfg := ConfigFromEnv()
	app := NewApp(cfg)
	return app.Run()
}

func envOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
