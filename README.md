# Prism

Go + [pion/webrtc](https://github.com/pion/webrtc) で構築した WebRTC SFU（Selective Forwarding Unit）。

## 機能

- 音声/映像パススルー（Opus, H.264, VP9, AV1）
- N:N ルーム（複数参加者間のメディア中継）
- SSRC / SeqNum / Timestamp リライト
- Simulcast（レイヤー切り替え + 帯域推定）
- NACK / PLI / FIR による品質制御
- DataChannel リレー
- JWT 認証
- gRPC シグナリング API
- 録画（WebM/MKV、ビルドタグ `recording` で有効化）
- 音声ミキシング（ビルドタグ `audiomix` で有効化）
- カスケード SFU（複数ノード間メディアリレー）
- 自前 TURN サーバー（pion/turn）

## クイックスタート

```bash
go build -o prism ./cmd/prism
./prism
```

ブラウザで http://localhost:8080/web/client.html?room=test を 2 つのタブで開く。

## ビルド

```bash
# SFU サーバー
go build -o prism ./cmd/prism

# TURN サーバー
go build -o turn ./cmd/turn

# 録画機能付き
go build -tags recording -o prism ./cmd/prism

# 音声ミキシング付き（cgo + libopus 必要）
go build -tags "audiomix nolibopusfile" -o prism ./cmd/prism
```

## 環境変数

### SFU サーバー (`cmd/prism`)

| 変数                          | デフォルト | 説明                                      |
| ----------------------------- | ---------- | ----------------------------------------- |
| `PRISM_ADDR`                  | `:8080`    | HTTP サーバーアドレス                     |
| `PRISM_GRPC_ADDR`             | (無効)     | gRPC サーバーアドレス                     |
| `PRISM_AUTH_ENABLED`          | `false`    | JWT 認証の有効化                          |
| `PRISM_AUTH_SECRET`           |            | JWT 署名シークレット                      |
| `PRISM_TURN_AUTH_SECRET`      |            | TURN クレデンシャル生成用共有シークレット |
| `PRISM_TURN_URL`              |            | クライアントに配布する TURN URL           |
| `PRISM_TURN_CREDENTIAL_TTL`   | `24h`      | TURN クレデンシャルの有効期限             |
| `PRISM_CASCADE_ENABLED`       | `false`    | カスケードリレーの有効化                  |
| `PRISM_CASCADE_LISTEN_ADDR`   |            | カスケード gRPC アドレス                  |
| `PRISM_CASCADE_PEER_URLS`     |            | ピアノードの URL（カンマ区切り）          |
| `PRISM_CASCADE_SHARED_SECRET` |            | カスケード認証シークレット                |

### TURN サーバー (`cmd/turn`)

| 変数                        | デフォルト | 説明                           |
| --------------------------- | ---------- | ------------------------------ |
| `PRISM_TURN_ADDR`           | `:3478`    | TURN リスニングアドレス        |
| `PRISM_TURN_REALM`          | `prism`    | TURN realm                     |
| `PRISM_TURN_AUTH_SECRET`    | **(必須)** | TURN REST API 共有シークレット |
| `PRISM_TURN_PUBLIC_IP`      | **(必須)** | TURN サーバーのパブリック IP   |
| `PRISM_TURN_MIN_PORT`       | `49152`    | リレーポート範囲（下限）       |
| `PRISM_TURN_MAX_PORT`       | `65535`    | リレーポート範囲（上限）       |
| `PRISM_TURN_CREDENTIAL_TTL` | `24h`      | クレデンシャルの有効期限       |

## TURN サーバー付きで起動

```bash
# ターミナル 1: TURN サーバー
export PRISM_TURN_AUTH_SECRET="your-secret"
export PRISM_TURN_PUBLIC_IP="127.0.0.1"
./turn

# ターミナル 2: SFU サーバー
export PRISM_TURN_AUTH_SECRET="your-secret"
export PRISM_TURN_URL="turn:127.0.0.1:3478"
./prism
```

## カスケード（マルチノード）

```bash
# ノード A
export PRISM_ADDR=":8080"
export PRISM_CASCADE_ENABLED=true
export PRISM_CASCADE_LISTEN_ADDR=":9000"
export PRISM_CASCADE_PEER_URLS="localhost:9001"
export PRISM_CASCADE_SHARED_SECRET="cascade-secret"
./prism

# ノード B
export PRISM_ADDR=":8081"
export PRISM_CASCADE_ENABLED=true
export PRISM_CASCADE_LISTEN_ADDR=":9001"
export PRISM_CASCADE_PEER_URLS="localhost:9000"
export PRISM_CASCADE_SHARED_SECRET="cascade-secret"
./prism
```

異なるノードに接続したクライアント同士でもメディアがリレーされる。

## テスト

```bash
# 全テスト
go test ./...

# E2E テスト
go test ./test/e2e/ -timeout 120s

# TURN リレーテスト
go test -run TestTURNRelayE2E ./test/e2e/ -timeout 120s

# カスケードテスト
go test ./internal/cascade/ -timeout 60s

# 録画機能のテスト
go test -tags recording ./internal/recording/... -timeout 30s

# 音声ミキシングのテスト（cgo + libopus 必要）
go test -tags "audiomix nolibopusfile" ./internal/audio/... -timeout 30s
```

## アーキテクチャ

```
cmd/prism/main.go          # SFU エントリポイント
cmd/turn/main.go           # TURN エントリポイント
internal/
  server/                  # HTTP + WebSocket シグナリング
  auth/                    # JWT 認証
  room/                    # ルーム管理 + メディアルーティング
  buffer/                  # RTP リングバッファ + NACK
  rtcphandler/             # PLI / FIR / NACK ハンドラ
  codec/                   # VP9 SVC / AV1 OBU / H.264
  bwe/                     # 帯域推定
  datachannel/             # DataChannel リレー
  recording/               # 録画（build tag: recording）
  audio/                   # 音声ミキシング（build tag: audiomix）
  cascade/                 # カスケード SFU
  turn/                    # TURN サーバー
  grpc/                    # gRPC シグナリング
  signaling/               # メッセージ型定義
pkg/config/                # 設定
api/proto/                 # Protocol Buffers 定義
web/client.html            # ブラウザテスト用クライアント
test/e2e/                  # E2E テスト
```

## ライセンス

MIT
