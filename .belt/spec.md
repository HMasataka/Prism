# 仕様: Prism — WebRTC SFU (Go / pion)

## 技術コンテキスト

pion/webrtc v4.2.9 をベースに Go で WebRTC SFU を自作する。コアとなるメディアルーティングエンジンを中心に、コーデック別パケット解析、Simulcast/SVC レイヤー管理、NACK バッファ、SSRC リライトの各サブシステムを独立したパッケージとして設計する。

**技術スタック検証結果:**

- pion/webrtc v4.2.9: H.264, VP9, AV1 全て対応済み
- pion/rtp v2: VP9 SVC ペイロードデスクリプタ (`VP9Packet`: SID, TID, D ビット) 完備
- pion/interceptor v0.1.44: NACK, Interval PLI, TWCC, GCC, Jitter Buffer 提供（ただし NACK は P2P 前提のため SFU 用途には自前拡張が必要）
- AV1 OBU パーサー（SVC レイヤー識別用）は Go 既存ライブラリなし、自前実装が必要

**アーキテクチャ:**

- Room → Router → track.Receiver (1:Publisher) → track.Sender (N:Subscriber) の fan-out 構造
- Subscriber ごとに独立した Rewriter（SSRC/SeqNum/Timestamp リライト）
- WebSocket ベースの JSON シグナリング（MVP）
- クライアントはブラウザおよびアプリ（Unity 等）を想定

**フェーズ戦略:**

- Phase 1 (MVP): H.264 Simulcast + VP9 SVC + Opus パススルー + NACK/PLI/FIR + 手動レイヤー選択
- Phase 2: AV1 SVC (OBU パーサー) + BWE (自動レイヤー選択) + gRPC シグナリング + 音声ミキシング

## 機能要件

### コーデックサポート

- [x] H.264 の RTP パケット受信・転送（Payloader/Depayloader 利用）
- [x] VP9 の RTP パケット受信・転送（SVC フィールド解析含む）
- [x] AV1 の RTP パケット受信・転送（SVC なしのパススルー、Phase 1）
- [x] Opus 音声の RTP パケット受信・転送（パススルー、ミキシングなし）
- [x] SDP コーデックネゴシエーション（サポートコーデックを設定で制限可能）
- [x] コーデック混在時の動作（H.264 Publisher と VP9 Publisher が同一ルームに共存、トランスコードはスコープ外）

### Simulcast

- [x] H.264 Simulcast 受信（最大 3 レイヤー: low/mid/high、RID ベース）
- [x] RID と SSRC のマッピングテーブル構築（最初の RTP 拡張ヘッダから RID を読み取り）
- [x] Subscriber ごとのレイヤー選択（API 経由で手動指定）
- [x] レイヤー切替時の PLI 送信（新レイヤーのキーフレーム要求）
- [x] レイヤー切替時の SeqNum 連続性保証（Rewriter の snOffset 再計算）
- [x] Publisher 帯域低下による上位レイヤー消失時の下位レイヤーへの自動フォールバック
- [x] クライアントが 4 レイヤー以上送信した場合の上位 3 レイヤーのみ受け入れ

### SVC (VP9)

- [x] VP9 ペイロードデスクリプタから SID（Spatial Layer ID）/ TID（Temporal Layer ID）を抽出
- [x] Subscriber ごとの最大 Spatial / Temporal レイヤー指定（API 経由で手動指定）
- [x] 指定レイヤーを超えるパケットのドロップ
- [x] Inter-layer dependency（D ビット）の追跡と依存関係に基づく正確なフィルタリング
- [x] 最大 S3T3（3 spatial x 3 temporal）構成のサポート、超過構成のリジェクト
- [x] Spatial レイヤー切替時のキーフレーム未到着ケースの処理（PLI 送信 + 現行レイヤー維持）

### NACK 再送

- [x] Subscriber からの NACK 受信と処理
- [x] Publisher 側 RTP パケットのリングバッファへの保存（設定可能、デフォルト 512 パケット）
- [x] バッファからの該当パケット検索と Rewriter 経由での再送
- [x] バッファにないパケットへの NACK 時の PLI フォールバック
- [x] NACK レート制限（1 秒あたり最大 N 回、設定可能）
- [x] シーケンス番号ラップアラウンド（65535→0）時の正常な NACK 処理（モジュラー演算）
- [x] 大量 NACK 攻撃への耐性（存在しない SeqNum の NACK に対するレート制限）

### PLI / FIR

- [x] Subscriber からの PLI 受信と Publisher への転送
- [x] Subscriber からの FIR 受信と Publisher への転送
- [x] PLI 送信レート制限（同一 Publisher への最小間隔 1 秒、設定可能）
- [x] FIR シーケンス番号による重複排除

### SSRC / SeqNum / Timestamp リライト

- [x] Subscriber ごとに独立した SSRC の割り当て
- [x] Subscriber ごとに独立した SeqNum カウンター（単調増加、ラップアラウンド対応）
- [x] Timestamp へのオフセット適用
- [x] Simulcast レイヤー切替時の SeqNum 不連続吸収（snOffset 動的更新）
- [x] SSRC 衝突回避（受信 SSRC と送信 SSRC の完全分離管理）

### ルーム管理

- [x] ルームの作成・削除
- [x] N:N 会議トポロジ（複数人が双方向にメディアを送受信）
- [x] Publisher のルーム参加・離脱
- [x] Subscriber のトラック購読・購読解除
- [x] Publisher 退出時の Subscriber への通知（シグナリングで track removed）
- [x] パブリッシャー上限（デフォルト 10、設定可能）
- [x] サブスクライバー上限（デフォルト 100、設定可能）

### シグナリング

- [x] WebSocket ベースの JSON シグナリング
- [x] SDP Offer/Answer 交換
- [x] ICE Candidate 交換
- [x] レイヤー切替要求メッセージ（trackId + target layer）
- [x] トラック購読 / 購読解除メッセージ
- [x] ブラウザおよびクライアントからの接続対応

### パケット比較テスト

- [x] pion/webrtc のローカル PeerConnection ペアを使った統合テスト
- [x] 送受信パケットのペイロード一致検証
- [x] SSRC リライト検証（送信 SSRC ≠ 受信 SSRC）
- [x] SeqNum 連続性検証（NACK 再送による重複を考慮）
- [x] Timestamp 単調増加検証
- [x] Simulcast レイヤー切替後の SeqNum 連続性検証
- [x] 人工パケットロス下での NACK 再送成功検証
- [x] VP9 SVC レイヤーフィルタリング検証（指定レイヤーのみ転送、不要レイヤー 0 パケット）
- [x] PLI フォールバック検証（NACK 失敗時に PLI が送信される）
- [x] SeqNum ラップアラウンド時の正常動作検証

## 非機能要件

### パフォーマンス

- [x] Simulcast レイヤー切替応答時間: 要求から新レイヤーパケット到達まで 500ms 以内
- [x] NACK 再送成功率: 5% パケットロス環境下で 99% 以上のパケットリカバリー
- [x] PLI によるキーフレーム到着: PLI 送信から 2 秒以内（送信者応答に依存）
- [x] 同時接続安定性: N:N 会議（参加者数は設定上限まで）で 10 分間のメディア送受信において goroutine リーク・メモリリーク・パニックなし

### リソース管理

- [x] 1 接続あたりのパケットバッファメモリ上限: デフォルト 2MB（設定可能）
- [x] クライアント異常切断（TCP RST）時のリソース解放: 30 秒以内に goroutine・バッファ解放
- [x] 全 goroutine の context.Context によるライフサイクル管理
- [x] goleak パッケージによるテスト時の goroutine リーク検出

### 設定

- [x] バッファサイズ（パケット数、バイト数上限）の外部設定
- [x] RTCP パラメータ（PLI 最小間隔、NACK レート制限）の外部設定
- [x] ルーム制限（最大パブリッシャー数、最大サブスクライバー数）の外部設定
- [x] 有効コーデック一覧の外部設定
- [x] ICE サーバー（STUN/TURN）の外部設定

### セキュリティ

- [x] DTLS-SRTP による RTP/RTCP の暗号化（pion/webrtc デフォルト）
- [x] PLI/FIR/NACK のレート制限による DoS 耐性
- [x] ルームへの参加制御（認証方式は別途検討）
  - トークンベース認証の実装（JWT など）

## エッジケース・リスク

### プロトコルレベル

- [x] Simulcast の RID/MID と SSRC のマッピング不整合（ブラウザ実装差異）への対応
- [x] SDP で AV1 を offer するがクライアントが実際にはエンコードできないケースのタイムアウト処理
- [x] SSRC 衝突（同一ルーム内で複数 Publisher の SSRC が偶然一致）時のリマップ処理
- [x] シーケンス番号ラップアラウンド（65535→0）中の NACK 処理
- [x] VP9 SVC の inter-layer dependency 違反防止（D ビット解析による依存グラフ追跡）

### 運用レベル

- [x] Publisher の帯域低下による Simulcast 上位レイヤー消失への自動フォールバック
- [x] NACK バッファから既に押し出されたパケットへの NACK に対する PLI フォールバック
- [x] 悪意あるクライアントによる大量 NACK/PLI 攻撃へのレート制限
- [x] Publisher 離脱後の Subscriber への適切な通知とリソースクリーンアップ
- [x] SVC キーフレーム未到着状態でのレイヤー切替要求（PLI 送信 + 現行レイヤー維持）

### クライアント互換性

- [ ] Unity クライアントの WebRTC スタック差異（SDP フォーマット、拡張ヘッダ）への対応
- [ ] Unity クライアントが VP9/AV1 未サポートの場合の H.264 フォールバック（トランスコードはスコープ外）
- [x] ブラウザ間の Simulcast 実装差異（RID 付与タイミング等）への対応

## Open Questions

- [x] 認証・認可の具体的な方式（トークンベース、API キー等）
  - JWT トークンの発行・検証の実装
- [x] TURN サーバーの運用方針（自前構築 vs 外部サービス）
  - 自前構築
- [x] データチャネル（チャット、ファイル共有等）の中継要件の有無
  - 必要
- [x] 録画機能の要否（Phase 2 候補）
  - Phase 2 にて実装
- [x] 将来的なカスケード SFU（マルチサーバースケールアウト）の必要性
  - Phase 2 で実装
- [x] 音声ミキシング実装時のアーキテクチャ方針（Phase 2）
  - Phase 2 で実装
- [x] 最大同時接続数の目標値（メモリ見積もり: 1 接続あたり約 5MB、100 接続で約 500MB）
  - 100 接続を目標とするが、実際のリソース使用量はテストで検証する必要あり
