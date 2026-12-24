# icloud-cli

Go 標準ライブラリのみ（**完全ゼロ依存**）で実装した Apple iCloud 用 CLI クライアントです。
人間による対話利用、cron / systemd timer での無人運用、AI エージェントからの利用を想定しています。

[English README](README.md)

> [!IMPORTANT]
> **非公式プロジェクトです。** icloud-cli は Apple Inc. とは無関係で、Apple による承認やサポートも受けていません。
> icloud.com が使っている非公開の Web API を使います。Apple がいつでも仕様を変えられるため、予告なく動かなくなることがあります。
> また、普段と違うサインインとして追加の確認やアカウントの一時ロックを招くことがあります。自己責任で使ってください。
> iCloud、Apple ID、Find My（探す）は Apple Inc. の商標です。

## 主な特徴

- **完全ゼロ依存**: `go.mod` に外部 `require` を一切持たず、`go.sum` も存在しません（`make deps-check` で強制）。Apple SRP-6a（`NG_2048` / SHA-256 / `s2k`・`s2k_fo`）も Go 標準の `crypto/pbkdf2` と `math/big` で実装しています。
- **信頼トークンの先行更新（`icloud auth renew`）**:
  - 30 日で自動延長されない `DES…` Cookie（`idmsa.apple.com`）と 90 日の `X-APPLE-WEBAUTH-HSA-TRUST` Cookie（`icloud.com`）の**早い方**を `trust_deadline` として監視します。
  - 残りが `--within`（デフォルト `14d`）を切ったら `/2sv/trust` + `/accountLogin` で信頼セッションを更新します。
  - Apple は HSA-TRUST しか延ばさないことがあります。期限が延びないとき（`trust_not_extended`）と `DES…` がないとき（`signin_trust_missing`）は終了コード `4` を返すので、`icloud auth login --force`（2FA あり）を実行してください。
  - 非対話実行時に 2FA コードを勝手に自動送信しません。Apple の 5xx や一時ネットワーク障害で保存済みセッションを破棄せず、期限前拒否（`session_revoked_before_expiry`）も判別します。
- **慎重な保存設計**:
  - セッションと Cookie のファイル（`$XDG_STATE_HOME/icloud-cli/`）は、長期間有効な信頼トークンを含む平文の JSON です。パスワードと同じように扱ってください。
  - Linux / macOS では `0700` ディレクトリに `0600` で作成し、権限が緩いパスワードファイルは読み込みを拒否します。Windows ではユーザプロファイルのアクセス権（ACL）を引き継ぎ、追加の権限チェックはしません。
  - 排他ロック（`flock` / `LockFileEx`）と、一時ファイル → `fsync` → `rename` の原子的書き込み。
  - CLI 自体はパスワードをディスクに保存しません。
- **対応コマンド**:
  - `auth`（`login`, `2fa`, `status`, `renew`, `logout`）
  - `devices`（Find My: `list`, `get`, `locate`, `play-sound`, `display-message`, `lost-mode`）
  - `account`（`devices`, `storage`, `plan`, `family`）
  - `drive`（`ls`, `get`, `upload`, `mkdir`, `rename`, `mv`, `trash`, `trash-ls`, `recover`, `delete-forever`）
  - `calendar`（`list`, `add-calendar`, `remove-calendar`, `events`, `get-event`, `add-event`, `delete-event`）
  - `contacts`（`list`, `search`, `me`）
  - `reminders`（CloudKit 経由の `lists`, `list`, `add`, `complete`, `delete`）
  - `notes`（CloudKit 経由の `folders`, `list`, `get` ※gzip+protobuf 本文展開対応）
  - `photos`（CloudKit 経由の `count`, `albums`, `list` ※スマートアルバム／アルバム絞り込み・CPLAsset メタデータ・ページング対応, `download`）
  - `hidemyemail`（`list`, `generate`, `deactivate`, `reactivate`, `delete`）
  - `invites`（CloudKit 経由の `list`）
  - `mail`（読み取り専用: `folders`, `list`, `get`。@icloud.com のアドレスが必要。`get` は既読にしません）
  - `mcp`（Claude Desktop などの MCP クライアント向け stdio MCP サーバ。`--allow-write` を付けない限り読み取り専用。事前ログイン方式と `--auth-web` のローカル一時 Web 認証フォームの両方に対応）
  - `config`, `doctor`, `schema`, `completion`, `version`

## インストール

- **ビルド済みバイナリ**：[Releases](https://github.com/s8a-uk/icloud-cli/releases) から Linux（x64・arm64）・macOS（Intel・Apple シリコン）・Windows（x64・arm64）向けのアーカイブを取得し、`SHA256SUMS` で照合してください。
- **Claude Desktop の拡張機能（macOS・Windows）**：[MCP サーバ](#mcp-サーバ) を参照してください。
- **Go で入れる**（`go.mod` のバージョンが必要）：`go install github.com/s8a-uk/icloud-cli/cmd/icloud@latest`
- **ソースからビルド**：`make build` で dev コンテナ内に `bin/icloud` を作ります（Docker と make が必要）。

## クイックスタート

```bash
# ログイン（SRP-6a）
./bin/icloud auth login --account you@example.com

# 2FA が求められた場合
./bin/icloud auth 2fa --account you@example.com --code 123456

# Cookie・信頼トークンの期限確認（オフライン）
./bin/icloud auth status --account you@example.com

# 無人での定期更新（cron / systemd timer から毎時〜毎日実行）
./bin/icloud auth renew --account you@example.com --within 14d

# 強制再ログイン（DES… と trust_token を捨てて 2FA を通し直す）
./bin/icloud auth login --force --account you@example.com

# iCloud のサービスを使う
./bin/icloud devices list --account you@example.com
./bin/icloud account storage --account you@example.com
./bin/icloud drive ls --account you@example.com
```

## 出力と終了コード

- `stdout` にはデータだけを出します（TTY では `table`、それ以外では `json`。ほかに `ndjson` と `--fields`）。
- `stderr` には構造化された JSON エラー（`{"error":{"code","message","http_status","retryable",...}}`）を出します。
- 終了コード：`0` 成功、`1` 内部エラー、`2` 使い方の誤り、`3` 見つからない、`4` 認証・2FA、`5` 拒否、`6` レート制限、`7` ネットワーク、`8` サーバエラー、`9` 整合性・権限、`130` 中断。

## パスワードと環境変数

パスワードは `--password-file`、`ICLOUD_PASSWORD_FILE`、`--password-stdin`、`ICLOUD_PASSWORD`、対話プロンプトの順に探します。

| 変数 | 用途 |
| --- | --- |
| `ICLOUD_ACCOUNT` | 既定の Apple ID（`--account` が優先） |
| `ICLOUD_PASSWORD_FILE` | パスワードファイルのパス（Linux / macOS では `0600` 必須） |
| `ICLOUD_PASSWORD` | 平文のパスワード。非推奨です。環境変数はプロセス一覧・クラッシュレポート・CI のログから漏れることがあります。パスワードファイルか `--password-stdin` を使ってください。 |
| `XDG_CONFIG_HOME` / `XDG_STATE_HOME` | `config.json` とセッションファイルの置き場所 |

秘密でない既定値は `config.json` に保存します。`icloud config show` と `icloud config set --default-account you@example.com --timeout-seconds 60` を参照してください。

## MCP サーバ

`icloud mcp` は stdio で iCloud のツールを提供します。**既定では読み取り専用のツールだけ**を公開します。データを変更するツール（Drive、カレンダー、リマインダー、Find My のサウンド再生）は、`--allow-write` を付けて起動したときだけ使えます。

ツールの結果には、他人が書いた文章（共有されたメモ、カレンダーの招待）が含まれることがあります。AI クライアントがそこに仕込まれた指示に従ってしまうおそれがあるので、`--allow-write` はツール呼び出しのたびに確認を求めるクライアントでだけ有効にしてください。

### Claude Desktop の拡張機能（macOS・Windows）

1. [Releases](https://github.com/s8a-uk/icloud-cli/releases) から、使っているコンピュータに合う `icloud-mcp_<バージョン>_<OS>_<CPU>.mcpb` をダウンロードします。`darwin_arm64`（Apple シリコンの Mac）、`darwin_amd64`（Intel の Mac）、`windows_amd64`（ほとんどの Windows PC）、`windows_arm64`（Arm 版 Windows）のいずれかです。
2. ファイルを開く（または Claude Desktop の「設定」→「拡張機能」にドラッグする）と、Apple ID の入力を求められます。
3. Claude に iCloud へのサインインを頼むと、一時ページのリンクが表示されます。リンクが `http://127.0.0.1:` で始まることを確かめてから開き、パスワードと 2FA コードはそのページで入力してください。チャットには流れません。

拡張機能は読み取り専用です。書き込み系のツールを使う場合は、次の手動設定で `--allow-write` を付けてください。

### 手動での設定

`claude_desktop_config.json`（ほかの MCP クライアントでも `command` と `args` は同じです）：

```json
{
  "mcpServers": {
    "icloud": {
      "command": "/path/to/icloud",
      "args": ["mcp", "--account", "you@example.com", "--auth-web"]
    }
  }
}
```

Windows では `icloud.exe` を絶対パスで指定し、バックスラッシュは 2 つ重ねて書きます。例：
`"command": "C:\\Users\\you\\bin\\icloud.exe"`。相対パスは使わないでください。Claude Desktop は
`C:\Windows\System32` のような固定の作業ディレクトリでサーバを起動することがあります。

先に `icloud auth login` でログインしておくか、`--auth-web` を付けたまま `127.0.0.1` の一時ページからサインインしてください。

## 開発・検証

```bash
make check   # gofmt チェック, go vet, staticcheck, go test -race, deps-check
make smoke   # ビルドと version/schema スモークテスト
make dist    # linux・darwin・windows（amd64・arm64）のリリース用アーカイブ、.mcpb（macOS・Windows）、SHA256SUMS
```

## 制限事項

- 高度なデータ保護（ADP）有効アカウント、および FIDO セキュリティキー必須アカウントは Apple 側仕様により非対応です。
- `--timeout`（既定 `30s`）は API 呼び出しごとの制限時間です。`drive get`、`drive upload`、`photos download` では応答を待つ時間だけに効くので、大きなファイルでも途中で打ち切られません。転送が止まったときは Ctrl-C で中断してください。

## セキュリティ

脆弱性の報告方法は [SECURITY.md](SECURITY.md) を参照してください。

## 謝辞

このツールのプロトコルに関する知見（エンドポイント、リクエストの形、SRP サインインの流れ）は [pyicloud](https://github.com/timlaing/pyicloud)（MIT License）に基づいています。icloud-cli は、pyicloud と同等の機能を目指して Go で独自に実装したものです。

## ライセンス

[MIT](LICENSE)
