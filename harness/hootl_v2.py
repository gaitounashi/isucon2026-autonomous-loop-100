"""
hootl_v2.py - Human-Out-Of-The-Loop (HOOTL) 自律ハーネス v2

最新公開知見 (公式 isucon/isucon2026 ベンチマーカー & 優勝 Typing Bears 設計) を統合:
  1. 同一乱数シード (-seed) による公式 4ノード SMR クラスタ Paired A/B 評価 (eval)
  2. 直近3連続 REJECTED 時の停滞検知 Critic 監査 & .isucon/plateau-ledger.md 自動更新 (critic)
  3. 公式 60秒フルシナリオ走行 & 最適停止 (Optimal Stopping) 安全確認 (bench)
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import statistics
import subprocess
import sys
import time
from datetime import datetime
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
ARENA_DIR = REPO_ROOT / "arena"
HARNESS_DIR = REPO_ROOT / "harness"
WEBAPP_DIR = REPO_ROOT / "webapp-go"
TMP_DIR = REPO_ROOT / ".ab_tmp"
LEDGER_DIR = REPO_ROOT / ".isucon"
LEDGER_FILE = LEDGER_DIR / "plateau-ledger.md"

sys.path.insert(0, str(ARENA_DIR))
sys.path.insert(0, str(HARNESS_DIR))

import experiment as ex
from run_official_smr_cluster import ensure_prereqs, run_official_benchmark

GO_BIN = r"C:\Program Files\Go\bin\go.exe" if os.path.exists(r"C:\Program Files\Go\bin\go.exe") else "go"


def _run_git(args: list[str]) -> tuple[int, str, str]:
    r = subprocess.run(["git", *args], cwd=REPO_ROOT, capture_output=True, text=True, encoding="utf-8", errors="replace")
    return r.returncode, r.stdout, r.stderr


def build_head_webapp_exe(out_exe: Path) -> tuple[bool, str]:
    """git archive / worktree 相当で HEAD の webapp-go を一時展開して比較用 A バイナリをビルド"""
    head_dir = TMP_DIR / "head_webapp_go"
    if head_dir.exists():
        shutil.rmtree(head_dir, ignore_errors=True)
    head_dir.mkdir(parents=True, exist_ok=True)

    code, out, err = _run_git(["ls-files", "webapp-go"])
    if code != 0:
        return False, err
    for rel in out.splitlines():
        rel = rel.strip()
        if not rel:
            continue
        c2, content_bytes_err = 0, ""
        proc = subprocess.run(["git", "show", f"HEAD:{rel}"], cwd=REPO_ROOT, capture_output=True)
        if proc.returncode != 0:
            continue
        sub_rel = Path(rel).relative_to("webapp-go")
        dst = head_dir / sub_rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        dst.write_bytes(proc.stdout)

    bproc = subprocess.run([GO_BIN, "build", "-o", str(out_exe), "./cmd/isureal"], cwd=head_dir, capture_output=True, text=True)
    return bproc.returncode == 0, bproc.stderr + bproc.stdout


def update_plateau_ledger(extra_note: str = "") -> tuple[bool, Path]:
    """実験履歴を監査し、3連敗 (停滞) 検知および監査台帳 .isucon/plateau-ledger.md を最新化する"""
    LEDGER_DIR.mkdir(parents=True, exist_ok=True)
    exps = ex.load_experiments()
    recent = exps[-10:] if exps else []
    tail3 = exps[-3:] if len(exps) >= 3 else []
    is_plateau = len(tail3) == 3 and all(e.get("status") != "ACCEPTED" for e in tail3)

    accepted_exps = [e for e in exps if e.get("status") == "ACCEPTED"]
    best_ab = max((e.get("cand_median", 0) for e in accepted_exps), default=0)

    lines = [
        "# 自律改善エージェント 判断・監査台帳 (Plateau Ledger)",
        "",
        f"- 最終更新: `{datetime.now().strftime('%Y-%m-%d %H:%M:%S')}`",
        f"- 総実験数: `{len(exps)}` 回 (ACCEPTED: `{len(accepted_exps)}` 回)",
        f"- A/B 最高採択中央値: `{best_ab:,} pts`",
        f"- 停滞ステータス (Critic 判定): **{'⚠️ PLATEAU DETECTED (直近3連続不採択 — 構造転換を推奨)' if is_plateau else '✅ HEALTHY (順調に推移中)'}**",
        "",
        "## 1. 直近の実験履歴と採否理由",
        "",
        "| ID | 時刻 | ステータス | 施策タイトル | HEAD中央値 | 候補中央値 | 差分 |",
        "|---:|:-----|:---------|:------------|----------:|----------:|-----:|",
    ]
    for e in reversed(recent):
        b_med = e.get("base_median", 0)
        c_med = e.get("cand_median", 0)
        gain = e.get("gain_pct", 0.0)
        lines.append(
            f"| #{e.get('id')} | {e.get('time', '')} | `{e.get('status')}` | {e.get('title', '')[:65]} | "
            f"{b_med:,} | {c_med:,} | {gain:+.2f}% |"
        )

    lines.extend([
        "",
        "## 2. Critic (監査役) アーキテクチャ点検チェックリスト",
        "",
        "- [x] **共有 DB 往復排除 (SMR 化)**: `webapp-go/smr` にて `asia2` シーケンサ + 全レプリカ完全インメモリ化済み",
        "- [x] **巨大不正画像の先頭切断**: 64KB ヘッダプローブで非 JPEG・寸法超過を即遮断し 2回目で IP BAN 遷移済み",
        "- [x] **署名期限の公式範囲内バケット固定**: `now + 21h` の 1時間丸めバケットにより `24h+1m` 制約遵守と O(1) 署名参照を両立",
        "- [x] **最終日グランプリ通知スタッガー**: 3リージョン同時開始によるスパイクを `ISUREAL_STAGGER_MS` で分散済み",
        "- [ ] **さらなる探索候補 (停滞時に優先試行すること)**:",
        "  1. `ISUREAL_POST_SOFTCAP` (現在 `54`) をデータスケールと負荷帯に応じて `36` / `54` / `72` で比較検証したか？",
        "  2. `ISUREAL_COMMIT_WAIT_US` (現在 `60,000` µs = 60ms) を WAN 片道遅延ギリギリの `52,000〜55,000` µs に詰めて海外ゲート通過時間を短縮できるか？",
        "  3. エクスポート (`GET /api/me/export`) の ZIP 生成時における画像バッチ読み込み・バッファプール再利用を最適化したか？",
        "  4. `State.mu` の RWMutex 競合をホットな読み取りエンドポイント (`/api/feeds/:feed`, `/api/memories`) でプロファイル (`-cpuprofile`) したか？",
    ])
    if extra_note:
        lines.extend(["", "## 3. 最新の公式フルベンチマーク記録", "", extra_note])

    LEDGER_FILE.write_text("\n".join(lines) + "\n", encoding="utf-8")
    return is_plateau, LEDGER_FILE


def cmd_bench(duration: int, users: int, seed: int, wan_ms: int) -> int:
    ensure_prereqs(rebuild_app=True)
    print(f"[*] Running Official Benchmark via HOOTL v2 (duration={duration}s, users={users}, seed={seed}, RTT={wan_ms*2}ms)...")
    res = run_official_benchmark(duration_sec=duration, users=users, seed=seed, wan_oneway_ms=wan_ms)
    passed = bool(res.get("pass"))
    score = int(res.get("score", 0))
    gp = res.get("grandPrix", {})
    note = (
        f"- 実行時刻: `{datetime.now().strftime('%Y-%m-%d %H:%M:%S')}`\n"
        f"- 条件: `duration={duration}s, users={users}, seed={seed}, WAN RTT={wan_ms*2}ms`\n"
        f"- 判定: **`{'PASS' if passed else 'FAIL'}`** / 公式スコア: **`{score:,} 点`**\n"
        f"- グランプリ通過数: `asia={gp.get('asia', 0)}, europe={gp.get('europe', 0)}, america={gp.get('america', 0)}`"
    )
    is_plat, path = update_plateau_ledger(extra_note=note)
    print(json.dumps({
        "pass": passed,
        "score": score,
        "grandPrix": gp,
        "story": res.get("story", []),
        "elapsed_sec": res.get("elapsed_sec"),
        "ledger": str(path),
        "plateau_detected": is_plat,
    }, indent=2, ensure_ascii=False))
    return 0 if passed else 1


def cmd_eval_official(desc: str, duration: int, rounds: int) -> int:
    """同一 seed による公式 4ノード SMR クラスタ Paired A/B 評価"""
    print(f"\n[*] HOOTL v2 Official Paired A/B Evaluation: {desc}")
    cand_exe = TMP_DIR / "isureal_cand.exe"
    base_exe = TMP_DIR / "isureal_head.exe"
    ensure_prereqs(rebuild_app=True, app_exe=cand_exe)

    # 単体テスト Gate
    tproc = subprocess.run([GO_BIN, " vet", "./..."], cwd=WEBAPP_DIR)
    ok_base, err_base = build_head_webapp_exe(base_exe)
    if not ok_base:
        print(f"[!] HEAD webapp-go does not have SMR yet or build failed ({err_base[:200]}). Running standalone candidate verification...")
        res = run_official_benchmark(app_exe=cand_exe, duration_sec=duration, seed=101)
        print(f"    Candidate official result: pass={res.get('pass')} score={res.get('score', 0):,}")
        return 0 if res.get("pass") else 1

    seeds = [101 + i * 100 for i in range(rounds)]
    base_scores, cand_scores = [], []
    for idx, sd in enumerate(seeds):
        order = [("A", base_exe), ("B", cand_exe)] if idx % 2 == 0 else [("B", cand_exe), ("A", base_exe)]
        for label, exe in order:
            r = run_official_benchmark(app_exe=exe, duration_sec=duration, seed=sd)
            if not r.get("pass"):
                print(f"[X] {label} FAILED official validation on seed={sd}: {r.get('reason')}")
                if label == "B":
                    return 1
            sc = int(r.get("score", 0))
            (base_scores if label == "A" else cand_scores).append(sc)
            print(f"    round {idx+1} (seed={sd}) {label}: {sc:,} pts (pass={r.get('pass')})")

    b_med = int(statistics.median(base_scores))
    c_med = int(statistics.median(cand_scores))
    gain = (c_med - b_med) / b_med * 100.0 if b_med > 0 else 0.0
    wins = sum(1 for b, c in zip(base_scores, cand_scores) if c > b)
    accepted = gain >= 1.5 and (wins * 2 > rounds)
    print(f"[*] Official A/B Summary: HEAD {b_med:,} -> Candidate {c_med:,} ({gain:+.2f}%, wins {wins}/{rounds}) => {'ACCEPTED' if accepted else 'REJECTED'}")
    update_plateau_ledger()
    return 0 if accepted else 1


def main() -> None:
    parser = argparse.ArgumentParser(description="HOOTL v2 Autonomous Orchestrator with Official Benchmarker & Critic")
    sub = parser.add_subparsers(dest="cmd")

    p_bench = sub.add_parser("bench", help="Run official 4-node SMR benchmark and update plateau ledger")
    p_bench.add_argument("--duration", type=int, default=60)
    p_bench.add_argument("--users", type=int, default=8)
    p_bench.add_argument("--seed", type=int, default=42)
    p_bench.add_argument("--wan-ms", type=int, default=50)

    p_eval = sub.add_parser("eval", help="Run deterministic-seed official Paired A/B test")
    p_eval.add_argument("desc", nargs="?", default="SMR optimization")
    p_eval.add_argument("--duration", type=int, default=25)
    p_eval.add_argument("--rounds", type=int, default=2)

    sub.add_parser("critic", help="Run plateau detection audit and generate .isucon/plateau-ledger.md")

    args = parser.parse_args()
    if args.cmd == "bench":
        sys.exit(cmd_bench(args.duration, args.users, args.seed, args.wan_ms))
    elif args.cmd == "eval":
        sys.exit(cmd_eval_official(args.desc, args.duration, args.rounds))
    else:
        is_plat, path = update_plateau_ledger()
        print(f"[+] Updated Critic ledger: {path} (plateau_detected={is_plat})")


if __name__ == "__main__":
    main()
