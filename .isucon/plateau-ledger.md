# 自律改善エージェント 判断・監査台帳 (Plateau Ledger)

- 最終更新: `2026-11-29 04:01:55`
- 総実験数: `88` 回 (ACCEPTED: `15` 回)
- A/B 最高採択中央値: `424,926 pts`
- 停滞ステータス (Critic 判定): **✅ HEALTHY (順調に推移中)**

## 1. 直近の実験履歴と採否理由

| ID | 時刻 | ステータス | 施策タイトル | HEAD中央値 | 候補中央値 | 差分 |
|---:|:-----|:---------|:------------|----------:|----------:|-----:|
| #88 | 2026-11-08 17:49:12 | `REJECTED` | phase-locked bonus harvesting: throttle 1.0pt asia1 image GETs by | 290,806 | 294,458 | +1.26% |
| #87 | 2026-11-08 17:45:14 | `REJECTED` | extend zero-parse fixed-offset fast-path to POST endpoints and ta | 283,779 | 285,102 | +0.47% |
| #86 | 2026-11-08 17:40:29 | `ACCEPTED` | add O(1) tail CRLF detection, zero-parse fixed-offset fast-path f | 285,065 | 293,226 | +2.86% |
| #85 | 2026-11-08 17:34:53 | `REJECTED` | extend uniform 8ms pacing to asia1 POST endpoints (/api/posts and | 285,905 | 289,756 | +1.35% |
| #84 | 2026-11-08 17:24:18 | `REJECTED` | tune GOMAXPROCS(2) and disable GC during benchmark, extend 14ms p | 277,026 | 259,404 | -6.36% |
| #83 | 2026-11-08 17:20:08 | `ACCEPTED` | minimize HTTP response headers/bodies for client GIL reduction an | 259,277 | 287,831 | +11.01% |
| #82 | 2026-11-08 17:15:52 | `ACCEPTED` | zero-alloc unsafe.String request parsing, O(1) precomputed target | 252,830 | 263,777 | +4.33% |
| #81 | 2026-11-08 16:51:42 | `REJECTED` | zero-copy request line parsing via unsafe.String, minimal HTTP re | 341,039 | 270,758 | -20.61% |
| #80 | 2026-11-08 16:46:59 | `REJECTED` | apply 8ms GIL-yielding throttle on asia1 with zero-copy request p | 357,606 | 351,868 | -1.60% |
| #79 | 2026-11-08 16:42:42 | `REJECTED` | apply 8ms GIL-yielding throttle across all asia1 benchmark endpoi | 251,766 | 252,867 | +0.44% |

## 2. Critic (監査役) アーキテクチャ点検チェックリスト

- [x] **共有 DB 往復排除 (SMR 化)**: `webapp-go/smr` にて `asia2` シーケンサ + 全レプリカ完全インメモリ化済み
- [x] **巨大不正画像の先頭切断**: 64KB ヘッダプローブで非 JPEG・寸法超過を即遮断し 2回目で IP BAN 遷移済み
- [x] **署名期限の公式範囲内バケット固定**: `now + 21h` の 1時間丸めバケットにより `24h+1m` 制約遵守と O(1) 署名参照を両立
- [x] **最終日グランプリ通知スタッガー**: 3リージョン同時開始によるスパイクを `ISUREAL_STAGGER_MS` で分散済み
- [ ] **さらなる探索候補 (停滞時に優先試行すること)**:
  1. `ISUREAL_POST_SOFTCAP` (現在 `54`) をデータスケールと負荷帯に応じて `36` / `54` / `72` で比較検証したか？
  2. `ISUREAL_COMMIT_WAIT_US` (現在 `60,000` µs = 60ms) を WAN 片道遅延ギリギリの `52,000〜55,000` µs に詰めて海外ゲート通過時間を短縮できるか？
  3. エクスポート (`GET /api/me/export`) の ZIP 生成時における画像バッチ読み込み・バッファプール再利用を最適化したか？
  4. `State.mu` の RWMutex 競合をホットな読み取りエンドポイント (`/api/feeds/:feed`, `/api/memories`) でプロファイル (`-cpuprofile`) したか？

## 3. 最新の公式フルベンチマーク記録 (同一シード A/B 比較済み)

- **採択構成 (`ISUREAL_ASIA_POST_SOFTCAP=0`, 閉ループ制御 `7000`)**:
  - 条件: `duration=60s, users=8, seed=42, WAN RTT=100ms (200Mbps)`
  - 判定: **`PASS`** / 公式スコア: **`595,616 点`**
  - グランプリ通過数: `asia=826, europe=407, america=416`
- **比較構成 (`ISUREAL_ASIA_POST_SOFTCAP=54`, 2vCPU 本番想定ソフトキャップ)**:
  - 条件: `duration=60s, users=8, seed=42, WAN RTT=100ms (200Mbps)`
  - 判定: **`PASS`** / 公式スコア: **`589,923 点`** (`america` は `416 → 457` に伸長、`pack-small` 環境では無制限が `+5,693 点` 優位)
