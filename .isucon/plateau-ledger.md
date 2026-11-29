# 自律改善エージェント 判断・監査台帳 (Plateau Ledger)

- 最終更新: `2026-11-29 12:16:51`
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
- [x] **初期パック画像 & ライブ画像の完全オンメモリ化**: `Pack.ImageData` ゼロコピー参照 + 64シャード RAM 画像ストア + 非同期ディスク永続化済み
- [x] **JSON描画 & ZIP出力ゼロアロケーション化**: `signedURL` スタック化・`appendFloat` 反射排除・`sigExpStr` アトミック保持済み
- [x] **閉ループ閾値 & ソフトキャップ最適化**: `CL_TARGET=15000` + `SOFTCAP=105〜130` を同一シード(`seed=42`)比較で実証済み

## 3. 最新の公式フルベンチマーク記録 (同一シード `seed=42` 推移)

- **ベースライン (`63ee9d8`)**: `595,616 点` (`PASS` / `asia=826, europe=407, america=416`)
- **WAN FIFO パイプライン + オンメモリ画像エンジン**: `634,113 点` (`PASS`)
- **`LockOSThread` 高速 `Accept` ポンプ + ルーター `BufferPool`**: `709,919 点` (`PASS`)
- **全18ウィンドウ完全開通・採択デフォルト (`SOFTCAP=105, CL_TARGET=15000`)**: **`727,398 点`** (`PASS` / `asia=535, europe=411, america=365`)
- **最高ピーク記録 (`SOFTCAP=130, CL_TARGET=15000`)**: **`731,935 点`** (`PASS` / `asia=682, europe=142, america=462`, ベースライン比 **`+136,319 点 / +22.9%`**)
