+++
title = "自宅サーバーをCloudflare TunnelとAccessで自分だけに公開する"
url = "2026-12-27-cloudflare-tunnel-access"
date = "2026-12-27"
description = "ルーターのポートを開けずに、Cloudflare TunnelとAccessで自宅サーバーのWebアプリを自分だけが使えるように公開する方法です。設定はTerraformで管理します。"
summary = "ルーターのポートを開けずに、Cloudflare TunnelとAccessで自宅サーバーのWebアプリを自分だけに公開します。"
tags = ["Cloudflare", "Linux", "Terraform"]
categories = ["Cloudflare"]
archives = "2026/12"
+++

自宅サーバーのWebアプリを、ルーターのポートを開けずに、外出先からも自分だけが使えるように公開する方法です。

Cloudflare Tunnelでサーバーまでの通り道を作り、Cloudflare Accessで使える人を絞ります。設定はTerraformで管理します。

<!--more-->

## 構成

<img src="architecture.svg" width="480" height="578" alt="構成図。ブラウザやプログラムからのアクセスは、Cloudflare Accessで確認され、Cloudflare Tunnelを通って自宅サーバーのcloudflaredに届く。cloudflaredがAccessの署名をもう一度確認し、127.0.0.1:8080のWebアプリへ渡す。" style="display:block;max-width:100%;height:auto;margin:1em 0">

- サーバーのcloudflaredからCloudflareへ接続しに行くので、ルーターの設定は変えません。
- Webアプリは`127.0.0.1`だけで待ち受けます。同じLANの端末からも、Accessを通らずに開くことはできません。

Accessを通す相手は2種類です。

| 使い方 | 確認の方法 |
| --- | --- |
| ブラウザ | 自分のメールアドレスに届くワンタイムコード |
| ほかのプログラム | サービストークンをHTTPヘッダーに付ける |

どちらもCloudflare Zero TrustのFreeプランで使えました。ドメインのDNSはCloudflareで管理している前提です。サーバーのOSはUbuntu 24.04です。

## ダッシュボードで準備する

### Zero Trustを有効にする

[Cloudflareのダッシュボード](https://dash.cloudflare.com/)でZero Trustを開き、チーム名とプランを決めます。[公式の説明](https://developers.cloudflare.com/cloudflare-one/setup/)によると、Freeプランでも支払い情報の入力は必要ですが、請求はされません。

ログイン方法は「Integrations」の「Identity providers」で確認します。One-time PINがなければ追加します。

### サービストークンを作る

「Access controls」の「Service credentials」で作ります。Client Secretは作成時にしか表示されないので、パスワードマネージャーなどに保存します。

Terraformでも作れますが、Client Secretがstateに平文で残ります。そのためダッシュボードで作り、TerraformにはIDだけを書きます。

ここで使うIDは、末尾が`.access`のClient IDではなくUUIDです。サービストークンとOne-time PINのIDは、それぞれの詳細画面のURLの末尾で確認できました。

### TerraformのAPIトークン

次の権限を付けます。

| 対象 | 権限 |
| --- | --- |
| Zone | DNS / Edit |
| Account | Cloudflare Tunnel / Edit |
| Account | Access: Apps and Policies / Edit |

CIでplanだけを実行するトークンは、すべてReadにします。Tunnelのトークンの取得にはEditが必要なので、plan用のトークンからは読めません。

## Terraformで設定する

[main.tfをダウンロード](main.tf)

```hcl
terraform {
  required_providers {
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "~> 5.26"
    }
  }
}

variable "account_id" { type = string }
variable "zone_id" { type = string }
variable "team_name" { type = string }        # <チーム名>.cloudflareaccess.com
variable "service_token_id" { type = string } # Client IDではなく、トークンのUUID
variable "one_time_pin_id" { type = string }  # ログイン方法「One-time PIN」のID
variable "owner_email" { type = string }

locals {
  hostname = "app.example.com"
}

resource "cloudflare_zero_trust_tunnel_cloudflared" "app" {
  account_id = var.account_id
  name       = "home-server"
  config_src = "cloudflare"
}

# ほかのプログラムから使う: サービストークン
resource "cloudflare_zero_trust_access_policy" "service_token" {
  account_id = var.account_id
  name       = "app: service token"
  decision   = "non_identity"
  include    = [{ service_token = { token_id = var.service_token_id } }]
}

# ブラウザから使う: 自分のメールアドレスとワンタイムコード
resource "cloudflare_zero_trust_access_policy" "owner" {
  account_id = var.account_id
  name       = "app: owner login"
  decision   = "allow"
  include    = [{ email = { email = var.owner_email } }]
  require    = [{ login_method = { id = var.one_time_pin_id } }]
}

resource "cloudflare_zero_trust_access_application" "app" {
  account_id                = var.account_id
  name                      = "app"
  type                      = "self_hosted"
  domain                    = local.hostname
  session_duration          = "24h"
  service_auth_401_redirect = false

  policies = [
    { id = cloudflare_zero_trust_access_policy.service_token.id, precedence = 1 },
    { id = cloudflare_zero_trust_access_policy.owner.id, precedence = 2 },
  ]
}

resource "cloudflare_zero_trust_tunnel_cloudflared_config" "app" {
  account_id = var.account_id
  tunnel_id  = cloudflare_zero_trust_tunnel_cloudflared.app.id

  config = {
    ingress = [
      {
        hostname = local.hostname
        service  = "http://127.0.0.1:8080"

        # Accessの署名をcloudflaredでも検証する
        origin_request = {
          access = {
            required  = true
            team_name = var.team_name
            aud_tag   = [cloudflare_zero_trust_access_application.app.aud]
          }
        }
      },
      { service = "http_status:404" },
    ]
  }
}

# DNSは最後に作る
resource "cloudflare_dns_record" "app" {
  zone_id = var.zone_id
  name    = local.hostname
  type    = "CNAME"
  content = "${cloudflare_zero_trust_tunnel_cloudflared.app.id}.cfargotunnel.com"
  ttl     = 1
  proxied = true

  depends_on = [cloudflare_zero_trust_tunnel_cloudflared_config.app]
}
```

### ポリシーは2つに分ける

`decision`の`non_identity`は、ダッシュボードの「Service Auth」です。サービストークンには`allow`ではなくこちらを使います。ブラウザ用のポリシーは`allow`にします。

### ログイン方法も条件にする

`include`のメールアドレスだけでは、あとから別のログイン方法を追加したとき、それが同じアドレスを返せば通ってしまいます。`require`でOne-time PINを必須にしました。

### 401ではなくログイン画面を出す

`service_auth_401_redirect`を`true`にすると、サービストークンのないリクエストに401が返ります。プログラムだけが使うなら便利ですが、ブラウザにもログイン画面が出なくなるので、併用する場合は`false`にします。

### cloudflaredでも確認する

Accessを通ったリクエストには、署名（JWT）が付きます。`origin_request`の`access`を設定すると、cloudflaredがこの署名を検証し、なければ拒否します。Accessのアプリが誤って消えても、サーバーのアプリには届きません。

### DNSを最後に作る

Access、Tunnelの設定、DNSの順に作られるようにしています。Tunnelの設定は`aud`を参照しているのでAccessのあとになり、DNSには`depends_on`を付けました。保護される前に公開されるのを防ぎます。

## サーバーでcloudflaredを動かす

[公式のaptリポジトリ](https://pkg.cloudflare.com/)から入れます。

```sh
curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg \
  | sudo tee /usr/share/keyrings/cloudflare-main.gpg >/dev/null
echo 'deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main' \
  | sudo tee /etc/apt/sources.list.d/cloudflared.list
sudo apt-get update && sudo apt-get install cloudflared
```

ダッシュボードの「Networking」の「Tunnels」で作成したTunnelを開き、Tunnel tokenをコピーします。サービストークンのClient Secretとは別のもので、`eyJ`で始まる長い文字列です。

トークンは、rootだけが読めるファイルに保存します。

```sh
sudo install -d -m 700 /etc/cloudflared
sudo sh -c 'umask 077; cat > /etc/cloudflared/token'
# トークンを貼り付けてEnterを押し、Control + Dで終了
```

**/etc/systemd/system/cloudflared.service**

```ini
[Unit]
Description=Cloudflare Tunnel
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
LoadCredential=token:/etc/cloudflared/token
ExecStart=/usr/bin/cloudflared --no-autoupdate tunnel run --token-file ${CREDENTIALS_DIRECTORY}/token
DynamicUser=yes
ProtectSystem=strict
ProtectHome=yes
NoNewPrivileges=yes
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

`--token-file`を使うと、トークンがプロセスの一覧に出ません。`LoadCredential`で渡しているので、root以外の専用ユーザーで動かせます。

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now cloudflared
```

## 動作を確認する

アプリがまだない場合は、テスト用のページを`127.0.0.1`だけで公開して試せます。

```sh
mkdir -p ~/sandbox && echo 'Hello from home' > ~/sandbox/index.html
python3 -m http.server 8080 --bind 127.0.0.1 --directory ~/sandbox
```

ログインしていない状態では、ログイン画面へ転送されます。

```sh
curl -sS -o /dev/null -w '%{http_code}\n' https://app.example.com/
# 302
```

ブラウザで開くとメールアドレスを聞かれ、届いたコードを入れるとページが表示されます。`session_duration`を`24h`にしたので、ログインは24時間有効です。

プログラムからは、サービストークンを付けて呼び出します。

```sh
curl -sS -o /dev/null -w '%{http_code}\n' \
  -H "CF-Access-Client-Id: $CLIENT_ID" \
  -H "CF-Access-Client-Secret: $CLIENT_SECRET" \
  https://app.example.com/
# 200
```

LANの別の端末から`http://サーバーのIPアドレス:8080/`を開き、つながらないことも確認しておきます。

## 公開をやめるとき

cloudflaredが接続している間は、Tunnelを削除できません。先にサーバーで止めます。

```sh
sudo systemctl disable --now cloudflared
```

ダッシュボードで接続がなくなったことを確認してから、Terraformで削除します。Tunnelの割り当て（`cloudflare_zero_trust_tunnel_cloudflared_config`）は、Provider 5.26.0では単独で削除できず、stateから外れるだけです。最後にTunnelが残っていないか確認し、サービストークンもダッシュボードで削除します。

## 例: 音声合成アプリを公開する

この仕組みで、文章を読み上げるアプリを公開しました。

<img src="app.png" width="500" alt="文章を入力して読み上げるWebアプリの画面" loading="lazy" style="max-width:100%;height:auto">

<audio controls preload="none" src="sample.mp3" style="max-width:100%"></audio>

「こんにちは！このブログの記事のために、自宅サーバーで作った音声です。GPUは使っていません。」と読んでいます（AIによる合成音声）。

音声は[irodori-cpu](https://github.com/nyosegawa/irodori-cpu)で作っています。日本語の音声合成モデルIrodori-TTSをCPUだけで動かすソフトです。モデルには、DeNAが蒸留した[Irodori-TTS-v5-Small-PDD-2step](https://huggingface.co/dena-ai/Irodori-TTS-v5-Small-PDD-2step)の量子化版を使いました。

Xeon E-2136（6コア）、メモリ16GB、GPUなしのサーバーで、約10秒の音声を0.8秒ほどで作れました。

irodori-cpuはOpenAI互換のAPIサーバーになるので、Goのアプリから`127.0.0.1`経由で呼び出しています。画面写真のアプリを短くしたコードを置いておきます。`index.html.txt`は`index.html`に名前を変えて、`main.go`と同じ場所に置いてください。`genki`は、irodori-cpuに登録した声の名前です。

- [main.go](main.go)
- [index.html.txt](index.html.txt)

アプリを入れ替えても、待ち受けるアドレスが同じなら、Cloudflare側の設定は変わりません。

## 参考

- [Cloudflare: Service tokens](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/)
- [Cloudflare: Access policies](https://developers.cloudflare.com/cloudflare-one/access-controls/policies/)
- [Cloudflare: One-time PIN login](https://developers.cloudflare.com/cloudflare-one/integrations/identity-providers/one-time-pin/)
- [Cloudflare: Tunnel permissions](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/remote-tunnel-permissions/)

cloudflared 2026.12.2、Cloudflare Terraform Provider 5.26.0で確認しました。掲載したTerraformは、実際に使っている設定を1ファイルにまとめ直したもので、`terraform validate`で確認しています。
