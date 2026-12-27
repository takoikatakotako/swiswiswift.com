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
