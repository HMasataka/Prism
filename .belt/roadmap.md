# ロードマップ: Prism — WebRTC SFU (Go / pion)

## アーキテクチャ方針

pion/webrtc v4.2.9 をベースに、レイヤードアーキテクチャで WebRTC SFU を構築する。ブラウザクライアントを前提とし、外部依存は pion/webrtc + 標準ライブラリに極力抑える。

**コア構造:** Room → Router → track.Receiver (1:Publisher) → track.Sender (N:Subscriber) の fan-out 構造。Subscriber ごとに独立した Rewriter（SSRC/SeqNum/Timestamp リライト）を持つ。

**依存方針:** 各マイルストーンで必要になったタイミングで依存を追加する。不要な依存を先行追加しない。

**テスト方針:** E2E テスト基盤を v0.2 で導入。SFU をプロセス内起動し、pion/webrtc のローカル PeerConnection ペアでパケットレベルの検証を行う。機能実装とテストは常に同時に書く。

**ディレクトリ構成:**

```tree
prism/
├── cmd/prism/main.go
├── internal/
│   ├── server/        # HTTP + WebSocket シグナリング
│   ├── auth/          # JWT 認証 (v0.8)
│   ├── room/          # ルーム管理 + メディアルーティング
│   ├── track/         # Receiver / Sender / Layer
│   ├── buffer/        # RTP リングバッファ + NACK 処理
│   ├── codec/         # vp9/svc, av1/obu, h264/simulcast
│   ├── rewriter/      # SSRC/SeqNum/Timestamp リライト
│   ├── rtcp/          # PLI/FIR/NACK ハンドラ
│   ├── bwe/           # 帯域推定 (Phase 2)
│   ├── datachannel/   # データチャネル中継 (Phase 2)
│   ├── recording/     # 録画 (Phase 2)
│   └── cascade/       # カスケード SFU (Phase 2)
├── pkg/config/        # 設定
├── e2e/               # E2E テスト + testutil/
└── web/               # ブラウザテスト用クライアント
```

---

## Phase 1 (MVP)

## v0.1 — プロジェクト基盤 + 最小パケット転送

**ゴール**: Go モジュール初期化、WebSocket シグナリング、最小の 1:1 Opus 音声パススルーを動作させる
**完動品としての価値**: Publisher が送った音声を Subscriber がそのまま受信できる最小の SFU が動作する

- [x] プロジェクト初期化: `go mod init`、依存追加（`pion/webrtc/v4`、WebSocket ライブラリ）、`cmd/prism/main.go` エントリポイント作成、`pkg/config/config.go` に `ServerConfig` のみ定義
- [x] WebSocket シグナリングサーバー: `internal/server/server.go` に HTTP サーバー + WebSocket エンドポイント実装。メッセージ型は join/offer/answer/candidate のみ（拡張可能な構造にすること）。SDP/ICE 交換で PeerConnection が CONNECTED 状態になること
- [x] 最小ルーム + 音声パススルー: `internal/room/room.go` + `internal/room/manager.go`（1 ルーム、1:1 接続）、`internal/room/router.go`（Router 最小実装、**N:N 拡張を見越した設計**）、OnTrack で受信 → そのまま転送（リライトなし）、context.Context でライフサイクル管理

## v0.2 — E2E テスト基盤 + SSRC/SeqNum リライト

**ゴール**: E2E テスト基盤を構築し、SSRC/SeqNum/Timestamp リライトを実装する
**完動品としての価値**: SFU として正しいメディアストリーム識別子を持つパケットを送出でき、自動テストで品質が検証される

- [x] E2E テスト基盤: 依存追加（`go.uber.org/goleak`）、`e2e/testutil/peerconn.go`（ローカル PeerConnection ペア生成、SFU プロセス内起動、httptest.Server 使用）、`e2e/testutil/packet.go`（テストパケット生成）、`e2e/testutil/assertions.go`（AssertSeqNumContinuity, AssertTimestampMonotonic, AssertSSRCRewritten, AssertPayloadMatch）、goleak 統合
- [x] SSRC/SeqNum/Timestamp リライト: `internal/rewriter/rewriter.go`（SSRC 差し替え、SeqNum リマップ、Timestamp オフセット、uint16 ラップアラウンド対応）、`internal/track/receiver.go`（TrackReceiver インターフェース）、`internal/track/sender.go`（TrackSender インターフェース、Rewriter 経由書き込み）、Router 更新
- [x] E2E テスト: `e2e/basic_test.go`（Opus パススルー + SSRC リライト + SeqNum 連続性 + ラップアラウンド検証）。テストマトリクス #1, #2, #10 が通過すること

## v0.3 — H.264 映像転送 + 複数コーデック対応

**ゴール**: H.264 映像と Opus 音声を同時に中継する。AV1 パススルーにも対応
**完動品としての価値**: 映像と音声を含む 1:1 ビデオ通話が SFU 経由で成立する

- [x] コーデック対応拡張: MediaEngine にコーデック登録（H.264, VP9, AV1, Opus）、`pkg/config` に `CodecConfig` 追加（有効コーデック制限可能）、SDP コーデックネゴシエーション実装
- [x] H.264 映像パススルー + AV1 パススルー: `internal/codec/h264/simulcast.go`（H.264 パケット基本処理、Simulcast はまだなし）、AV1 パススルー（SVC なし RTP 転送）
- [x] E2E テスト + ブラウザクライアント: `e2e/basic_test.go` 拡張（H.264 映像パケット転送、映像+音声同時転送）、`web/client.html`（手動テスト用最小 HTML/JS クライアント）。テストマトリクス #3 が通過すること

## v0.4 — N:N ルーム + 参加者ライフサイクル

**ゴール**: 複数参加者がルームに参加・離脱でき、全員のメディアが相互に配信される N:N 会議を実現する
**完動品としての価値**: 複数人のビデオ会議が SFU 経由で動作する

- [x] N:N ルーム対応: Room を N:N に拡張（publishers/subscribers マップ管理）、Router の fan-out を N:N に拡張（1 Receiver → N Sender の動的追加/削除）、`pkg/config` に `RoomConfig` 追加（MaxPublishers: 10、MaxSubscribers: 100）
- [x] シグナリング拡張: subscribe/unsubscribe/track_added/track_removed メッセージ対応、購読管理（ルーム参加時に全トラックを自動購読、不要なものを解除する方式）
- [x] 参加者離脱処理: context キャンセルによるリソースクリーンアップ、退出通知、goleak による goroutine リーク検出。テストマトリクス #11, #12 が通過すること

## v0.5 — H.264 Simulcast

**ゴール**: H.264 Simulcast（RID ベース、最大 3 レイヤー）の受信と手動レイヤー選択を実装する
**完動品としての価値**: Simulcast による帯域適応の基本機能が動作する

- [x] Simulcast 受信基盤: `internal/track/layer.go`（Layer 定義: low/mid/high、LayerSelection、RID/SSRC マッピングテーブル）、Receiver の Simulcast モード対応（RID ごとの Layer 管理）、4 レイヤー以上の上位 3 のみ受け入れ
- [x] レイヤー選択 + 切替: Sender のレイヤー切替（targetLayer 更新 → PLI 送信 → Rewriter snOffset 再計算）、シグナリングの layer メッセージ処理、SeqNum 連続性保証、**切替応答時間 500ms 以内**
- [x] Simulcast E2E テスト: `e2e/simulcast_test.go`（3 レイヤー送信・指定レイヤー受信、レイヤー切替後 SeqNum 連続性、500ms 以内の応答時間検証）。テストマトリクス #4, #5 が通過すること

## v0.6 — NACK 再送 + PLI/FIR

**ゴール**: NACK によるパケット再送と PLI/FIR の転送・スロットルを実装する
**完動品としての価値**: パケットロスに対する自動復帰が動作し、映像品質が安定する

- [x] RTP バッファ + NACK 処理: 依存追加（`golang.org/x/time/rate`）、`internal/buffer/rtpbuffer.go`（RTP リングバッファ、`pkg/config` に `BufferConfig` 追加: デフォルト 512 パケット / 2MB 上限）、`internal/buffer/nack.go`（NACKHandler: バッファ検索 + Rewriter 経由再送、レート制限、ラップアラウンド対応、攻撃耐性）
- [x] RTCP ハンドラ: `internal/rtcp/handler.go`（PLI スロットル: デフォルト 1 秒間隔、FIR SeqNum 重複排除）、`pkg/config` に `RTCPConfig` 追加、NACK 失敗時の PLI フォールバック、Publisher 帯域低下時の下位レイヤー自動フォールバック（パケット停止タイムアウト検知）
- [x] E2E テスト: `e2e/nack_test.go`（人工 5% ロス下で再送成功率 99%）、`e2e/rtcp_test.go`（PLI フォールバック: 2 秒以内にキーフレーム到着）。テストマトリクス #6, #7 が通過すること

## v0.7 — VP9 SVC レイヤーフィルタリング

**ゴール**: VP9 ペイロードデスクリプタから SID/TID を抽出し、D ビット依存関係追跡付きでレイヤーフィルタリングする
**完動品としての価値**: VP9 SVC を使った帯域適応が動作する

- [x] VP9 SVC フィルタ: `internal/codec/vp9/svc.go`（SVCFilter: SID/TID フィルタリング、D ビット依存関係追跡、最大 S3T3 サポート、超過構成リジェクト）、Sender に SVCFilter 統合（VP9 トラック時に自動適用）、シグナリング拡張（maxSpatialLayer, maxTemporalLayer 指定）
- [x] キーフレーム処理: キーフレーム未到着ケースの処理（PLI 送信 + 現行レイヤー維持）
- [x] E2E テスト: `e2e/svc_test.go`（指定 SID/TID のみ転送、D ビット考慮のフィルタリング、レイヤー変更）。テストマトリクス #8, #9 が通過すること

## v0.8 — JWT 認証 + セキュリティ強化

**ゴール**: JWT トークンによる認証と DoS 耐性を導入する
**完動品としての価値**: 認証付きで外部公開可能な SFU になる

- [x] JWT 認証: 依存追加（`golang-jwt/jwt/v5`）、`internal/auth/jwt.go`（JWT 検証、Claims: RoomID/ParticipantID/CanPublish）、`pkg/config` に `AuthConfig` 追加、WebSocket 接続時の認証（join メッセージの token フィールド）、Publish 権限チェック
- [x] セキュリティ強化: NACK 攻撃耐性（レート制限強化）、異常切断ハンドリング（30 秒以内にリソース解放）、Room 管理 HTTP API（作成・削除・一覧）

## v0.9 — エッジケース + 品質強化

**ゴール**: Phase 1 全機能のエッジケーステストと非機能要件検証を行い、MVP 品質を確立する
**完動品としての価値**: Phase 1 MVP 完成。本番運用に耐えるレベルの品質

- [x] エッジケース対応 — プロトコル: RID/SSRC マッピング不整合処理、AV1 offer タイムアウト処理、SSRC 衝突リマップ（受信/送信 SSRC の完全分離管理）
- [x] エッジケース対応 — 運用: レイヤー消失フォールバック、バッファ外 PLI フォールバック、SVC キーフレーム未到着処理
- [x] エッジケース対応 — クライアント互換性: ブラウザ Simulcast 差異（RID 付与タイミング等）対応、コーデック混在時の動作
- [x] 非機能要件検証: レイヤー切替 500ms 以内・NACK 再送 99%・PLI 2 秒以内のベンチマーク（テストマトリクス #16）、10 分間連続接続安定性テスト（テストマトリクス #17）、`pkg/config` に `ICEConfig` 追加、設定の外部化完成

---

## Phase 2

## v0.10 — AV1 SVC（OBU パーサー）

**ゴール**: AV1 の OBU パーサーを実装し、SVC レイヤーフィルタリングを AV1 でも利用可能にする
**完動品としての価値**: 全コーデック（H.264, VP9, AV1）で SVC レイヤー制御が可能な SFU

- [x] AV1 OBU パーサー: `internal/codec/av1/obu.go`（OBU ヘッダ解析、leb128 デコード、FrameHeader 解析: spatial_id/temporal_id 抽出、ScalabilityMetadata 解析）。各 OBU タイプのゴールデンファイルによるユニットテスト
- [x] AV1 SVC フィルタ: `internal/codec/av1/svc.go`（AV1SVCFilter）、Receiver/Sender の AV1 SVC モード対応、`e2e/svc_test.go` 拡張。テストマトリクス #13 が通過すること

## v0.11 — BWE（帯域推定 + 自動レイヤー選択）

**ゴール**: pion/interceptor の GCC を活用した帯域推定と自動レイヤー選択を実装する
**完動品としての価値**: ネットワーク帯域に応じて自動的に最適なレイヤーを選択する SFU

- [x] 帯域推定 (BWE): `internal/bwe/estimator.go`（GCC インターセプター統合、帯域推定値取得、OnBitrateChange コールバック、REMB/Transport-CC 対応）
- [x] 自動レイヤー選択: LayerSelector（推定帯域に基づく最適レイヤー選択、ヒステリシス: UP=120%, DOWN=80%）、手動指定優先との共存、`e2e/simulcast_test.go` 拡張。テストマトリクス #14 が通過すること

## v0.12 — gRPC シグナリング

**ゴール**: WebSocket に加えて gRPC シグナリングエンドポイントを提供する
**完動品としての価値**: gRPC 対応のネイティブクライアントから SFU に接続可能

- [ ] Proto 定義 + gRPC サーバー: 依存追加（`google.golang.org/grpc`, `google.golang.org/protobuf`）、`api/proto/signaling.proto`、`internal/server/grpc.go`（アダプターパターンで Room/Router コアを共有）
- [ ] gRPC 認証 + テスト: JWT をメタデータで受け渡し、gRPC シグナリングの結合テスト

## v0.13 — データチャネル中継

**ゴール**: データチャネルメッセージをルーム内の参加者間で中継する
**完動品としての価値**: テキストチャット等のデータ通信が SFU 経由で可能

- [ ] DataChannel リレー: `internal/datachannel/relay.go`（メッセージ受信 → ルーム内ブロードキャスト）、PeerConnection への DataChannel 統合、チャネルラベルによるフィルタリング基盤、`e2e/datachannel_test.go`。テストマトリクス #15 が通過すること

## v0.14 — 音声ミキシング

**ゴール**: Opus デコード → PCM 加算ミキシング → 再エンコードによる音声ミキシング
**完動品としての価値**: 全参加者の音声をミックスして各参加者に配信できる

- [ ] Opus デコード/エンコード: 依存追加（`gopkg.in/hraban/opus.v2`、cgo）、`internal/audio/mixer.go`、AudioSource バッファ管理（20ms フレーム単位）、ビルドタグ `//go:build audiomix` で分離
- [ ] ミキシングロジック: PCM 加算ミキシング、クリッピング防止（リミッター）、自分の音声除外（exclude パターン）。3 人以上でミキシング動作検証

## v0.15 — 録画機能

**ゴール**: ルーム内のメディアストリームをファイルとして録画する
**完動品としての価値**: 会議の録画・アーカイブが可能

- [ ] 録画実装: 録画フォーマット選定（WebM/MKV/MP4）、`internal/recording/recorder.go`（TrackRecorder）、録画の開始・停止 API、複数トラックの同期録画、ビルドタグ `//go:build recording` で分離

## v0.16 — カスケード SFU

**ゴール**: 複数の SFU ノード間でメディアをリレーし、スケーラブルな構成を実現する
**完動品としての価値**: 単一サーバーの制約を超えた大規模会議が可能

- [ ] ノード間メディアリレー: `internal/cascade/relay.go`（gRPC ストリーミングによるノード間リレー）、リモートトラックの透過的な購読
- [ ] ルーム状態同期: 外部ストアの選定・導入、ノード検出メカニズム、カスケード E2E テスト（2 ノード構成）

## v0.17 — TURN サーバー自前構築

**ゴール**: pion/turn を使った TURN サーバーを構築し、NAT 越え接続を自前で提供する
**完動品としての価値**: 外部 TURN サービスへの依存なしで NAT 越え接続が可能

- [ ] TURN サーバー: 依存追加（`pion/turn/v4`）、`cmd/turn/main.go`、SFU と共通の JWT シークレットによる認証、TURN クレデンシャルのシグナリング配布、TURN 経由接続の E2E テスト

---

## 依存関係

```
v0.1 (基盤 + 音声パススルー)
  │
  v
v0.2 (E2E基盤 + SSRC リライト)
  │
  v
v0.3 (H.264 + コーデック対応)
  │
  v
v0.4 (N:N ルーム)
  │
  v
v0.5 (H.264 Simulcast)
  │
  v
v0.6 (NACK + PLI/FIR)
  │
  v
v0.7 (VP9 SVC)
  │
  v
v0.8 (JWT 認証 + セキュリティ)
  │
  v
v0.9 (エッジケース + 品質強化) ← Phase 1 MVP 完成
  │
  ├──→ v0.10 (AV1 SVC)       ─┐
  ├──→ v0.11 (BWE)            │
  ├──→ v0.13 (データチャネル)   │ 全て v0.9 から並列着手可能
  ├──→ v0.14 (音声ミキシング)  │
  └──→ v0.15 (録画)           ─┘
  │
  v
v0.12 (gRPC シグナリング)
  │
  v
v0.16 (カスケード SFU) ← v0.12 の gRPC インフラに依存
  │
v0.17 (TURN サーバー) ← v0.9 完了後、v0.16 と並列可能
```

## 依存ライブラリ追加タイミング

| マイルストーン | 追加する依存                                                                       |
| -------------- | ---------------------------------------------------------------------------------- |
| v0.1           | `pion/webrtc/v4`, WebSocket ライブラリ（nhooyr.io/websocket or gorilla/websocket） |
| v0.2           | `go.uber.org/goleak`（テスト専用）                                                 |
| v0.6           | `golang.org/x/time/rate`（NACK/PLI レート制限）                                    |
| v0.8           | `golang-jwt/jwt/v5`（JWT 認証）                                                    |
| v0.12          | `google.golang.org/grpc`, `google.golang.org/protobuf`                             |
| v0.14          | `gopkg.in/hraban/opus.v2`（cgo, ビルドタグ分離）                                   |
| v0.15          | `github.com/at-wat/ebml-go`（WebM 書き出し）                                       |
| v0.17          | `pion/turn/v4`                                                                     |

## テストマトリクス

| #   | テスト名                | コーデック | 検証内容                                               | 導入MS |
| --- | ----------------------- | ---------- | ------------------------------------------------------ | ------ |
| 1   | 基本転送                | Opus       | 送受信パケットのペイロード一致                         | v0.2   |
| 2   | SSRC リライト           | Opus       | 送信 SSRC ≠ 受信 SSRC、SeqNum 連続                     | v0.2   |
| 3   | 映像基本転送            | H.264      | H.264 映像パケットが正しく中継される                   | v0.3   |
| 4   | Simulcast 転送          | H.264      | 3 レイヤー送信、指定レイヤーのみ受信                   | v0.5   |
| 5   | Simulcast 切替          | H.264      | レイヤー変更後 SeqNum 連続、500ms 以内                 | v0.5   |
| 6   | NACK 再送               | H.264      | 人工 5% ロス下で再送成功率 99%                         | v0.6   |
| 7   | PLI フォールバック      | H.264      | NACK 失敗時に PLI 送信、2 秒以内にキーフレーム         | v0.6   |
| 8   | VP9 SVC フィルタ        | VP9        | 特定 SID/TID のみ転送、他はドロップ                    | v0.7   |
| 9   | VP9 SVC 依存関係        | VP9        | D ビット考慮のフィルタリング                           | v0.7   |
| 10  | SeqNum ラップアラウンド | Opus       | 65535→0 遷移時の正常動作                               | v0.2   |
| 11  | 複数参加者              | H.264+Opus | N:N 会議で全員がメディアを送受信                       | v0.4   |
| 12  | 参加者離脱              | H.264      | Publisher 退出後のクリーンアップ、goroutine リークなし | v0.4   |
| 13  | AV1 SVC フィルタ        | AV1        | OBU 解析によるレイヤー識別・フィルタリング             | v0.10  |
| 14  | BWE 自動切替            | H.264      | 帯域低下時の自動レイヤーダウン                         | v0.11  |
| 15  | データチャネル          | -          | メッセージ送受信の中継                                 | v0.13  |
| 16  | 非機能ベンチマーク      | H.264+Opus | 切替 500ms、NACK 99%、PLI 2 秒の定量検証               | v0.9   |
| 17  | 長時間安定性            | H.264+Opus | 10 分間 N:N 会議、メモリ/goroutine/FD リークなし       | v0.9   |

## ガードレール

### 必須事項（MUST）

- 各マイルストーンで `go test ./...` が全て通過すること
- E2E テストは機能実装と同時に書くこと（後回しにしない）
- context.Context で goroutine ライフサイクルを管理し、goleak でリーク検出すること
- SSRC/SeqNum リライトはモジュラー演算で uint16 ラップアラウンドに対応すること
- バッファメモリ上限 2MB/接続を遵守すること
- 依存ライブラリは使用するマイルストーンで追加すること（先行追加しない）

### 禁止事項（MUST NOT）

- トランスコード処理を Phase 1 に含めないこと
- pion/interceptor の NACK Responder を SFU のサブスクライバー再送にそのまま使わないこと（P2P 前提のため）
- Phase 2 の機能を Phase 1 に前倒ししないこと
- cgo 依存を Phase 1 に持ち込まないこと

## 注記（Critic レビューからの留保事項）

- v0.1 の Router 設計は最初から N:N 対応可能な fan-out 構造とすること（テストは 1:1 で検証するが、API は N:N 前提）
- WebSocket ライブラリの選定（nhooyr.io/websocket vs gorilla/websocket）は v0.1 開始時に最終判断
- v0.16 カスケード SFU は分散システムの問題であり、2 週間の見積もりが楽観的な可能性がある
- Graceful shutdown、構造化ログ、CI 統合は必要に応じて各マイルストーンで追加検討
