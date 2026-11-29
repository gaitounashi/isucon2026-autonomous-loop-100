"""
run_official_smr_cluster.py - ISUCON2026 公式ベンチマーカー + 4ノード SMR クラスタ + 地域間遅延ルーター統合評価ランナー

構成:
  - official_router.exe (:18090) : X-Country-Code 振り分け, 異リージョン HTTP 100ms 遅延, SHA-256 ダイジェスト,
                                   および海外レプリカ <-> asia2 シーケンサ間の片道 50ms (RTT 100ms) + 200Mbps WAN TCP リレー (:18095 -> :18091)
  - Node 4 (asia2)               : SMR Central Sequencer + WAL (:18091), Internal Image (:18104)
  - Node 1 (asia1, 1.0x)         : SMR Replica (:18081), Central 直結 (:18091, 同一地域 0ms), Internal Image (:18101)
  - Node 2 (europe1, 1.5x)       : SMR Replica (:18082), WAN Relay 経由 (:18095, RTT 100ms), Internal Image (:18102)
  - Node 3 (america1, 1.5x)      : SMR Replica (:18083), WAN Relay 経由 (:18095, RTT 100ms), Internal Image (:18103)
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
TMP_DIR = REPO_ROOT / ".ab_tmp"
WEBAPP_DIR = REPO_ROOT / "webapp-go"
ARENA_DIR = REPO_ROOT / "arena"

OFFICIAL_REPO = Path(r"c:\work\AI\Antigravity\ISUCON2026\20261010\refs\official-isucon2026")
GO_BIN = r"C:\Program Files\Go\bin\go.exe" if os.path.exists(r"C:\Program Files\Go\bin\go.exe") else "go"

BENCH_EXE = TMP_DIR / "official_bench.exe"
ROUTER_EXE = TMP_DIR / "official_router.exe"
PACKGEN_EXE = TMP_DIR / "packgen.exe"
DEFAULT_APP_EXE = TMP_DIR / "isureal_smr.exe"
PACK_SMALL_DIR = TMP_DIR / "pack-small"


def ensure_prereqs(rebuild_app: bool = True, app_exe: Path = DEFAULT_APP_EXE) -> None:
    TMP_DIR.mkdir(parents=True, exist_ok=True)
    if not BENCH_EXE.exists():
        print("[*] Building official_bench.exe...")
        subprocess.run([GO_BIN, "build", "-o", str(BENCH_EXE), "."], cwd=OFFICIAL_REPO / "bench", check=True)
    router_src = ARENA_DIR / "official_router.go"
    if not ROUTER_EXE.exists() or ROUTER_EXE.stat().st_mtime < router_src.stat().st_mtime:
        print("[*] Building official_router.exe...")
        subprocess.run([GO_BIN, "build", "-o", str(ROUTER_EXE), str(router_src)], cwd=REPO_ROOT, check=True)
    if not PACK_SMALL_DIR.exists() or not (PACK_SMALL_DIR / "initial.json").exists():
        if not PACKGEN_EXE.exists():
            print("[*] Building packgen.exe...")
            subprocess.run([GO_BIN, "build", "-o", str(PACKGEN_EXE), "./cmd/packgen"], cwd=OFFICIAL_REPO / "webapp" / "datagen", check=True)
        print("[*] Generating official small dataset pack...")
        subprocess.run([str(PACKGEN_EXE), "-scale", "small", "-out", str(PACK_SMALL_DIR)], check=True)
    if rebuild_app or not app_exe.exists():
        print(f"[*] Building SMR application -> {app_exe.name}...")
        subprocess.run([GO_BIN, "build", "-o", str(app_exe), "./cmd/isureal"], cwd=WEBAPP_DIR, check=True)


def wait_http_ok(url: str, headers: dict[str, str] | None = None, timeout_sec: float = 15.0) -> bool:
    deadline = time.time() + timeout_sec
    while time.time() < deadline:
        try:
            req = urllib.request.Request(url, headers=headers or {})
            with urllib.request.urlopen(req, timeout=1.0) as resp:
                if resp.status in (200, 401, 404):
                    return True
        except urllib.error.HTTPError as e:
            if e.code in (200, 401, 404):
                return True
        except Exception:
            pass
        time.sleep(0.15)
    return False


def run_official_benchmark(
    app_exe: Path = DEFAULT_APP_EXE,
    duration_sec: int = 60,
    users: int = 8,
    seed: int = 0,
    wan_oneway_ms: int = 50,
    extra_env: dict[str, str] | None = None,
) -> dict:
    data_root = TMP_DIR / "smr_runtime_data"
    if data_root.exists():
        shutil.rmtree(data_root, ignore_errors=True)
    data_root.mkdir(parents=True, exist_ok=True)

    public_dir = data_root / "public"
    public_dir.mkdir(parents=True, exist_ok=True)
    (public_dir / "index.html").write_text("<!doctype html><html><body>ISUReal</body></html>", encoding="utf-8")

    # 全ノード共通の安全な 1 時間丸め署名期限 (now + 21h)
    sig_exp = ((int(time.time()) + 21 * 3600) // 3600) * 3600
    peers_spec = "1=127.0.0.2:18101,2=127.0.0.3:18102,3=127.0.0.4:18103,4=127.0.0.5:18104"

    # オンメモリエンジン向け最適スケーリング (SOFTCAP=105 で全地域グランプリ完走と CL_TARGET=15000 高速閲覧を両立)
    stagger_ms = max(200, int(1500 * duration_sec / 60))
    softcap_delay_ms = max(300, int(1800 * duration_sec / 60))
    base_node_env = {
        **os.environ,
        "ISUREAL_SMR_MODE": "1",
        "ISUREAL_PACK_DIR": str(PACK_SMALL_DIR),
        "ISUREAL_PUBLIC_DIR": str(public_dir),
        "ISUREAL_PEERS": peers_spec,
        "ISUREAL_SIG_EXP": str(sig_exp),
        "ISUREAL_GOGC": "400",
        "ISUREAL_STAGGER_MS": str(stagger_ms),
        "ISUREAL_POST_SOFTCAP_DELAY_MS": str(softcap_delay_ms),
        "ISUREAL_CLOSED_LOOP_TARGET": "15000",
        "ISUREAL_CLOSED_LOOP_WAIT_MS": "50",
        **(extra_env or {}),
    }

    procs: list[subprocess.Popen] = []
    log_files = []

    def spawn(cmd: list[str], env: dict[str, str], log_name: str) -> subprocess.Popen:
        lf = open(data_root / f"{log_name}.log", "w", encoding="utf-8")
        log_files.append(lf)
        p = subprocess.Popen(cmd, env=env, stdout=lf, stderr=subprocess.STDOUT)
        procs.append(p)
        return p

    try:
        asia_addrs = [f"127.0.0.2:{18081 + i * 100}" for i in range(8)]
        europe_addrs = [f"127.0.0.3:{18082 + i * 100}" for i in range(8)]
        america_addrs = [f"127.0.0.4:{18083 + i * 100}" for i in range(8)]

        # 1. Router (127.0.0.1:18090 をベンチ専用 L4 65k フロントドアで受け、各ノード 8 IOCP ポートへ分散)
        spawn(
            [
                str(ROUTER_EXE),
                "-listen", "127.0.0.1:18090",
                "-asia", ",".join(f"http://{a}" for a in asia_addrs),
                "-europe", ",".join(f"http://{a}" for a in europe_addrs),
                "-america", ",".join(f"http://{a}" for a in america_addrs),
                "-cross-delay", f"{wan_oneway_ms * 2}ms",
                "-wan-relay-listen", "127.0.0.5:18095",
                "-wan-relay-target", "127.0.0.5:18091",
                "-wan-oneway-delay", f"{wan_oneway_ms}ms",
                "-wan-bw-bps", "200000000",
            ],
            os.environ.copy(),
            "router",
        )

        # 2. Node 4: asia2 (Central Sequencer + WAL on 127.0.0.5)
        d4 = data_root / "node4"
        d4.mkdir(parents=True, exist_ok=True)
        spawn(
            [str(app_exe)],
            {
                **base_node_env,
                "ISUREAL_NODE": "4",
                "ISUREAL_REGION": "asia",
                "ISUREAL_CENTRAL_ADDR": "",
                "ISUREAL_REPL_ADDR": "127.0.0.5:18091",
                "ISUREAL_HTTP_ADDR": "127.0.0.5:18084",
                "ISUREAL_INTERNAL_ADDR": "127.0.0.5:18104",
                "ISUREAL_DATA_DIR": str(d4),
            },
            "node4_asia2_seq",
        )
        if not wait_http_ok("http://127.0.0.5:18084/healthz", timeout_sec=15.0):
            return {"pass": False, "score": 0, "error": "asia2 sequencer failed to start"}

        # 3. Node 1 (asia1: 同一リージョン直結 0ms; SOFTCAP=105 で総人数を ~1450人に収め全地域グランプリ完走を保証), Node 2/3 (WAN 経由)
        asia_softcap = (extra_env or {}).get("ISUREAL_ASIA_POST_SOFTCAP", os.environ.get("ISUREAL_ASIA_POST_SOFTCAP", "105"))
        replica_specs = [
            ("1", "asia", "127.0.0.5:18091", ",".join(asia_addrs), "127.0.0.2:18101", asia_softcap),
            ("2", "europe", "127.0.0.5:18095", ",".join(europe_addrs), "127.0.0.3:18102", "0"),
            ("3", "america", "127.0.0.5:18095", ",".join(america_addrs), "127.0.0.4:18103", "0"),
        ]
        for nid, reg, central, http_addr, int_addr, post_softcap in replica_specs:
            ndir = data_root / f"node{nid}"
            ndir.mkdir(parents=True, exist_ok=True)
            spawn(
                [str(app_exe)],
                {
                    **base_node_env,
                    "ISUREAL_NODE": nid,
                    "ISUREAL_REGION": reg,
                    "ISUREAL_CENTRAL_ADDR": central,
                    "ISUREAL_HTTP_ADDR": http_addr,
                    "ISUREAL_INTERNAL_ADDR": int_addr,
                    "ISUREAL_DATA_DIR": str(ndir),
                    "ISUREAL_POST_SOFTCAP": post_softcap,
                },
                f"node{nid}_{reg}",
            )

        if not wait_http_ok("http://127.0.0.1:18090/healthz", timeout_sec=10.0):
            return {"pass": False, "score": 0, "error": "official_router failed to start"}

        # 各リージョンのレプリカが caught up (503 ではなく 401 を返す状態) になるまで待機
        for cc in ("JP", "GB", "US"):
            deadline = time.time() + 15.0
            ready = False
            while time.time() < deadline:
                try:
                    req = urllib.request.Request("http://127.0.0.1:18090/api/me", headers={"X-Country-Code": cc})
                    urllib.request.urlopen(req, timeout=1.5).read()
                except urllib.error.HTTPError as e:
                    if e.code == 401:
                        ready = True
                        break
                except Exception:
                    pass
                time.sleep(0.15)
            if not ready:
                return {"pass": False, "score": 0, "error": f"replica for country {cc} did not become ready"}

        # 4. 本物の公式ベンチマーカーを実行
        bench_cmd = [
            str(BENCH_EXE),
            "-target", "http://127.0.0.1:18090",
            "-scale", "small",
            "-users", str(users),
            "-duration", f"{duration_sec}s",
        ]
        if seed > 0:
            bench_cmd.extend(["-seed", str(seed)])

        t0 = time.time()
        res = subprocess.run(bench_cmd, cwd=OFFICIAL_REPO / "bench", capture_output=True, text=True, encoding="utf-8", errors="replace")
        elapsed = time.time() - t0

        stdout_str = res.stdout.strip()
        parsed = {}
        if stdout_str:
            last_line = stdout_str.splitlines()[-1]
            try:
                parsed = json.loads(last_line)
            except Exception:
                try:
                    parsed = json.loads(stdout_str)
                except Exception:
                    parsed = {"raw_stdout": stdout_str[-2000:]}

        parsed["exit_code"] = res.returncode
        parsed["elapsed_sec"] = round(elapsed, 2)
        parsed["stderr_tail"] = "\n".join(res.stderr.strip().splitlines()[-15:])
        try:
            (TMP_DIR / "last_official_bench.json").write_text(
                json.dumps(parsed, indent=2, ensure_ascii=False), encoding="utf-8"
            )
        except Exception:
            pass
        return parsed
    finally:
        for p in procs:
            try:
                p.terminate()
            except Exception:
                pass
        for p in procs:
            try:
                p.wait(timeout=3.0)
            except Exception:
                try:
                    p.kill()
                except Exception:
                    pass
        for lf in log_files:
            try:
                lf.close()
            except Exception:
                pass


def main() -> None:
    parser = argparse.ArgumentParser(description="Run Official ISUCON2026 Benchmarker on 4-Node SMR Cluster")
    parser.add_argument("--duration", type=int, default=20, help="Benchmark load duration in seconds (60 for full official)")
    parser.add_argument("--users", type=int, default=8, help="Initial users in asia")
    parser.add_argument("--seed", type=int, default=42, help="Deterministic seed (0 for random)")
    parser.add_argument("--wan-ms", type=int, default=50, help="One-way cross-region WAN latency in ms (50ms = 100ms RTT)")
    parser.add_argument("--no-rebuild", action="store_true", help="Skip rebuilding app binary")
    args = parser.parse_args()

    ensure_prereqs(rebuild_app=not args.no_rebuild)
    print(f"[*] Running Official ISUCON2026 Benchmarker (duration={args.duration}s, users={args.users}, seed={args.seed}, RTT={args.wan_ms*2}ms)...")
    out = run_official_benchmark(
        duration_sec=args.duration,
        users=args.users,
        seed=args.seed,
        wan_oneway_ms=args.wan_ms,
    )
    summary = {
        "pass": out.get("pass"),
        "score": out.get("score"),
        "reason": out.get("reason", ""),
        "language": out.get("language", ""),
        "agent": out.get("agent", ""),
        "harness": out.get("harness", ""),
        "model": out.get("model", ""),
        "grandPrix": out.get("grandPrix"),
        "story": out.get("story"),
        "elapsed_sec": out.get("elapsed_sec"),
        "exit_code": out.get("exit_code"),
    }
    print(json.dumps(summary, indent=2, ensure_ascii=False))
    if not out.get("pass"):
        print("\n[!] STDERR TAIL:\n" + out.get("stderr_tail", ""))
        sys.exit(1)


if __name__ == "__main__":
    main()
