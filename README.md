# mdpub

画像付きMarkdownを書いて、静的HTMLとして公開するための1人用ツールです。

- ブラウザ上のGitHub風エディタ（Write / Preview、画像のペースト・ドラッグ＆ドロップ・ファイル選択、Ctrl+S）
- 公開すると `/<slug>/index.html`、一覧ページ、Atomフィードを静的に生成
- 非公開ページ（一覧・フィードに出さない。記事ごとに閲覧パスワードも設定可）
- GFM・脚注・コードハイライト（chroma）・Mermaid・KaTeX（すべて同梱、CDN不使用）
- Go単一バイナリ + SQLite（`modernc.org/sqlite`、CGO不要）。Docker / Traefik 配下での運用を想定

## クイックスタート（Docker Compose）

1. パスワードのハッシュを作る（入力はエコーされません）

   ```sh
   docker build -t mdpub:latest .
   docker run --rm -it mdpub:latest hash-password
   ```

2. `docker-compose.yml` と同じ場所に `.env` を作る。ハッシュは `$` を含むので**シングルクォートで囲む**

   ```sh
   MDPUB_ADMIN_PASSWORD_HASH='$argon2id$v=19$m=65536,t=3,p=4$....$....'
   ```

3. `docker-compose.yml` のホスト名（`BASE_URL` と Traefik の `Host()`）、ネットワーク名、certresolver を環境に合わせて書き換え、起動する

   ```sh
   docker compose up -d --build
   ```

4. `https://<host>/_admin/` からログインする

## 環境変数

| 変数 | 既定値 | 内容 |
|---|---|---|
| `BASE_URL` | （必須） | 公開URLの起点（例: `https://p.example.com`）。パスは付けられません。絶対URL（canonical、OGP、フィード）はすべてここから組み立てます |
| `LISTEN_ADDR` | `:8080` | 待ち受けアドレス |
| `DATA_DIR` | `/data` | データの保存先 |
| `ADMIN_USER` / `ADMIN_PASSWORD_HASH` | （必須） | 認証情報。ハッシュは `mdpub hash-password` で作成（argon2id） |
| `SITE_TITLE` | `mdpub` | 一覧ページ・フィードのタイトル |
| `MAX_UPLOAD_MB` | `20` | アップロード画像のサイズ上限 |
| `IMAGE_MAX_EDGE` | `2000` | JPEG/PNG を縮小するときの長辺の上限（px） |
| `ALLOW_RAW_HTML` | `false` | Markdown中の生HTMLを許可するか |
| `TRUSTED_PROXIES` | 空 | X-Forwarded-For を信用するプロキシのCIDR（カンマ区切り）。ログイン失敗のレート制限に使うIPの判定に使います |
| `TZ` | `UTC` | 日付表示のタイムゾーン（例: `Asia/Tokyo`）。tzdataはバイナリに同梱 |

必須の値が欠けている・不正な場合は起動時にエラーで終了します。`BASE_URL`・`SITE_TITLE`・`ALLOW_RAW_HTML` を変えると、次回起動時に全ページを自動で再生成します。

## CLI

```sh
mdpub [serve]          # サーバー起動（既定）
mdpub rebuild          # 全ページを再生成
mdpub hash-password    # 標準入力からパスワードを読み、argon2idハッシュを出力
mdpub backup <file|->  # DBの一貫したコピーを作成（VACUUM INTO）。"-" で標準出力へ
mdpub healthcheck      # /_health を確認（Docker HEALTHCHECK用）
mdpub version
```

コンテナでは `docker compose exec mdpub mdpub rebuild` のように実行できます。

## URL

| URL | 内容 |
|---|---|
| `/` | 記事一覧（`/data/public/index.html`） |
| `/<slug>/` | 記事（`/data/public/<slug>/index.html`）。`/<slug>` は `/<slug>/` に301。パスワード付きの非公開記事はファイルを書き出さず、mdpubがパスワード確認後に配信します |
| `/feed.xml` | Atomフィード（最新20件） |
| `/_media/<sha256>.<ext>` | アップロード画像（immutableでキャッシュ） |
| `/_assets/...` | CSS/JS（ハイライト・Mermaid・KaTeX・QRコード）。バイナリに埋め込み |
| `/_admin/...` | 管理画面（要ログイン） |
| `/_health` | ヘルスチェック |

slugを変更すると、旧slugから新slugへ301でリダイレクトします（何度変更しても最新のslugへ直接飛びます）。旧slugを別の記事で使うと、そのリダイレクトは消えます。

## バックアップ

バックアップ対象は `/data` の中身すべて（`mdpub.db` と `public/`）です。`public/` のHTMLはDBから再生成できますが、`public/_media/` の画像はここにしかありません。

### 1. DB（稼働中のまま取れます）

```sh
# 方法A: mdpub 自身で VACUUM INTO して標準出力へ（distrolessイメージでも使えます）
docker compose exec -T mdpub mdpub backup - > mdpub-$(date +%Y%m%d).db

# 方法B: sqlite3 の .backup（ボリュームを別コンテナでマウント）
docker run --rm -v mdpub_mdpub-data:/data -v "$PWD":/backup alpine \
  sh -c 'apk add -q sqlite && sqlite3 /data/mdpub.db ".backup /backup/mdpub-$(date +%Y%m%d).db"'
```

WALモードなので、稼働中に `mdpub.db` ファイルを単純コピーするのは避けてください（`-wal` の内容が含まれず、不整合になることがあります）。

### 2. 公開ファイル（画像を含む）

```sh
docker run --rm -v mdpub_mdpub-data:/data:ro -v "$PWD":/backup alpine \
  tar czf /backup/mdpub-public-$(date +%Y%m%d).tar.gz -C /data public
```

ボリューム名（`mdpub_mdpub-data`）は `docker volume ls` で確認してください。

### リストア

```sh
docker compose stop mdpub
docker run --rm -v mdpub_mdpub-data:/data -v "$PWD":/backup alpine sh -c '
  rm -f /data/mdpub.db-wal /data/mdpub.db-shm &&
  cp /backup/mdpub-YYYYMMDD.db /data/mdpub.db &&
  tar xzf /backup/mdpub-public-YYYYMMDD.tar.gz -C /data &&
  chown -R 65532:65532 /data'
docker compose start mdpub
docker compose exec mdpub mdpub rebuild
```

## 仕様の詳細と設計上の判断

- **画像の形式**: JPEG/PNG は元の形式のまま再エンコードします（JPEGは品質90）。Goの標準・準標準ライブラリにWebPエンコーダーがないため、WebPへの変換はしていません。WebP は RIFF チャンクの `EXIF` / `XMP ` を取り除き、VP8X のフラグも合わせて落とします。GIF は無加工です。1億ピクセルを超える画像は拒否します（展開爆弾対策）。ICCプロファイルなどのメタデータも再エンコードで失われます。
- **アップロード中の表記**: GitHubと同じく `![Uploading image.png…]()` を挿入し、完了後に `![image](/_media/<sha256>.<ext>)` に置き換えます。拡張子は実際の形式（`jpg` / `png` / `gif` / `webp`）です。
- **見出しID**: GitHub方式（小文字化・記号除去・空白→`-`・重複は `-1`, `-2`）で、日本語などの文字はそのまま残します（例: `## 設定（環境変数）` → `#設定環境変数`）。
- **数式**: `$...$`（インライン）と `$$...$$`（ブロック）を `<span class="math math-inline">` / `<div class="math math-display">` に素通しし、KaTeXで描画します。JSが無効でもTeXのソースが読めます。通貨の `$` が2つ並ぶ文章は数式として扱われるので、`\$` とエスケープしてください。
- **CSP**: 公開ページは `script-src 'self'`・`img-src 'self' data:` など同梱アセットのみ許可します。KaTeX と Mermaid がstyle属性を使うため `style-src` のみ `'unsafe-inline'` を許可しています。外部サイトの画像を本文に直接埋め込むと表示されません（アップロードして使ってください）。
- **Cookie**: `Secure` 固定です。HTTPで動かす場合は `localhost` 以外ではログインできません（ブラウザがCookieを保存しないため）。
- **CSRF**: ログイン後はセッションごとのトークン（フォームの `csrf_token` または `X-CSRF-Token` ヘッダー）、ログインフォームはダブルサブミットCookieで保護しています。
- **ログインのレート制限**: IPごとに15分間で5回失敗すると、その後は一時的に拒否します（メモリ上で管理）。
- **QRコード**: QRアイコンは次の2か所に付きます。サイズは128〜1024px（数値入力なら64〜2048px）でその場で変えられ、PNGでダウンロードでき、URLのコピーもできます。どちらも、各マスが同じ幅になるよう整数倍で描画し、指定サイズとの差は白い余白になります。
  - 管理画面: 記事一覧の「公開URL」列と編集画面の「公開ページを開く」の後ろに付きます。QRはサーバー側で作り（`/_admin/qr?path=/<slug>/&size=<px>`）、中身は常に `BASE_URL` + 記事のパスです。
  - 公開ページ: 記事本文中のhttp(s)リンクの後ろに付きます。ページ内リンク（`#...`・脚注）、`mailto:` など、画像だけのリンク、コード内やMermaid図の中のリンクには付けません。アイコンはJSで付けるので、保存されるHTMLとフィードには入りません。QRはブラウザで作ります（同梱の qrcode-generator は最初にアイコンを押したときだけ読み込みます）。相対リンクは表示中のページのホストを基準に絶対URLにします。
- **未参照の画像**: 下書きを含むすべての記事本文に `/_media/<hash>.` が現れない画像を「未参照」とします。自動削除はしません。
- **フィードのID**: slugを変えても変わらないよう `tag:<host>,<作成日>:article-<id>` 形式にしています。
- **非公開ページ**: 編集画面の「状態」で「非公開（一覧に出さない）」を選びます。
  - 一覧ページとフィードには出ず、URLを知っている人だけが開けます。ページには `noindex` が付きます。slugを変えたときのリダイレクトは公開記事と同じです。
  - **閲覧パスワード**（任意、4〜200文字）を設定すると、開いたときにパスワード入力画面が出ます。入力画面にはタイトルや本文は出しません。
  - パスワード付きの記事は `/data/public` に書き出しません。mdpubがパスワードを確認してから、その都度レンダリングして返します（`Cache-Control: private, no-store`）。そのため `/data/public` を別のWebサーバーで配信したりコピーしたりしても、パスワード付きの本文は含まれません。
  - 正しいパスワードを入れると、署名付きCookie（記事ごと、7日間有効、HttpOnly・Secure）で閲覧できるようになります。パスワードを変更すると、発行済みのCookieはすべて無効になります。署名鍵はDBの `meta` テーブルに保存されます。
  - パスワードの試行は、IPごとに15分間で10回まで失敗できます（管理画面のログインとは別に数えます）。
  - パスワードは「公開」や「下書き」に切り替えても保存されたままで（「公開」中は無効）、「非公開」に戻すと再び有効になります。外すには「パスワードを外す」にチェックして保存します。
  - 本文の画像（`/_media/<sha256>.<ext>`）は保護されません。URLは内容のハッシュなので推測はできませんが、URLを知っていれば誰でも開けます。
- **全再生成**: 起動時に、テンプレート・アセット・レンダラーのバージョンと出力に影響する設定のハッシュを前回と比べ、異なれば全再生成します。全再生成では公開中でない記事のHTMLも掃除します。

## 開発

```sh
make test      # go test ./...
make lint      # go vet + staticcheck + gofmt
make vendor    # Mermaid / KaTeX / qrcode-generator を web/static/vendor に取得し直す
make testdata  # EXIF入りのテスト画像を再生成
```

ローカルで動かす例:

```sh
export BASE_URL=http://localhost:8080 DATA_DIR=./data ADMIN_USER=admin
export ADMIN_PASSWORD_HASH="$(echo 'your-password' | go run . hash-password)"
go run .
```

同梱ライブラリ: Mermaid 12.4.1（MIT）、KaTeX 0.19.1（MIT）、qrcode-generator 2.0.4（MIT）。ライセンスは `web/static/vendor/*/LICENSE`（qrcode-generator はファイル先頭のコメント）にあります。
