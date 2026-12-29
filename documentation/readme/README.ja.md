<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <b>日本語</b> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> このページは機械翻訳の下書きで、ネイティブによる確認はまだ済んでいません。内容が異なる場合は[英語版](../../README.md)が優先されます。[翻訳の改善](../../CONTRIBUTING.md)を歓迎します。

[ウェブサイト](https://perkyquirky.github.io/Pademelon/) · [サンプルデータのデモ](https://perkyquirky.github.io/Pademelon/demo/)

## Pademelon とは？

Pademelon は、TrueNAS Scale の libvirt/KVM 仮想マシンをもっと使いやすくするために開発しています。現在の TrueNAS の機能には、物足りない点が多くあります。

私は VM を最大 5 台ほど動かしたいだけなので、TrueNAS を Proxmox などの上で仮想化するより、すでにある機能をそのまま使うシンプルさが気に入っています。だからといって、TrueNAS の仮想化が使いにくいままでよいわけではありません。QEMU ゲストエージェントを活用できるのですから、なおさらです。

![Pademelon](../../images/Screenshot.png)

## パディメロンとはどんな動物？

パディメロンは、カンガルーやワラビーに似た、オーストラリア原産の有袋類です。一般に小柄で、大きさはクオッカと同じくらいです。ただし、パディメロンはカンガルー科の動物のグループの名前で、クオッカは属で唯一の種です。

## なぜ Pademelon という名前なのか？

有袋類は子どもを袋に入れて運びます。その姿が、中で VM が動いているハイパーバイザーを連想させます。

それに、とてもかわいいからです。

## 機能

TrueNAS Scale 25.10 で、Windows Server 2022 と Ubuntu Server 24.04 のゲストを使ってテストしています。

### 監視
- 実行中と停止中の VM の一覧（リアルタイム更新）
- ホスト名、OS、カーネル（Linux）または OS ビルド（Windows）
- CPU の構成と使用率
- メモリ使用量
- IP アドレスと NIC 名
- ドライブのパーティションと使用量（90% で「ディスクがいっぱい」と表示）
- ディスクとネットワークのスループット
- ゲストエージェントの検出とバージョン
- 時計のずれと、時計の同期ボタン
- ログイン中のゲストユーザー（シャットダウン、再起動、強制終了、復元の前に警告）
- 生の XML ビューアー
- 手動更新ボタン

### 電源
- 起動、シャットダウン、再起動、強制終了、一時停止、再開
- ゲスト OS を再起動（VM はそのまま）
- すべての VM をシャットダウン

### VM の作成と編集
- TrueNAS のすべての VM オプションを備えた作成ウィザード
- ISO またはディスクイメージから VM を作成
- 複製（新しいディスクごとに名前を指定）
- 削除（ディスクも一緒に削除可能）
- 設定とデバイスの編集：CD-ROM、ディスク、NIC、VNC または SPICE コンソール
- ディスクイメージから VM にディスクを追加
- ディスクの zvol を、スナップショットとタスクごと別のデータセットやプールへ移動

### イメージ
- コンピューターからのアップロードと URL からのダウンロード
- 形式：`.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- ダウンロードした `.xz` と `.gz` の自動展開
- SHA-256 チェック（任意）

### スナップショットとタスク
- VM ごとの ZFS スナップショット一覧
- ゲストのファイルシステムを凍結してスナップショットを作成
- 復元と削除
- スケジュール済みスナップショットタスク（ゲストの凍結あり、なし）
- レプリケーションタスクの概要
- カレンダーと次回の実行予定を表示するスケジュールエディター

### ゲストツール
- ゲストのパスワードをリセット
- SSH キーを追加
- ディスクの trim（手動またはスケジュール）

### コンソール
- ブラウザー内の VNC コンソール（noVNC）。TrueNAS の Web 画面へのアクセスは不要
- 負荷の高い VM 向けの画質設定と、切断後の自動再接続
- テキストをキー入力として VM に貼り付け（23 種類のキーボード配列に対応）

### インターフェース
- 13 言語：English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- アクセシビリティ：キーボード操作、スクリーンリーダー用ラベル、ハイコントラスト、動きの軽減に対応
- ライトとダークを含む 15 種類のカラーテーマ
- モバイル向けレイアウト
- ログイントークン

## 必要なもの

- `FULL_ADMIN` 権限を持つ TrueNAS API キー
- 自分で決めるログイントークン

これらがない場合、Pademelon は設定が必要な項目だけを表示します。詳細：[documentation/access.md](../access.md)

## はじめかた

Pademelon を使うには、VM に QEMU ゲストエージェントが必要です。TrueNAS の設定を変更する必要はありません。

1. 各 VM にゲストエージェントをインストールします。
2. [compose ファイル](../../docker-compose.yaml)をコピーし、API キーとログイントークンを設定して NAS にデプロイします。すべてのオプション：[docker-compose-examples.yaml](../../docker-compose-examples.yaml)
3. `http://<your-nas>:8088` を開きます。

詳しい手順：[documentation/setup.md](../setup.md)

Pademelon は家庭内 LAN 向けです。インターネットに公開しないでください。

## ドキュメント

すべてのページ（英語）：[documentation/README.md](../README.md)
