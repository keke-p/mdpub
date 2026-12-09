# 開発依頼: 画像付きMarkdown公開ツール「mdpub」

## 概要
1人で使う、画像付きMarkdownの公開ツールを作ってください。
ブラウザ上のGitHubライクな編集画面で記事を書き、画像をアップロードし、公開すると静的HTMLが生成されて誰でも閲覧できる状態になります。
Docker上で動かし、Traefik（TLS終端）の配下に置く前提です。

## 技術スタック（固定）
- Go（最新安定版）。単一バイナリにする
- DB: SQLite。CGO不要な `modernc.org/sqlite` を使い、WALモードにする。PostgreSQL等は使わない
- HTTP: 標準の `net/http` を使う（Go 1.22以降のルーティングパターンで十分。重いフレームワークは不要）
- テンプレート: `html/template`
- Markdown: `goldmark` と拡張機能
- フロントエンド: ビルド工程（npm等）を持たない。素のJS/CSSを `embed` でバイナリに埋め込む。Mermaid・KaTeXなど外部ライブラリはリポジトリに同梱（vendoring）し、CDNには依存しない

## ディレクトリとURL設計
- データはすべて `/data` ボリュームに置く
  - `/data/mdpub.db` … SQLite
  - `/data/public/` … 生成した静的HTMLと画像（公開ルート）
- 公開URL
  - `/<slug>/` → `/data/public/<slug>/index.html`
  - `/` → 記事一覧ページ
  - `/feed.xml` → Atomフィード
  - `/_media/<sha256>.<ext>` → アップロード画像
  - `/_assets/...` → 公開ページ用のCSS/JS（ハイライト用CSS・Mermaid・KaTeX）
- 管理URL: `/_admin/...`（要認証）
- ヘルスチェック: `/_health`
- slug（URL）は記事ごとに自由に設定できる
  - 使える文字は `a-z 0-9 - _` と、階層用の `/`（例: `notes/2026/hedgedoc`）。前後の `/`、連続する `/`、`.`、`..` は禁止
  - `_` で始まるセグメントは予約語として禁止（`_admin`、`_media` などとの衝突を防ぐ）。`feed.xml` も禁止
  - 重複は禁止
  - slugを変更した場合は、旧slugから新slugへ301リダイレクトする（redirectsテーブルで管理）

## 機能要件

### 記事
- フィールド: id, slug, title, description（任意。OGPに使う）, body（Markdown原文）, status（draft / published）, created_at, updated_at, published_at
- 下書きの記事はHTMLを出力しない。公開中の記事を下書きに戻したら、出力済みのHTMLを削除する
- 削除時は確認ダイアログを出し、出力済みのHTMLも削除する
- 公開の状態では、保存のたびにその記事のHTML・一覧ページ・フィードを再生成する
- ファイルへの書き出しはアトミックに行う（一時ファイルに書いてからrename）
- 「全再生成」ボタンとCLIのサブコマンド `mdpub rebuild` を用意する。起動時に、テンプレートのバージョンが前回生成時と異なれば自動で全再生成する

### 編集画面（GitHubのIssue/PRのコメント欄に近い操作感）
- `/_admin/` に記事一覧（状態、slug、更新日時、公開URLへのリンク）を表示する
- 編集画面の構成
  - タイトル、slug、description、状態の入力欄
  - 本文は textarea に「Write / Preview」タブ。Previewは、サーバー側で公開時と同じレンダラーを通したHTMLを表示する
  - 画像は「ペースト」「ドラッグ＆ドロップ」「ファイル選択ボタン」のどれでもアップロードできる。アップロード中はカーソル位置に `![Uploading image.png…]()` を挿入し、完了したら `![image](/_media/xxx.webp)` に置き換える（GitHubと同じ挙動）
  - Ctrl+S / Cmd+S で保存する。未保存のままページを離れようとしたら警告する
  - Tabキーでインデントできる。Markdownの補助ボタン（太字・リンク・コード・リスト）を数個置く
- textarea自体は等幅フォント・適度な行間にし、GitHubのような落ち着いた見た目にする

### 画像処理
- 受け付ける形式は JPEG / PNG / GIF / WebP。上限サイズは環境変数で設定する（既定20MB）。SVGはXSS対策のため受け付けない
- 形式はContent-Typeではなく、ファイル先頭のマジックバイトで判定する
- JPEG/PNG: EXIFのOrientationを反映して回転させてから再エンコードし、EXIF等のメタデータを除去する。長辺が上限（既定2000px、環境変数で変更可）を超える場合は縮小する
- WebP: 再エンコードはせず、RIFFチャンクのレベルで EXIF / XMP チャンクを取り除く
- GIF: アニメーションを壊さないよう、そのまま保存する
- ファイル名は、処理後のバイト列のsha256にする（同じ画像は重複保存しない）。DBに images テーブル（hash, ext, size, width, height, created_at）を持つ
- どの記事からも参照されていない画像を一覧・削除できる管理ページを用意する（自動削除はしない）

### Markdownレンダリング
- GFM（表、取り消し線、タスクリスト、自動リンク）、脚注、見出しへのアンカーID（日本語の見出しでも安定したIDにする）
- コードハイライト: chroma を使い、CSSクラス方式で出力する（インラインstyleは使わない）
- Mermaid: ` ```mermaid ` ブロックを `<pre class="mermaid">` として出力し、公開ページでは同梱したmermaid.jsで描画する
- 数式: `$...$` と `$$...$$` をMarkdownの処理で壊されないよう素通しする拡張を使い、公開ページでは同梱したKaTeXで描画する
- Mermaid・KaTeXのJS/CSSは、その記事で実際に使われている場合だけ読み込む
- Markdown中の生HTMLは、既定で無効にする（環境変数 `ALLOW_RAW_HTML=true` で有効化）

### 公開ページ（静的HTML）
- JSなしでも本文が読める、軽量でシンプルなデザインにする。GitHubのMarkdown表示に近いタイポグラフィにし、ダークモード（prefers-color-scheme）に対応する
- `<title>`、meta description、OGP（og:title, og:description, og:url, og:image＝本文の最初の画像）、canonical を出力する
- 一覧ページ: 公開記事を published_at の降順で並べる（タイトル、日付、descriptionを表示）
- Atomフィード: 公開記事の最新20件
- 絶対URLはすべて環境変数 `BASE_URL`（例: `https://p.0mm.uk`）から組み立てる。リクエストのHostやスキームから推測しない
- 公開ページには、セキュリティヘッダー（CSP、X-Content-Type-Options、Referrer-Policy）を付ける。CSPは同梱アセットだけを許可する最小限の内容にする

### 認証（編集画面のみ）
- ユーザーは1人。`ADMIN_USER` と `ADMIN_PASSWORD_HASH`（argon2id）を環境変数で渡す
- ハッシュを作るサブコマンド `mdpub hash-password` を用意する（標準入力から読み、エコーしない）
- ログイン後はランダムなセッショントークンを発行し、SQLiteに保存する（有効期限は既定30日）
- Cookieは `HttpOnly`、`Secure`、`SameSite=Lax`、`Path=/_admin`
- `/_admin` 配下のPOST/PUT/DELETEにはすべてCSRFトークンを要求する
- ログイン失敗のレート制限を設ける（IP単位。IPは `TRUSTED_PROXIES` に含まれる場合だけ X-Forwarded-For を信用する）
- ログアウトの機能を用意する

## 設定（環境変数）
| 変数 | 既定値 | 内容 |
|---|---|---|
| `BASE_URL` | （必須） | 公開URLの起点 |
| `LISTEN_ADDR` | `:8080` | 待ち受けアドレス |
| `DATA_DIR` | `/data` | データの保存先 |
| `ADMIN_USER` / `ADMIN_PASSWORD_HASH` | （必須） | 認証情報 |
| `SITE_TITLE` | `mdpub` | 一覧ページ・フィードのタイトル |
| `MAX_UPLOAD_MB` | `20` | 画像サイズの上限 |
| `IMAGE_MAX_EDGE` | `2000` | 縮小する長辺の上限 |
| `ALLOW_RAW_HTML` | `false` | 生HTMLを許可するか |
| `TRUSTED_PROXIES` | 空 | 信用するプロキシのCIDR |

必須の値が欠けていたら、起動時にエラーで終了する。

## Docker
- マルチステージビルドにする。実行イメージは distroless/static 等の最小構成で、非rootユーザーで動かす
- `/data` をVOLUMEにする。HEALTHCHECKは `/_health` を使う
- `docker-compose.yml` のサンプルを付ける（Traefikのラベル例を含む。Traefik側でTLSを終端する前提）
- `docker compose exec mdpub mdpub rebuild` のようにCLIのサブコマンドも使えるようにする

## 非機能要件・品質
- DBマイグレーションは起動時に自動で行う（バージョン管理されたSQLを埋め込む）
- 構造化ログ（`log/slog`）で、アクセスログとエラーを標準出力に出す
- バックアップ手順をREADMEに書く（SQLiteの `.backup` か `VACUUM INTO` と、`/data/public` のコピー）
- テスト: slugのバリデーション、Markdownのレンダリング（Mermaid・数式・コード）、画像のEXIF除去（テスト画像を同梱）、認証とCSRF、生成・削除の流れについて、ユニットテストまたは統合テストを書く
- `go vet` と `staticcheck` が通る状態にする

## 進め方
次の順に、各段階で動く状態を保ちながら実装してください。各段階が終わったら、何ができたかを短く報告してください。
1. プロジェクトの雛形、設定の読み込み、DBとマイグレーション、ヘルスチェック、Dockerfile
2. 認証（ログイン・ログアウト・セッション・CSRF・hash-password）
3. 記事のCRUDと編集画面（Write/Preview）
4. Markdownのレンダリングと静的HTMLの生成・削除・rebuild、一覧ページ、フィード、slug変更時のリダイレクト
5. 画像のアップロードと処理（ペースト・D&D・ボタン、EXIF除去・縮小・WebPのチャンク除去）
6. Mermaid・KaTeX・コードハイライトの同梱と、条件付きの読み込み
7. 未参照画像の管理ページ、README、docker-compose のサンプル、テストの拡充

仕様に曖昧な点や、より良い代替案があれば、実装前に質問・提案してください。
