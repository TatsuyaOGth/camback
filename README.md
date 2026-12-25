# camback
Backup your photos. Bring your memories back.

[日本語](#日本語) | [English](#english)

## 日本語

camback は、カメラのメモリーカードの中身を SFTP で NAS に直接バックアップするコマンドラインツールです。マウント済みの共有フォルダ（SMB）や外付けディスクにもバックアップできます。macOS・Windows・Linux で同じように動きます。

- **新しいファイルだけをコピーします。** NAS にすでにある写真は飛ばすので、転送済みの写真をカードに残したままでもかまいません。
- **既存のファイルは決して上書きしません。** 同じ名前で中身の*違う*写真・動画が NAS にある場合は、何もコピーせずに中断します（`--on-conflict` で、そのファイルだけ飛ばすことも、隣に別の名前で保存することもできます）。カメラの管理ファイル（データベースや XML）のように内容が変わっていくファイルは、古いものを残したまま、更新日時（UTC）付きの名前で隣に保存します（例：`MEDIAPRO_20261016-002627Z.XML`）。
- **カメラを EXIF から自動で判定します。** カード上のすべての写真が、設定ファイルに登録した同じ1台のものでなければ中断するので、別の機材の写真が混ざりません（`exif_check = "sample"` にした場合は一部の写真だけを確かめます。[カメラの判定](#カメラの判定)を参照）。
- **先に計画を示してからコピーします。** 何をするかを表示し、確認してから転送します。`--dry-run` を付けると計画の表示だけで終わります。
- **すべてのファイルを検証します**（SHA-256）。検証が済んでから最終的な名前に変えます。

NAS 上の構成はカードと同じです：`<dest>/<カード上のパス>`（例：`/photo/GR3x/DCIM/100RICOH/R0001185.DNG`）。

### 必要なもの

- `PATH` の通った [ExifTool](https://exiftool.org/)
  - macOS：`brew install exiftool`
  - Windows：Windows 用の実行ファイルをダウンロードし、`exiftool(-k).exe` を `exiftool.exe` に名前を変える
- NAS 側で SFTP が有効な SSH サーバー（[共有フォルダや外付けディスク](#共有フォルダsmbや外付けディスクに保存する)だけを使う場合は不要）。Synology DSM の場合は「コントロールパネル → ファイルサービス → FTP → SFTP」で有効にし、ポート番号が設定ファイルと一致しているか確認してください。

### インストール

[Releases](https://github.com/TatsuyaOGth/camback/releases/latest) から、使う PC に合ったファイルをダウンロードして展開し、中の `camback`（Windows は `camback.exe`）を `PATH` の通ったフォルダに置きます。

| OS | ファイル |
| --- | --- |
| macOS（Apple シリコン） | `camback_macos_arm64.tar.gz` |
| macOS（Intel） | `camback_macos_amd64.tar.gz` |
| Windows | `camback_windows_amd64.zip`（ARM 版 Windows は `camback_windows_arm64.zip`） |
| Linux | `camback_linux_amd64.tar.gz`（ARM は `camback_linux_arm64.tar.gz`） |

macOS と Linux では、ターミナルからまとめて実行できます（ファイル名は上の表に合わせて変えてください）。

```sh
curl -fL https://github.com/TatsuyaOGth/camback/releases/latest/download/camback_macos_arm64.tar.gz | tar -xzf - camback
sudo mkdir -p /usr/local/bin && sudo mv camback /usr/local/bin/
camback --version
```

ダウンロードしたファイルが壊れていないかは、同じページの `checksums.txt`（SHA-256）で確かめられます。

Go が入っていれば、ソースからもインストールできます。

```sh
go install github.com/TatsuyaOGth/camback/cmd/camback@latest
```

#### 警告が出たとき

実行ファイルには署名をしていないので、ブラウザでダウンロードした場合は、初回の実行時に OS が警告を出して止めることがあります。上のページから入手したものであることを確かめてから、次の方法で許可してください。

- **macOS**（「開発元を検証できない」「マルウェアが含まれていないことを検証できませんでした」など）：警告を閉じ、「システム設定 → プライバシーとセキュリティ」の「セキュリティ」にある「このまま開く」を押してから、もう一度実行します（このボタンは、実行しようとしてから約1時間だけ表示されます）。ターミナルで `xattr -d com.apple.quarantine <camback の場所>` を実行しても許可できます。
- **Windows**（「Windows によって PC が保護されました」）：「詳細情報 → 実行」を押します。または、PowerShell で `Unblock-File <camback.exe の場所>` を実行します。

### 設定

[config.example.toml](config.example.toml) を `~/.config/camback/config.toml`（Windows は `%AppData%\camback\config.toml`）にコピーして編集します。複数の PC で設定を共有したい場合は、同期フォルダに置いて環境変数 `CAMBACK_CONFIG` でその場所を指定してください。

カメラの `make` / `model` に書く文字列は、カードを挿して次のコマンドで確認できます。

```sh
camback inspect /Volumes/YOUR_CARD
```

NAS 上のファイルとフォルダのパーミッションは、`[remote.<名前>]` の `file_mode` / `dir_mode`（例：`0o644` / `0o755`、`0o` を付けた 8 進数）で指定できます。指定しなければ NAS のサーバー任せです（Synology では `0o666` / `0o777` になることがあります）。指定した場合は、camback が新しく作ったファイルとフォルダだけを変え、すでにあるフォルダはそのままにします。サーバーが指定どおりに設定しない場合は、転送を始める前に中断します。

> **注意（Synology など ACL を使う NAS）：** Windows ACL が有効な共有フォルダでは、パーミッションの変更でファイルの ACL が変わることがあります。使う前に、1 枚だけ転送して File Station などでアクセス権が期待どおりか確認してください。

### 共有フォルダ（SMB）や外付けディスクに保存する

SFTP の代わりに、OS がマウントした共有フォルダや外付けディスクなど、PC から見えるフォルダを宛先にできます。`type = "local"` の remote を作り、`root` にそのフォルダを書きます。

```toml
[remote.share]
type = "local"
root = "/Volumes/photo"      # Windows の例：'\\nas\photo' や 'E:\photo'（\ を含むのでシングルクォートで囲む）

[[camera]]
id = "GR3x"
match = [{ make = "RICOH IMAGING COMPANY, LTD.", model = "RICOH GR IIIx" }]
remote = "share"
dest = "/GR3x"               # root の下のパス。Windows でも / で区切る
```

- 認証は OS に任せます。先に Finder やエクスプローラーで共有フォルダに接続しておいてください。
- `root` がなければ（マウントし忘れなど）、フォルダを作らずに中断します。ただし、Linux の `/mnt/photo` のようにマウントしていなくてもフォルダが残る場所は区別できないので、マウントポイントの中のフォルダを `root` にしてください（例：`/mnt/photo/camera`）。
- 既存のファイルを上書きしないこと、一時ファイル名で書いて検証してから名前を変えることは、SFTP と同じです。
- 検証は、書いたファイルを読み直して行います。NAS 側では計算できないので、共有フォルダではその分の通信が増えます。また、OS がメモリーに残している内容を読むことがあるので、ディスクやネットワークの先で起きた破損までは見つけられない場合があります。
- `file_mode` / `dir_mode` は、Windows や、パーミッションのないファイルシステム（exFAT など）では使えません（転送の前に中断します）。

### 環境を点検する

設定を書いたとき、PC を変えたときは、`camback doctor` でまとめて点検できます。項目ごとに `OK` / `WARN`（警告）/ `FAIL`（問題）と、`fix:` に対処方法を表示します。

```sh
camback doctor               # NAS には何も書き込まない
camback doctor --write-test  # 各カメラの dest にプローブファイルを書いて消す
```

- exiftool が見つかるか、そのバージョン
- 設定ファイルの場所（`--config` / `CAMBACK_CONFIG` / 既定の場所のどれか）と、検証の結果
- remote ごとの接続：名前解決、TCP 接続、ホスト鍵、使われた認証方法（ssh-agent・鍵ファイル・保存したパスワード・入力したパスワード）、SFTP。`type = "local"` の場合は `root` のフォルダがあるか
- カメラごとの `dest`：あるかどうかと、NAS 上の `sha256sum` が SFTP と同じファイルを読んでいるか（`shell_path_map` が正しいか）。`--write-test` を付けない場合は、`dest` にあるファイルを1つダウンロードして照合します
- `--write-test` を付けた場合だけ：`dest` に書き込めるか、`file_mode` / `dir_mode` が反映されるか（`dest` がまだなければ、その上にある既存のフォルダで確かめます）
- remote ごとの `log_dir`（設定した場合）：あるかどうかと、`--write-test` を付けた場合は書き込めるか。まだ送っていないログの件数
- 挿さっているメモリーカード

`run` と同じく、初めて接続する NAS ではホスト鍵を表示し、確認してから `~/.ssh/known_hosts` に追加します。問題（`FAIL`）が1つでもあれば終了コードは `1`、警告だけなら `0` です。

### 使い方

```sh
camback              # カードを検出 → 計画を表示 → 確認 → 転送
camback --dry-run    # 計画を表示するだけ
camback --yes        # 確認せずに転送
camback --source <dir> --camera <id>   # DCIM フォルダや EXIF のない機器向け
camback --jobs 1     # 1ファイルずつ転送する（既定は4ファイルずつ同時に転送）
camback --on-conflict rename   # 衝突したファイルを隣に別の名前で保存する
```

同時に転送するファイルの数は、`--jobs`（1〜8）か設定ファイルの `[defaults] jobs` で変えられます。小さいファイルが多いカードほど速くなりますが、NAS の負荷（同時に動く `sha256sum` の数）も増えます。

同じ名前で中身の違うファイルが NAS にある（衝突する）ときの動作は、`--on-conflict` か設定ファイルの `[defaults] on_conflict` で選べます。

- `abort`（既定）：何も転送せずに中断します。
- `skip`：衝突したファイルだけ転送せず、ほかのファイルを転送します。飛ばしたファイルは最後に一覧を表示します。**カードにしか残っていないので、カードを消す前に確かめてください。**
- `rename`：NAS のファイルはそのまま残し、カードのファイルを更新日時（UTC）付きの名前で隣に保存します（例：`R0001185_20261016-002627Z.DNG`）。その名前も別のファイルで埋まっていれば中断します。

カメラがファイル番号を使い直したとき（カードのフォーマットや番号のリセットのあと）によく衝突します。この場合はどちらも別の写真なので、`rename` を使えば両方残せます。一度この名前で保存したファイルは、次からはどの設定でも保存済みとして飛ばします。

終了コード：`0` 成功（`skip` で飛ばしたファイルがあっても）、`1` エラー、`2` 衝突（転送の前に見つかった場合は何も転送していません。転送中に NAS 側にファイルが現れた場合は、それまでのファイルは転送済みです）、`3` キャンセル。

Ctrl-C を1回押すと、処理の切れ目で安全に止まります（転送中の一時ファイルは削除します）。もう1回押すと即座に終了します。

### カメラの判定

カメラは、カード上の写真・動画の EXIF（Make / Model）から判定します。読んだ結果は PC にキャッシュするので、2回目からはカードに新しく増えたファイルの EXIF だけを読みます。

- キャッシュの保存先：`~/Library/Caches/camback`（macOS）、`%LocalAppData%\camback`（Windows）、`~/.cache/camback`（Linux）。カード（ボリューム名）ごとに1ファイルで、いつ消してもかまいません（次の実行で作り直します）。
- キャッシュするのは Make / Model を読めたファイルだけです。サイズか更新日時が変わったファイルは読み直します。
- キャッシュを使わない（読みも書きもしない）場合は、`--no-exif-cache` を付けるか、設定ファイルの `[defaults]` に `exif_cache = false` と書きます。

カードを挿した直後は、ファイルが多いと EXIF の読み込みに時間がかかります（1000 ファイル以上で十数秒）。`--exif-check sample` か設定ファイルの `[defaults] exif_check = "sample"` にすると、フォルダごとに拡張子別の先頭と末尾のファイルだけを確かめます（キャッシュにあるファイルはすべて使います）。

> **注意：** `sample` では、フォルダの途中に別のカメラの写真が混ざっていても気づかずに転送します。1枚のカードを複数のカメラで使い回さない場合にだけ使ってください。既定は `all`（すべてのファイルを確かめる）です。

### ログ

ログ（JSON Lines 形式、実行1回につき1ファイル）の保存先：`~/Library/Logs/camback`（macOS）、`%LocalAppData%\camback\logs`（Windows）、`~/.local/state/camback`（Linux）。

複数の PC で使う場合は、`[remote.<名前>]` に `log_dir` を書くと、ログを NAS にも保存します。どの PC の実行でも同じ場所に集まります。

```toml
[remote.nas]
# ...
log_dir = "/home/camback/logs"
```

- 保存先は `<log_dir>/<年>/camback-<日時>-<PC 名>-<乱数>.jsonl` です（例：`/home/camback/logs/2026/camback-20261130-153012-MacBook-Air-a1b2c3.jsonl`）。ログの最初の記録（`"msg":"start"`）にも PC 名（`hostname`）、OS、camback のバージョンが入ります。
- 実行の最後に、転送と同じ接続でアップロードします。失敗・中断した実行のログも送ります。写真と同じく一時ファイル名で書いてから名前を変えるので、途中までのログが正式な名前で残ることはありません。
- `file_mode` / `dir_mode` を設定していれば、ログとそのフォルダにも使います。
- NAS に保存できなくても実行は失敗にせず、警告を表示します。ログは PC には必ず残ります。
- 保存できなかったログは、次に同じ remote へ接続した実行の最後（転送するものがないときも）にまとめて送ります。かける時間は合計 30 秒までで、残りはその次に回します。`--dry-run` では送りません。`log_dir` を変えた場合は新しい場所に送ります。送っていないログの件数は `camback doctor` で確認できます。

### SSH のパスワード入力をなくす

camback は ssh-agent → `~/.ssh/id_ed25519` / `id_ecdsa` / `id_rsa` → パスワード（`camback login` で保存したもの。なければ入力。入力は1回の実行につき1回だけ）の順で認証を試します。パスフレーズ付きの鍵は、NAS がその鍵を受け付ける場合にだけパスフレーズを聞きます（空のまま Enter で、その鍵を飛ばします）。

入力をなくす方法は、鍵の設定（推奨）とパスワードの保存の2つです。鍵の設定方法：

```sh
ssh-keygen -t ed25519
ssh-copy-id -p 22 me@nas.local     # または ~/.ssh/id_ed25519.pub を NAS の ~/.ssh/authorized_keys に追記
```

Synology では、権限が厳しく設定されていないと鍵によるログインが無視されます。

```sh
chmod 755 ~ && chmod 700 ~/.ssh && chmod 600 ~/.ssh/authorized_keys
```

鍵を設定できない場合は、パスワードを OS の資格情報ストア（macOS のキーチェーン、Windows の資格情報マネージャー、Linux の Secret Service）に保存できます。

```sh
camback login nas     # [remote.nas] のパスワードを聞き、NAS にログインできることを確かめてから保存する
camback logout nas    # 保存したパスワードを削除する
```

- SFTP の remote が1つだけなら、名前（`nas`）は省略できます。
- `login` を実行したときだけ保存します。`camback` の実行中に入力したパスワードは保存しません。設定ファイルやログにも書きません。
- 保存したパスワードを NAS が受け付けなければ、入力を求めます。NAS のパスワードを変えたら、もう一度 `camback login` を実行してください（上書きします）。
- `user@host:port` ごとに保存します。設定ファイルでこれらを変えるときは、先に `camback logout` を実行してください（変えたあとは、OS の資格情報の管理画面で `camback` の項目を削除します）。
- 保存したパスワードは、その PC に同じユーザーでログインして動くほかのプログラムからも読める場合があります。
- Linux では、GNOME Keyring や KWallet などの Secret Service が必要です。

初めて接続するときは NAS のホスト鍵のフィンガープリントを表示し、確認してから `~/.ssh/known_hosts` に追加します。ホスト鍵が変わっていた場合は、必ず中断します。`known_hosts` に camback が読めない行（対応していない鍵の種類など）があれば、その行を無視して警告を表示します（`@revoked` の行だけは、読めなければ中断します）。

### 開発

```sh
go test ./...                    # 単体テスト（exiftool がなければ一部をスキップ）
go test -count=1 -tags e2e ./e2e/...   # Docker の OpenSSH サーバーを相手にした E2E テスト（Linux のみ、Docker と exiftool が必要）
```

全 OS 向けの実行ファイルは `./scripts/build.sh [出力先]` でまとめて作れます。

`v` で始まるタグを push すると、GitHub Actions が [GoReleaser](https://goreleaser.com/) で全 OS 分をビルドし、GitHub Releases に公開します。

```sh
git tag -a v0.3.0 -m v0.3.0 && git push origin v0.3.0
goreleaser release --snapshot --clean   # 公開せずに、同じものを dist/ に作る
```

### ライセンス

MIT

---

## English

camback copies everything on a camera's memory card straight to a NAS over
SFTP, or to a mounted shared folder (SMB) or an external disk. It works the
same on macOS, Windows and Linux.

- **Only new files are copied.** Photos already on the NAS are skipped, so you
  can leave old shots on the card.
- **Nothing is ever overwritten.** If a *different* photo or video with the
  same name is already on the NAS, camback stops before copying anything
  (or, with `--on-conflict`, skips it or saves it next to the other one).
  Other files that change over time (camera databases, XML) are saved next to
  the old copy with their modification time in UTC, e.g.
  `MEDIAPRO_20261016-002627Z.XML`.
- **The camera is detected from EXIF.** Every photo on the card must belong to
  the same configured camera, so shots from different bodies never get mixed
  (with `exif_check = "sample"`, only some photos are checked; see
  [Camera detection](#camera-detection)).
- **Plan first, then copy.** camback shows what it will do and asks before
  transferring. `--dry-run` stops after the plan.
- **Every file is verified** (SHA-256) before it gets its final name.

The NAS layout mirrors the card: `<dest>/<path on the card>`, for example
`/photo/GR3x/DCIM/100RICOH/R0001185.DNG`.

### Requirements

- [ExifTool](https://exiftool.org/) on your `PATH`
  - macOS: `brew install exiftool`
  - Windows: download the Windows executable and rename `exiftool(-k).exe`
    to `exiftool.exe`
- An SSH server with the SFTP subsystem enabled on the NAS (not needed if you
  only use [shared folders or external disks](#save-to-a-shared-folder-smb-or-an-external-disk)). On Synology DSM:
  *Control Panel → File Services → FTP → SFTP*. Check that its port matches
  the one in your config.

### Install

Download the file for your PC from
[Releases](https://github.com/TatsuyaOGth/camback/releases/latest), extract
it, and put `camback` (`camback.exe` on Windows) in a folder on your `PATH`.

| OS | File |
| --- | --- |
| macOS (Apple silicon) | `camback_macos_arm64.tar.gz` |
| macOS (Intel) | `camback_macos_amd64.tar.gz` |
| Windows | `camback_windows_amd64.zip` (Windows on Arm: `camback_windows_arm64.zip`) |
| Linux | `camback_linux_amd64.tar.gz` (Arm: `camback_linux_arm64.tar.gz`) |

On macOS and Linux you can do it all in a terminal (change the file name to
the one in the table):

```sh
curl -fL https://github.com/TatsuyaOGth/camback/releases/latest/download/camback_macos_arm64.tar.gz | tar -xzf - camback
sudo mkdir -p /usr/local/bin && sudo mv camback /usr/local/bin/
camback --version
```

To check a download, compare it with `checksums.txt` (SHA-256) on the same
page.

With Go installed, you can also install from source:

```sh
go install github.com/TatsuyaOGth/camback/cmd/camback@latest
```

#### If your OS blocks camback

The binaries are not signed, so your OS may stop one downloaded with a
browser the first time you run it. Make sure it came from the page above,
then allow it:

- **macOS** (the developer cannot be verified, or Apple could not verify it
  is free of malware): close the warning, click *Open Anyway* under
  *System Settings → Privacy & Security → Security*, and run camback again.
  The button is only there for about an hour after you tried to run it.
  Running `xattr -d com.apple.quarantine <path to camback>` in a terminal
  also allows it.
- **Windows** ("Windows protected your PC"): click *More info → Run anyway*,
  or run `Unblock-File <path to camback.exe>` in PowerShell.

### Configure

Copy [config.example.toml](config.example.toml) to
`~/.config/camback/config.toml` (Windows: `%AppData%\camback\config.toml`)
and edit it. To share one config between PCs, put it in a synced folder and
point `CAMBACK_CONFIG` at it.

To find the `make` / `model` strings of a camera, insert its card and run:

```sh
camback inspect /Volumes/YOUR_CARD
```

Set `file_mode` / `dir_mode` under `[remote.<name>]` (in octal, e.g. `0o644`
/ `0o755`) to choose the permissions of what camback creates on the NAS.
Without them the server decides (Synology may use `0o666` / `0o777`). Only
the files and directories camback creates get them; existing directories
are left alone. If the server does not apply them, camback stops before
transferring anything.

> **Note (Synology and other NASes with ACLs):** on a shared folder with
> Windows ACLs, changing permissions can change a file's ACL. Transfer a
> single photo first and check its access rights, e.g. in File Station.

### Save to a shared folder (SMB) or an external disk

Instead of SFTP, the destination can be any folder this PC sees: a shared
folder the OS has mounted, an external disk and so on. Make a remote with
`type = "local"` and set `root` to the folder:

```toml
[remote.share]
type = "local"
root = "/Volumes/photo"      # on Windows, e.g. '\\nas\photo' or 'E:\photo' (single quotes, because of the \)

[[camera]]
id = "GR3x"
match = [{ make = "RICOH IMAGING COMPANY, LTD.", model = "RICOH GR IIIx" }]
remote = "share"
dest = "/GR3x"               # below root; always with /, on Windows too
```

- The OS handles the login. Connect to the shared folder in Finder or
  Explorer first.
- If `root` does not exist (say, the share is not mounted), camback stops and
  does not create it. It cannot tell when the mount point stays there without
  the share, like `/mnt/photo` on Linux: use a folder inside the share as
  `root` (e.g. `/mnt/photo/camera`).
- As with SFTP, existing files are never replaced, and files are written
  under a temporary name and verified before they get their final one.
- Files are verified by reading them back. The NAS cannot hash them itself,
  so on a shared folder this adds network traffic. The OS may answer from its
  memory, so damage on the disk or beyond the network can go unnoticed.
- `file_mode` / `dir_mode` do not work on Windows or on file systems without
  permissions (such as exFAT); camback stops before transferring.

### Check your setup

After writing the config, or on a new PC, `camback doctor` checks
everything at once. Each item is `OK`, `WARN` or `FAIL`, with what to do
about it after `fix:`.

```sh
camback doctor               # writes nothing to the NAS
camback doctor --write-test  # writes and removes a probe file in each camera's dest
```

- exiftool, and its version
- which config file is used (from `--config`, `CAMBACK_CONFIG` or the
  default location) and whether it is valid
- the connection to each remote: name lookup, TCP connection, host key, how
  the login worked (ssh-agent, key file, saved or typed password), SFTP; for
  `type = "local"`, whether the `root` folder exists
- each camera's `dest`: whether it exists, and whether `sha256sum` on the NAS
  reads the same file as SFTP (that `shell_path_map` is right). Without
  `--write-test` this downloads one file already in `dest` to compare.
- with `--write-test` only: whether camback can write in `dest`, and whether
  `file_mode` / `dir_mode` are applied (in the nearest existing folder above
  `dest` if `dest` does not exist yet)
- each remote's `log_dir`, if set: whether it exists, and with
  `--write-test`, whether camback can write there; and how many logs are
  still waiting to be sent
- the memory cards that are inserted

As with `run`, an unknown NAS shows its host key and is added to
`~/.ssh/known_hosts` once you trust it. The exit code is `1` if anything
`FAIL`s, `0` if there are only warnings.

### Use

```sh
camback              # detect the card, show the plan, confirm, transfer
camback --dry-run    # show the plan only
camback --yes        # transfer without asking
camback --source <dir> --camera <id>   # for devices without a DCIM folder or EXIF
camback --jobs 1     # one file at a time (by default, 4 files at a time)
camback --on-conflict rename   # save conflicting files next to the other one
```

Set how many files are transferred at the same time with `--jobs` (1-8) or
`jobs` under `[defaults]` in the config. More is faster for cards with many
small files, but runs more `sha256sum` processes on the NAS at once.

Choose what happens when a different file with the same name is already on
the NAS (a conflict) with `--on-conflict` or `on_conflict` under
`[defaults]` in the config:

- `abort` (default): stop without transferring anything.
- `skip`: transfer everything else and list the conflicting files at the
  end. **They are only on the card, so check them before erasing it.**
- `rename`: keep the file on the NAS and save the one from the card next to
  it with its modification time in UTC, e.g. `R0001185_20261016-002627Z.DNG`.
  If that name is taken by yet another file, camback stops.

Conflicts usually mean the camera reused its file numbers (after formatting
the card or resetting the numbering): both are different photos, and
`rename` keeps both. A file once saved under its timestamped name is skipped
as already saved from then on, whatever `on_conflict` says.

Exit codes: `0` success (even if `skip` left files out), `1` error,
`2` conflict (nothing transferred when found before transferring; files
transferred until then when one appeared on the NAS during the transfer),
`3` cancelled.

Press Ctrl-C once to stop safely at the next step (a partially written file is
removed); press it again to quit immediately.

### Camera detection

The camera is found from the EXIF Make/Model of the photos and videos on the
card. What camback reads is cached on the PC, so from the second run on it
reads only the files that are new on the card.

- The cache is in `~/Library/Caches/camback` (macOS),
  `%LocalAppData%\camback` (Windows) or `~/.cache/camback` (Linux), one file
  per card (volume label). You can delete it at any time; the next run
  rebuilds it.
- Only files whose Make/Model could be read are cached. A file whose size or
  modification time changed is read again.
- To run without the cache (nothing read from or written to it), pass
  `--no-exif-cache` or set `exif_cache = false` under `[defaults]`.

Right after inserting a card with many files, reading their EXIF takes time
(over ten seconds for more than 1000 files). With `--exif-check sample` or
`exif_check = "sample"` under `[defaults]`, camback checks only the first and
the last file of each extension in each folder (and still uses everything in
the cache).

> **Note:** with `sample`, another camera's photos in the middle of a folder
> go unnoticed and are transferred. Use it only if you never share a card
> between cameras. The default is `all` (every file is checked).

### Logs

Logs (JSON Lines, one file per run) are written to `~/Library/Logs/camback`
(macOS), `%LocalAppData%\camback\logs` (Windows) or `~/.local/state/camback`
(Linux).

If you use camback on several PCs, set `log_dir` under `[remote.<name>]` to
save the logs on the NAS too, so the runs of every PC are in one place:

```toml
[remote.nas]
# ...
log_dir = "/home/camback/logs"
```

- Each log is saved as `<log_dir>/<year>/camback-<time>-<PC name>-<id>.jsonl`,
  e.g. `/home/camback/logs/2026/camback-20261130-153012-MacBook-Air-a1b2c3.jsonl`.
  The first record (`"msg":"start"`) also has the PC name (`hostname`), the
  OS and the camback version.
- It is uploaded at the end of the run over the same connection, also when
  the run failed or was interrupted. Like photos, it is written under a
  temporary name and then renamed, so a partial log never gets the final name.
- `file_mode` / `dir_mode`, if set, apply to the log and its folders.
- If the log cannot be saved on the NAS, the run does not fail; camback
  warns, and the log is always kept on the PC.
- Logs that could not be saved are sent at the end of the next run that
  connects to the same remote, even if it has nothing to transfer. This takes
  30 seconds at most; the rest waits for the run after. `--dry-run` sends
  nothing. If `log_dir` changed, they go to the new place. `camback doctor`
  shows how many are waiting.

### SSH without typing a password

camback tries ssh-agent, then `~/.ssh/id_ed25519` / `id_ecdsa` / `id_rsa`,
then the password: the one saved with `camback login`, or else it asks, once
per run. The passphrase of an encrypted key is asked only when the NAS accepts
that key (press Enter on an empty prompt to skip it).

To stop typing it, set up a key (recommended) or save the password. To set up
a key:

```sh
ssh-keygen -t ed25519
ssh-copy-id -p 22 me@nas.local     # or append ~/.ssh/id_ed25519.pub to ~/.ssh/authorized_keys on the NAS
```

On Synology, key login is ignored unless the permissions are strict:

```sh
chmod 755 ~ && chmod 700 ~/.ssh && chmod 600 ~/.ssh/authorized_keys
```

If you cannot use a key, save the password in the OS's credential store (the
macOS Keychain, the Windows Credential Manager or the Linux Secret Service):

```sh
camback login nas     # asks for the password of [remote.nas], checks that it logs in, and saves it
camback logout nas    # removes the saved password
```

- The name (`nas`) can be left out when there is only one SFTP remote.
- Only `login` saves a password. One typed during a run is not saved, and it
  is never written to the config or the logs.
- If the NAS does not accept the saved password, camback asks for it. After
  changing the password on the NAS, run `camback login` again to replace it.
- It is saved per `user@host:port`. Run `camback logout` before changing any
  of these in the config (afterwards, delete the `camback` entry in the OS's
  own credential settings).
- Other programs running as you on that PC may be able to read it.
- On Linux this needs a Secret Service, such as GNOME Keyring or KWallet.

The first connection shows the NAS host key fingerprint and asks before
adding it to `~/.ssh/known_hosts`. A changed host key always aborts.
Lines of `known_hosts` that camback cannot parse (such as unsupported key
types) are ignored with a warning, except `@revoked` lines, which abort.

### Development

```sh
go test ./...                    # unit tests (some are skipped without exiftool)
go test -count=1 -tags e2e ./e2e/...   # end-to-end tests against OpenSSH in Docker (Linux only; needs Docker and exiftool)
```

`./scripts/build.sh [output-dir]` builds binaries for every OS.

Pushing a tag that starts with `v` makes GitHub Actions build every OS with
[GoReleaser](https://goreleaser.com/) and publish them to GitHub Releases:

```sh
git tag -a v0.3.0 -m v0.3.0 && git push origin v0.3.0
goreleaser release --snapshot --clean   # build the same files into dist/ without publishing
```

### License

MIT
